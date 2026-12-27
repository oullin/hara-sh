package t3

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/oullin/hara-sh/scripts/hara/internal/clients"
	"github.com/oullin/hara-sh/scripts/hara/internal/host"
	"github.com/oullin/hara-sh/scripts/hara/internal/hosttest"
)

const t3Template = "model_provider = \"hara-proxy\"\nbase_url = \"http://localhost:8317/v1\"\nauth.command = \"" +
	clients.KeyPlaceholder + "\"\n"

func newT3Host(t *testing.T, env map[string]string, installed ...string) hosttest.Host {
	t.Helper()

	h := hosttest.New(t, env, installed...)

	for path, content := range map[string]string{"codex/proxy.config.toml": t3Template, "bin/hara": ""} {
		if err := os.WriteFile(filepath.Join(h.Root, path), []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	return h
}

func TestT3PicksTheProxyAddress(t *testing.T) {
	h := newT3Host(t, map[string]string{"T3_URL": "https://cliproxy.example.ts.net/"}, "portless")

	if settings, err := loadSettings(h.Host); err != nil || settings.url != "https://cliproxy.example.ts.net" ||
		settings.ca != "" {
		t.Fatalf("T3_URL: %+v, %v", settings, err)
	}

	env := map[string]string{"HARA_PORT": "9000"}
	h = newT3Host(t, env, "portless")

	if settings, _ := loadSettings(h.Host); settings.url != "http://localhost:9000" || settings.ca != "" {
		t.Fatalf("portless without its certificate authority: %+v", settings)
	}

	ca := filepath.Join(h.Home, ".portless", "ca.pem")

	if err := os.MkdirAll(filepath.Dir(ca), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(ca, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	if settings, _ := loadSettings(h.Host); settings.url != "http://localhost:9000" || settings.ca != "" {
		t.Fatalf("portless without LAN opt-in: %+v", settings)
	}

	env["HARA_LAN"] = "1"

	if settings, _ := loadSettings(h.Host); settings.url != "https://hara.local" || settings.ca != ca {
		t.Fatalf("portless: %+v", settings)
	}

	env["HARA_LAN_NAME"] = "hara-laptop"

	if settings, _ := loadSettings(h.Host); settings.url != "https://hara-laptop.local" || settings.ca != ca {
		t.Fatalf("custom Portless name: %+v", settings)
	}

	env["T3_URL"] = "https://example.ts.net"

	if settings, _ := loadSettings(h.Host); settings.url != env["T3_URL"] || settings.ca != "" {
		t.Fatalf("T3_URL must take precedence over LAN settings: %+v", settings)
	}

	if _, err := loadSettings(newT3Host(t, map[string]string{"T3_TAILSCALE_PORT": "443x"}).Host); err == nil {
		t.Fatal("accepted an invalid Tailscale port")
	}

	if err := Run(h.Host, []string{"nope"}); err == nil {
		t.Fatal("accepted an unknown t3 action")
	}
}

func TestT3SetupWritesTheCodexHomeAndTailscalePort(t *testing.T) {
	h := newT3Host(t, map[string]string{"T3_URL": "https://hara.local"})
	desktop := filepath.Join(h.Home, ".t3", "userdata", "desktop-settings.json")

	if err := Run(h.Host, nil); err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(h.Out.String(), "T3 Code desktop settings not found") ||
		!strings.Contains(h.Out.String(), "ca.pem is missing") {
		t.Fatalf("output: %s", h.Out)
	}

	if err := os.MkdirAll(filepath.Dir(desktop), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(desktop, []byte(
		`{"theme":"dark","tailscaleServePort":443,"window":{"width":1200}}`,
	), 0o640); err != nil {
		t.Fatal(err)
	}

	h.Out.Reset()

	if err := Run(h.Host, []string{"setup"}); err != nil {
		t.Fatal(err)
	}

	config, _ := os.ReadFile(filepath.Join(h.Home, ".codex-t3-hara", "config.toml"))

	if !strings.Contains(string(config), "base_url = \"https://hara.local/v1\"\n") ||
		!strings.Contains(string(config), filepath.Join(h.Root, "bin", "hara")) {
		t.Errorf("Codex config: %s", config)
	}

	var settings map[string]any

	content, _ := os.ReadFile(desktop)

	if err := json.Unmarshal(content, &settings); err != nil || settings["tailscaleServePort"] != float64(8443) ||
		settings["theme"] != "dark" || settings["window"] == nil {
		t.Errorf("desktop settings: %s", content)
	}

	if info, _ := os.Stat(desktop); info.Mode().Perm() != 0o640 {
		t.Errorf("desktop settings mode = %v", info.Mode().Perm())
	}

	for _, want := range []string{
		"T3 Code serves Tailscale HTTPS on port 8443",
		"ANTHROPIC_BASE_URL     https://hara.local\n",
		filepath.Join(h.Root, "bin", "hara") + " key claude-api-key",
		"NODE_EXTRA_CA_CERTS    " + filepath.Join(h.Home, ".portless", "ca.pem"),
		"CODEX_CA_CERTIFICATE   ",
	} {
		if !strings.Contains(h.Out.String(), want) {
			t.Errorf("output is missing %q:\n%s", want, h.Out)
		}
	}

	current := `{ "tailscaleServePort": 8443, "theme": "dark" }`

	if err := os.WriteFile(desktop, []byte(current), 0o640); err != nil {
		t.Fatal(err)
	}

	h.Out.Reset()

	if err := Run(h.Host, nil); err != nil {
		t.Fatal(err)
	}

	if content, _ := os.ReadFile(desktop); string(content) != current ||
		!strings.Contains(h.Out.String(), "already serves Tailscale HTTPS on port 8443") {
		t.Errorf("rewrote desktop settings that already had the port: %s\n%s", content, h.Out)
	}

	if err := os.WriteFile(desktop, []byte(`[]`), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := Run(h.Host, nil); err == nil {
		t.Error("rewrote desktop settings that are not a JSON object")
	}
}

func TestT3SetupHidesCursorAttribution(t *testing.T) {
	h := newT3Host(t, nil)
	path := filepath.Join(h.Home, ".cursor", "cli-config.json")

	if err := Run(h.Host, nil); err != nil {
		t.Fatal(err)
	}

	if host.Exists(path) || !strings.Contains(h.Out.String(), "Cursor config not found") {
		t.Fatalf("created a Cursor config the CLI had not written:\n%s", h.Out)
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte(`{"version":1,"maxMode":false,"limit":9007199254740993}`), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := Run(h.Host, nil); err != nil {
		t.Fatal(err)
	}

	content, _ := os.ReadFile(path)

	var cursor map[string]any

	if err := json.Unmarshal(content, &cursor); err != nil || fmt.Sprint(
		cursor["attribution"],
	) != fmt.Sprint(map[string]any{"attributeCommitsToAgent": false, "attributePRsToAgent": false}) ||
		cursor["version"] != float64(1) || !strings.Contains(string(content), "9007199254740993") {
		t.Errorf("Cursor config: %s", content)
	}

	if !strings.Contains(h.Out.String(), "Cursor commits and pull requests carry no attribution") {
		t.Errorf("output: %s", h.Out)
	}
}

func TestT3SetupHidesClaudeAttribution(t *testing.T) {
	h := newT3Host(t, nil)
	path := filepath.Join(h.Home, ".claude-hara", "settings.json")
	hidden := map[string]any{"commit": "", "pr": "", "sessionUrl": false}

	if err := Run(h.Host, nil); err != nil {
		t.Fatal(err)
	}

	var claude map[string]any

	content, _ := os.ReadFile(path)

	if err := json.Unmarshal(content, &claude); err != nil || fmt.Sprint(claude["attribution"]) != fmt.Sprint(hidden) {
		t.Errorf("new Claude settings: %s", content)
	}

	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Errorf("Claude settings mode = %v", info.Mode().Perm())
	}

	if !strings.Contains(h.Out.String(), "carry no attribution") {
		t.Errorf("output: %s", h.Out)
	}

	if err := os.WriteFile(path, []byte(`{"model":"opus","disabledMcpjsonServers":["executor"]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := Run(h.Host, nil); err != nil {
		t.Fatal(err)
	}

	claude = nil
	content, _ = os.ReadFile(path)

	if err := json.Unmarshal(content, &claude); err != nil || fmt.Sprint(
		claude["attribution"],
	) != fmt.Sprint(hidden) || claude["model"] != "opus" || claude["disabledMcpjsonServers"] == nil {
		t.Errorf("existing Claude settings: %s", content)
	}

	custom := `{ "attribution": { "pr": "Made by me" } }`

	if err := os.WriteFile(path, []byte(custom), 0o600); err != nil {
		t.Fatal(err)
	}

	h.Out.Reset()

	if err := Run(h.Host, nil); err != nil {
		t.Fatal(err)
	}

	if content, _ := os.ReadFile(path); string(content) != custom ||
		!strings.Contains(h.Out.String(), "already configured") {
		t.Errorf("replaced an existing attribution: %s\n%s", content, h.Out)
	}

	if err := os.WriteFile(path, []byte(`[]`), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := Run(h.Host, nil); err == nil {
		t.Error("rewrote Claude settings that are not a JSON object")
	}
}

func TestClaudeLauncher(t *testing.T) {
	const binary = "/opt/hara/t3/claude-portless.ts"
	env := map[string]string{"T3_CLAUDE_BINARY": binary, "T3_URL": "https://hara-laptop.local"}
	h := newT3Host(t, env, binary)

	if err := Run(h.Host, nil); err != nil || !strings.Contains(h.Out.String(), binary) {
		t.Fatalf("launcher missing from setup: %v, %s", err, h.Out)
	}

	h.Fake.Respond = func(line string, cmd *exec.Cmd) error {
		switch {
		case strings.HasSuffix(line, "tools key claude-api-key"):
			fmt.Fprintln(cmd.Stdout, "client-key-value")
		case strings.HasPrefix(line, binary+" "):
			fmt.Fprintln(cmd.Stdout, "pong")
		}

		return nil
	}

	settings, err := loadSettings(h.Host)

	if err != nil {
		t.Fatal(err)
	}

	if err := t3Claude(h.Host, settings); err != nil {
		t.Fatal(err)
	}

	call := binary + " -p --model claude-haiku-4-5-20251001 Reply with exactly: pong"

	if !slices.Contains(h.Fake.Envs[call], "ANTHROPIC_BASE_URL="+env["T3_URL"]) {
		t.Errorf("launcher did not get the configured URL: %v", h.Fake.Calls)
	}

	if err := t3Claude(newT3Host(t, env).Host, settings); err == nil {
		t.Fatal("skipped a missing explicit launcher")
	}
}

func TestT3Smoke(t *testing.T) {
	healthy := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(healthy.Close)

	port := strings.TrimPrefix(healthy.URL, "http://127.0.0.1:")
	env := map[string]string{"HARA_PORT": port, "MODEL": "claude-test"}

	if err := Run(newT3Host(t, env).Host, []string{"smoke"}); err == nil ||
		!strings.Contains(err.Error(), "run: make t3") {
		t.Fatalf("smoke ran without the Codex home: %v", err)
	}

	h := newT3Host(t, env, "claude")
	codexHome := filepath.Join(h.Home, ".codex-t3-hara")

	if err := Run(h.Host, []string{"setup"}); err != nil {
		t.Fatal(err)
	}

	h.Fake.Calls = nil
	h.Fake.Respond = func(line string, cmd *exec.Cmd) error {
		switch {
		case strings.HasSuffix(line, "tools key claude-api-key"):
			fmt.Fprintln(cmd.Stdout, "client-key-value")
		case strings.HasPrefix(line, "claude "), strings.HasPrefix(line, "codex "):
			fmt.Fprintln(cmd.Stdout, "pong")
		}

		return nil
	}

	if err := Run(h.Host, []string{"smoke"}); err != nil {
		t.Fatal(err)
	}

	claude := "claude -p --model claude-test Reply with exactly: pong"
	codex := "codex exec --skip-git-repo-check Reply with exactly: pong"
	hosttest.AssertCalls(t, h.Fake.Calls,
		"docker image inspect hara-tools:local",
		"compose run --rm --no-deps -T tools key claude-api-key",
		claude,
		codex,
	)

	for _, want := range []string{
		"ANTHROPIC_AUTH_TOKEN=client-key-value",
		"ANTHROPIC_API_KEY=",
		"ANTHROPIC_BASE_URL=http://localhost:" + port,
		"CLAUDE_CONFIG_DIR=" + filepath.Join(h.Home, ".claude-hara"),
	} {
		if !slices.Contains(h.Fake.Envs[claude], want) {
			t.Errorf("Claude environment is missing %s", want)
		}
	}

	if !slices.Contains(h.Fake.Envs[codex], "CODEX_HOME="+codexHome) || slices.ContainsFunc(
		h.Fake.Envs[codex],
		func(value string) bool { return strings.HasPrefix(value, "CODEX_CA_CERTIFICATE=") },
	) {
		t.Errorf("Codex environment: %v", h.Fake.Envs[codex])
	}

	if !strings.Contains(h.Out.String(), "ok: Claude answered pong") || !strings.Contains(
		h.Out.String(),
		"ok: Codex answered pong over the WebSocket ("+filepath.Join(codexHome, "config.toml"),
	) {
		t.Errorf("output: %s", h.Out)
	}

	if err := os.WriteFile(filepath.Join(codexHome, "config.toml"), []byte("[tui]\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	h.Fake.Calls = nil

	if err := Run(h.Host, []string{"smoke"}); err == nil || !strings.Contains(
		err.Error(),
		`does not route Codex through Hara (model_provider is "", want "hara-proxy"); run: make t3`,
	) {
		t.Errorf("smoke accepted a Codex home without the Hara provider: %v", err)
	}

	if slices.Contains(h.Fake.Calls, codex) {
		t.Errorf("smoke sent a Codex turn: %v", h.Fake.Calls)
	}

	skip := newT3Host(t, env)

	if err := Run(skip.Host, []string{"setup"}); err != nil {
		t.Fatal(err)
	}

	skip.Fake.Respond = func(_ string, cmd *exec.Cmd) error { fmt.Fprintln(cmd.Stdout, "pong"); return nil }

	if err := Run(skip.Host, []string{"smoke"}); err != nil ||
		!strings.Contains(skip.Out.String(), "claude is not installed") {
		t.Fatalf("err %v, output %s", err, skip.Out)
	}
}
