package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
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

	h := newTestHost(t, map[string]string{
		"SKILLS_DIR":        source,
		"CLAUDE_CONFIG_DIR": "/ignored/by/skills",
	})
	t3, claude := filepath.Join(h.home, ".claude-hara"), filepath.Join(h.home, ".claude")
	mkdirs(t, t3, filepath.Join(claude, "skills", "deploy"))
	symlink(t, filepath.Join(source, "retired"), filepath.Join(claude, "skills", "retired"))

	if err := h.dispatch([]string{"skills"}); err != nil {
		t.Fatal(err)
	}

	linked := []string{
		filepath.Join(t3, "skills"),
		filepath.Join(claude, "skills"),
		filepath.Join(h.home, ".agents", "skills"),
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

	if exists(filepath.Join(h.home, ".cursor")) {
		t.Fatal("a missing Cursor home was created")
	}

	for _, want := range []string{"Cursor: skipped", "removed retired", "kept deploy: real file or directory"} {
		if !strings.Contains(h.out.String(), want) {
			t.Fatalf("output lacks %q:\n%s", want, h.out)
		}
	}

	h.out.Reset()

	if err := h.dispatch([]string{"skills", "--check"}); err != nil {
		t.Fatalf("check after linking: %v\n%s", err, h.out)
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

	h := newTestHost(t, nil)
	t3Skills := filepath.Join(h.home, ".claude-hara", "skills")
	agentsSkills := filepath.Join(h.home, ".agents", "skills")
	mkdirs(t, t3Skills, agentsSkills, filepath.Join(t3Skills, "plan"))
	symlink(t, filepath.Join(oldClone, "arch"), filepath.Join(t3Skills, "arch"))
	symlink(t, filepath.Join(oldClone, "only-old"), filepath.Join(t3Skills, "only-old"))
	symlink(t, filepath.Join(oldClone, "dangling"), filepath.Join(agentsSkills, "arch"))

	// Dry run with --replace reports planned replacements without changing disk.
	err = h.dispatch([]string{"skills", "--from", checkout, "--check", "--replace"})

	if status, ok := errors.AsType[exitStatus](err); !ok || status != 1 {
		t.Fatalf("check --replace returned %v, want exit status 1", err)
	}

	assertLink(t, filepath.Join(t3Skills, "arch"), filepath.Join(oldClone, "arch"))

	for _, want := range []string{"stale arch", "-> " + filepath.Join(resolvedSkills, "arch"), "REPLACE=1"} {
		if !strings.Contains(h.out.String(), want) {
			t.Fatalf("dry-run output lacks %q:\n%s", want, h.out)
		}
	}

	// Apply with --replace repoints foreign and dangling links, keeps real dirs and unrelated links.
	h.out.Reset()

	if err := h.dispatch([]string{"skills", "--from=" + checkout, "--replace"}); err != nil {
		t.Fatal(err)
	}

	assertLink(t, filepath.Join(t3Skills, "arch"), filepath.Join(resolvedSkills, "arch"))
	assertLink(t, filepath.Join(t3Skills, "only-old"), filepath.Join(oldClone, "only-old"))
	assertLink(t, filepath.Join(agentsSkills, "arch"), filepath.Join(resolvedSkills, "arch"))
	assertLink(t, filepath.Join(agentsSkills, "plan"), filepath.Join(resolvedSkills, "plan"))

	if info, err := os.Lstat(filepath.Join(t3Skills, "plan")); err != nil || !info.IsDir() {
		t.Fatalf("real directory plan was overwritten: %v", err)
	}

	if err := h.dispatch([]string{"skills", "--from", checkout, "--check", "--replace"}); err != nil {
		t.Fatalf("check after replace: %v\n%s", err, h.out)
	}
}

func TestSkillsCheckReportsWithoutChanging(t *testing.T) {
	old, source := writeSkills(t, "review"), writeSkills(t, "review")
	h := newTestHost(t, map[string]string{"SKILLS_DIR": source})
	dir := filepath.Join(h.home, ".claude", "skills")
	mkdirs(t, dir)
	symlink(t, filepath.Join(old, "review"), filepath.Join(dir, "review"))

	err := h.dispatch([]string{"skills", "--check"})

	if status, ok := errors.AsType[exitStatus](err); !ok || status != 1 {
		t.Fatalf("check returned %v, want exit status 1", err)
	}

	if exists(filepath.Join(h.home, ".agents", "skills")) || !strings.Contains(h.out.String(), "missing review") {
		t.Fatalf("check changed files or missed the gap:\n%s", h.out)
	}

	if !strings.Contains(h.out.String(), "--replace") {
		t.Fatalf("expected --replace hint for kept foreign symlink:\n%s", h.out)
	}

	assertLink(t, filepath.Join(dir, "review"), filepath.Join(old, "review"))
}

func TestSkillsTargetsDeduplicateAndSkipSourceSelf(t *testing.T) {
	other, source := writeSkills(t, "review"), writeSkills(t, "review", "deploy")
	dir := filepath.Join(t.TempDir(), "tool", "skills")
	alias := filepath.Join(t.TempDir(), "alias-skills")
	symlink(t, dir, alias)

	targets := strings.Join([]string{dir, alias, source}, string(os.PathListSeparator))
	h := newTestHost(t, map[string]string{"SKILLS_DIR": source, "SKILLS_TARGETS": targets})
	mkdirs(t, dir)
	symlink(t, filepath.Join(other, "review"), filepath.Join(dir, "review"))
	symlink(t, filepath.Join(source, "deploy-v1"), filepath.Join(dir, "deploy"))

	if err := h.dispatch([]string{"skills"}); err != nil {
		t.Fatal(err)
	}

	assertLink(t, filepath.Join(dir, "review"), filepath.Join(other, "review"))
	assertLink(t, filepath.Join(dir, "deploy"), filepath.Join(source, "deploy"))

	if exists(filepath.Join(h.home, ".agents")) || !strings.Contains(h.out.String(), "relinked deploy") {
		t.Fatalf("SKILLS_TARGETS did not replace the defaults:\n%s", h.out)
	}

	if strings.Count(h.out.String(), "relinked deploy") != 1 {
		t.Fatalf("duplicate symlinked target was processed twice:\n%s", h.out)
	}

	if !strings.Contains(h.out.String(), "skipped, same as source") {
		t.Fatalf("target equal to source was not skipped:\n%s", h.out)
	}
}

func TestSkillsHandlesSymlinkedSourceRelativeLinksAndDeduplication(t *testing.T) {
	realSource := writeSkills(t, "review")
	sourceLink := filepath.Join(t.TempDir(), "skills-link")
	symlink(t, realSource, sourceLink)

	h := newTestHost(t, nil)
	claude := filepath.Join(h.home, ".claude")
	mkdirs(t, filepath.Join(claude, "skills"))

	relTarget, err := filepath.Rel(filepath.Join(claude, "skills"), filepath.Join(realSource, "review"))

	if err != nil {
		t.Fatal(err)
	}

	symlink(t, relTarget, filepath.Join(claude, "skills", "review"))

	// Point T3_CURSOR_HOME to ~/.claude (non-adjacent to Cursor in the default list).
	h.getenv = func(name string) string {
		return map[string]string{
			"SKILLS_DIR":     sourceLink,
			"T3_CURSOR_HOME": claude,
		}[name]
	}

	if err := h.dispatch([]string{"skills", "--check"}); err == nil {
		t.Fatal("expected check to report missing ~/.agents/skills")
	}

	if !strings.Contains(h.out.String(), "Claude Code ("+filepath.Join(claude, "skills")+"): 1 linked") {
		t.Fatalf("relative link into canonical source was not recognized:\n%s", h.out)
	}

	if strings.Contains(h.out.String(), "Cursor (") {
		t.Fatalf("non-adjacent duplicate target was not deduplicated:\n%s", h.out)
	}
}

func TestSkillsFailsCleanlyOnBrokenTargetDirOrApplyError(t *testing.T) {
	source := writeSkills(t, "review")
	broken := filepath.Join(t.TempDir(), "broken-skills")
	symlink(t, filepath.Join(t.TempDir(), "missing"), broken)

	h := newTestHost(t, map[string]string{"SKILLS_DIR": source, "SKILLS_TARGETS": broken})

	if err := h.dispatch([]string{"skills"}); err == nil || !strings.Contains(err.Error(), "broken") {
		t.Fatalf("expected broken target dir error, got: %v", err)
	}

	if h.out.Len() != 0 {
		t.Fatalf("failed host should not report success:\n%s", h.out)
	}

	// Regular file as target dir fails cleanly without output (works as root too).
	fileTarget := filepath.Join(t.TempDir(), "file-not-dir")

	if err := os.WriteFile(fileTarget, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	hFile := newTestHost(t, map[string]string{"SKILLS_DIR": source, "SKILLS_TARGETS": fileTarget})

	if err := hFile.dispatch([]string{"skills"}); err == nil {
		t.Fatal("expected error for file target dir")
	}

	if hFile.out.Len() != 0 {
		t.Fatalf("failed file target printed output:\n%s", hFile.out)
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
	h2 := newTestHost(t, map[string]string{"SKILLS_DIR": source, "SKILLS_TARGETS": blockedTarget})

	if err := h2.dispatch([]string{"skills"}); err == nil {
		t.Fatal("expected apply error on read-only parent")
	}

	if h2.out.Len() != 0 {
		t.Fatalf("apply failure printed misleading report:\n%s", h2.out)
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
		"no source":          {},
		"relative source":    {"SKILLS_DIR": "skills"},
		"file source":        {"SKILLS_DIR": filePath},
		"no skills":          {"SKILLS_DIR": empty},
		"relative target":    {"SKILLS_DIR": source, "SKILLS_TARGETS": "tool/skills"},
		"empty targets":      {"SKILLS_DIR": source, "SKILLS_TARGETS": "::"},
		"relative t3 claude": {"SKILLS_DIR": source, "T3_CLAUDE_HOME": "claude"},
		"relative t3 cursor": {"SKILLS_DIR": source, "T3_CURSOR_HOME": "cursor"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newTestHost(t, env)

			if err := h.dispatch([]string{"skills"}); err == nil {
				t.Fatal("skills accepted the settings")
			}
		})
	}

	for _, args := range [][]string{
		{"skills", "--force"},
		{"skills", "--from"},
		{"skills", "--from="},
	} {
		if err := newTestHost(t, map[string]string{"SKILLS_DIR": source}).dispatch(args); err == nil {
			t.Fatalf("skills accepted bad args %v", args)
		}
	}
}
