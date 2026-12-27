// Package host defines the shared host runtime, process execution, private settings, and path helpers.
package host

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// ExitStatus carries a child's exit code; the child already reported why it failed.
type ExitStatus int

// Host runs host-side helpers against a checkout; tests replace Exec, Look, Sleep and the streams.
type Host struct {
	Root   string
	Home   string
	State  string
	Getenv func(string) string
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	Exec   func(*exec.Cmd) error
	Look   func(string) bool
	Sleep  func(time.Duration)
	Client *http.Client
}

func (status ExitStatus) Error() string {
	return fmt.Sprintf("exit status %d", int(status))
}

func (h Host) Log(format string, args ...any) {
	fmt.Fprintf(h.Stdout, format+"\n", args...)
}

func (h Host) Command(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = h.Stdin, h.Stdout, h.Stderr

	return cmd
}

// Call runs cmd and turns its failure into the child's exit status.
func (h Host) Call(cmd *exec.Cmd) error {
	err := h.Exec(cmd)

	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		return ExitStatus(exitErr.ExitCode())
	}

	if err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(cmd.Args[0]), err)
	}

	return nil
}

// Output runs cmd and returns its standard output; standard error still reaches the terminal.
func (h Host) Output(cmd *exec.Cmd) (string, error) {
	var out bytes.Buffer

	cmd.Stdout = &out
	err := h.Call(cmd)

	return out.String(), err
}

// Quiet runs cmd with no input or output and reports only whether it succeeded.
func (h Host) Quiet(cmd *exec.Cmd) bool {
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil

	return h.Call(cmd) == nil
}

func (h Host) Port() string {
	return cmp.Or(h.Getenv("HARA_PORT"), "8317")
}

// LANName is the DNS label registered by Portless on this computer.
func (h Host) LANName() string {
	return cmp.Or(h.Getenv("HARA_LAN_NAME"), "hara")
}

func (h Host) Compose(args ...string) *exec.Cmd {
	return h.Command("docker", append([]string{
		"compose",
		"-f",
		filepath.Join(h.Root, "local", "compose.yaml"),
	}, args...)...)
}

func (h Host) Healthy(proxyURL string) bool {
	response, err := h.Client.Get(strings.TrimRight(proxyURL, "/") + "/healthz")

	if err != nil {
		return false
	}

	defer response.Body.Close()

	return response.StatusCode < http.StatusBadRequest
}

func (h Host) CodexHome() string {
	return cmp.Or(h.Getenv("CODEX_HOME"), filepath.Join(h.Home, ".codex"))
}

func (h Host) T3ClaudeHome() string {
	return cmp.Or(h.Getenv("T3_CLAUDE_HOME"), filepath.Join(h.Home, ".claude-hara"))
}

func (h Host) T3CursorHome() string {
	return cmp.Or(h.Getenv("T3_CURSOR_HOME"), filepath.Join(h.Home, ".cursor"))
}

// T3AntigravityHomes returns T3 Code's Antigravity profile directories: T3_ANTIGRAVITY_HOME when
// set, or every discovered profile under $T3_HOME/userdata/providers/antigravity.
func (h Host) T3AntigravityHomes() ([]string, error) {
	if profile := h.Getenv("T3_ANTIGRAVITY_HOME"); profile != "" {
		if !filepath.IsAbs(profile) {
			return nil, fmt.Errorf("T3_ANTIGRAVITY_HOME must be an absolute path, not %s", profile)
		}

		return []string{filepath.Clean(profile)}, nil
	}

	base := filepath.Join(cmp.Or(h.Getenv("T3_HOME"), filepath.Join(h.Home, ".t3")), "userdata", "providers", "antigravity")
	entries, err := os.ReadDir(base)

	if err != nil {
		return nil, nil
	}

	var profiles []string

	for _, entry := range entries {
		if entry.IsDir() && IsDir(filepath.Join(base, entry.Name(), "antigravity-acp")) {
			profiles = append(profiles, filepath.Join(base, entry.Name()))
		}
	}

	return profiles, nil
}

// WritePrivate replaces path atomically with an owner-only file.
func WritePrivate(path string, content []byte) error {
	temporary, err := os.CreateTemp(filepath.Dir(path), ".hara-*")

	if err != nil {
		return err
	}

	defer os.Remove(temporary.Name())

	defer temporary.Close()

	if err := temporary.Chmod(0o600); err != nil {
		return err
	}

	if _, err := temporary.Write(content); err != nil {
		return err
	}

	if err := temporary.Close(); err != nil {
		return err
	}

	return os.Rename(temporary.Name(), path)
}
