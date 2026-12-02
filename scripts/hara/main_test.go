package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oullin/hara-sh/scripts/hara/internal/hosttest"
)

func TestDispatchRejectsUnknownCommands(t *testing.T) {
	h := hosttest.New(t, nil)

	for _, args := range [][]string{
		nil,
		{"nope"},
		{"down", "extra"},
		{"backup"},
		{"backup", "vim"},
		{"bench", "1", "a", "b", "c"},
		{"t3", "nope"},
		{"skills", "--force"},
	} {
		if err := dispatch(h.Host, args); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
}

func TestDispatchRoutesEachConcern(t *testing.T) {
	h := hosttest.New(t, nil)

	if err := dispatch(h.Host, []string{"down"}); err != nil {
		t.Fatalf("stack route failed: %v", err)
	}

	hosttest.AssertCalls(t, h.Fake.Calls, "compose --profile tailscale down")

	source := t.TempDir()

	if err := os.MkdirAll(filepath.Join(source, "review"), 0o755); err != nil {
		t.Fatal(err)
	}

	skill := []byte("---\nname: review\n---\n")

	if err := os.WriteFile(filepath.Join(source, "review", "SKILL.md"), skill, 0o644); err != nil {
		t.Fatal(err)
	}

	if err := dispatch(h.Host, []string{"skills", "--from", source}); err != nil {
		t.Fatalf("skills route failed: %v", err)
	}

	if !strings.Contains(h.Out.String(), "added review") {
		t.Fatalf("skills route produced unexpected output:\n%s", h.Out)
	}
}
