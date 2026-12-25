package stack

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/oullin/hara-sh/scripts/hara/internal/host"
	"github.com/oullin/hara-sh/scripts/hara/internal/hosttest"
)

func runStack(t *testing.T, h host.Host, args ...string) error {
	t.Helper()

	handled, err := Run(h, args[0], args[1:], "usage")

	if !handled {
		t.Fatalf("stack did not handle %q", args[0])
	}

	return err
}

func TestToolsMapsLoopbackToTheProxyService(t *testing.T) {
	for _, tc := range []struct{ url, port, want string }{
		{"", "", "http://proxy:8317"},
		{"http://localhost:8317", "", "http://proxy:8317"},
		{"http://127.0.0.1:9000", "9000", "http://proxy:8317"},
		{"http://127.0.0.1:9000", "", "http://127.0.0.1:9000"},
		{"https://hara.local", "", "https://hara.local"},
	} {
		h := hosttest.New(t, map[string]string{"URL": tc.url, "HARA_PORT": tc.port})

		if err := runStack(t, h.Host, "tools", "quota"); err != nil {
			t.Fatal(err)
		}

		line := "compose run --rm --no-deps -T tools quota"
		hosttest.AssertCalls(t, h.Fake.Calls, line)

		if !slices.Contains(h.Fake.Envs[line], "TOOLS_URL="+tc.want) {
			t.Errorf("URL %q: TOOLS_URL missing %q", tc.url, tc.want)
		}
	}
}

func TestWsSmokeAndBenchArguments(t *testing.T) {
	h := hosttest.New(t, map[string]string{"URL": "https://hara.local"})

	for _, args := range [][]string{
		{"ws-smoke"},
		{"ws-smoke", "2m", "https://cliproxy.example.ts.net"},
		{"bench", "3", "claude-haiku", ""},
		{"bench"},
	} {
		if err := runStack(t, h.Host, args...); err != nil {
			t.Fatal(err)
		}
	}

	hosttest.AssertCalls(t, h.Fake.Calls,
		"compose run --rm --no-deps -T tools wssmoke -idle 0s https://hara.local",
		"compose run --rm --no-deps -T tools wssmoke -idle 2m https://hara.local https://cliproxy.example.ts.net",
		"compose run --rm --no-deps -T tools bench -n 3 -claude-model claude-haiku -codex-model  https://hara.local",
		"compose run --rm --no-deps -T tools bench -n 5 -claude-model  -codex-model  https://hara.local",
	)
}

func TestStackShortcuts(t *testing.T) {
	h := hosttest.New(t, nil)

	for _, command := range []string{"init", "rotate", "down"} {
		if err := runStack(t, h.Host, command); err != nil {
			t.Fatal(err)
		}
	}

	if err := runStack(t, h.Host, "logs", "proxy"); err != nil {
		t.Fatal(err)
	}

	hosttest.AssertCalls(t, h.Fake.Calls,
		"compose build init",
		"compose run --rm --no-deps -T init init",
		"compose run --rm --no-deps -T init rotate",
		"compose --profile tailscale down",
		"compose logs -f --tail=100 proxy",
	)

	if info, err := os.Stat(h.State); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("private state directory was not prepared: %v", err)
	}
}

func TestUpStopsWithoutDocker(t *testing.T) {
	h := hosttest.New(t, nil)
	h.Fake.Respond = hosttest.Failing("docker info")

	if err := runStack(t, h.Host, "up"); err == nil || err.Error() != "Docker is not running" {
		t.Fatalf("err = %v", err)
	}

	hosttest.AssertCalls(t, h.Fake.Calls, "docker info")
}

func TestUpStartsTheStackAndOptInPortless(t *testing.T) {
	h := hosttest.New(
		t,
		map[string]string{"HARA_PORT": "9000", "HARA_INGRESS_PORT": "9001", "HARA_LAN": "1"},
		"portless",
	)
	h.Fake.Respond = func(line string, cmd *exec.Cmd) error {
		if line == "compose port ingress 8318" {
			fmt.Fprintln(cmd.Stdout, "127.0.0.1:9001")
		}

		return nil
	}

	if err := runStack(t, h.Host, "up"); err != nil {
		t.Fatal(err)
	}

	hosttest.AssertCalls(t, h.Fake.Calls,
		"docker info",
		"compose config --quiet",
		"compose build init proxy",
		"portless alias --remove hara",
		"compose up -d --no-build --force-recreate --wait --wait-timeout 60",
		"compose run --rm --no-deps -T tools health",
		"compose port ingress 8318",
		"portless proxy start --lan",
		"portless alias hara 9001 --force",
		"compose ps",
		"compose run --rm --no-deps -T tools status",
		"compose --profile tailscale ps -q --status running tailscale",
	)

	if !strings.Contains(h.Out.String(), "Host endpoint: http://localhost:9000") {
		t.Errorf("output: %s", h.Out)
	}
}

func TestUpRemovesLegacyPortlessAliasWithoutEnablingLAN(t *testing.T) {
	h := hosttest.New(t, nil, "portless")
	h.Fake.Respond = func(line string, cmd *exec.Cmd) error {
		if line == "portless alias --remove hara" {
			fmt.Fprintln(cmd.Stderr, `Error: No alias found for "hara.local".`)

			return host.ExitStatus(1)
		}

		return nil
	}

	if err := runStack(t, h.Host, "up"); err != nil {
		t.Fatal(err)
	}

	if !slices.Contains(h.Fake.Calls, "portless alias --remove hara") ||
		slices.Contains(h.Fake.Calls, "portless proxy start --lan") {
		t.Fatalf("unexpected Portless calls: %v", h.Fake.Calls)
	}
}

func TestUpStopsAtFailedPreparationOrReadiness(t *testing.T) {
	steps := []string{
		"docker info",
		"compose config --quiet",
		"compose build init proxy",
		"portless alias --remove hara",
		"compose up -d --no-build --force-recreate --wait --wait-timeout 60",
	}

	for i, step := range steps[1:] {
		t.Run(step, func(t *testing.T) {
			h := hosttest.New(t, nil, "portless")
			h.Fake.Respond = hosttest.Failing(step)

			if err := runStack(t, h.Host, "up"); err == nil {
				t.Fatal("failed preparation or readiness reported success")
			}

			hosttest.AssertCalls(t, h.Fake.Calls, steps[:i+2]...)
		})
	}
}

func TestPortlessCanTargetTheFullProxy(t *testing.T) {
	h := hosttest.New(t, map[string]string{"HARA_LAN_TARGET": "proxy"}, "portless")
	h.Fake.Respond = func(line string, cmd *exec.Cmd) error {
		if line == "compose port proxy 8317" {
			fmt.Fprintln(cmd.Stdout, "127.0.0.1:9000")
		}

		return nil
	}

	if err := runStack(t, h.Host, "portless"); err != nil {
		t.Fatal(err)
	}

	hosttest.AssertCalls(t, h.Fake.Calls,
		"compose port proxy 8317",
		"portless proxy start --lan",
		"portless alias hara 9000 --force",
	)

	h = hosttest.New(t, map[string]string{"HARA_LAN_TARGET": "panel"}, "portless")

	if err := runStack(t, h.Host, "portless"); err == nil || !strings.Contains(err.Error(), "choose ingress or proxy") {
		t.Fatalf("err = %v", err)
	}

	if len(h.Fake.Calls) != 0 {
		t.Fatalf("unexpected calls: %v", h.Fake.Calls)
	}
}

func TestPortlessIsOptional(t *testing.T) {
	h := hosttest.New(t, nil)

	if err := runStack(t, h.Host, "portless"); err != nil || len(h.Fake.Calls) != 0 ||
		!strings.Contains(h.Out.String(), "portless not installed") {
		t.Fatalf("err %v, calls %v, output %s", err, h.Fake.Calls, h.Out)
	}

	h = hosttest.New(t, nil, "portless")
	h.Fake.Respond = func(line string, cmd *exec.Cmd) error {
		if line == "compose port ingress 8318" {
			fmt.Fprintln(cmd.Stdout, "127.0.0.1:8318")
		}

		return hosttest.Failing("portless proxy start --lan")(line, cmd)
	}

	if err := runStack(t, h.Host, "portless"); err != nil ||
		!strings.Contains(h.Out.String(), "https://hara.local is unavailable") {
		t.Fatalf("err %v, output %s", err, h.Out)
	}

	hosttest.AssertCalls(t, h.Fake.Calls, "compose port ingress 8318", "portless proxy start --lan")

	h = hosttest.New(t, nil, "portless")

	if err := runStack(t, h.Host, "portless"); err == nil {
		t.Fatal("Portless started without a published inference port")
	}

	hosttest.AssertCalls(t, h.Fake.Calls, "compose port ingress 8318")
}

func TestStatusWaitsForTailscale(t *testing.T) {
	const tailscale = "compose exec -T tailscale tailscale status --peers=false"

	h := hosttest.New(t, nil)
	checks := 0
	h.Fake.Respond = func(line string, cmd *exec.Cmd) error {
		switch line {
		case "compose --profile tailscale ps -q --status running tailscale":
			fmt.Fprintln(cmd.Stdout, "abc123")
		case tailscale:
			checks++

			if checks < 3 {
				fmt.Fprintln(cmd.Stdout, "Tailscale is stopped: NoState")

				return nil
			}

			if checks == 3 {
				fmt.Fprintln(cmd.Stdout, "100.64.0.1 cliproxy")

				return nil
			}

			return host.ExitStatus(1)
		}

		return nil
	}

	if err := runStack(t, h.Host, "status"); err != nil {
		t.Fatal(err)
	}

	if checks != 4 || strings.Count(h.Out.String(), "Waiting for Tailscale") != 1 ||
		!strings.Contains(h.Out.String(), "Tailscale needs attention") {
		t.Fatalf("checks %d, output %s", checks, h.Out)
	}
}

func TestPurgeKeepsPrivateState(t *testing.T) {
	h := hosttest.New(t, nil, "portless")
	h.Fake.Respond = hosttest.Failing("portless alias --remove hara")

	if err := runStack(t, h.Host, "purge"); err != nil {
		t.Fatal(err)
	}

	hosttest.AssertCalls(t, h.Fake.Calls,
		"compose --profile tailscale --profile tools down --rmi all --volumes --remove-orphans",
		"docker builder prune -f",
		"portless alias --remove hara",
	)

	if !strings.Contains(h.Out.String(), "Private state kept in "+h.State) {
		t.Errorf("output: %s", h.Out)
	}
}

func TestImportOpPipesBothCredentials(t *testing.T) {
	env := map[string]string{"OP_ACCOUNT": "my.1password.com", "OP_VAULT": "Private", "OP_ITEM_NAME": "cli-proxy-api"}

	if err := runStack(t, hosttest.New(t, env).Host, "import-op"); err == nil {
		t.Fatal("import-op ran without the 1Password CLI")
	}

	h := hosttest.New(t, env, "op")
	h.Fake.Respond = func(line string, cmd *exec.Cmd) error {
		if strings.HasPrefix(line, "op read") {
			fmt.Fprintf(cmd.Stdout, "value-for-%s\n\n", filepath.Base(cmd.Args[len(cmd.Args)-1]))
		}

		return nil
	}

	if err := runStack(t, h.Host, "import-op"); err != nil {
		t.Fatal(err)
	}

	importLine := "compose run --rm --no-deps -T init import"
	hosttest.AssertCalls(t, h.Fake.Calls,
		"op read --account my.1password.com op://Private/cli-proxy-api/claude-api-key",
		"op read --account my.1password.com op://Private/cli-proxy-api/management-password",
		"compose build init",
		importLine,
	)

	if got := h.Fake.Stdin[importLine]; got != "value-for-claude-api-key\nvalue-for-management-password\n" {
		t.Errorf("import input = %q", got)
	}
}
