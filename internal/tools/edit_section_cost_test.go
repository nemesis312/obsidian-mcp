package tools_test

import (
	"strings"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/internal/testvault"
)

// A note of 100,000 short lines with no blank line used to stall every
// edit_section call for over a minute while the heading scan ran.
func TestEditSectionLargeParagraphNoteIsPrompt(t *testing.T) {
	limit := 5 * time.Second
	if testvault.RaceEnabled {
		limit *= 15
	}
	e := newEnv(t)
	body := strings.Repeat("some words\n", 100_000)
	e.write("big.md", "# Top\n"+body+"## Tail\nend\n")

	start := time.Now()
	out, isErr := e.call("edit_section", map[string]any{
		"path": "big.md", "heading": "Tail", "mode": "append", "content": "added",
	})
	if isErr {
		t.Fatalf("append to Tail: %s", out)
	}
	out, isErr = e.call("edit_section", map[string]any{
		"path": "big.md", "heading": "Missing", "mode": "append", "content": "x",
	})
	if !isErr || !strings.Contains(out, "not found") {
		t.Fatalf("missing heading: isErr=%v out=%s", isErr, out)
	}
	if el := time.Since(start); el > limit {
		t.Fatalf("two edit_section calls on a 100,000-line note took %v, want under %v", el, limit)
	}
	if got := e.read("big.md"); !strings.HasSuffix(got, "## Tail\nend\nadded\n") {
		t.Fatalf("unexpected tail: %q", got[len(got)-40:])
	}
}
