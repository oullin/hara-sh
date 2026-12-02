// Package skills links shared agent skills from a single source folder or checkout into installed agent homes.
package skills

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/oullin/hara-sh/scripts/hara/internal/host"
)

// skillHost is one agent's user skills folder. A default host whose home is missing is not
// installed here and is skipped; a folder named in SKILLS_TARGETS is always created.
type skillHost struct {
	name string
	home string
	dir  string
}

type skillOptions struct {
	from    string
	check   bool
	replace bool
}

type skillEntry struct {
	isLink         bool
	rawTarget      string
	resolvedTarget string
}

type skillRelink struct {
	name string
	old  string
}

// skillPlan is what one run changes in a host's folder: links to add, links to repoint,
// links of ours whose skill is gone, and entries kept untouched.
type skillPlan struct {
	add       []string
	relink    []skillRelink
	remove    []string
	keptLinks []string
	keptFiles []string
	linked    int
}

const skillsUsage = "usage: hara skills [sync|schedule|unschedule] [--from DIR] [--check] [--replace] [--interval SECONDS]"

// Run links every skill in --from, SKILLS_DIR, or $LOCAL_DIR/skills (either a skills folder or a
// checkout with .agents/skills, where each skill holds a SKILL.md) into each agent host's user
// skills folder. Subcommands: sync pulls a git-backed source before linking; schedule and
// unschedule manage a macOS LaunchAgent that runs sync periodically.
// --check changes nothing and exits 1 when links need work; --replace also repoints symlinks
// from other folders (real files and directories are never overwritten).
// Env: SKILLS_DIR, SKILLS_TARGETS (colon-separated folders replacing defaults), T3_CLAUDE_HOME,
// T3_CURSOR_HOME, T3_ANTIGRAVITY_HOME, T3_HOME.
func Run(h host.Host, args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "sync":
			return runSync(h, args[1:])
		case "schedule":
			return runSchedule(h, args[1:])
		case "unschedule":
			return runUnschedule(h, args[1:])
		}
	}

	opts, err := parseSkillArgs(args)

	if err != nil {
		return err
	}

	return runLink(h, opts)
}

func runLink(h host.Host, opts skillOptions) error {
	source, names, err := skillSource(h, opts.from)

	if err != nil {
		return err
	}

	hosts, err := skillHosts(h)

	if err != nil {
		return err
	}

	pending := false

	for _, target := range hosts {
		hostPending, err := syncSkillHost(h, source, names, target, opts)

		if err != nil {
			return err
		}

		pending = pending || hostPending
	}

	if opts.check && pending {
		if opts.replace {
			h.Log("Run make skills REPLACE=1 to link them.")
		} else {
			h.Log("Run make skills to link them.")
		}

		return host.ExitStatus(1)
	}

	return nil
}

func syncSkillHost(h host.Host, source string, names []string, target skillHost, opts skillOptions) (bool, error) {
	if target.home != "" && !host.IsDir(target.home) {
		h.Log("- %s: skipped, %s does not exist", target.name, target.home)

		return false, nil
	}

	if canonicalPath(target.dir) == source {
		h.Log("- %s (%s): skipped, same as source", target.name, target.dir)

		return false, nil
	}

	plan, err := planSkills(source, names, target.dir, opts.replace)

	if err != nil {
		return false, fmt.Errorf("%s: %w", target.name, err)
	}

	if !opts.check {
		if err := applySkills(source, target.dir, plan); err != nil {
			return false, fmt.Errorf("%s: %w", target.name, err)
		}
	}

	reportSkills(h, source, target, plan, opts.check)

	return plan.pending(), nil
}

func parseSkillArgs(args []string) (skillOptions, error) {
	var opts skillOptions

	for i := 0; i < len(args); i++ {
		arg := args[i]

		switch {
		case arg == "--check":
			opts.check = true
		case arg == "--replace":
			opts.replace = true
		case arg == "--from":
			if i+1 >= len(args) || args[i+1] == "" {
				return opts, errors.New(skillsUsage)
			}

			i++
			opts.from = args[i]
		case strings.HasPrefix(arg, "--from="):
			opts.from = strings.TrimPrefix(arg, "--from=")

			if opts.from == "" {
				return opts, errors.New(skillsUsage)
			}
		default:
			return opts, errors.New(skillsUsage)
		}
	}

	return opts, nil
}

// skillRoot resolves --from, SKILLS_DIR, or the default $LOCAL_DIR/skills checkout to its
// canonical physical directory.
func skillRoot(h host.Host, from string) (string, error) {
	raw := cmp.Or(from, h.Getenv("SKILLS_DIR"))

	if raw == "" && h.State != "" {
		candidate := filepath.Join(h.State, "skills")

		if host.IsDir(candidate) {
			raw = candidate
		}
	}

	if raw == "" {
		return "", errors.New(
			"set SKILLS_DIR, pass --from, or keep a checkout at ~/.hara-sh/skills",
		)
	}

	if !filepath.IsAbs(raw) {
		return "", fmt.Errorf("skills source must be an absolute path, not %s", raw)
	}

	dir, err := filepath.EvalSymlinks(filepath.Clean(raw))

	if err != nil {
		return "", fmt.Errorf("skills source: %w", err)
	}

	if !host.IsDir(dir) {
		return "", fmt.Errorf("skills source %s is not a directory", dir)
	}

	return dir, nil
}

// skillSource resolves --from, SKILLS_DIR, or $LOCAL_DIR/skills to its canonical physical path and
// discovers skills either directly in that folder or under its .agents/skills subdirectory.
func skillSource(h host.Host, from string) (string, []string, error) {
	dir, err := skillRoot(h, from)

	if err != nil {
		return "", nil, err
	}

	names, err := readSkillNames(dir)

	if err != nil {
		return "", nil, fmt.Errorf("skills source: %w", err)
	}

	if len(names) > 0 {
		return dir, names, nil
	}

	nested := filepath.Join(dir, ".agents", "skills")

	if host.IsDir(nested) {
		resolved, err := filepath.EvalSymlinks(nested)

		if err != nil {
			return "", nil, fmt.Errorf("skills source: %w", err)
		}

		names, err = readSkillNames(resolved)

		if err != nil {
			return "", nil, fmt.Errorf("skills source: %w", err)
		}

		if len(names) > 0 {
			return resolved, names, nil
		}
	}

	return "", nil, fmt.Errorf(
		"skills source %s holds no skill: no directory in it (or in .agents/skills) has a SKILL.md",
		dir,
	)
}

func readSkillNames(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)

	if err != nil {
		return nil, err
	}

	var names []string

	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), ".") && host.IsRegularFile(filepath.Join(dir, entry.Name(), "SKILL.md")) {
			names = append(names, entry.Name())
		}
	}

	return names, nil
}

// skillHosts lists the folders to link into. T3 Code comes first: its Claude instance reads its own
// config directory. ~/.agents/skills is the shared user folder Codex, the ChatGPT Codex app and
// other agents read, so the T3 Codex home needs no copy of its own.
func skillHosts(h host.Host) ([]skillHost, error) {
	if targets := h.Getenv("SKILLS_TARGETS"); targets != "" {
		return parseSkillTargets(targets)
	}

	t3Claude := h.T3ClaudeHome()
	t3Cursor := h.T3CursorHome()

	if !filepath.IsAbs(t3Claude) {
		return nil, fmt.Errorf("T3_CLAUDE_HOME must be an absolute path, not %s", t3Claude)
	}

	if !filepath.IsAbs(t3Cursor) {
		return nil, fmt.Errorf("T3_CURSOR_HOME must be an absolute path, not %s", t3Cursor)
	}

	t3Antigravity, err := h.T3AntigravityHomes()

	if err != nil {
		return nil, err
	}

	// Not CLAUDE_CONFIG_DIR: a Claude session started by T3 Code sets it to the T3 Code home.
	hosts := []skillHost{
		{name: "T3 Code Claude", home: t3Claude, dir: filepath.Join(t3Claude, "skills")},
		{name: "Claude Code", home: filepath.Join(h.Home, ".claude"), dir: filepath.Join(h.Home, ".claude", "skills")},
		{name: "Codex, ChatGPT and other agents", home: h.Home, dir: filepath.Join(h.Home, ".agents", "skills")},
		{name: "Cursor", home: t3Cursor, dir: filepath.Join(t3Cursor, "skills")},
	}

	for _, profile := range t3Antigravity {
		hosts = append(hosts, skillHost{
			name: "T3 Code Antigravity",
			home: profile,
			dir:  filepath.Join(profile, "config", "skills"),
		})
	}

	hosts = append(hosts, skillHost{
		name: "Antigravity",
		home: filepath.Join(h.Home, ".gemini"),
		dir:  filepath.Join(h.Home, ".gemini", "config", "skills"),
	})

	return dedupeSkillHosts(hosts), nil
}

func parseSkillTargets(targets string) ([]skillHost, error) {
	var hosts []skillHost

	for dir := range strings.SplitSeq(targets, string(os.PathListSeparator)) {
		if dir == "" {
			continue
		}

		if !filepath.IsAbs(dir) {
			return nil, fmt.Errorf("SKILLS_TARGETS must list absolute paths, not %s", dir)
		}

		clean := filepath.Clean(dir)
		hosts = append(hosts, skillHost{name: filepath.Base(filepath.Dir(clean)), dir: clean})
	}

	if len(hosts) == 0 {
		return nil, errors.New("SKILLS_TARGETS must list at least one absolute path")
	}

	return dedupeSkillHosts(hosts), nil
}

func dedupeSkillHosts(hosts []skillHost) []skillHost {
	seen := make(map[string]bool, len(hosts))
	out := make([]skillHost, 0, len(hosts))

	for _, target := range hosts {
		key := canonicalPath(target.dir)

		if seen[key] {
			continue
		}

		seen[key] = true
		out = append(out, target)
	}

	return out
}

// planSkills compares dir with the skills in source. A link is ours when it resolves to an entry
// directly inside source; foreign symlinks are kept unless replace is true; real files/dirs are always kept.
func planSkills(source string, names []string, dir string, replace bool) (skillPlan, error) {
	var plan skillPlan

	if err := checkSkillDir(dir); err != nil {
		return plan, err
	}

	present, err := readSkillEntries(dir)

	if err != nil {
		return plan, err
	}

	ours := func(entry skillEntry) bool {
		return entry.isLink && filepath.Dir(entry.resolvedTarget) == source
	}

	for _, name := range names {
		entry, found := present[name]
		want := filepath.Join(source, name)

		switch {
		case !found:
			plan.add = append(plan.add, name)
		case entry.isLink && entry.resolvedTarget == want:
			plan.linked++
		case ours(entry) || (entry.isLink && replace):
			plan.relink = append(plan.relink, skillRelink{name: name, old: entry.rawTarget})
		case entry.isLink:
			plan.keptLinks = append(plan.keptLinks, name)
		default:
			plan.keptFiles = append(plan.keptFiles, name)
		}
	}

	for name, entry := range present {
		if ours(entry) && !slices.Contains(names, name) {
			plan.remove = append(plan.remove, name)
		}
	}

	slices.Sort(plan.remove)

	return plan, nil
}

func checkSkillDir(dir string) error {
	info, err := os.Lstat(dir)

	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}

		return err
	}

	if info.Mode()&fs.ModeSymlink != 0 && !host.IsDir(dir) {
		return fmt.Errorf("%s is a broken or non-directory symlink", dir)
	}

	return nil
}

func readSkillEntries(dir string) (map[string]skillEntry, error) {
	entries, err := os.ReadDir(dir)

	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}

	present := make(map[string]skillEntry, len(entries))

	for _, entry := range entries {
		if entry.Type()&fs.ModeSymlink == 0 {
			present[entry.Name()] = skillEntry{}

			continue
		}

		raw, err := os.Readlink(filepath.Join(dir, entry.Name()))

		if err != nil {
			return nil, err
		}

		present[entry.Name()] = skillEntry{
			isLink:         true,
			rawTarget:      raw,
			resolvedTarget: canonicalLinkTarget(dir, raw),
		}
	}

	return present, nil
}

func (plan skillPlan) pending() bool {
	return len(plan.add)+len(plan.relink)+len(plan.remove) > 0
}

func applySkills(source, dir string, plan skillPlan) error {
	if !plan.pending() {
		return nil
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	for _, name := range plan.remove {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			return err
		}
	}

	for _, name := range plan.add {
		if err := os.Symlink(filepath.Join(source, name), filepath.Join(dir, name)); err != nil {
			return err
		}
	}

	for i, item := range plan.relink {
		if err := replaceSymlink(filepath.Join(source, item.name), filepath.Join(dir, item.name), i); err != nil {
			return err
		}
	}

	return nil
}

// replaceSymlink atomically replaces dest with a symlink to target using a temporary sibling symlink.
func replaceSymlink(target, dest string, seq int) error {
	tmp := filepath.Join(filepath.Dir(dest), fmt.Sprintf(".hara-link-%d-%d", os.Getpid(), seq))
	_ = os.Remove(tmp)

	if err := os.Symlink(target, tmp); err != nil {
		return err
	}

	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)

		return err
	}

	return nil
}

func reportSkills(h host.Host, source string, target skillHost, plan skillPlan, check bool) {
	verbs := [3]string{"added", "relinked", "removed"}

	if check {
		verbs = [3]string{"missing", "stale", "to remove"}
	}

	linked := plan.linked

	if !check {
		linked += len(plan.add) + len(plan.relink)
	}

	relinkNames := make([]string, len(plan.relink))

	for i, item := range plan.relink {
		relinkNames[i] = item.name
	}

	parts := []string{fmt.Sprintf("%d linked", linked)}

	for i, names := range [][]string{plan.add, relinkNames, plan.remove} {
		if len(names) > 0 {
			parts = append(parts, verbs[i]+" "+strings.Join(names, ", "))
		}
	}

	h.Log("- %s (%s): %s", target.name, target.dir, strings.Join(parts, "; "))

	for _, item := range plan.relink {
		h.Log("  %s: %s -> %s", item.name, item.old, filepath.Join(source, item.name))
	}

	if len(plan.keptLinks) > 0 {
		h.Log(
			"  kept %s: symlink into another folder (pass --replace or REPLACE=1 to repoint)",
			strings.Join(plan.keptLinks, ", "),
		)
	}

	if len(plan.keptFiles) > 0 {
		h.Log("  kept %s: real file or directory, not overwritten", strings.Join(plan.keptFiles, ", "))
	}
}

// canonicalPath resolves symlinks along the longest existing ancestor of path so paths compare
// reliably across macOS /var -> /private/var and symlinked directories even before creation.
func canonicalPath(path string) string {
	clean := filepath.Clean(path)

	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return resolved
	}

	var tail []string

	for cur := clean; ; {
		parent := filepath.Dir(cur)

		if parent == cur {
			return clean
		}

		tail = append(tail, filepath.Base(cur))
		cur = parent

		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			slices.Reverse(tail)

			return filepath.Join(append([]string{resolved}, tail...)...)
		}
	}
}

// canonicalLinkTarget resolves relative targets against dir and canonicalizes the parent directory
// without dereferencing the final entry, so symlinks to symlinked skills still match source.
func canonicalLinkTarget(dir, raw string) string {
	target := raw

	if !filepath.IsAbs(target) {
		target = filepath.Join(dir, target)
	}

	target = filepath.Clean(target)
	parent := filepath.Dir(target)

	if parent == target {
		return target
	}

	return filepath.Join(canonicalPath(parent), filepath.Base(target))
}
