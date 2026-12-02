// Command hara is the host helper behind make: it drives the Docker Compose stack, prints client
// credentials, installs the Codex profile or the Codex app provider, backs up client settings,
// links shared agent skills and rebuilds the panel.
//
//	hara up|portless|init|import-op|rotate|status|down|purge
//	hara logs [SERVICE]
//	hara tools COMMAND [ARGS...]
//	hara ws-smoke [IDLE] [TS_URL]
//	hara bench [N] CLAUDE_MODEL CODEX_MODEL
//	hara key [claude-api-key|management-password]
//	hara backup claude|codex
//	hara codex-profile | codex-app | codex-smoke
//	hara t3 [setup|smoke|executor|backup]
//	hara skills [sync|schedule|unschedule] [--from DIR] [--check] [--replace] [--interval SECONDS]
//	hara panel
//
// Env: LOCAL_DIR (private state, default ~/.hara-sh), HARA_PORT, URL, HARA_SECRET_PROVIDER=op, OP_*.
package main

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"time"

	"github.com/oullin/hara-sh/scripts/hara/internal/clients"
	"github.com/oullin/hara-sh/scripts/hara/internal/host"
	"github.com/oullin/hara-sh/scripts/hara/internal/panel"
	"github.com/oullin/hara-sh/scripts/hara/internal/secrets"
	"github.com/oullin/hara-sh/scripts/hara/internal/skills"
	"github.com/oullin/hara-sh/scripts/hara/internal/stack"
	"github.com/oullin/hara-sh/scripts/hara/internal/t3"
)

const usage = "usage: hara up|portless|init|import-op|rotate|status|tools COMMAND|ws-smoke|bench|logs [service]|down|purge|key [field]|backup claude|codex|codex-profile|codex-app|codex-smoke|t3 setup|smoke|executor|backup|skills [sync|schedule|unschedule] [--from DIR] [--check] [--replace] [--interval SECONDS]|panel"

func main() {
	err := run(os.Args[1:])

	if err == nil {
		return
	}

	var status host.ExitStatus

	if !errors.As(err, &status) {
		fmt.Fprintln(os.Stderr, "error:", err)
		status = 1
	}

	os.Exit(int(status))
}

func run(args []string) error {
	home, err := os.UserHomeDir()

	if err != nil {
		return err
	}

	root, err := host.Repository()

	if err != nil {
		return err
	}

	state, err := host.Configure(home, os.Getenv, os.Setenv)

	if err != nil {
		return err
	}

	h := host.Host{
		Root:   root,
		Home:   home,
		State:  state,
		Getenv: os.Getenv,
		Stdin:  os.Stdin,
		Stdout: os.Stdout,
		Stderr: os.Stderr,
		Exec:   (*exec.Cmd).Run,
		Look:   func(name string) bool { _, err := exec.LookPath(name); return err == nil },
		Sleep:  time.Sleep,
		Client: &http.Client{Timeout: 5 * time.Second},
	}

	return dispatch(h, args)
}

func dispatch(h host.Host, args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}

	command, rest := args[0], args[1:]

	if handled, err := stack.Run(h, command, rest, usage); handled {
		return err
	}

	switch command {
	case "key":
		return secrets.Key(h, rest)
	case "backup":
		return clients.Backup(h, rest)
	case "codex-profile":
		return clients.CodexProfile(h)
	case "codex-app":
		return clients.CodexApp(h)
	case "codex-smoke":
		return clients.CodexSmoke(h)
	case "t3":
		return t3.Run(h, rest)
	case "skills":
		return skills.Run(h, rest)
	case "panel":
		return panel.Build(h)
	default:
		return errors.New(usage)
	}
}
