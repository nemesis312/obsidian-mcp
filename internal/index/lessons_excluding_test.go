package index_test

import (
	"fmt"
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
)

// LessonsIn counts only the notes under the folder, on whole segments.
func TestLessonsInFolder(t *testing.T) {
	files := map[string]string{
		"memory/a.md":     lessonNote("p", "decision", "active", "corrected", "in", "In", "2026-12-01"),
		"memory2/b.md":    lessonNote("p", "decision", "active", "corrected", "near", "Near", "2026-12-01"),
		"raw/c.md":        lessonNote("p", "decision", "active", "corrected", "raw", "Raw", "2026-12-01"),
		"Memory/sub/d.md": lessonNote("p", "decision", "active", "dead_end", "deep", "Deep", "2026-12-01"),
	}
	ix := build(t, newFake(files))
	items, total := ix.LessonsIn("p", index.MaxLessons, nil, "memory")
	if total != 2 || len(items) != 2 {
		t.Errorf("under memory: %d items, total %d, want 2", len(items), total)
	}
	if _, total := ix.LessonsIn("p", 10, nil, ""); total != 4 {
		t.Errorf("no folder: total %d, want 4", total)
	}
	if _, total := ix.LessonsIn("p", 10, nil, "../x"); total != 0 {
		t.Errorf("invalid folder selects nothing, total %d", total)
	}
}

// The excluded types are dropped before the count and before the cap.
func TestLessonsExcludingBeforeTheCap(t *testing.T) {
	files := map[string]string{}
	for i := 0; i < index.MaxLessons+10; i++ {
		files[fmt.Sprintf("w%02d.md", i)] = lessonNote("p", "Entity", "active", "corrected", "wiki", "Wiki", "2026-12-02")
	}
	for i := 0; i < 3; i++ {
		files[fmt.Sprintf("s%d.md", i)] = lessonNote("p", "session", "active", "corrected", "real", "Real", "2026-11-01")
	}
	ix := build(t, newFake(files))
	items, total := ix.LessonsExcluding("p", index.MaxLessons, []string{"entity", "source"})
	if total != 3 || len(items) != 3 {
		t.Errorf("excluding: %d items, total %d, want 3 and 3", len(items), total)
	}
	if items, total := ix.Lessons("p", index.MaxLessons); total != index.MaxLessons+13 || len(items) != index.MaxLessons {
		t.Errorf("Lessons is unchanged: %d items, total %d", len(items), total)
	}
	if got := index.CleanProject("a​ p​i  "); got != "a pi" {
		t.Errorf("index.CleanProject = %q", got)
	}
}
