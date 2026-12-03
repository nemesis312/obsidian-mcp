package tools_test

import (
	"fmt"
	"strings"
	"testing"
)

// A note whose links change between two pages gets the "list changed" note on
// the second page, and the note does not promise a repeat that a keyset cursor
// cannot make.
func TestOutgoingToolSaysWhenTheListChanged(t *testing.T) {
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
	t.Run("the note lost links", func(t *testing.T) {
		e := setup(t)
		first := e.page("get_outgoing_links", map[string]any{"path": "A", "limit": 100})
		if first.hasNote("changed since the previous page") {
			t.Fatalf("the first page cannot say the list changed: %v", first.notes())
		}
		e.write("A.md", links(120))
		second := e.page("get_outgoing_links", map[string]any{"path": "A", "limit": 100, "cursor": first.str("next_cursor")})
		if !second.hasNote("changed since the previous page") || !second.hasNote("without cursor") {
			t.Errorf("notes = %v", second.notes())
		}
	})
	t.Run("an unrelated edit, offset cursor", func(t *testing.T) {
		e := setup(t)
		first := e.page("get_outgoing_links", map[string]any{"path": "A", "limit": 100})
		e.write("other.md", "x\n")
		second := e.page("get_outgoing_links", map[string]any{"path": "A", "limit": 100, "cursor": first.str("next_cursor")})
		if !second.hasNote("changed since the previous page") || !second.hasNote("may repeat or skip") {
			t.Errorf("an offset cursor may repeat or skip: %v", second.notes())
		}
	})
	t.Run("an unrelated edit, keyset cursor", func(t *testing.T) {
		e := newEnv(t)
		e.write("T.md", "target\n")
		for i := 0; i < 30; i++ {
			e.write(spoke(i), "see [[T]]\n")
		}
		first := e.page("get_backlinks", map[string]any{"path": "T", "limit": 10})
		e.write("other.md", "x\n")
		second := e.page("get_backlinks", map[string]any{"path": "T", "limit": 10, "cursor": first.str("next_cursor")})
		if !second.hasNote("changed since the previous page") {
			t.Fatalf("notes = %v", second.notes())
		}
		if second.hasNote("may repeat or skip") || !second.hasNote("missing or in a different place") {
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
