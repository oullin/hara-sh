// Package hosttest provides a fake command recorder and temporary host fixture for unit tests.
package hosttest

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/oullin/hara-sh/scripts/hara/internal/host"
)

// Fake records each command as one line, with the Compose prefix shortened to "compose".
type Fake struct {
	Root    string
	Calls   []string
	Envs    map[string][]string
	Stdin   map[string]string
	Respond func(line string, cmd *exec.Cmd) error
}

// Host wraps host.Host with its command recorder and captured output buffers.
type Host struct {
	host.Host
	Fake   *Fake
	Out    *bytes.Buffer
	ErrOut *bytes.Buffer
}

func (f *Fake) Run(cmd *exec.Cmd) error {
	line := strings.Replace(strings.Join(cmd.Args, " "), "docker compose -f "+
		filepath.Join(f.Root, "local", "compose.yaml"), "compose", 1)
	f.Calls = append(f.Calls, line)
	f.Envs[line] = cmd.Env

	if reader, ok := cmd.Stdin.(*strings.Reader); ok {
		content, _ := io.ReadAll(reader)
		f.Stdin[line] = string(content)
	}

	if f.Respond == nil {
		return nil
	}

	return f.Respond(line, cmd)
}

func New(t *testing.T, env map[string]string, installed ...string) Host {
	t.Helper()

	root := t.TempDir()

	for _, dir := range []string{"local", "codex", "panel", "bin"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	f := &Fake{Root: root, Envs: map[string][]string{}, Stdin: map[string]string{}}
	out, errOut := &bytes.Buffer{}, &bytes.Buffer{}
	home := t.TempDir()

	return Host{
		Host: host.Host{
			Root:   root,
			Home:   home,
			State:  filepath.Join(home, ".hara-sh"),
			Getenv: func(name string) string { return env[name] },
			Stdin:  strings.NewReader(""),
			Stdout: out,
			Stderr: errOut,
			Exec:   f.Run,
			Look:   func(name string) bool { return slices.Contains(installed, name) },
			Sleep:  func(time.Duration) {},
			Client: &http.Client{Timeout: time.Second},
		},
		Fake:   f,
		Out:    out,
		ErrOut: errOut,
	}
}

func Failing(lines ...string) func(string, *exec.Cmd) error {
	return func(line string, _ *exec.Cmd) error {
		if slices.Contains(lines, line) {
			return host.ExitStatus(1)
		}

		return nil
	}
}

func AssertCalls(t *testing.T, got []string, want ...string) {
	t.Helper()

	if !slices.Equal(got, want) {
		t.Fatalf("commands:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}
