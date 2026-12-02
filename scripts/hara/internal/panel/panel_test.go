package panel

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/oullin/hara-sh/scripts/hara/internal/hosttest"
)

func TestPanelBuildsThePatchedUpstream(t *testing.T) {
	if err := Build(hosttest.New(t, nil).Host); err == nil ||
		!strings.Contains(err.Error(), "bun is required") {
		t.Fatalf("err = %v", err)
	}

	h := hosttest.New(t, map[string]string{"PANEL_TAG": "v9"}, "bun")

	var buildDir string

	h.Fake.Respond = func(line string, cmd *exec.Cmd) error {
		if line != "bun run build" {
			return nil
		}

		buildDir = cmd.Dir

		if !slices.Contains(cmd.Env, "VERSION=v9+ledger") || cmd.Stdout != nil {
			return errors.New("build environment")
		}

		if err := os.MkdirAll(filepath.Join(cmd.Dir, "dist"), 0o755); err != nil {
			return err
		}

		return os.WriteFile(filepath.Join(cmd.Dir, "dist", "index.html"), []byte("<html>"), 0o644)
	}

	if err := Build(h.Host); err != nil {
		t.Fatal(err)
	}

	html, _ := os.ReadFile(filepath.Join(h.Root, "panel", "management.html"))

	if string(html) != "<html>" || !strings.Contains(h.Out.String(), "wrote panel/management.html (6 bytes)") {
		t.Errorf("panel %q, output %s", html, h.Out)
	}

	if _, err := os.Stat(buildDir); !os.IsNotExist(err) {
		t.Errorf("build directory was kept: %v", err)
	}

	hosttest.AssertCalls(t, h.Fake.Calls,
		"git -c advice.detachedHead=false clone --quiet --depth 1 --branch v9 "+
			"https://github.com/router-for-me/Cli-Proxy-API-Management-Center "+
			buildDir,
		"git -C "+buildDir+" apply --whitespace=nowarn "+filepath.Join(h.Root, "panel", "ledger.patch"),
		"bun install --frozen-lockfile",
		"bun run build",
	)
}
