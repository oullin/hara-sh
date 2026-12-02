package main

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
)

// t3Settings are T3 Code's provider settings; its Claude and Codex instances run the CLIs, so each
// one gets the proxy URL and key the same way `make claude` and `make codex` do.
type t3Settings struct {
	url        string
	local      string
	ca         string
	codexHome  string
	claudeHome string
	cursorHome string
	desktop    string
	port       int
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
// Env: T3_URL (default http://localhost:8317, or https://hara.local with HARA_LAN=1 and Portless),
// T3_CODEX_HOME (default ~/.codex-t3-hara), T3_CLAUDE_HOME (default ~/.claude-hara), T3_CURSOR_HOME (default
// ~/.cursor),
// T3_HOME (default ~/.t3), T3_TAILSCALE_PORT (default 8443), MODEL (Claude model for smoke).
func (h host) t3(args []string) error {
	if len(args) > 0 && args[0] == "backup" {
		return h.t3Backup(args[1:])
	}

	if len(args) > 1 {
		return errors.New("usage: hara t3 setup|smoke|executor|backup")
	}

	settings, err := h.t3Settings()

	if err != nil {
		return err
	}

	action := "setup"

	if len(args) == 1 {
		action = args[0]
	}

	switch action {
	case "setup":
		return h.t3Setup(settings)
	case "smoke":
		return h.t3Smoke(settings)
	case "executor":
		return h.t3Executor(settings)
	default:
		return errors.New("usage: hara t3 setup|smoke|executor|backup")
	}
}

func (h host) t3Settings() (t3Settings, error) {
	portless := filepath.Join(h.home, ".portless", "ca.pem")
	settings := t3Settings{
		local:      "http://localhost:" + h.port(),
		codexHome:  cmp.Or(h.getenv("T3_CODEX_HOME"), filepath.Join(h.home, ".codex-t3-hara")),
		claudeHome: h.t3ClaudeHome(),
		cursorHome: h.t3CursorHome(),
		desktop:    filepath.Join(cmp.Or(h.getenv("T3_HOME"), filepath.Join(h.home, ".t3")), "userdata", "desktop-settings.json"),
	}

	port, err := strconv.Atoi(cmp.Or(h.getenv("T3_TAILSCALE_PORT"), "8443"))

	if err != nil || port < 1 || port > 65535 {
		return settings, errors.New("T3_TAILSCALE_PORT must be a port number")
	}

	settings.port = port

	switch {
	case h.getenv("T3_URL") != "":
		settings.url = strings.TrimSuffix(h.getenv("T3_URL"), "/")
	case h.getenv("HARA_LAN") == "1" && h.look("portless") && exists(portless):
		settings.url = "https://hara.local"
	default:
		settings.url = settings.local
	}

	// Only hara.local needs a certificate authority named: localhost is plain HTTP, and Tailscale
	// certificates are publicly trusted. Claude Code and Codex ignore the macOS keychain's copy.
	if parsed, err := url.Parse(settings.url); err == nil && parsed.Scheme == "https" &&
		strings.HasSuffix(parsed.Hostname(), ".local") {
		settings.ca = portless
	}

	return settings, nil
}

func (h host) t3ClaudeHome() string {
	return cmp.Or(h.getenv("T3_CLAUDE_HOME"), filepath.Join(h.home, ".claude-hara"))
}

func (h host) t3CursorHome() string {
	return cmp.Or(h.getenv("T3_CURSOR_HOME"), filepath.Join(h.home, ".cursor"))
}

// caEnv names the certificate authority only when needed; an empty path is not "unset" to every client.
func (settings t3Settings) caEnv() []string {
	if settings.ca == "" {
		return nil
	}

	return []string{"NODE_EXTRA_CA_CERTS=" + settings.ca, "CODEX_CA_CERTIFICATE=" + settings.ca}
}

func (h host) t3Setup(settings t3Settings) error {
	if err := h.installCodexConfig(filepath.Join(settings.codexHome, "config.toml"), settings.url+"/v1"); err != nil {
		return err
	}

	h.log("- Codex home for T3 Code: %s (%s/v1)", filepath.Join(settings.codexHome, "config.toml"), settings.url)

	if err := h.t3Attribution(settings); err != nil {
		return err
	}

	if err := h.t3TailscalePort(settings); err != nil {
		return err
	}

	if settings.ca != "" && !exists(settings.ca) {
		h.log("! %s is missing; run make portless, or set T3_URL=%s", settings.ca, settings.local)
	}

	lines := []string{
		"",
		"Quit T3 Code (Cmd-Q) and reopen it before changing any setting; it rewrites its settings from memory.",
		"Then add two provider instances in Settings -> Providers:",
		"",
		"Claude",
		"  CLAUDE_CONFIG_DIR path   " + settings.claudeHome,
		"  Environment",
		"    ANTHROPIC_BASE_URL     " + settings.url,
		"    ANTHROPIC_AUTH_TOKEN   output of: " + filepath.Join(h.root, "bin", "hara") + " key claude-api-key   (Sensitive)",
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
	h.log("%s", strings.Join(lines, "\n"))

	return nil
}

// t3Attribution keeps T3 Code's providers from signing the commits and pull requests they create.
// Claude Code takes the object form, because older releases reject `"attribution": false` and then
// skip the whole settings file. The Cursor CLI writes its own config, so a missing one is left for
// it to create. Codex has no such setting: it credits itself only for a ChatGPT login, and the
// Codex home here signs in with the Hara key. An attribution that is already set is kept.
func (h host) t3Attribution(settings t3Settings) error {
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
		if err := h.hideAttribution(agent); err != nil {
			return err
		}
	}

	return nil
}

func (h host) hideAttribution(agent agentAttribution) error {
	path := filepath.Join(agent.home, agent.file)
	content, err := os.ReadFile(path)

	if errors.Is(err, os.ErrNotExist) && !agent.create {
		h.log("- %s config not found at %s; run %s once and rerun", agent.name, path, agent.name)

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
		h.log("- %s attribution is already configured (%s)", agent.name, path)

		return nil
	}

	config["attribution"] = json.RawMessage(agent.hidden)
	updated, err := json.MarshalIndent(config, "", "  ")

	if err != nil {
		return err
	}

	if err := privateDir(agent.home, h.root); err != nil {
		return err
	}

	if err := writePrivate(path, append(updated, '\n')); err != nil {
		return err
	}

	h.log("- %s commits and pull requests carry no attribution (%s)", agent.name, path)

	return nil
}

// t3TailscalePort moves T3 Code's Tailscale Serve port. Portless in LAN mode listens on 443 on every
// interface, the tailnet address included, so it answers T3 Code's Tailscale Serve URL with its own
// certificate and a 404, and T3 Code turns the switch off.
func (h host) t3TailscalePort(settings t3Settings) error {
	content, err := os.ReadFile(settings.desktop)

	if errors.Is(err, os.ErrNotExist) {
		h.log("- T3 Code desktop settings not found at %s; open T3 Code once and rerun", settings.desktop)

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
		h.log("- T3 Code already serves Tailscale HTTPS on port %d (%s)", settings.port, settings.desktop)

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

	h.log("- T3 Code serves Tailscale HTTPS on port %d (%s)", settings.port, settings.desktop)

	return nil
}

// t3Smoke sends one Claude and one Codex request with the instance settings; it uses provider quota.
func (h host) t3Smoke(settings t3Settings) error {
	if !exists(filepath.Join(settings.codexHome, "config.toml")) {
		return fmt.Errorf("no Codex home at %s; run: make t3", settings.codexHome)
	}

	if err := h.t3Claude(settings); err != nil {
		return err
	}

	return h.checkCodex(codexCheck{
		home:      settings.codexHome,
		proxyURL:  settings.local,
		hint:      "make t3",
		installed: true,
		env:       append(settings.caEnv(), "CODEX_HOME="+settings.codexHome),
	})
}

func (h host) t3Claude(settings t3Settings) error {
	if !h.look("claude") {
		h.log("- claude is not installed; skipping the Claude check")

		return nil
	}

	key, err := h.secret(apiField)

	if err != nil {
		return err
	}

	var out strings.Builder

	model := cmp.Or(h.getenv("MODEL"), "claude-haiku-4-5-20251001")
	cmd := h.command("claude", "-p", "--model", model, "Reply with exactly: pong")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, &out, &out
	cmd.Env = append(append(os.Environ(), settings.caEnv()...),
		"CLAUDE_CONFIG_DIR="+settings.claudeHome,
		"ANTHROPIC_BASE_URL="+settings.url,
		"ANTHROPIC_AUTH_TOKEN="+key,
		"ANTHROPIC_API_KEY=",
	)

	if err := h.call(cmd); err != nil {
		fmt.Fprint(h.stderr, out.String())

		return fmt.Errorf("the Claude request failed (%s)", settings.url)
	}

	if !slices.Contains(strings.Split(out.String(), "\n"), "pong") {
		fmt.Fprint(h.stderr, out.String())

		return errors.New("Claude did not answer pong")
	}

	h.log("ok: Claude answered pong (%s)", settings.url)

	return nil
}
