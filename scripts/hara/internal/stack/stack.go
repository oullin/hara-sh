// Package stack drives the Docker Compose proxy stack, containerised tools, Tailscale wait, and Portless.
package stack

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"net"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/oullin/hara-sh/scripts/hara/internal/host"
	"github.com/oullin/hara-sh/scripts/hara/internal/secrets"
)

// A just-started node reports NoState, then offline, for a few seconds; a node that needs login settles at once.
var tailscaleStarting = regexp.MustCompile(`NoState|Starting|offline|failed to connect`)

// Run executes command when it is one of the Docker Compose stack shortcuts, returning handled=false otherwise.
// Every stack command prepares LOCAL_DIR as a private directory outside the checkout first.
func Run(h host.Host, command string, args []string, usage string) (bool, error) {
	action, ok := commands(h, usage)[command]

	if !ok {
		return false, nil
	}

	if err := host.PrivateDir(h.State, h.Root); err != nil {
		return true, err
	}

	return true, action(args)
}

func commands(h host.Host, usage string) map[string]func([]string) error {
	return map[string]func([]string) error{
		"up":        noArgs(usage, func() error { return up(h) }),
		"portless":  noArgs(usage, func() error { return portless(h) }),
		"init":      noArgs(usage, func() error { return initialise(h) }),
		"import-op": noArgs(usage, func() error { return importOp(h) }),
		"rotate":    noArgs(usage, func() error { return h.Call(h.Compose("run", "--rm", "--no-deps", "-T", "init", "rotate")) }),
		"status":    noArgs(usage, func() error { return status(h) }),
		"down":      noArgs(usage, func() error { return h.Call(h.Compose("--profile", "tailscale", "down")) }),
		"purge":     noArgs(usage, func() error { return purge(h) }),
		"tools":     func(args []string) error { return tools(h, args) },
		"ws-smoke":  func(args []string) error { return wsSmoke(h, args) },
		"bench":     func(args []string) error { return bench(h, args) },
		"logs": func(services []string) error {
			return h.Call(h.Compose(append([]string{"logs", "-f", "--tail=100"}, services...)...))
		},
	}
}

func noArgs(usage string, action func() error) func([]string) error {
	return func(args []string) error {
		if len(args) != 0 {
			return errors.New(usage)
		}

		return action()
	}
}

// tools runs one containerised tool; host loopback URLs become the proxy's Docker service address.
func tools(h host.Host, args []string) error {
	cmd := h.Compose(append([]string{"run", "--rm", "--no-deps", "-T", "tools"}, args...)...)
	cmd.Env = append(os.Environ(), "TOOLS_URL="+toolsURL(h))

	return h.Call(cmd)
}

func toolsURL(h host.Host) string {
	local := "http://localhost:" + h.Port()
	target := cmp.Or(h.Getenv("URL"), local)

	if target == local || target == "http://127.0.0.1:"+h.Port() {
		return "http://proxy:8317"
	}

	return target
}

// wsSmoke takes the idle time, then any extra addresses (the tailnet URL).
func wsSmoke(h host.Host, args []string) error {
	idle := "0s"

	if len(args) > 0 {
		idle, args = cmp.Or(args[0], idle), args[1:]
	}

	return tools(h, append([]string{"wssmoke", "-idle", idle, toolsURL(h)}, args...))
}

// bench takes the request count, the Claude model and the Codex model; an empty model skips its API.
func bench(h host.Host, args []string) error {
	if len(args) > 3 {
		return errors.New("usage: hara bench [N] CLAUDE_MODEL CODEX_MODEL")
	}

	values := make([]string, 3)
	copy(values, args)

	return tools(h, []string{
		"bench",
		"-n",
		cmp.Or(
			values[0],
			"5",
		),
		"-claude-model",
		values[1],
		"-codex-model",
		values[2],
		toolsURL(h),
	})
}

func status(h host.Host) error {
	if err := h.Call(h.Compose("ps")); err != nil {
		return err
	}

	if err := tools(h, []string{"status"}); err != nil {
		return err
	}

	h.Log("Host endpoint: http://localhost:%s", h.Port())

	// Tailscale is optional; show its login/address only when enabled and running.
	running, _ := h.Output(h.Compose("--profile", "tailscale", "ps", "-q", "--status", "running", "tailscale"))

	if strings.TrimSpace(running) == "" {
		return nil
	}

	waitTailscale(h)

	if h.Call(h.Compose("exec", "-T", "tailscale", "tailscale", "status", "--peers=false")) != nil {
		h.Log("! Tailscale needs attention; authorize its device before using the tailnet URL")
	}

	return nil
}

func waitTailscale(h host.Host) {
	for attempt := 1; attempt <= 15; attempt++ {
		cmd := h.Compose("exec", "-T", "tailscale", "tailscale", "status", "--peers=false")

		var state strings.Builder

		cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, &state, &state
		_ = h.Call(cmd)

		if state.Len() > 0 && !tailscaleStarting.MatchString(state.String()) {
			return
		}

		if attempt == 1 {
			h.Log("Waiting for Tailscale to connect...")
		}

		h.Sleep(time.Second)
	}
}

// portless serves https://hara.local in LAN mode; skipped when portless is not installed.
// Starting the proxy on port 443 may ask for sudo unless `portless service install --lan` was run.
// HARA_LAN_TARGET=proxy routes it to the full proxy, management panel included, instead of the
// inference-only listener; the panel is then reachable from the LAN behind its password.
func portless(h host.Host) error {
	if !h.Look("portless") {
		h.Log("portless not installed; skipping https://hara.local")

		return nil
	}

	service, port, listener := "ingress", "8318", "inference listener"

	switch target := h.Getenv("HARA_LAN_TARGET"); target {
	case "", "ingress":
	case "proxy":
		service, port, listener = "proxy", "8317", "proxy"
	default:
		return fmt.Errorf("HARA_LAN_TARGET %q: choose ingress or proxy", target)
	}

	published, err := h.Output(h.Compose("port", service, port))

	if err != nil {
		return fmt.Errorf("start the %s with make up: %w", listener, err)
	}

	address, ingressPort, err := net.SplitHostPort(strings.TrimSpace(published))

	if err != nil || address != "127.0.0.1" || ingressPort == "" || ingressPort == "0" {
		return fmt.Errorf("the %s must publish a loopback port; run make up", listener)
	}

	if h.Call(h.Command("portless", "proxy", "start", "--lan")) != nil {
		h.Log("! portless proxy did not start; https://hara.local is unavailable")

		return nil
	}

	return h.Call(h.Command("portless", "alias", "hara", ingressPort, "--force"))
}

// Older installs pointed this alias directly at the management listener.
func removePortlessAlias(h host.Host) error {
	if !h.Look("portless") {
		return nil
	}

	var stderr bytes.Buffer
	command := h.Command("portless", "alias", "--remove", "hara")
	command.Stderr = &stderr

	if err := h.Call(command); err != nil && !strings.Contains(stderr.String(), "No alias found for") {
		return fmt.Errorf("remove the existing Hara Portless alias before starting: %w: %s", err, strings.TrimSpace(
			stderr.String(),
		))
	}

	return nil
}

// up prepares images before touching the running stack, then waits for readiness.
// Existing keys are preserved; readers restart after the configuration is rendered.
func up(h host.Host) error {
	if !h.Quiet(h.Command("docker", "info")) {
		return errors.New("Docker is not running")
	}

	for _, args := range [][]string{
		{"config", "--quiet"},
		{"build", "init", "proxy"},
	} {
		if err := h.Call(h.Compose(args...)); err != nil {
			return err
		}
	}

	if err := removePortlessAlias(h); err != nil {
		return err
	}

	if err := h.Call(
		h.Compose("up", "-d", "--no-build", "--force-recreate", "--wait", "--wait-timeout", "60"),
	); err != nil {
		return err
	}

	if err := tools(h, []string{"health"}); err != nil {
		return err
	}

	if h.Getenv("HARA_LAN") == "1" {
		if err := portless(h); err != nil {
			return err
		}
	}

	return status(h)
}

func initialise(h host.Host) error {
	if err := h.Call(h.Compose("build", "init")); err != nil {
		return err
	}

	return h.Call(h.Compose("run", "--rm", "--no-deps", "-T", "init", "init"))
}

// purge leaves Docker to rebuild or pull everything on the next up; private state in LOCAL_DIR is kept.
func purge(h host.Host) error {
	if err := h.Call(h.Compose(
		"--profile",
		"tailscale",
		"--profile",
		"tools",
		"down",
		"--rmi",
		"all",
		"--volumes",
		"--remove-orphans",
	)); err != nil {
		return err
	}

	if err := h.Call(h.Command("docker", "builder", "prune", "-f")); err != nil {
		return err
	}

	if h.Look("portless") {
		_ = h.Call(h.Command("portless", "alias", "--remove", "hara"))
	}

	h.Log("Private state kept in %s; delete it yourself to remove keys and provider logins.", h.State)

	return nil
}

func importOp(h host.Host) error {
	if !h.Look("op") {
		return errors.New("install and sign in to the optional 1Password CLI first")
	}

	values := make([]string, 2)

	for i, field := range []string{secrets.APIField, secrets.ManagementField} {
		value, err := h.Output(secrets.OpRead(h, field))

		if err != nil {
			return err
		}

		values[i] = strings.TrimRight(value, "\n")
	}

	if err := h.Call(h.Compose("build", "init")); err != nil {
		return err
	}

	cmd := h.Compose("run", "--rm", "--no-deps", "-T", "init", "import")
	cmd.Stdin = strings.NewReader(values[0] + "\n" + values[1] + "\n")

	return h.Call(cmd)
}
