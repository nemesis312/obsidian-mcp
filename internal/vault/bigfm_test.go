package vault

import (
	"context"
	"strings"
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
)

// bigFM is a note whose frontmatter is over the parse limit: the tools that
// parse frontmatter refuse it, and the others touch only what they should.
func bigFM(link string) (frontmatter, note string) {
	frontmatter = "---\npad: " + strings.Repeat("a", markdown.MaxFrontmatterBytes) + "\nrelated: \"" + link + "\"\n---\n"
	return frontmatter, frontmatter + "# Head\n\nBody " + link + "\n"
}

func TestOversizedFrontmatterWritePaths(t *testing.T) {
	v := newTestVault(t)
	writeRaw(t, v, "Target.md", "t\n")
	fmText, note := bigFM("[[Target]]")
	writeRaw(t, v, "Big.md", note)

	// Tools that parse the frontmatter refuse, and write nothing.
	if _, err := v.GetFrontmatter("Big.md"); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("GetFrontmatter err = %v, want a too large refusal", err)
	}
	if _, err := v.UpdateFrontmatter("Big.md", map[string]any{"a": 1}, ""); err == nil {
		t.Errorf("UpdateFrontmatter must refuse, not strip the frontmatter")
	}
	if got, _ := v.ReadNote("Big.md"); got != note {
		t.Errorf("a refused update changed the note")
	}
	if _, err := v.CreateNote("New.md", note, map[string]any{"a": 1}); err == nil {
		t.Errorf("CreateNote with oversized frontmatter content and a frontmatter argument must refuse")
	}

	// Tools that do not parse it only touch their part.
	if _, err := v.AppendToNote("Big.md", "tail", ""); err != nil {
		t.Fatalf("AppendToNote: %v", err)
	}
	got, _ := v.ReadNote("Big.md")
	if !strings.HasPrefix(got, fmText) || !strings.Contains(got, "tail") {
		t.Errorf("AppendToNote changed the frontmatter or lost the text")
	}
	if _, err := v.EditSection("Big.md", "Head", SectionAppend, "more", ""); err != nil {
		t.Fatalf("EditSection: %v", err)
	}
	got, _ = v.ReadNote("Big.md")
	if !strings.HasPrefix(got, fmText) || !strings.Contains(got, "more") {
		t.Errorf("EditSection changed the frontmatter or lost the text")
	}
}

func TestOversizedFrontmatterMove(t *testing.T) {
	v := newTestVault(t)
	writeRaw(t, v, "Target.md", "t\n")
	fmText, note := bigFM("[[Target]]")
	writeRaw(t, v, "Big.md", note)

	if _, err := v.MoveNote(context.Background(), "Target", "sub/Moved", "", false); err != nil {
		t.Fatalf("MoveNote: %v", err)
	}
	got, _ := v.ReadNote("Big.md")
	want := strings.ReplaceAll(note, "[[Target]]", "[[Moved]]")
	if got != want {
		t.Errorf("only the two links may change.\n got %q...\nwant %q...", got[len(fmText)-40:], want[len(fmText)-40:])
	}
	// Moving the note itself works too.
	if _, err := v.MoveNote(context.Background(), "Big", "sub/Big2", "", false); err != nil {
		t.Fatalf("MoveNote(Big): %v", err)
	}
}
