package index_test

import (
	"reflect"
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
)

// The ordinal start (GraphPageFrom with skip) gives the same pages as the key
// start, and Start is the number of in-scope notes before a page, for the whole
// vault and for a folder.
func TestGraphPageFromOrdinal(t *testing.T) {
	ix := buildFixture(t)
	scopes := map[string]index.Scope{"all": {}}
	for _, folder := range []string{"docs", "deep", "b"} {
		s, err := (index.Filter{Folder: folder}).Normalize()
		if err != nil {
			t.Fatal(err)
		}
		scopes[folder] = s
	}
	for name, sc := range scopes {
		for _, limit := range []int{1, 3} {
			byKey := allPages(t, ix, sc, limit, 0, 0)
			var byOrd []index.GraphPage
			skip, seen := 0, 0
			for i := 0; i < 1000; i++ {
				p := ix.GraphPageFrom(sc, "", skip, limit, 0, 0)
				if p.Start != seen {
					t.Fatalf("%s limit %d page %d: Start = %d, want %d", name, limit, i, p.Start, seen)
				}
				byOrd = append(byOrd, p)
				seen += len(p.Notes)
				if p.Next == "" {
					break
				}
				skip = seen
			}
			if len(byKey) != len(byOrd) {
				t.Fatalf("%s limit %d: %d pages by key, %d by ordinal", name, limit, len(byKey), len(byOrd))
			}
			for i := range byKey {
				if !reflect.DeepEqual(byKey[i].Notes, byOrd[i].Notes) || !reflect.DeepEqual(byKey[i].Edges, byOrd[i].Edges) {
					t.Errorf("%s limit %d page %d differs between key and ordinal", name, limit, i)
				}
				if i > 0 && byKey[i].Start != byOrd[i].Start {
					t.Errorf("%s limit %d page %d: Start %d by key, %d by ordinal", name, limit, i, byKey[i].Start, byOrd[i].Start)
				}
			}
		}
		// Past the end: no notes, no next.
		p := ix.GraphPageFrom(sc, "", 100000, 5, 0, 0)
		if len(p.Notes) != 0 || p.Next != "" {
			t.Errorf("%s: a skip past the end returned %d notes", name, len(p.Notes))
		}
	}
}
