package index_test

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
)

// d1all pages NeighborsDepth1 to the end and returns every item.
func d1all(tb testing.TB, ix *index.Index, path string, o index.Depth1Options, limit int) []index.Neighbor {
	tb.Helper()
	var all []index.Neighbor
	o.Limit = limit
	for pages := 0; ; pages++ {
		if pages > 100_000 {
			tb.Fatal("the pages do not end")
		}
		r := ix.NeighborsDepth1(path, o)
		all = append(all, r.Items...)
		if len(r.Items) == 0 || r.Start+len(r.Items) >= r.Total {
			return all
		}
		last := r.Items[len(r.Items)-1]
		o.After, o.HasAfter = index.NeighborKey{Path: last.Path, Kind: last.Kind}, true
	}
}

// The keyset path lists exactly what the breadth-first walk lists at depth 1,
// with the same relations, directions, link kinds and ambiguity flags.
func TestNeighborsDepth1EqualsBreadthFirst(t *testing.T) {
	graphs := map[string]*index.Index{
		"small": smallGraph(t),
		"rel":   graphOf(t, relNotes()),
		"leaves": graphOf(t, map[string]string{
			"a.md": wl("b", "Ghost") + "![[img.png]] [x](b.md) [[b]]", "b.md": wl("a", "a") + "![[a]]",
			"c.md": wl("a"), "d.md": "[[a]] [[a]]",
		}, "img.png"),
		"dups": graphOf(t, map[string]string{
			"a/Dup.md": "", "b/Dup.md": "", "x.md": wl("Dup") + " [[a/Dup]]", "y.md": wl("x"),
		}),
	}
	rels := []string{"", "supersedes", "links_to"}
	for name, ix := range graphs {
		for _, start := range []string{"a.md", "b.md", "x.md", "d.md"} {
			for _, dir := range []index.Direction{index.DirBoth, index.DirOut, index.DirIn} {
				for _, rn := range rels {
					rf, err := index.ParseRelation(rn)
					if err != nil {
						t.Fatal(err)
					}
					want := ix.Neighbors(start, index.NeighborOptions{Direction: dir, Depth: 1, Relation: rf}).Items
					for _, limit := range []int{1, 2, 100} {
						got := d1all(t, ix, start, index.Depth1Options{Direction: dir, Relation: rf}, limit)
						if len(got) == 0 && len(want) == 0 {
							continue
						}
						if !reflect.DeepEqual(got, want) {
							t.Errorf("%s %s dir %d rel %q limit %d:\n got %+v\nwant %+v", name, start, dir, rn, limit, got, want)
						}
					}
				}
			}
		}
	}
}

func TestNeighborsDepth1LinkKindsAndAmbiguity(t *testing.T) {
	ix := graphOf(t, map[string]string{
		"a/Dup.md": "", "b/Dup.md": "", "t.md": "",
		// Every syntax that links s to t counts, whether or not a relation
		// declares it: a typed wikilink, a plain embed and a markdown link.
		"s.md": "---\nrelations:\n  supersedes: \"[[t]]\"\n---\n![[t]] then [[t]] and [md](t.md) [[Dup]]",
	})
	r := ix.NeighborsDepth1("s.md", index.Depth1Options{Direction: index.DirOut, Limit: 10})
	if r.Total != 2 || len(r.Items) != 2 {
		t.Fatalf("%+v", r)
	}
	var dup, tt index.Neighbor
	for _, n := range r.Items {
		if n.Path == "t.md" {
			tt = n
		} else {
			dup = n
		}
	}
	if tt.LinkKinds.Len() != 3 || tt.Ambiguous || len(tt.Relations) != 2 {
		t.Errorf("t.md: %+v, want three kinds, two relations, not ambiguous", tt)
	}
	if !dup.Ambiguous || dup.LinkKinds.Len() != 1 {
		t.Errorf("Dup: %+v, want ambiguous with one kind", dup)
	}
}

// Links of one note to one target in different syntaxes merge into one edge
// that reports every syntax, and is ambiguous when any of them was resolved by
// tie-break, whatever their order.
func TestNeighborsDepth1MergesLinksOfOnePair(t *testing.T) {
	for name, body := range map[string]string{
		"embed first":     "![[b]] then [[b]] and [m](b.md)",
		"markdown first":  "[m](b.md) ![[b]] [[b]]",
		"ambiguous first": "[[Dup]] [[a/Dup]]",
		"exact first":     "[[a/Dup]] [[Dup]]",
	} {
		ix := graphOf(t, map[string]string{"a/Dup.md": "", "b/Dup.md": "", "b.md": "", "x.md": body})
		for _, dir := range []index.Direction{index.DirOut, index.DirIn} {
			start := "x.md"
			if dir == index.DirIn {
				start = "b.md"
				if name[0] == 'a' || name[0] == 'e' && name != "embed first" {
					start = "a/Dup.md"
				}
			}
			r := ix.NeighborsDepth1(start, index.Depth1Options{Direction: dir, Limit: 10})
			var n index.Neighbor
			for _, it := range r.Items {
				if it.Path == "x.md" || it.Path == "b.md" || it.Path == "a/Dup.md" {
					n = it
				}
			}
			switch name {
			case "embed first", "markdown first":
				if n.LinkKinds.Len() != 3 {
					t.Errorf("%s dir %d: %d link kinds, want 3 (%+v)", name, dir, n.LinkKinds.Len(), n)
				}
			default:
				if !n.Ambiguous {
					t.Errorf("%s dir %d: not ambiguous (%+v)", name, dir, n)
				}
			}
		}
	}
}

// A hub with 20,000 backlinks pages to the end: every linker once, in order,
// with an exact total on every page, and no page costs more than a page.
func TestNeighborsDepth1HubPagesCompletely(t *testing.T) {
	const n = 20_000
	ix := graphOf(t, hubNotes(n))
	o := index.Depth1Options{Direction: index.DirIn, Limit: 200}
	seen := 0
	var slowest time.Duration
	for pages := 0; ; pages++ {
		start := time.Now()
		r := ix.NeighborsDepth1("hub.md", o)
		if took := time.Since(start); took > slowest {
			slowest = took
		}
		if r.Total != n {
			t.Fatalf("page %d: total %d, want %d", pages, r.Total, n)
		}
		if r.Start != seen {
			t.Fatalf("page %d starts at %d, want %d", pages, r.Start, seen)
		}
		for i, it := range r.Items {
			if want := fmt.Sprintf("s%06d.md", seen+i); it.Path != want {
				t.Fatalf("page %d item %d = %s, want %s", pages, i, it.Path, want)
			}
		}
		seen += len(r.Items)
		if seen >= n {
			break
		}
		last := r.Items[len(r.Items)-1]
		o.After, o.HasAfter = index.NeighborKey{Path: last.Path, Kind: last.Kind}, true
	}
	if seen != n {
		t.Fatalf("paged %d, want %d", seen, n)
	}
	// One page of a 20,000-link hub is a pass over its links.
	if slowest > scale(25*time.Millisecond) {
		t.Errorf("the slowest page took %v", slowest)
	}
}

// The page is the same whether it starts from a key or from a position.
func TestNeighborsDepth1SkipEqualsAfter(t *testing.T) {
	ix := graphOf(t, hubNotes(500))
	byKey := ix.NeighborsDepth1("hub.md", index.Depth1Options{Direction: index.DirIn, Limit: 7,
		After: index.NeighborKey{Path: "s000099.md"}, HasAfter: true})
	bySkip := ix.NeighborsDepth1("hub.md", index.Depth1Options{Direction: index.DirIn, Limit: 7, Skip: 100})
	if !reflect.DeepEqual(byKey, bySkip) || byKey.Start != 100 || byKey.Items[0].Path != "s000100.md" {
		t.Errorf("by key %+v\nby skip %+v", byKey, bySkip)
	}
	// Past the end: no items, Start is the total.
	past := ix.NeighborsDepth1("hub.md", index.Depth1Options{Direction: index.DirIn, Limit: 7, Skip: 9999})
	if len(past.Items) != 0 || past.Start != 500 || past.Total != 500 {
		t.Errorf("past the end: %+v", past)
	}
	if r := ix.NeighborsDepth1("nope.md", index.Depth1Options{Limit: 3}); len(r.Items) != 0 || r.Total != 0 {
		t.Errorf("unknown note: %+v", r)
	}
}
