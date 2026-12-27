package host

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigureAppliesPrivateSettingsAndDefaults(t *testing.T) {
	home := t.TempDir()
	state := filepath.Join(t.TempDir(), "state")
	file := filepath.Join(t.TempDir(), "credentials.env")
	content := "# names only\n: \"${OP_ACCOUNT:=ignored.1password.com}\"\n" +
		": \"${OP_VAULT:=Work}\"\nOP_ITEM_NAME='hara item'\n\nexport LOCAL_DIR=" +
		state + "\n"

	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	env := map[string]string{"HARA_ENV_FILE": file, "OP_ACCOUNT": "team.1password.com"}
	got, err := Configure(home, func(
		name string,
	) string {
		return env[name]
	}, func(name, value string) error { env[name] = value; return nil })

	if err != nil {
		t.Fatal(err)
	}

	want := map[string]string{
		"OP_ACCOUNT":   "team.1password.com",
		"OP_VAULT":     "Work",
		"OP_ITEM_NAME": "hara item",
		"LOCAL_DIR":    state,
	}

	for name, value := range want {
		if env[name] != value {
			t.Errorf("%s = %q, want %q", name, env[name], value)
		}
	}

	if got != state {
		t.Errorf("state = %q, want %q", got, state)
	}
}

func TestConfigureDefaultsAndRejections(t *testing.T) {
	home := t.TempDir()
	env := map[string]string{}
	getenv := func(name string) string { return env[name] }
	setenv := func(name, value string) error { env[name] = value; return nil }

	if state, err := Configure(home, getenv, setenv); err != nil || state != filepath.Join(home, ".hara-sh") ||
		env["OP_ITEM_NAME"] != "cli-proxy-api" {
		t.Fatalf("defaults: state %q, err %v, env %v", state, err, env)
	}

	if err := os.Mkdir(filepath.Join(home, ".cli-proxy-api"), 0o700); err != nil {
		t.Fatal(err)
	}

	clear(env)

	if _, err := Configure(home, getenv, setenv); err == nil ||
		!strings.Contains(err.Error(), "mv ~/.cli-proxy-api ~/.hara-sh") {
		t.Fatalf("legacy state was not refused: %v", err)
	}

	file := filepath.Join(t.TempDir(), "credentials.env")

	if err := os.WriteFile(file, []byte("OP_VAULT=Work\n: \"${OP_VAULT:-Work}\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	env = map[string]string{"HARA_ENV_FILE": file, "LOCAL_DIR": t.TempDir()}

	if _, err := Configure(home, getenv, setenv); err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("invalid settings line was accepted: %v", err)
	}
}

func TestConfigureRejectsInvalidLANNames(t *testing.T) {
	for _, name := range []string{"-force", "name.local", "end-", strings.Repeat("a", 64)} {
		env := map[string]string{"HARA_LAN_NAME": name}
		getenv := func(k string) string { return env[k] }
		setenv := func(k, v string) error { env[k] = v; return nil }
		_, err := Configure(t.TempDir(), getenv, setenv)

		if err == nil || !strings.Contains(err.Error(), "HARA_LAN_NAME") {
			t.Errorf("invalid LAN name %q: %v", name, err)
		}
	}
}

func TestPrivateDirRefusesTheCheckout(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "state")

	if err := PrivateDir(outside, root); err != nil {
		t.Fatal(err)
	}

	if info, _ := os.Stat(outside); info.Mode().Perm() != 0o700 {
		t.Errorf("mode = %v, want 0700", info.Mode().Perm())
	}

	link := filepath.Join(t.TempDir(), "link")

	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}

	for _, dir := range []string{filepath.Join(root, "backups"), filepath.Join(link, "backups"), root} {
		if err := PrivateDir(dir, root); err == nil {
			t.Errorf("accepted %s inside the checkout", dir)
		}
	}
}

func TestCallKeepsTheChildExitStatus(t *testing.T) {
	h := Host{
		Stdin:  strings.NewReader(""),
		Stdout: &bytes.Buffer{},
		Stderr: &bytes.Buffer{},
		Exec:   (*exec.Cmd).Run,
	}

	if err := h.Call(h.Command("sh", "-c", "exit 3")); !errors.Is(err, ExitStatus(3)) {
		t.Fatalf("err = %v", err)
	}

	if err := h.Call(h.Command("hara-missing-command")); err == nil || errors.As(err, new(ExitStatus)) {
		t.Fatalf("a missing command was reported as a child failure: %v", err)
	}
}
