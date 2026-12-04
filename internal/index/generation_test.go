package index_test

import (
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
)

// Generation is the same while nothing changes and different after any change
// a query could show, however the change got into the index.
func TestGenerationTracksChanges(t *testing.T) {
	src := newFake(map[string]string{"a.md": "alpha", "b.md": "beta"})
	ix, err := index.Build(src)
	if err != nil {
		t.Fatal(err)
	}
	g0 := ix.Generation()
	for i := 0; i < 3; i++ {
		if err := ix.Refresh(); err != nil {
			t.Fatal(err)
		}
	}
	if ix.Generation() != g0 {
		t.Fatal("a refresh that finds nothing must leave the generation alone")
	}
	step := func(name string, change func(), want bool) {
		t.Helper()
		before := ix.Generation()
		change()
		if err := ix.Refresh(); err != nil {
			t.Fatal(err)
		}
		if got := ix.Generation() != before; got != want {
			t.Errorf("%s: generation changed = %v, want %v", name, got, want)
		}
	}
	step("edit", func() { src.set("a.md", "alpha edited") }, true)
	step("add", func() { src.set("c.md", "gamma") }, true)
	step("nothing", func() {}, false)
	step("update by the server", func() { src.set("b.md", "beta2"); _ = ix.Update("b.md") }, true)
	step("remove", func() { ix.Remove("c.md") }, true)
	// Another index never shares a generation by accident (a restart).
	other, _ := index.Build(newFake(map[string]string{"a.md": "alpha"}))
	if other.Generation() == ix.Generation() {
		t.Error("two indexes share a generation")
	}
}
