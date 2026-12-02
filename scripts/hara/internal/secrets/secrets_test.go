package secrets

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oullin/hara-sh/scripts/hara/internal/host"
	"github.com/oullin/hara-sh/scripts/hara/internal/hosttest"
)

func TestKey(t *testing.T) {
	h := hosttest.New(t, nil)

	for _, args := range [][]string{{"--refresh"}, {"other"}, {APIField, ManagementField}} {
		if err := Key(h.Host, args); err == nil {
			t.Errorf("accepted key %q", args)
		}
	}

	h.Fake.Respond = func(line string, cmd *exec.Cmd) error {
		if line == "docker image inspect "+toolsImage {
			return host.ExitStatus(1)
		}

		fmt.Fprintln(cmd.Stdout, "output of", line)

		return nil
	}

	if err := Key(h.Host, nil); err != nil {
		t.Fatal(err)
	}

	hosttest.AssertCalls(t, h.Fake.Calls,
		"docker image inspect "+toolsImage,
		"compose build tools",
		"compose run --rm --no-deps -T tools key claude-api-key",
	)

	if h.Out.String() != "output of compose run --rm --no-deps -T tools key claude-api-key\n" ||
		!strings.Contains(h.ErrOut.String(), "compose build tools") {
		t.Errorf("the credential shared standard output with the build: %q", h.Out)
	}

	h = hosttest.New(
		t,
		map[string]string{"HARA_SECRET_PROVIDER": "op", "OP_ACCOUNT": "a", "OP_VAULT": "v", "OP_ITEM_NAME": "i"},
	)

	if err := Key(h.Host, []string{ManagementField}); err != nil {
		t.Fatal(err)
	}

	hosttest.AssertCalls(t, h.Fake.Calls, "op read --account a op://v/i/management-password")
}

func TestLocalCredentialSkipsDocker(t *testing.T) {
	h := hosttest.New(t, nil)

	if err := os.MkdirAll(filepath.Join(h.State, "secrets"), 0o700); err != nil {
		t.Fatal(err)
	}

	for _, field := range []string{APIField, ManagementField} {
		value := "synthetic-local-credential-" + field

		if err := os.WriteFile(filepath.Join(h.State, "secrets", field), []byte(value+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		h.Out.Reset()

		if err := Key(h.Host, []string{field}); err != nil {
			t.Fatal(err)
		}

		if h.Out.String() != value+"\n" || len(h.Fake.Calls) != 0 {
			t.Fatal("local key retrieval spawned a process or changed credential output")
		}
	}
}

func TestInvalidLocalCredentialDoesNotFallBackOrLeak(t *testing.T) {
	for _, value := range []string{
		"",
		strings.Repeat("x", 19),
		strings.Repeat(
			"x",
			74,
		),
		"synthetic-credential\nwith-newline",
		"synthetic-credential\x00null",
		"synthetic-credential\xff",
	} {
		h := hosttest.New(t, nil)
		path := filepath.Join(h.State, "secrets", APIField)

		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}

		if err := Key(h.Host, nil); err == nil || h.Out.Len() != 0 || len(h.Fake.Calls) != 0 {
			t.Fatal("invalid local credential was accepted, leaked, or passed to Docker")
		}
	}
}
