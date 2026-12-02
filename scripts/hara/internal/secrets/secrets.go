// Package secrets reads credentials from private local state, 1Password, or the tools container.
package secrets

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/oullin/hara-sh/scripts/hara/internal/host"
)

const (
	APIField        = "claude-api-key"
	ManagementField = "management-password"
	toolsImage      = "hara-tools:local"
)

// Key prints a credential from private local state; HARA_SECRET_PROVIDER=op reads 1Password instead.
// Codex runs it as its auth command, so standard output carries the credential and nothing else.
func Key(h host.Host, args []string) error {
	if len(args) > 1 {
		return errors.New("usage: hara key [claude-api-key|management-password]")
	}

	field := APIField

	if len(args) == 1 {
		field = args[0]
	}

	value, err := Read(h, field)

	if err != nil {
		return err
	}

	_, err = fmt.Fprintln(h.Stdout, value)

	return err
}

// Read returns a client credential for a child process's environment.
func Read(h host.Host, field string) (string, error) {
	if h.Getenv("HARA_SECRET_PROVIDER") != "op" {
		value, err := localCredential(h.State, field)

		if !errors.Is(err, os.ErrNotExist) {
			return value, err
		}
	}

	cmd, err := keyCommand(h, field)

	if err != nil {
		return "", err
	}

	value, err := h.Output(cmd)

	return strings.TrimRight(value, "\n"), err
}

// OpRead returns the 1Password CLI command that reads field.
func OpRead(h host.Host, field string) *exec.Cmd {
	item := fmt.Sprintf("op://%s/%s/%s", h.Getenv("OP_VAULT"), h.Getenv("OP_ITEM_NAME"), field)

	return h.Command("op", "read", "--account", h.Getenv("OP_ACCOUNT"), item)
}

// keyCommand returns the command that prints field on standard output, building the tools image first if needed.
func keyCommand(h host.Host, field string) (*exec.Cmd, error) {
	if err := validateCredentialField(field); err != nil {
		return nil, err
	}

	if h.Getenv("HARA_SECRET_PROVIDER") == "op" {
		return OpRead(h, field), nil
	}

	// The tools image is never published, and an implicit build inside `run` fails while stdout is captured.
	if !h.Quiet(h.Command("docker", "image", "inspect", toolsImage)) {
		build := h.Compose("build", "tools")
		build.Stdout = h.Stderr

		if err := h.Call(build); err != nil {
			return nil, err
		}
	}

	return h.Compose("run", "--rm", "--no-deps", "-T", "tools", "key", field), nil
}

// localCredential avoids starting Docker for every new provider session. The
// initializer already writes these owner-only files to the host's private state.
// Missing files retain the existing container fallback; invalid files fail closed.
func localCredential(state, field string) (string, error) {
	if err := validateCredentialField(field); err != nil {
		return "", err
	}

	file, err := os.Open(filepath.Join(state, "secrets", field))

	if err != nil {
		return "", fmt.Errorf("read credential file: %w", err)
	}

	defer file.Close()

	content, err := io.ReadAll(io.LimitReader(file, 74))

	if err != nil {
		return "", fmt.Errorf("read credential file: %w", err)
	}

	value := strings.TrimSuffix(string(content), "\n")

	if len(value) < 20 || len(value) > 72 || !utf8.ValidString(value) || strings.ContainsAny(value, "\r\n\x00") {
		return "", errors.New("credential file must contain 20–72 UTF-8 bytes without line breaks")
	}

	return value, nil
}

func validateCredentialField(field string) error {
	switch field {
	case APIField, ManagementField:
		return nil
	case "--refresh", "--clear":
		return errors.New("use make ops import-op to sync 1Password, or make ops keys to rotate local keys")
	default:
		return errors.New("unknown credential field")
	}
}
