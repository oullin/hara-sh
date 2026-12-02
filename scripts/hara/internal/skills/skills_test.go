package skills

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oullin/hara-sh/scripts/hara/internal/host"
	"github.com/oullin/hara-sh/scripts/hara/internal/hosttest"
)

func writeSkills(t *testing.T, names ...string) string {
	t.Helper()

	dir := t.TempDir()
	writeSkillsAt(t, dir, names...)

	resolved, err := filepath.EvalSymlinks(dir)

	if err != nil {
		t.Fatal(err)
	}

	return resolved
}

func writeSkillsAt(t *testing.T, dir string, names ...string) {
	t.Helper()

	for _, name := range names {
		if err := os.MkdirAll(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatal(err)
		}

		content := []byte("---\nname: " + name + "\n---\n")

		if err := os.WriteFile(filepath.Join(dir, name, "SKILL.md"), content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func mkdirs(t *testing.T, dirs ...string) {
	t.Helper()

	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func symlink(t *testing.T, target, link string) {
	t.Helper()

	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func assertLink(t *testing.T, link, want string) {
	t.Helper()

	got, err := os.Readlink(link)

	if err != nil || got != want {
		t.Fatalf("%s points at %q (%v), want %q", link, got, err, want)
	}
}

func TestSkillsLinksEveryInstalledHostAndConverges(t *testing.T) {
	source := writeSkills(t, "review", "deploy")
	mkdirs(t, filepath.Join(source, ".system"), filepath.Join(source, "notes"), filepath.Join(source, "fake", "SKILL.md"))

	h := hosttest.New(t, map[string]string{
		"SKILLS_DIR":        source,
		"CLAUDE_CONFIG_DIR": "/ignored/by/skills",
	})
	t3, claude := filepath.Join(h.Home, ".claude-hara"), filepath.Join(h.Home, ".claude")
	mkdirs(t, t3, filepath.Join(claude, "skills", "deploy"))
	symlink(t, filepath.Join(source, "retired"), filepath.Join(claude, "skills", "retired"))

	if err := Run(h.Host, nil); err != nil {
		t.Fatal(err)
	}

	linked := []string{
		filepath.Join(t3, "skills"),
		filepath.Join(claude, "skills"),
		filepath.Join(h.Home, ".agents", "skills"),
	}

	for _, dir := range linked {
		assertLink(t, filepath.Join(dir, "review"), filepath.Join(source, "review"))

		for _, name := range []string{".system", "notes", "fake", "retired"} {
			if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("%s/%s should not exist: %v", dir, name, err)
			}
		}
	}

	if info, err := os.Lstat(filepath.Join(claude, "skills", "deploy")); err != nil || !info.IsDir() {
		t.Fatalf("the personal copy of deploy was not kept: %v", err)
	}

	if host.Exists(filepath.Join(h.Home, ".cursor")) {
		t.Fatal("a missing Cursor home was created")
	}

	for _, want := range []string{"Cursor: skipped", "removed retired", "kept deploy: real file or directory"} {
		if !strings.Contains(h.Out.String(), want) {
			t.Fatalf("output lacks %q:\n%s", want, h.Out)
		}
	}

	h.Out.Reset()

	if err := Run(h.Host, []string{"--check"}); err != nil {
		t.Fatalf("check after linking: %v\n%s", err, h.Out)
	}
}

func TestSkillsFromCheckoutAndReplaceForeignSymlinks(t *testing.T) {
	oldClone := writeSkills(t, "arch", "only-old")
	checkout := t.TempDir()
	checkoutSkills := filepath.Join(checkout, ".agents", "skills")
	writeSkillsAt(t, checkoutSkills, "arch", "plan")

	resolvedSkills, err := filepath.EvalSymlinks(checkoutSkills)

	if err != nil {
		t.Fatal(err)
	}

	h := hosttest.New(t, nil)
	t3Skills := filepath.Join(h.Home, ".claude-hara", "skills")
	agentsSkills := filepath.Join(h.Home, ".agents", "skills")
	mkdirs(t, t3Skills, agentsSkills, filepath.Join(t3Skills, "plan"))
	symlink(t, filepath.Join(oldClone, "arch"), filepath.Join(t3Skills, "arch"))
	symlink(t, filepath.Join(oldClone, "only-old"), filepath.Join(t3Skills, "only-old"))
	symlink(t, filepath.Join(oldClone, "dangling"), filepath.Join(agentsSkills, "arch"))

	// Dry run with --replace reports planned replacements without changing disk.
	err = Run(h.Host, []string{"--from", checkout, "--check", "--replace"})

	if status, ok := errors.AsType[host.ExitStatus](err); !ok || status != 1 {
		t.Fatalf("check --replace returned %v, want exit status 1", err)
	}

	assertLink(t, filepath.Join(t3Skills, "arch"), filepath.Join(oldClone, "arch"))

	for _, want := range []string{"stale arch", "-> " + filepath.Join(resolvedSkills, "arch"), "REPLACE=1"} {
		if !strings.Contains(h.Out.String(), want) {
			t.Fatalf("dry-run output lacks %q:\n%s", want, h.Out)
		}
	}

	// Apply with --replace repoints foreign and dangling links, keeps real dirs and unrelated links.
	h.Out.Reset()

	if err := Run(h.Host, []string{"--from=" + checkout, "--replace"}); err != nil {
		t.Fatal(err)
	}

	assertLink(t, filepath.Join(t3Skills, "arch"), filepath.Join(resolvedSkills, "arch"))
	assertLink(t, filepath.Join(t3Skills, "only-old"), filepath.Join(oldClone, "only-old"))
	assertLink(t, filepath.Join(agentsSkills, "arch"), filepath.Join(resolvedSkills, "arch"))
	assertLink(t, filepath.Join(agentsSkills, "plan"), filepath.Join(resolvedSkills, "plan"))

	if info, err := os.Lstat(filepath.Join(t3Skills, "plan")); err != nil || !info.IsDir() {
		t.Fatalf("real directory plan was overwritten: %v", err)
	}

	if err := Run(h.Host, []string{"--from", checkout, "--check", "--replace"}); err != nil {
		t.Fatalf("check after replace: %v\n%s", err, h.Out)
	}
}

func TestSkillsCheckReportsWithoutChanging(t *testing.T) {
	old, source := writeSkills(t, "review"), writeSkills(t, "review")
	h := hosttest.New(t, map[string]string{"SKILLS_DIR": source})
	dir := filepath.Join(h.Home, ".claude", "skills")
	mkdirs(t, dir)
	symlink(t, filepath.Join(old, "review"), filepath.Join(dir, "review"))

	err := Run(h.Host, []string{"--check"})

	if status, ok := errors.AsType[host.ExitStatus](err); !ok || status != 1 {
		t.Fatalf("check returned %v, want exit status 1", err)
	}

	if host.Exists(filepath.Join(h.Home, ".agents", "skills")) || !strings.Contains(h.Out.String(), "missing review") {
		t.Fatalf("check changed files or missed the gap:\n%s", h.Out)
	}

	if !strings.Contains(h.Out.String(), "--replace") {
		t.Fatalf("expected --replace hint for kept foreign symlink:\n%s", h.Out)
	}

	assertLink(t, filepath.Join(dir, "review"), filepath.Join(old, "review"))
}

func TestSkillsTargetsDeduplicateAndSkipSourceSelf(t *testing.T) {
	other, source := writeSkills(t, "review"), writeSkills(t, "review", "deploy")
	dir := filepath.Join(t.TempDir(), "tool", "skills")
	alias := filepath.Join(t.TempDir(), "alias-skills")
	symlink(t, dir, alias)

	targets := strings.Join([]string{dir, alias, source}, string(os.PathListSeparator))
	h := hosttest.New(t, map[string]string{"SKILLS_DIR": source, "SKILLS_TARGETS": targets})
	mkdirs(t, dir)
	symlink(t, filepath.Join(other, "review"), filepath.Join(dir, "review"))
	symlink(t, filepath.Join(source, "deploy-v1"), filepath.Join(dir, "deploy"))

	if err := Run(h.Host, nil); err != nil {
		t.Fatal(err)
	}

	assertLink(t, filepath.Join(dir, "review"), filepath.Join(other, "review"))
	assertLink(t, filepath.Join(dir, "deploy"), filepath.Join(source, "deploy"))

	if host.Exists(filepath.Join(h.Home, ".agents")) || !strings.Contains(h.Out.String(), "relinked deploy") {
		t.Fatalf("SKILLS_TARGETS did not replace the defaults:\n%s", h.Out)
	}

	if strings.Count(h.Out.String(), "relinked deploy") != 1 {
		t.Fatalf("duplicate symlinked target was processed twice:\n%s", h.Out)
	}

	if !strings.Contains(h.Out.String(), "skipped, same as source") {
		t.Fatalf("target equal to source was not skipped:\n%s", h.Out)
	}
}

func TestSkillsHandlesSymlinkedSourceRelativeLinksAndDeduplication(t *testing.T) {
	realSource := writeSkills(t, "review")
	sourceLink := filepath.Join(t.TempDir(), "skills-link")
	symlink(t, realSource, sourceLink)

	h := hosttest.New(t, nil)
	claude := filepath.Join(h.Home, ".claude")
	mkdirs(t, filepath.Join(claude, "skills"))

	relTarget, err := filepath.Rel(filepath.Join(claude, "skills"), filepath.Join(realSource, "review"))

	if err != nil {
		t.Fatal(err)
	}

	symlink(t, relTarget, filepath.Join(claude, "skills", "review"))

	// Point T3_CURSOR_HOME to ~/.claude (non-adjacent to Cursor in the default list).
	h.Getenv = func(name string) string {
		return map[string]string{
			"SKILLS_DIR":     sourceLink,
			"T3_CURSOR_HOME": claude,
		}[name]
	}

	if err := Run(h.Host, []string{"--check"}); err == nil {
		t.Fatal("expected check to report missing ~/.agents/skills")
	}

	if !strings.Contains(h.Out.String(), "Claude Code ("+filepath.Join(claude, "skills")+"): 1 linked") {
		t.Fatalf("relative link into canonical source was not recognized:\n%s", h.Out)
	}

	if strings.Contains(h.Out.String(), "Cursor (") {
		t.Fatalf("non-adjacent duplicate target was not deduplicated:\n%s", h.Out)
	}
}

func TestSkillsFailsCleanlyOnBrokenTargetDirOrApplyError(t *testing.T) {
	source := writeSkills(t, "review")
	broken := filepath.Join(t.TempDir(), "broken-skills")
	symlink(t, filepath.Join(t.TempDir(), "missing"), broken)

	h := hosttest.New(t, map[string]string{"SKILLS_DIR": source, "SKILLS_TARGETS": broken})

	if err := Run(h.Host, nil); err == nil || !strings.Contains(err.Error(), "broken") {
		t.Fatalf("expected broken target dir error, got: %v", err)
	}

	if h.Out.Len() != 0 {
		t.Fatalf("failed host should not report success:\n%s", h.Out)
	}

	// Regular file as target dir fails cleanly without output (works as root too).
	fileTarget := filepath.Join(t.TempDir(), "file-not-dir")

	if err := os.WriteFile(fileTarget, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	hFile := hosttest.New(t, map[string]string{"SKILLS_DIR": source, "SKILLS_TARGETS": fileTarget})

	if err := Run(hFile.Host, nil); err == nil {
		t.Fatal("expected error for file target dir")
	}

	if hFile.Out.Len() != 0 {
		t.Fatalf("failed file target printed output:\n%s", hFile.Out)
	}

	if os.Geteuid() == 0 {
		return
	}

	// Unwritable target dir fails during apply without printing misleading "added" output.
	lockedParent := filepath.Join(t.TempDir(), "locked")
	mkdirs(t, lockedParent)

	if err := os.Chmod(lockedParent, 0o555); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = os.Chmod(lockedParent, 0o755) })

	blockedTarget := filepath.Join(lockedParent, "skills")
	h2 := hosttest.New(t, map[string]string{"SKILLS_DIR": source, "SKILLS_TARGETS": blockedTarget})

	if err := Run(h2.Host, nil); err == nil {
		t.Fatal("expected apply error on read-only parent")
	}

	if h2.Out.Len() != 0 {
		t.Fatalf("apply failure printed misleading report:\n%s", h2.Out)
	}
}

func TestSkillsRejectsUnusableSettings(t *testing.T) {
	source := writeSkills(t, "review")
	empty := t.TempDir()
	filePath := filepath.Join(t.TempDir(), "not-a-dir")

	if err := os.WriteFile(filePath, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	for name, env := range map[string]map[string]string{
		"no source":               {},
		"relative source":         {"SKILLS_DIR": "skills"},
		"file source":             {"SKILLS_DIR": filePath},
		"no skills":               {"SKILLS_DIR": empty},
		"relative target":         {"SKILLS_DIR": source, "SKILLS_TARGETS": "tool/skills"},
		"empty targets":           {"SKILLS_DIR": source, "SKILLS_TARGETS": "::"},
		"relative t3 claude":      {"SKILLS_DIR": source, "T3_CLAUDE_HOME": "claude"},
		"relative t3 cursor":      {"SKILLS_DIR": source, "T3_CURSOR_HOME": "cursor"},
		"relative t3 antigravity": {"SKILLS_DIR": source, "T3_ANTIGRAVITY_HOME": "antigravity"},
	} {
		t.Run(name, func(t *testing.T) {
			h := hosttest.New(t, env)

			if err := Run(h.Host, nil); err == nil {
				t.Fatal("skills accepted the settings")
			}
		})
	}

	for _, args := range [][]string{
		{"--force"},
		{"--from"},
		{"--from="},
		{"sync", "--check"},
		{"sync", "--from"},
		{"sync", "--from="},
		{"schedule", "--interval", "30"},
		{"schedule", "--interval=abc"},
		{"schedule", "--from"},
		{"schedule", "--unknown"},
		{"unschedule", "extra"},
	} {
		if err := Run(hosttest.New(t, map[string]string{"SKILLS_DIR": source}).Host, args); err == nil {
			t.Fatalf("skills accepted bad args %v", args)
		}
	}
}

func TestSkillsLinksAntigravityAndDefaultsToStateSkillsDir(t *testing.T) {
	h := hosttest.New(t, nil)
	defaultCheckout := filepath.Join(h.State, "skills")
	writeSkillsAt(t, filepath.Join(defaultCheckout, ".agents", "skills"), "review", "ship")

	resolvedSkills, err := filepath.EvalSymlinks(filepath.Join(defaultCheckout, ".agents", "skills"))

	if err != nil {
		t.Fatal(err)
	}

	t3Profile := filepath.Join(h.Home, ".t3", "userdata", "providers", "antigravity", "profile-1")
	geminiHome := filepath.Join(h.Home, ".gemini")
	mkdirs(t, filepath.Join(t3Profile, "antigravity-acp"), geminiHome)

	if err := Run(h.Host, nil); err != nil {
		t.Fatalf("default state dir link failed: %v", err)
	}

	for _, dir := range []string{
		filepath.Join(t3Profile, "config", "skills"),
		filepath.Join(geminiHome, "config", "skills"),
		filepath.Join(h.Home, ".agents", "skills"),
	} {
		assertLink(t, filepath.Join(dir, "review"), filepath.Join(resolvedSkills, "review"))
		assertLink(t, filepath.Join(dir, "ship"), filepath.Join(resolvedSkills, "ship"))
	}

	if err := Run(h.Host, []string{"--check"}); err != nil {
		t.Fatalf("check after linking Antigravity failed: %v\n%s", err, h.Out)
	}
}

func TestSkillsSyncPullsGitRepoAndLinks(t *testing.T) {
	checkout := t.TempDir()
	writeSkillsAt(t, filepath.Join(checkout, ".agents", "skills"), "plan")

	resolvedCheckout, err := filepath.EvalSymlinks(checkout)

	if err != nil {
		t.Fatal(err)
	}

	h := hosttest.New(t, map[string]string{"SKILLS_DIR": checkout}, "git")
	h.Fake.Respond = func(line string, cmd *exec.Cmd) error {
		if strings.Contains(line, "rev-parse --show-toplevel") {
			_, _ = cmd.Stdout.Write([]byte(resolvedCheckout + "\n"))
		}

		return nil
	}

	if err := Run(h.Host, []string{"sync"}); err != nil {
		t.Fatalf("skills sync failed: %v", err)
	}

	hosttest.AssertCalls(
		t,
		h.Fake.Calls,
		"git -C "+resolvedCheckout+" rev-parse --show-toplevel",
		"git -C "+resolvedCheckout+" pull --ff-only",
	)
	assertLink(
		t,
		filepath.Join(h.Home, ".agents", "skills", "plan"),
		filepath.Join(resolvedCheckout, ".agents", "skills", "plan"),
	)
}

func TestSkillsSyncSkipsPullForNonGitFolder(t *testing.T) {
	source := writeSkills(t, "review")
	h := hosttest.New(t, map[string]string{"SKILLS_DIR": source}, "git")
	h.Fake.Respond = hosttest.Failing("git -C " + source + " rev-parse --show-toplevel")

	if err := Run(h.Host, []string{"sync"}); err != nil {
		t.Fatalf("skills sync on plain dir failed: %v", err)
	}

	if !strings.Contains(h.Out.String(), "not a git repository, skipping pull") {
		t.Fatalf("expected non-git skip message:\n%s", h.Out)
	}

	assertLink(t, filepath.Join(h.Home, ".agents", "skills", "review"), filepath.Join(source, "review"))
}

func TestSkillsScheduleAndUnschedule(t *testing.T) {
	source := writeSkills(t, "review")
	h := hosttest.New(t, map[string]string{"SKILLS_DIR": source}, "launchctl")

	if err := Run(h.Host, []string{"schedule", "--interval", "1800", "--replace"}); err != nil {
		t.Fatalf("skills schedule failed: %v", err)
	}

	plist := launchAgentPlistPath(h.Home)
	data, err := os.ReadFile(plist)

	if err != nil {
		t.Fatalf("plist was not written: %v", err)
	}

	text := string(data)

	for _, want := range []string{
		"<string>" + launchAgentLabel + "</string>",
		"<string>" + filepath.Join(h.Root, "bin", "hara") + "</string>",
		"<string>sync</string>",
		"<string>--replace</string>",
		"<integer>1800</integer>",
		"<string>" + filepath.Join(h.State, "logs", "skills-sync.log") + "</string>",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("plist missing %q:\n%s", want, text)
		}
	}

	domain := fmt.Sprintf("gui/%d", os.Getuid())
	hosttest.AssertCalls(
		t,
		h.Fake.Calls,
		"launchctl bootout "+domain+" "+plist,
		"launchctl bootstrap "+domain+" "+plist,
	)

	h.Fake.Calls = nil

	if err := Run(h.Host, []string{"unschedule"}); err != nil {
		t.Fatalf("skills unschedule failed: %v", err)
	}

	hosttest.AssertCalls(t, h.Fake.Calls, "launchctl bootout "+domain+" "+plist)

	if host.Exists(plist) {
		t.Fatalf("plist still exists after unschedule: %s", plist)
	}
}
