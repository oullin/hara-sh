package clients

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/oullin/hara-sh/scripts/hara/internal/hosttest"
	"github.com/pelletier/go-toml/v2"
)

func TestBackupCopiesPrivateSettings(t *testing.T) {
	h := hosttest.New(t, nil)
	source := filepath.Join(h.Home, ".codex")

	if err := os.MkdirAll(filepath.Join(source, "openai.config.toml"), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(source, "config.toml"), []byte("model = \"x\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := Backup(h.Host, []string{"codex"}); err != nil {
		t.Fatal(err)
	}

	dest := filepath.Join(h.State, "backups", "codex")
	entries, _ := os.ReadDir(dest)
	info, err := os.Stat(filepath.Join(dest, "config.toml"))

	if err != nil || info.Mode().Perm() != 0o600 || len(entries) != 1 {
		t.Fatalf("backup: %v, entries %v", err, entries)
	}

	if !strings.Contains(h.Out.String(), "saved private Codex settings") {
		t.Errorf("output: %s", h.Out)
	}

	inside := hosttest.New(t, nil)
	inside.Getenv = func(name string) string {
		return map[string]string{"BACKUP_DIR": filepath.Join(inside.Root, "backups")}[name]
	}

	if err := Backup(inside.Host, []string{"claude"}); err == nil {
		t.Fatal("backup was written inside the checkout")
	}
}

func TestCodexProfileInstallsTheHelperPath(t *testing.T) {
	codexHome := filepath.Join(t.TempDir(), "codex")
	h := hosttest.New(t, map[string]string{"CODEX_HOME": codexHome})
	template := "base_url = \"http://localhost:8317/v1\"\nauth.command = \"" + KeyPlaceholder + "\"\n"

	if err := os.WriteFile(filepath.Join(h.Root, "codex", "proxy.config.toml"), []byte(template), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := CodexProfile(h.Host); err == nil ||
		!strings.Contains(err.Error(), "bin/hara is missing") {
		t.Fatalf("installed a profile without the helper: %v", err)
	}

	h.Root = filepath.Join(h.Root, `quote"and\slash`)

	for _, dir := range []string{"codex", "bin"} {
		if err := os.MkdirAll(filepath.Join(h.Root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	for path, content := range map[string]string{"codex/proxy.config.toml": template, "bin/hara": ""} {
		if err := os.WriteFile(filepath.Join(h.Root, path), []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	if err := CodexProfile(h.Host); err != nil {
		t.Fatal(err)
	}

	profile := filepath.Join(codexHome, "proxy.config.toml")
	content, _ := os.ReadFile(profile)
	escaped := strings.ReplaceAll(strings.ReplaceAll(filepath.Join(h.Root, "bin", "hara"), `\`, `\\`), `"`, `\"`)

	if string(content) != "base_url = \""+defaultCodexURL+"\"\nauth.command = \""+escaped+"\"\n" {
		t.Errorf("profile = %s", content)
	}

	if info, _ := os.Stat(profile); info.Mode().Perm() != 0o600 {
		t.Errorf("profile mode = %v", info.Mode().Perm())
	}

	if strings.Contains(h.Out.String(), "no longer exists") {
		t.Errorf("warned about the profile it just installed:\n%s", h.Out)
	}
}

func TestCodexProfileWarnsAboutMissingAuthCommands(t *testing.T) {
	codexHome := t.TempDir()
	h := hosttest.New(t, map[string]string{"CODEX_HOME": codexHome})
	template := "model_provider = \"hara-proxy\"\nbase_url = \"http://localhost:8317/v1\"\nauth.command = \"" +
		KeyPlaceholder + "\"\n"

	for path, content := range map[string]string{"codex/proxy.config.toml": template, "bin/hara": ""} {
		if err := os.WriteFile(filepath.Join(h.Root, path), []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	removed := filepath.Join(h.Root, "scripts", "hara-key")
	config := strings.Join([]string{
		`model_provider = "hara-proxy"`,
		`[mcp_servers.playwright]`,
		`command = "/nowhere/npx"`,
		`[model_providers.hara-proxy]`,
		`auth.command = "` + removed + `"`,
		`[model_providers.relative]`,
		`auth.command = "hara-key"`,
		`[model_providers.present]`,
		`auth.command = "` + filepath.Join(h.Root, "bin", "hara") + `"`,
	}, "\n")

	if err := os.WriteFile(filepath.Join(codexHome, "config.toml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := CodexProfile(h.Host); err != nil {
		t.Fatal(err)
	}

	want := `! ` + filepath.Join(codexHome, "config.toml") + `:5 runs ` + removed +
		`, which no longer exists; set auth.command = "` +
		filepath.Join(h.Root, "bin", "hara") + `" and auth.args = ["key", "claude-api-key"], then restart Codex`

	if lines := strings.Count(h.Out.String(), "no longer exists"); lines != 1 ||
		!strings.Contains(h.Out.String(), want) {
		t.Errorf("output:\n%s\nwant one warning:\n%s", h.Out, want)
	}
}

// appTemplate is codex/proxy.config.toml as `make codex app` reads it: a top-level key, a table the
// Codex app writes too, and Hara's own provider table.
const appTemplate = `# Codex profile: select with codex --profile proxy.
model_provider = "hara-proxy"

[features]
# Queue steering input until the current response finishes.
instant_interrupt = false

[model_providers.hara-proxy]
name = "hara local proxy"
base_url = "http://localhost:8317/v1"
wire_api = "responses"
supports_websockets = true
# The proxy's client key through bin/hara.
auth.command = "` + KeyPlaceholder + `"
auth.args = ["key", "claude-api-key"]
`

// appConfig is a config.toml as the Codex app writes it, plus a stale Hara provider added by hand.
const appConfig = `notify = ["/Applications/Codex.app/Contents/MacOS/notify", "turn-ended"]
model_provider = "openai"

[features]
web_search_request = true
instant_interrupt = true

[desktop]
followUpQueueMode = "queue"

[plugins."browser@openai-bundled"]
enabled = true

[mcp_servers.node_repl]
args = []
command = "/Applications/ChatGPT.app/Contents/Resources/cua_node/bin/node_repl"

[mcp_servers.node_repl.env]
NODE_REPL_TRUSTED_SERVICES = '{"browser":"/opt/codex/browser-service.mjs"}'
CODEX_HOME = "/opt/codex"

# Hara, added by hand.
[model_providers."hara-proxy"]
name = "old name"
base_url = "http://localhost:9999/v1"
auth.command = "/old/checkout/scripts/hara-key"
stale = true

[model_providers.other]
name = "another provider"
`

func newCodexAppHost(t *testing.T, config string) (hosttest.Host, string) {
	t.Helper()

	codexHome := filepath.Join(t.TempDir(), `quote"and\slash`, "codex")
	h := hosttest.New(t, map[string]string{"CODEX_HOME": codexHome})

	for path, content := range map[string]string{"codex/proxy.config.toml": appTemplate, "bin/hara": ""} {
		if err := os.WriteFile(filepath.Join(h.Root, path), []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	if config != "" {
		if err := os.MkdirAll(codexHome, 0o700); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(filepath.Join(codexHome, "config.toml"), []byte(config), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	return h, filepath.Join(codexHome, "config.toml")
}

func parseTOML(t *testing.T, path string) map[string]any {
	t.Helper()

	content, err := os.ReadFile(path)

	if err != nil {
		t.Fatal(err)
	}

	config := map[string]any{}

	if err := toml.Unmarshal(content, &config); err != nil {
		t.Fatalf("%s: %v\n%s", path, err, content)
	}

	return config
}

func TestCodexAppWritesAFreshConfig(t *testing.T) {
	h, config := newCodexAppHost(t, "")

	if err := CodexApp(h.Host); err != nil {
		t.Fatal(err)
	}

	content, _ := os.ReadFile(config)
	escaped := strings.ReplaceAll(strings.ReplaceAll(filepath.Join(h.Root, "bin", "hara"), `\`, `\\`), `"`, `\"`)
	want := strings.ReplaceAll(strings.TrimPrefix(
		appTemplate,
		"# Codex profile: select with codex --profile proxy.\n",
	), KeyPlaceholder, escaped)

	if string(content) != want {
		t.Errorf("config.toml:\n%s\nwant:\n%s", content, want)
	}

	if info, _ := os.Stat(config); info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", info.Mode().Perm())
	}

	if parsed := parseTOML(
		t,
		config,
	); tomlLookup(parsed, "model_providers.hara-proxy.auth.command") != filepath.Join(h.Root, "bin", "hara") {
		t.Errorf("auth.command = %v", tomlLookup(parsed, "model_providers.hara-proxy.auth.command"))
	}

	if !strings.Contains(h.Out.String(), "installed the Hara provider in "+config+"; quit and reopen the Codex app") {
		t.Errorf("output:\n%s", h.Out)
	}

	if _, err := os.Stat(filepath.Join(h.State, "backups", "codex", "config.toml")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("backed up a config that did not exist: %v", err)
	}
}

func TestCodexAppKeepsWhatTheAppWrote(t *testing.T) {
	h, config := newCodexAppHost(t, appConfig)

	if err := CodexApp(h.Host); err != nil {
		t.Fatal(err)
	}

	backup, _ := os.ReadFile(filepath.Join(h.State, "backups", "codex", "config.toml"))

	if string(backup) != appConfig {
		t.Errorf("backup:\n%s", backup)
	}

	content, _ := os.ReadFile(config)
	before, after := parseTOML(t, filepath.Join(h.State, "backups", "codex", "config.toml")), parseTOML(t, config)

	for _, path := range []string{
		"notify",
		"features.web_search_request",
		"desktop.followUpQueueMode",
		"plugins.browser@openai-bundled.enabled",
		"mcp_servers.node_repl.command",
		"mcp_servers.node_repl.env.NODE_REPL_TRUSTED_SERVICES",
		"model_providers.other.name",
	} {
		if want, got := tomlLookup(before, path), tomlLookup(after, path); !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %v, want %v", path, got, want)
		}
	}

	for path, want := range map[string]any{
		"model_provider":                          "hara-proxy",
		"features.instant_interrupt":              false,
		"model_providers.hara-proxy.name":         "hara local proxy",
		"model_providers.hara-proxy.base_url":     defaultCodexURL,
		"model_providers.hara-proxy.auth.command": filepath.Join(h.Root, "bin", "hara"),
		"model_providers.hara-proxy.stale":        nil,
	} {
		if got := tomlLookup(after, path); got != want {
			t.Errorf("%s = %v, want %v", path, got, want)
		}
	}

	for _, line := range []string{
		"# Hara, added by hand.\n[model_providers.hara-proxy]\n",
		"web_search_request = true\ninstant_interrupt = false\n",
		"# The proxy's client key through bin/hara.\n",
	} {
		if !strings.Contains(string(content), line) {
			t.Errorf("config.toml lacks %q:\n%s", line, content)
		}
	}

	if strings.Count(string(content), "[features]") != 1 || strings.Count(string(content), "model_provider = ") != 1 {
		t.Errorf("config.toml repeats a key or table:\n%s", content)
	}
}

func TestCodexAppRunsAgainAndRefreshesTheHelperPath(t *testing.T) {
	h, config := newCodexAppHost(t, appConfig)

	if err := CodexApp(h.Host); err != nil {
		t.Fatal(err)
	}

	first, _ := os.ReadFile(config)

	if err := CodexApp(h.Host); err != nil {
		t.Fatal(err)
	}

	if second, _ := os.ReadFile(config); string(second) != string(first) {
		t.Errorf("the second run changed the file:\n%s\nfirst:\n%s", second, first)
	}

	moved := filepath.Join(t.TempDir(), "moved")

	if err := os.Rename(h.Root, moved); err != nil {
		t.Fatal(err)
	}

	h.Root = moved

	if err := CodexApp(h.Host); err != nil {
		t.Fatal(err)
	}

	if got := tomlLookup(
		parseTOML(t, config),
		"model_providers.hara-proxy.auth.command",
	); got != filepath.Join(moved, "bin", "hara") {
		t.Errorf("auth.command = %v after the move", got)
	}

	if strings.Contains(h.Out.String(), "no longer exists") {
		t.Errorf("warned about the provider it just installed:\n%s", h.Out)
	}
}

func TestCodexAppLeavesAConfigItCannotMerge(t *testing.T) {
	for _, tc := range []struct{ config, want string }{
		{"model_provider = [unterminated\n", "not valid TOML"},
		{"features = { instant_interrupt = true }\n", "not valid TOML"},
		{"[model_providers]\nhara-proxy = { base_url = \"http://elsewhere/v1\" }\n", "add the provider by hand"},
	} {
		h, config := newCodexAppHost(t, tc.config)
		err := CodexApp(h.Host)

		if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), config) {
			t.Errorf("%q: err = %v, want %s", tc.config, err, tc.want)
		}

		if content, _ := os.ReadFile(config); string(content) != tc.config {
			t.Errorf("%q was rewritten:\n%s", tc.config, content)
		}
	}

	h, _ := newCodexAppHost(t, "")

	if err := os.Remove(filepath.Join(h.Root, "bin", "hara")); err != nil {
		t.Fatal(err)
	}

	if err := CodexApp(h.Host); err == nil || !strings.Contains(err.Error(), "bin/hara is missing") {
		t.Fatalf("installed without the helper: %v", err)
	}
}

func TestCodexSmoke(t *testing.T) {
	healthy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(healthy.Close)

	codexHome := t.TempDir()
	env := map[string]string{"CODEX_HOME": codexHome, "PROXY_URL": healthy.URL}

	// The expected provider comes from the checkout's template, so the test names its own.
	smokeHost := func(env map[string]string, template string) hosttest.Host {
		h := hosttest.New(t, env)

		if err := os.WriteFile(filepath.Join(h.Root, "codex", "proxy.config.toml"), []byte(
			template,
		), 0o644); err != nil {
			t.Fatal(err)
		}

		h.Fake.Respond = func(_ string, cmd *exec.Cmd) error {
			fmt.Fprintln(cmd.Stdout, "pong")

			return nil
		}

		return h
	}

	template := "# Hara\nmodel_provider = \"hara-test\"\n\n[model_providers.hara-test]\nname = \"hara\"\n"

	if err := CodexSmoke(hosttest.New(t, env).Host); err == nil || !strings.Contains(
		err.Error(),
		"no Codex config at "+filepath.Join(codexHome, "proxy.config.toml")+"; run: make codex profile",
	) {
		t.Fatalf("err = %v", err)
	}

	profile := filepath.Join(codexHome, "proxy.config.toml")

	// Configs that leave Codex on its built-in OpenAI provider fail before any turn is sent.
	for _, tc := range []struct{ content, provider string }{
		{"", ""},
		{"[tui]\nscreen_reader_detection_done = true\n", ""},
		{"[profiles.work]\nmodel_provider = \"hara-test\"\n", ""},
		{"model_provider = \"openai\"\n", "openai"},
	} {
		if err := os.WriteFile(profile, []byte(tc.content), 0o600); err != nil {
			t.Fatal(err)
		}

		h := smokeHost(env, template)
		want := fmt.Sprintf(
			"%s does not route Codex through Hara (model_provider is %q, want \"hara-test\"); run: make codex profile",
			profile,
			tc.provider,
		)

		if err := CodexSmoke(h.Host); err == nil || err.Error() != want {
			t.Errorf("config %q: err = %v, want %q", tc.content, err, want)
		}

		if len(h.Fake.Calls) != 0 {
			t.Errorf("config %q ran %v", tc.content, h.Fake.Calls)
		}
	}

	if err := CodexSmoke(smokeHost(env, "base_url = \"x\"\n").Host); err == nil ||
		!strings.Contains(err.Error(), "sets no model_provider") {
		t.Errorf("template without a provider: err = %v", err)
	}

	// A profile chosen with CODEX_PROFILE is the user's own, so its provider name is not checked.
	if err := os.WriteFile(filepath.Join(codexHome, "mine.config.toml"), []byte(
		"model_provider = \"my-hara\"\n",
	), 0o600); err != nil {
		t.Fatal(err)
	}

	mine := smokeHost(
		map[string]string{"CODEX_HOME": codexHome, "PROXY_URL": healthy.URL, "CODEX_PROFILE": "mine"},
		template,
	)

	if err := CodexSmoke(mine.Host); err != nil {
		t.Errorf("custom profile: %v", err)
	}

	if err := os.WriteFile(profile, []byte(template), 0o600); err != nil {
		t.Fatal(err)
	}

	down := smokeHost(map[string]string{"CODEX_HOME": codexHome, "PROXY_URL": "http://127.0.0.1:1"}, template)

	if err := CodexSmoke(down.Host); err == nil || !strings.Contains(err.Error(), "does not answer") {
		t.Fatalf("err = %v", err)
	}

	for _, tc := range []struct{ output, want string }{
		{"warning: Falling back from WebSockets to HTTPS transport\npong\n", "answered over HTTP"},
		{"Pong.\n", "did not answer pong"},
		{"thinking\npong\n", ""},
	} {
		h := smokeHost(env, template)
		h.Fake.Respond = func(_ string, cmd *exec.Cmd) error {
			fmt.Fprint(cmd.Stdout, tc.output)

			return nil
		}

		err := CodexSmoke(h.Host)

		if tc.want == "" && (err != nil || !strings.Contains(h.Out.String(), "ok: Codex answered pong")) {
			t.Errorf("good turn failed: %v", err)
		}

		if tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("output %q: err = %v, want %q", tc.output, err, tc.want)
		}
	}
}
