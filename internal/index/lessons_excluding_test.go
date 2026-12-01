package index_test

import (
	"fmt"
	"testing"

	"github.com/nemesis312/obsidian-mcp/internal/index"
)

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
