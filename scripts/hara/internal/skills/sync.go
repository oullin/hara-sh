package skills

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/oullin/hara-sh/scripts/hara/internal/host"
)

type scheduleOptions struct {
	from     string
	replace  bool
	interval int
}

const (
	syncUsage        = "usage: hara skills sync [--from DIR] [--replace]"
	scheduleUsage    = "usage: hara skills schedule [--from DIR] [--replace] [--interval SECONDS]"
	unscheduleUsage  = "usage: hara skills unschedule"
	launchAgentLabel = "sh.hara.skills-sync"
	defaultInterval  = 3600
	minInterval      = 60
	launchAgentPath  = "/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"
	plistDoctype     = `<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN"` +
		` "http://www.apple.com/DTDs/PropertyList-1.0.dtd">`
)

// runSync fast-forwards a git-backed skills source before linking every installed agent host.
func runSync(h host.Host, args []string) error {
	opts, err := parseSyncArgs(args)

	if err != nil {
		return err
	}

	root, err := skillRoot(h, opts.from)

	if err != nil {
		return err
	}

	if err := pullSkillRepo(h, root); err != nil {
		return err
	}

	return runLink(h, opts)
}

func parseSyncArgs(args []string) (skillOptions, error) {
	var opts skillOptions

	for i := 0; i < len(args); i++ {
		arg := args[i]

		switch {
		case arg == "--replace":
			opts.replace = true
		case arg == "--from":
			if i+1 >= len(args) || args[i+1] == "" {
				return opts, errors.New(syncUsage)
			}

			i++
			opts.from = args[i]
		case strings.HasPrefix(arg, "--from="):
			opts.from = strings.TrimPrefix(arg, "--from=")

			if opts.from == "" {
				return opts, errors.New(syncUsage)
			}
		default:
			return opts, errors.New(syncUsage)
		}
	}

	return opts, nil
}

func pullSkillRepo(h host.Host, root string) error {
	if !h.Look("git") {
		if host.Exists(filepath.Join(root, ".git")) {
			return errors.New("git is required to pull the skills repository")
		}

		h.Log("- source (%s): git not installed, skipping pull", root)

		return nil
	}

	repo, ok := gitTopLevel(h, root)

	if !ok {
		h.Log("- source (%s): not a git repository, skipping pull", root)

		return nil
	}

	h.Log("- pulling %s", repo)

	if err := h.Call(h.Command("git", "-C", repo, "pull", "--ff-only")); err != nil {
		return fmt.Errorf("pull skills repository %s: %w", repo, err)
	}

	return nil
}

func gitTopLevel(h host.Host, dir string) (string, bool) {
	var out bytes.Buffer

	cmd := h.Command("git", "-C", dir, "rev-parse", "--show-toplevel")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, &out, nil

	if err := h.Call(cmd); err != nil {
		return "", false
	}

	repo := strings.TrimSpace(out.String())

	if repo == "" {
		return "", false
	}

	return repo, true
}

// runSchedule writes and loads a macOS LaunchAgent that runs `hara skills sync` periodically.
func runSchedule(h host.Host, args []string) error {
	opts, err := parseScheduleArgs(args)

	if err != nil {
		return err
	}

	if _, _, err := skillSource(h, opts.from); err != nil {
		return err
	}

	if !h.Look("launchctl") {
		return errors.New("skills schedule requires macOS launchctl")
	}

	plist := launchAgentPlistPath(h.Home)
	logPath := filepath.Join(h.State, "logs", "skills-sync.log")

	if err := os.MkdirAll(filepath.Dir(plist), 0o755); err != nil {
		return err
	}

	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		return err
	}

	content, err := renderLaunchAgentPlist(h, opts, logPath)

	if err != nil {
		return err
	}

	if err := writePlist(plist, content); err != nil {
		return err
	}

	domain := fmt.Sprintf("gui/%d", os.Getuid())
	_ = h.Quiet(h.Command("launchctl", "bootout", domain, plist))

	if err := h.Call(h.Command("launchctl", "bootstrap", domain, plist)); err != nil {
		return fmt.Errorf("load LaunchAgent %s: %w", plist, err)
	}

	h.Log("Scheduled %s every %ds via %s (log: %s)", launchAgentLabel, opts.interval, plist, logPath)

	return nil
}

// runUnschedule unloads and removes the macOS LaunchAgent installed by runSchedule.
func runUnschedule(h host.Host, args []string) error {
	if len(args) > 0 {
		return errors.New(unscheduleUsage)
	}

	plist := launchAgentPlistPath(h.Home)

	if h.Look("launchctl") {
		domain := fmt.Sprintf("gui/%d", os.Getuid())
		_ = h.Quiet(h.Command("launchctl", "bootout", domain, plist))
	}

	if err := os.Remove(plist); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	h.Log("Removed LaunchAgent %s (%s)", launchAgentLabel, plist)

	return nil
}

func parseScheduleArgs(args []string) (scheduleOptions, error) {
	opts := scheduleOptions{interval: defaultInterval}

	for i := 0; i < len(args); i++ {
		arg := args[i]

		switch {
		case arg == "--replace":
			opts.replace = true
		case arg == "--from":
			if i+1 >= len(args) || args[i+1] == "" {
				return opts, errors.New(scheduleUsage)
			}

			i++
			opts.from = args[i]
		case strings.HasPrefix(arg, "--from="):
			opts.from = strings.TrimPrefix(arg, "--from=")

			if opts.from == "" {
				return opts, errors.New(scheduleUsage)
			}
		case arg == "--interval":
			if i+1 >= len(args) {
				return opts, errors.New(scheduleUsage)
			}

			i++
			value, err := parseInterval(args[i])

			if err != nil {
				return opts, err
			}

			opts.interval = value
		case strings.HasPrefix(arg, "--interval="):
			value, err := parseInterval(strings.TrimPrefix(arg, "--interval="))

			if err != nil {
				return opts, err
			}

			opts.interval = value
		default:
			return opts, errors.New(scheduleUsage)
		}
	}

	return opts, nil
}

func parseInterval(raw string) (int, error) {
	seconds, err := strconv.Atoi(raw)

	if err != nil || seconds < minInterval {
		return 0, fmt.Errorf("interval must be an integer >= %d seconds, not %q", minInterval, raw)
	}

	return seconds, nil
}

func launchAgentPlistPath(home string) string {
	return filepath.Join(home, "Library", "LaunchAgents", launchAgentLabel+".plist")
}

func renderLaunchAgentPlist(h host.Host, opts scheduleOptions, logPath string) ([]byte, error) {
	programArgs := []string{filepath.Join(h.Root, "bin", "hara"), "skills", "sync"}

	if opts.from != "" {
		programArgs = append(programArgs, "--from", opts.from)
	}

	if opts.replace {
		programArgs = append(programArgs, "--replace")
	}

	var buf bytes.Buffer

	buf.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	buf.WriteString(plistDoctype + "\n")
	buf.WriteString("<plist version=\"1.0\">\n<dict>\n")
	writePlistKeyString(&buf, "Label", launchAgentLabel)
	buf.WriteString("\t<key>ProgramArguments</key>\n\t<array>\n")

	for _, arg := range programArgs {
		buf.WriteString("\t\t<string>")

		if err := xml.EscapeText(&buf, []byte(arg)); err != nil {
			return nil, err
		}

		buf.WriteString("</string>\n")
	}

	buf.WriteString("\t</array>\n")
	writePlistKeyString(&buf, "WorkingDirectory", h.Root)
	fmt.Fprintf(&buf, "\t<key>StartInterval</key>\n\t<integer>%d</integer>\n", opts.interval)
	buf.WriteString("\t<key>RunAtLoad</key>\n\t<true/>\n")
	buf.WriteString("\t<key>EnvironmentVariables</key>\n\t<dict>\n")
	writePlistIndentedKeyString(&buf, "\t\t", "HOME", h.Home)
	writePlistIndentedKeyString(&buf, "\t\t", "PATH", launchAgentPath)
	buf.WriteString("\t</dict>\n")
	writePlistKeyString(&buf, "StandardOutPath", logPath)
	writePlistKeyString(&buf, "StandardErrorPath", logPath)
	buf.WriteString("</dict>\n</plist>\n")

	return buf.Bytes(), nil
}

func writePlistKeyString(buf *bytes.Buffer, key, value string) {
	writePlistIndentedKeyString(buf, "\t", key, value)
}

func writePlistIndentedKeyString(buf *bytes.Buffer, indent, key, value string) {
	buf.WriteString(indent + "<key>")
	_ = xml.EscapeText(buf, []byte(key))
	buf.WriteString("</key>\n" + indent + "<string>")
	_ = xml.EscapeText(buf, []byte(value))
	buf.WriteString("</string>\n")
}

func writePlist(path string, content []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".hara-plist-*")

	if err != nil {
		return err
	}

	defer os.Remove(tmp.Name())

	defer tmp.Close()

	if err := tmp.Chmod(0o644); err != nil {
		return err
	}

	if _, err := tmp.Write(content); err != nil {
		return err
	}

	if err := tmp.Close(); err != nil {
		return err
	}

	return os.Rename(tmp.Name(), path)
}
