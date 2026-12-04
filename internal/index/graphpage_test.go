package index_test

import (
	"fmt"
	"reflect"
	"sort"
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
)

// allPages follows Next until it is empty and fails if that takes too long.
func allPages(t *testing.T, ix *index.Index, f index.Scope, limit, perNote, budget int) []index.GraphPage {
	t.Helper()
	var pages []index.GraphPage
	after := ""
	for i := 0; i < 1000; i++ {
		p := ix.GraphPage(f, after, limit, perNote, budget)
		pages = append(pages, p)
		if p.Next == "" {
			return pages
		}
		after = p.Next
	}
	t.Fatal("pages do not end")
	return nil
}

func TestGraphPageConcatenationEqualsGraph(t *testing.T) {
	for name, ix := range map[string]*index.Index{"linkvault": buildFixture(t)} {
		nodes, edges := ix.Graph()
		for _, limit := range []int{1, 4, 100} {
			var gotNotes []string
			var gotEdges []index.Edge
			gotNodes := map[index.GraphNode]bool{}
			for _, p := range allPages(t, ix, index.Scope{}, limit, 0, 0) {
				if p.TotalNotes != len(ix.NotePaths()) {
					t.Errorf("%s: TotalNotes = %d", name, p.TotalNotes)
				}
				if len(p.Notes) > limit {
					t.Errorf("%s: %d notes on a page of %d", name, len(p.Notes), limit)
				}
				for _, n := range p.Notes {
					gotNotes = append(gotNotes, n.Path)
					if n.EdgesTruncated {
						t.Errorf("%s: %s truncated", name, n.Path)
					}
				}
				gotEdges = append(gotEdges, p.Edges...)
				for _, n := range p.Nodes {
					gotNodes[n] = true
				}
			}
			if !sort.StringsAreSorted(gotNotes) || len(gotNotes) != len(ix.NotePaths()) {
				t.Errorf("%s limit %d: notes %d, sorted %v", name, limit, len(gotNotes), sort.StringsAreSorted(gotNotes))
			}
			if !reflect.DeepEqual(gotEdges, edges) {
				t.Errorf("%s limit %d: %d edges, Graph has %d", name, limit, len(gotEdges), len(edges))
			}
			for _, n := range nodes {
				if !gotNodes[n] {
					t.Errorf("%s limit %d: node %+v is on no page", name, limit, n)
				}
			}
			if len(gotNodes) != len(nodes) {
				t.Errorf("%s limit %d: %d distinct nodes, Graph has %d", name, limit, len(gotNodes), len(nodes))
			}
		}
	}
}

func TestGraphPageEdgeCap(t *testing.T) {
	notes := map[string]string{"big.md": "", "small.md": wl("big")}
	var names []string
	for i := 0; i < 30; i++ {
		n := fmt.Sprintf("t%02d", i)
		names = append(names, n)
		notes[n+".md"] = ""
	}
	notes["big.md"] = wl(names...) + wl("g1", "g2")
	ix := graphOf(t, notes)
	p := ix.GraphPage(index.Scope{}, "", 500, 10, 0)
	var big index.PageNote
	for _, n := range p.Notes {
		if n.Path == "big.md" {
			big = n
		}
	}
	if !big.EdgesTruncated || big.OutTotal != 32 {
		t.Errorf("big = %+v", big)
	}
	n := 0
	for _, e := range p.Edges {
		if e.From == "big.md" {
			n++
		}
	}
	if n != 10 {
		t.Errorf("big has %d edges on the page, want 10", n)
	}
	// The first ten in (ToKind, To) order are notes: no ghost node is listed.
	for _, nd := range p.Nodes {
		if nd.Kind == index.NodeGhost {
			t.Errorf("ghost %s listed though its edge was cut", nd.ID)
		}
	}
	// Defaults and ceilings.
	if p := ix.GraphPage(index.Scope{}, "", 0, 0, 0); len(p.Notes) != 32 {
		t.Errorf("default limit: %d notes", len(p.Notes))
	}
	if p := ix.GraphPage(index.Scope{}, "", 10_000, 10_000, 100_000); p.Next != "" {
		t.Errorf("Next = %q", p.Next)
	}
	big500 := map[string]string{}
	for i := 0; i < 600; i++ {
		big500[fmt.Sprintf("n%03d.md", i)] = ""
	}
	if p := graphOf(t, big500).GraphPage(index.Scope{}, "", 10_000, 0, 0); len(p.Notes) != 500 || p.Next != "n499.md" || p.TotalNotes != 600 {
		t.Errorf("ceiling: %d notes, next %q, total %d", len(p.Notes), p.Next, p.TotalNotes)
	}
}

func TestGraphPageStableUnderInsertion(t *testing.T) {
	src := newFake(map[string]string{
		"a.md": wl("b"), "c.md": wl("d"), "e.md": "", "g.md": "", "i.md": "", "k.md": "",
	})
	ix, err := index.Build(src)
	if err != nil {
		t.Fatal(err)
	}
	p1 := ix.GraphPage(index.Scope{}, "", 2, 0, 0)
	if got := pageNotes(p1); !reflect.DeepEqual(got, []string{"a.md", "c.md"}) || p1.Next != "c.md" {
		t.Fatalf("page 1 = %v next %q", got, p1.Next)
	}
	// Notes appear before and after the cursor, and one before it disappears.
	src.set("b.md", "")
	src.set("d.md", "")
	src.set("f.md", "")
	src.del("a.md")
	if err := ix.Refresh(); err != nil {
		t.Fatal(err)
	}
	var rest []string
	after := p1.Next
	for {
		p := ix.GraphPage(index.Scope{}, after, 2, 0, 0)
		rest = append(rest, pageNotes(p)...)
		if p.Next == "" {
			break
		}
		after = p.Next
	}
	if want := []string{"d.md", "e.md", "f.md", "g.md", "i.md", "k.md"}; !reflect.DeepEqual(rest, want) {
		t.Errorf("rest = %v, want %v: nothing repeated or skipped after the cursor", rest, want)
	}
}

func pageNotes(p index.GraphPage) []string {
	var out []string
	for _, n := range p.Notes {
		out = append(out, n.Path)
	}
	return out
}

func TestGraphPageNodesHaveProjectAndType(t *testing.T) {
	ix := graphOf(t, map[string]string{
		"p/a.md": "---\nproject: alpha\ntype: decision\ntitle: The A\n---\n" + wl("b", "Ghost") + "![[i.png]]",
		"p/b.md": "plain",
		"q/c.md": "---\nproject: beta\n---\n" + wl("p/a"),
	}, "i.png")
	p := ix.GraphPage(sc(t, index.Filter{Folder: "p"}), "", 10, 0, 0)
	if p.TotalNotes != 2 || len(p.Notes) != 2 {
		t.Fatalf("page = %+v", p)
	}
	byID := map[string]index.GraphNode{}
	for _, n := range p.Nodes {
		byID[n.ID] = n
	}
	if n := byID["p/a.md"]; n.Kind != index.NodeNote || n.Project != "alpha" || n.Type != "decision" {
		t.Errorf("a = %+v", n)
	}
	if n := byID["p/b.md"]; n.Project != "" || n.Type != "" || n.Kind != index.NodeNote {
		t.Errorf("b = %+v", n)
	}
	if n := byID["ghost"]; n.Kind != index.NodeGhost || n.Project != "" {
		t.Errorf("ghost = %+v", n)
	}
	if n := byID["i.png"]; n.Kind != index.NodeAttachment {
		t.Errorf("attachment = %+v", n)
	}
	if _, ok := byID["q/c.md"]; ok {
		t.Error("a note outside the filter is a node of the page")
	}
	if a := p.Notes[0]; a.Title != "The A" || a.Project != "alpha" || a.Type != "decision" || a.OutTotal != 3 {
		t.Errorf("note = %+v", a)
	}
	// Nodes are sorted by (Kind, ID).
	if !sort.SliceIsSorted(p.Nodes, func(i, j int) bool {
		if p.Nodes[i].Kind != p.Nodes[j].Kind {
			return p.Nodes[i].Kind < p.Nodes[j].Kind
		}
		return p.Nodes[i].ID < p.Nodes[j].ID
	}) {
		t.Errorf("nodes are not sorted: %+v", p.Nodes)
	}
	// Graph() keeps its nodes free of metadata.
	nodes, _ := ix.Graph()
	for _, n := range nodes {
		if n.Project != "" || n.Type != "" {
			t.Errorf("Graph node %+v carries metadata", n)
		}
	}
}
