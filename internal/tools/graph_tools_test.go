package tools_test

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"
)

func init() {
	// The chains run on seedHostileVault: hub.md has a backlink from every
	// note (get_neighbors declares its own chain), fan.md many links, widget.md is said in running text by every
	// note, and orphan notes and missing targets are added by seedGraphHostile.
	declareSweep("get_orphaned_notes", sweepConfig{
		Echoed: []string{"folder"}, ChainArgs: map[string]any{"limit": 10}, ItemsKey: "orphans",
		Seed: seedGraphHostile,
	})
	declareSweep("get_link_graph", sweepConfig{
		ChainArgs: map[string]any{"limit": 10}, ItemsKey: "nodes",
		Seed: seedGraphHostile,
	})
	declareSweep("get_linked_mentions", sweepConfig{
		Defaults:  map[string]any{"path": "A"},
		ChainArgs: map[string]any{"path": "widget.md", "limit": 10}, ItemsKey: "mentions",
		Seed: seedGraphHostile,
	})
	declareSweep("list_unresolved_links", sweepConfig{
		Echoed: []string{"folder"}, ChainArgs: map[string]any{"limit": 10}, ItemsKey: "unresolved",
		Seed: seedGraphHostile,
	})
}

// seedGraphHostile adds what the graph tools need to return several pages on
// the hostile vault: 60 notes nothing links (orphans), a note with 130 links,
// and a note named widget that every other note says in running text.
func seedGraphHostile(t *testing.T, e *env) {
	t.Helper()
	for i := 0; i < 60; i++ {
		e.write(fmt.Sprintf("lonely/orphan%03d.md", i), fmt.Sprintf("alone %d\n", i))
	}
	var sb strings.Builder
	for i := 0; i < 130; i++ {
		fmt.Fprintf(&sb, "[[fan target %d]] ", i)
	}
	e.write("fan.md", sb.String()+"\n")
	e.write("widget.md", "the widget note\n")
}

func TestGraphToolsJSON(t *testing.T) {
	e := newEnv(t)
	e.write("A.md", "[[B]] ![[img.png]] [[Missing]]")
	e.write("sub/B.md", "[x](../A.md)")
	e.write("img.png", "p")
	e.write("Lonely.md", "")
	e.write("x/Dup.md", "")
	e.write("y/Dup.md", "[[A]]")
	e.write("Amb.md", "[[Dup]]")

	noBackslash := func(tool, text string) {
		t.Helper()
		if strings.Contains(text, `\\`) {
			t.Errorf("%s output contains a backslash: %s", tool, text)
		}
		if strings.Contains(text, e.root) {
			t.Errorf("%s output contains the vault root: %s", tool, text)
		}
		if strings.Contains(text, "\n  ") {
			t.Errorf("%s output is indented, want compact: %s", tool, text)
		}
	}

	// get_neighbors, direction in: the backlinks.
	bl := e.nb(map[string]any{"path": "SUB/b", "direction": "in"})
	if bl.Path != "sub/B.md" || bl.Returned != 1 || len(bl.Neighbors) != 1 || bl.Neighbors[0].Path != "A.md" ||
		bl.Neighbors[0].Kind != "note" || strings.Join(bl.Neighbors[0].LinkKinds, ",") != "wikilink" || bl.Neighbors[0].Ambiguous ||
		bl.Neighbors[0].Forward || bl.Neighbors[0].Via != "sub/B.md" || bl.Neighbors[0].Depth != 1 {
		t.Errorf("backlinks of sub/B.md = %+v", bl)
	}
	text, _ := e.call("get_neighbors", map[string]any{"path": "x/Dup.md", "direction": "in"})
	noBackslash("get_neighbors", text)
	if dup := e.nb(map[string]any{"path": "x/Dup.md", "direction": "in"}); len(dup.Neighbors) != 1 || dup.Neighbors[0].Path != "Amb.md" || !dup.Neighbors[0].Ambiguous {
		t.Errorf("backlinks of x/Dup.md = %+v, want an ambiguous one from Amb.md", dup.Neighbors)
	}

	// get_neighbors, direction out: the links of a note, resolved.
	out := e.nb(map[string]any{"path": "a", "direction": "out"})
	if out.Path != "A.md" || out.Returned != 3 || len(out.Neighbors) != 3 {
		t.Fatalf("outgoing of A.md = %+v", out)
	}
	got := map[string]string{}
	for _, l := range out.Neighbors {
		if !l.Forward || l.Via != "A.md" {
			t.Errorf("neighbor %+v: want forward from A.md", l)
		}
		got[l.Path] = l.Kind + "/" + strings.Join(l.LinkKinds, ",")
	}
	if got["sub/B.md"] != "note/wikilink" || got["img.png"] != "attachment/embed" || got["missing"] != "unresolved/wikilink" {
		t.Errorf("outgoing kinds = %v", got)
	}
	// Sorted by path, and a note is never its own neighbor.
	if p := out.paths(); !sort.StringsAreSorted(p) {
		t.Errorf("outgoing paths %v are not sorted", p)
	}

	// markdown kind
	md := e.nb(map[string]any{"path": "sub/B.md", "direction": "out"})
	if len(md.Neighbors) != 1 || md.Neighbors[0].Path != "A.md" || strings.Join(md.Neighbors[0].LinkKinds, ",") != "markdown" {
		t.Errorf("markdown link: %+v", md.Neighbors)
	}

	// get_orphaned_notes
	text, isErr := e.call("get_orphaned_notes", map[string]any{})
	if isErr {
		t.Fatalf("get_orphaned_notes: %s", text)
	}
	noBackslash("get_orphaned_notes", text)
	var orph struct {
		Orphans []string `json:"orphans"`
		Count   int      `json:"count"`
	}
	if err := json.Unmarshal([]byte(text), &orph); err != nil {
		t.Fatalf("unmarshal %s: %v", text, err)
	}
	if orph.Count != 1 || len(orph.Orphans) != 1 || orph.Orphans[0] != "Lonely.md" {
		t.Errorf("get_orphaned_notes = %s", text)
	}

	// get_link_graph
	text, isErr = e.call("get_link_graph", map[string]any{})
	if isErr {
		t.Fatalf("get_link_graph: %s", text)
	}
	noBackslash("get_link_graph", text)
	var g struct {
		Nodes []struct {
			ID   string `json:"id"`
			Kind string `json:"kind"`
		} `json:"nodes"`
		Edges []struct {
			From      string `json:"from"`
			To        string `json:"to"`
			ToKind    string `json:"to_kind"`
			Kind      string `json:"kind"`
			Ambiguous *bool  `json:"ambiguous"`
		} `json:"edges"`
		NodeCount int `json:"node_count"`
		EdgeCount int `json:"edge_count"`
	}
	if err := json.Unmarshal([]byte(text), &g); err != nil {
		t.Fatalf("unmarshal %s: %v", text, err)
	}
	if g.NodeCount != len(g.Nodes) || g.EdgeCount != len(g.Edges) || g.NodeCount != 8 || g.EdgeCount != 6 {
		t.Errorf("get_link_graph counts = %s", text)
	}
	ghost, amb := false, false
	for _, ed := range g.Edges {
		if ed.Ambiguous == nil {
			t.Errorf("edge %s -> %s has no ambiguous field", ed.From, ed.To)
		} else if *ed.Ambiguous {
			amb = ed.From == "Amb.md" && ed.To == "x/Dup.md"
		}
		if ed.ToKind == "ghost" && ed.To == "missing" && ed.From == "A.md" && ed.Kind == "wikilink" {
			ghost = true
		}
	}
	if !ghost {
		t.Errorf("get_link_graph has no ghost edge: %s", text)
	}
	if !amb {
		t.Errorf("get_link_graph has no ambiguous edge Amb.md -> x/Dup.md: %s", text)
	}
	if desc := e.s.GetTool("get_link_graph").Tool.Description; strings.Contains(desc, "Full graph") || !strings.Contains(desc, "obsidian-mcp-graph/1") {
		t.Errorf("get_link_graph description = %q", desc)
	}
}

func TestGraphToolsNotFound(t *testing.T) {
	e := newEnv(t)
	e.write("A.md", "x")
	for _, direction := range []string{"in", "out"} {
		tool := "get_neighbors"
		for _, arg := range []string{"nope", "../x"} {
			text, isErr := e.call(tool, map[string]any{"path": arg, "direction": direction})
			if !isErr {
				t.Fatalf("%s(%q): want error, got %s", tool, arg, text)
			}
			if want := "note not found: " + arg; text != want {
				t.Errorf("%s(%q) = %q, want %q", tool, arg, text, want)
			}
			if strings.Contains(text, e.root) {
				t.Errorf("%s(%q) leaks root: %q", tool, arg, text)
			}
		}
	}
}

func TestRelationFieldInNeighborsAndGraph(t *testing.T) {
	e := newEnv(t)
	e.write("A.md", "---\nrelations:\n  supersedes: \"[[B]]\"\n---\nBody [[B]] and [[C]].\n")
	e.write("B.md", "")
	e.write("C.md", "")

	// A typed and a plain link to the same note are one neighbor with both
	// relations; a plain link alone has links_to.
	out := e.nb(map[string]any{"path": "A.md", "direction": "out"})
	rels := map[string]string{}
	for _, n := range out.Neighbors {
		rels[n.Path] = strings.Join(n.Relations, ",")
	}
	if len(out.Neighbors) != 2 || rels["B.md"] != "links_to,supersedes" || rels["C.md"] != "links_to" {
		t.Errorf("outgoing relations = %v", rels)
	}
	in := e.nb(map[string]any{"path": "B.md", "direction": "in"})
	if len(in.Neighbors) != 1 || in.Neighbors[0].Path != "A.md" || strings.Join(in.Neighbors[0].Relations, ",") != "links_to,supersedes" {
		t.Errorf("incoming relations = %+v", in.Neighbors)
	}
	// relation narrows the list to the links with that relation.
	only := e.nb(map[string]any{"path": "A.md", "direction": "out", "relation": "supersedes"})
	if len(only.Neighbors) != 1 || only.Neighbors[0].Path != "B.md" || strings.Join(only.Neighbors[0].Relations, ",") != "supersedes" {
		t.Errorf("relation=supersedes: %+v", only.Neighbors)
	}

	// get_link_graph still gives one edge per target and relation.
	text, isErr := e.call("get_link_graph", map[string]any{})
	if isErr {
		t.Fatal(text)
	}
	var res map[string]json.RawMessage
	if err := json.Unmarshal([]byte(text), &res); err != nil {
		t.Fatal(err)
	}
	var edges []map[string]any
	if err := json.Unmarshal(res["edges"], &edges); err != nil {
		t.Fatal(err)
	}
	typed, plain := 0, 0
	for _, it := range edges {
		if it["to"] != "B.md" {
			continue
		}
		if r, ok := it["relation"]; ok {
			if r != "supersedes" {
				t.Errorf("relation = %v, want supersedes", r)
			}
			typed++
		} else {
			plain++
		}
	}
	if typed != 1 || plain != 1 || len(edges) != 3 {
		t.Errorf("get_link_graph: %d typed and %d plain edges to B.md, %d edges in all: %s", typed, plain, len(edges), text)
	}
}

// A body link and a typed link to the same note are two edges, but the
// metadata lists each path once.
func TestNoteMetadataDedupesPaths(t *testing.T) {
	e := newEnv(t)
	e.write("A.md", "---\nrelations:\n  supersedes: \"[[B]]\"\n---\nBody [[B]] and [[C]].\n")
	e.write("B.md", "Back to [[A]].\n")
	e.write("C.md", "")
	e.write("D.md", "---\nrelations:\n  extends: \"[[A]]\"\n---\nSee [[A]].\n")

	get := func(path string) (out, back []string) {
		t.Helper()
		text, isErr := e.call("get_note_metadata", map[string]any{"path": path})
		if isErr {
			t.Fatalf("get_note_metadata(%s): %s", path, text)
		}
		var res struct {
			Outgoing  []string `json:"outgoing"`
			Backlinks []string `json:"backlinks"`
		}
		if err := json.Unmarshal([]byte(text), &res); err != nil {
			t.Fatalf("%v: %s", err, text)
		}
		return res.Outgoing, res.Backlinks
	}
	out, _ := get("A.md")
	if strings.Join(out, ",") != "B.md,C.md" {
		t.Errorf("outgoing = %v, want [B.md C.md] with B once, first-seen order", out)
	}
	_, back := get("A.md")
	if strings.Join(back, ",") != "B.md,D.md" {
		t.Errorf("backlinks = %v, want [B.md D.md]", back)
	}
}
