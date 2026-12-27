// Package t3 manages T3 Code setup, inference smoke checks, executor MCP access, and encrypted backups.
package t3

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/oullin/hara-sh/scripts/hara/internal/clients"
	"github.com/oullin/hara-sh/scripts/hara/internal/host"
	"github.com/oullin/hara-sh/scripts/hara/internal/secrets"
)

// t3Settings are T3 Code's provider settings; its Claude and Codex instances run the CLIs, so each
// one gets the proxy URL and key the same way `make claude` and `make codex` do.
type t3Settings struct {
	url          string
	local        string
	ca           string
	codexHome    string
	claudeHome   string
	claudeBinary string
	cursorHome   string
	desktop      string
	port         int
}

// agentAttribution is one provider's switch for the credit lines it adds to commits and pull requests.
type agentAttribution struct {
	name   string
	home   string
	file   string
	hidden string
	create bool
}

// t3 prepares (setup) or checks (smoke) T3 Code's provider instances.
// Env: T3_URL (default http://localhost:8317, or the Portless URL with HARA_LAN=1),
// T3_CLAUDE_BINARY (default claude),
// T3_CODEX_HOME (default ~/.codex-t3-hara), T3_CLAUDE_HOME (default ~/.claude-hara), T3_CURSOR_HOME (default
// ~/.cursor),
// T3_HOME (default ~/.t3), T3_TAILSCALE_PORT (default 8443), MODEL (Claude model for smoke).
func Run(h host.Host, args []string) error {
	if len(args) > 0 && args[0] == "backup" {
		return t3Backup(h, args[1:])
	}

	if len(args) > 1 {
		return errors.New("usage: hara t3 setup|smoke|executor|backup")
	}

	settings, err := loadSettings(h)

	if err != nil {
		return err
	}

	action := "setup"

	if len(args) == 1 {
		action = args[0]
	}

	switch action {
	case "setup":
		return t3Setup(h, settings)
	case "smoke":
		return t3Smoke(h, settings)
	case "executor":
		return t3Executor(h, settings)
	default:
		return errors.New("usage: hara t3 setup|smoke|executor|backup")
	}
}

func loadSettings(h host.Host) (t3Settings, error) {
	portless := filepath.Join(h.Home, ".portless", "ca.pem")
	settings := t3Settings{
		local:        "http://localhost:" + h.Port(),
		codexHome:    cmp.Or(h.Getenv("T3_CODEX_HOME"), filepath.Join(h.Home, ".codex-t3-hara")),
		claudeHome:   h.T3ClaudeHome(),
		claudeBinary: cmp.Or(h.Getenv("T3_CLAUDE_BINARY"), "claude"),
		cursorHome:   h.T3CursorHome(),
		desktop:      filepath.Join(cmp.Or(h.Getenv("T3_HOME"), filepath.Join(h.Home, ".t3")), "userdata", "desktop-settings.json"),
	}

	port, err := strconv.Atoi(cmp.Or(h.Getenv("T3_TAILSCALE_PORT"), "8443"))

	if err != nil || port < 1 || port > 65535 {
		return settings, errors.New("T3_TAILSCALE_PORT must be a port number")
	}

	settings.port = port

	switch {
	case h.Getenv("T3_URL") != "":
		settings.url = strings.TrimSuffix(h.Getenv("T3_URL"), "/")
	case h.Getenv("HARA_LAN") == "1" && h.Look("portless") && host.Exists(portless):
		settings.url = "https://" + h.LANName() + ".local"
	default:
		settings.url = settings.local
	}

	// Only a .local HTTPS endpoint needs a certificate authority named: localhost is plain HTTP, and Tailscale
	// certificates are publicly trusted. Claude Code and Codex ignore the macOS keychain's copy.
	if parsed, err := url.Parse(settings.url); err == nil && parsed.Scheme == "https" &&
		strings.HasSuffix(parsed.Hostname(), ".local") {
		settings.ca = portless
	}

	return settings, nil
}

// caEnv names the certificate authority only when needed; an empty path is not "unset" to every client.
func (settings t3Settings) caEnv() []string {
	if settings.ca == "" {
		return nil
	}

	return []string{"NODE_EXTRA_CA_CERTS=" + settings.ca, "CODEX_CA_CERTIFICATE=" + settings.ca}
}

func t3Setup(h host.Host, settings t3Settings) error {
	codexConfig := filepath.Join(settings.codexHome, "config.toml")

	if err := clients.InstallCodexConfig(h, codexConfig, settings.url+"/v1"); err != nil {
		return err
	}

	h.Log("- Codex home for T3 Code: %s (%s/v1)", codexConfig, settings.url)

	if err := t3Attribution(h, settings); err != nil {
		return err
	}

	if err := t3TailscalePort(h, settings); err != nil {
		return err
	}

	if settings.ca != "" && !host.Exists(settings.ca) {
		h.Log("! %s is missing; run make portless, or set T3_URL=%s", settings.ca, settings.local)
	}

	lines := []string{
		"",
		"Quit T3 Code (Cmd-Q) and reopen it before changing any setting; it rewrites its settings from memory.",
		"Then add two provider instances in Settings -> Providers:",
		"",
		"Claude",
		"  Binary path              " + settings.claudeBinary,
		"  CLAUDE_CONFIG_DIR path   " + settings.claudeHome,
		"  Environment",
		"    ANTHROPIC_BASE_URL     " + settings.url,
		"    ANTHROPIC_AUTH_TOKEN   output of: " + filepath.Join(h.Root, "bin", "hara") + " key claude-api-key   (Sensitive)",
		"    ANTHROPIC_API_KEY      empty value",
	}

	if settings.ca != "" {
		lines = append(lines, "    NODE_EXTRA_CA_CERTS    "+settings.ca)
	}

	lines = append(lines, "", "Codex", "  CODEX_HOME path          "+settings.codexHome, "  Shadow home path         empty")

	if settings.ca != "" {
		lines = append(lines, "  Environment", "    CODEX_CA_CERTIFICATE   "+settings.ca)
	}

	lines = append(lines, "", "Tailscale HTTPS can now be switched on in T3 Code. Check both instances with: make t3 smoke")
	h.Log("%s", strings.Join(lines, "\n"))

	return nil
}

// t3Attribution keeps T3 Code's providers from signing the commits and pull requests they create.
// Claude Code takes the object form, because older releases reject `"attribution": false` and then
// skip the whole settings file. The Cursor CLI writes its own config, so a missing one is left for
// it to create. Codex has no such setting: it credits itself only for a ChatGPT login, and the
// Codex home here signs in with the Hara key. An attribution that is already set is kept.
func t3Attribution(h host.Host, settings t3Settings) error {
	for _, agent := range []agentAttribution{
		{"Claude", settings.claudeHome, "settings.json", `{"commit":"","pr":"","sessionUrl":false}`, true},
		{
			"Cursor",
			settings.cursorHome,
			"cli-config.json",
			`{"attributeCommitsToAgent":false,"attributePRsToAgent":false}`,
			false,
		},
	} {
		if err := hideAttribution(h, agent); err != nil {
			return err
		}
	}

	return nil
}

func hideAttribution(h host.Host, agent agentAttribution) error {
	path := filepath.Join(agent.home, agent.file)
	content, err := os.ReadFile(path)

	if errors.Is(err, os.ErrNotExist) && !agent.create {
		h.Log("- %s config not found at %s; run %s once and rerun", agent.name, path, agent.name)

		return nil
	}

	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}

	config := map[string]json.RawMessage{}

	if err == nil && (json.Unmarshal(content, &config) != nil || config == nil) {
		return fmt.Errorf("%s is not a JSON object", path)
	}

	if _, ok := config["attribution"]; ok {
		h.Log("- %s attribution is already configured (%s)", agent.name, path)

		return nil
	}

	config["attribution"] = json.RawMessage(agent.hidden)
	updated, err := json.MarshalIndent(config, "", "  ")

	if err != nil {
		return err
	}

	if err := host.PrivateDir(agent.home, h.Root); err != nil {
		return err
	}

	if err := host.WritePrivate(path, append(updated, '\n')); err != nil {
		return err
	}

	h.Log("- %s commits and pull requests carry no attribution (%s)", agent.name, path)

	return nil
}

// t3TailscalePort moves T3 Code's Tailscale Serve port. Portless in LAN mode listens on 443 on every
// interface, the tailnet address included, so it answers T3 Code's Tailscale Serve URL with its own
// certificate and a 404, and T3 Code turns the switch off.
func t3TailscalePort(h host.Host, settings t3Settings) error {
	content, err := os.ReadFile(settings.desktop)

	if errors.Is(err, os.ErrNotExist) {
		h.Log("- T3 Code desktop settings not found at %s; open T3 Code once and rerun", settings.desktop)

		return nil
	}

	if err != nil {
		return err
	}

	var desktop map[string]json.RawMessage

	if err := json.Unmarshal(content, &desktop); err != nil || desktop == nil {
		return fmt.Errorf("%s is not a JSON object", settings.desktop)
	}

	// A running T3 Code writes this file from memory, so leave it alone when nothing changes.
	if string(desktop["tailscaleServePort"]) == strconv.Itoa(settings.port) {
		h.Log("- T3 Code already serves Tailscale HTTPS on port %d (%s)", settings.port, settings.desktop)

		return nil
	}

	desktop["tailscaleServePort"] = json.RawMessage(strconv.Itoa(settings.port))
	updated, err := json.Marshal(desktop)

	if err != nil {
		return err
	}

	// Rewrite in place so the file keeps its owner and mode.
	if err := os.WriteFile(settings.desktop, append(updated, '\n'), 0o600); err != nil {
		return err
	}

	h.Log("- T3 Code serves Tailscale HTTPS on port %d (%s)", settings.port, settings.desktop)

	return nil
}

// t3Smoke sends one Claude and one Codex request with the instance settings; it uses provider quota.
func t3Smoke(h host.Host, settings t3Settings) error {
	if !host.Exists(filepath.Join(settings.codexHome, "config.toml")) {
		return fmt.Errorf("no Codex home at %s; run: make t3", settings.codexHome)
	}

	if err := t3Claude(h, settings); err != nil {
		return err
	}

	return clients.CheckCodex(h, clients.CodexCheck{
		Home:      settings.codexHome,
		ProxyURL:  settings.local,
		Hint:      "make t3",
		Installed: true,
		Env:       append(settings.caEnv(), "CODEX_HOME="+settings.codexHome),
	})
}

func t3Claude(h host.Host, settings t3Settings) error {
	if !h.Look(settings.claudeBinary) {
		if settings.claudeBinary != "claude" {
			return fmt.Errorf("T3_CLAUDE_BINARY is unavailable: %s", settings.claudeBinary)
		}

		h.Log("- claude is not installed; skipping the Claude check")

		return nil
	}

	key, err := secrets.Read(h, secrets.APIField)

	if err != nil {
		return err
	}

	var out strings.Builder

	model := cmp.Or(h.Getenv("MODEL"), "claude-haiku-4-5-20251001")
	cmd := h.Command(settings.claudeBinary, "-p", "--model", model, "Reply with exactly: pong")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, &out, &out
	cmd.Env = append(append(os.Environ(), settings.caEnv()...),
		"CLAUDE_CONFIG_DIR="+settings.claudeHome,
		"ANTHROPIC_BASE_URL="+settings.url,
		"ANTHROPIC_AUTH_TOKEN="+key,
		"ANTHROPIC_API_KEY=",
	)

	if err := h.Call(cmd); err != nil {
		fmt.Fprint(h.Stderr, out.String())

		return fmt.Errorf("the Claude request failed (%s)", settings.url)
	}

	if !slices.Contains(strings.Split(out.String(), "\n"), "pong") {
		fmt.Fprint(h.Stderr, out.String())

		return errors.New("Claude did not answer pong")
	}

	h.Log("ok: Claude answered pong (%s)", settings.url)

	return nil
}
