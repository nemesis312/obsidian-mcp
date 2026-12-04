package tools_test

import (
	"fmt"
	"strings"
	"testing"
)

// A note whose links change between two pages gets the "list changed" note on
// the second page, and the note does not promise a repeat that a keyset cursor
// cannot make.
func TestNeighborsDepth1SaysWhenTheListChanged(t *testing.T) {
	links := func(n int) string {
		var sb strings.Builder
		for i := 0; i < n; i++ {
			fmt.Fprintf(&sb, "[[n%03d]] ", i)
		}
		return sb.String()
	}
	setup := func(t *testing.T) *env {
		e := newEnv(t)
		for i := 0; i < 150; i++ {
			e.write(fmt.Sprintf("n%03d.md", i), "x\n")
		}
		e.write("A.md", links(150))
		return e
	}
	args := func(cursor string) map[string]any {
		a := map[string]any{"path": "A", "direction": "out", "limit": 100}
		if cursor != "" {
			a["cursor"] = cursor
		}
		return a
	}
	t.Run("the note lost links", func(t *testing.T) {
		e := setup(t)
		first := e.page("get_neighbors", args(""))
		if first.hasNote("changed since the previous page") {
			t.Fatalf("the first page cannot say the list changed: %v", first.notes())
		}
		e.write("A.md", links(120))
		second := e.page("get_neighbors", args(first.str("next_cursor")))
		if !second.hasNote("changed since the previous page") || !second.hasNote("without cursor") {
			t.Errorf("notes = %v", second.notes())
		}
		// The page continues after the last neighbor served: n100 on.
		if got := collect(t, []gpage{second}, "neighbors", "path"); len(got) != 20 || got[0] != "n100.md" {
			t.Errorf("second page = %v", got)
		}
	})
	t.Run("an unrelated edit, keyset cursor", func(t *testing.T) {
		e := setup(t)
		first := e.page("get_neighbors", args(""))
		e.write("other.md", "x\n")
		second := e.page("get_neighbors", args(first.str("next_cursor")))
		if !second.hasNote("changed since the previous page") {
			t.Fatalf("notes = %v", second.notes())
		}
		if second.hasNote("may repeat or skip") || !second.hasNote("none repeats") {
			t.Errorf("a keyset cursor must not promise repeats or skips: %v", second.notes())
		}
	})
}

// folder matches whole path segments: "a" is the folder a, not a prefix of ab.
func TestFolderMatchesWholePathSegments(t *testing.T) {
	e := newEnv(t)
	e.write("a/x.md", "x\n")
	e.write("a/b/y.md", "x\n")
	e.write("ab/x.md", "x\n")
	e.write("abc.md", "x\n")
	for _, folder := range []string{"a", "a/"} {
		g := joinGraph(t, e.chain("get_link_graph", map[string]any{"folder": folder}, 5))
		sameList(t, "get_link_graph folder "+folder, g.notes, []string{"a/b/y.md", "a/x.md"})
		orphans := strList(t, e.chain("get_orphaned_notes", map[string]any{"folder": folder}, 5), "orphans")
		sameList(t, "get_orphaned_notes folder "+folder, orphans, []string{"a/b/y.md", "a/x.md"})
	}
}
