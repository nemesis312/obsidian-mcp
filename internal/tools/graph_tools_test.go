package tools_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func init() {
	// The chains run on seedHostileVault: hub.md has a backlink from every
	// note, fan.md many links, widget.md is said in running text by every
	// note, and orphan notes and missing targets are added by seedGraphHostile.
	declareSweep("get_backlinks", sweepConfig{
		Defaults:  map[string]any{"path": "A"},
		ChainArgs: map[string]any{"path": "hub.md", "limit": 10}, ItemsKey: "backlinks",
		Seed: seedGraphHostile,
	})
	declareSweep("get_outgoing_links", sweepConfig{
		Defaults:  map[string]any{"path": "A"},
		ChainArgs: map[string]any{"path": "fan.md", "limit": 10}, ItemsKey: "links",
		Seed: seedGraphHostile,
	})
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

	// get_backlinks
	text, isErr := e.call("get_backlinks", map[string]any{"path": "SUB/b"})
	if isErr {
		t.Fatalf("get_backlinks: %s", text)
	}
	noBackslash("get_backlinks", text)
	var bl struct {
		Path      string `json:"path"`
		Backlinks []struct {
			From      string `json:"from"`
			Kind      string `json:"kind"`
			Ambiguous *bool  `json:"ambiguous"`
		} `json:"backlinks"`
		Count int `json:"count"`
	}
	if err := json.Unmarshal([]byte(text), &bl); err != nil {
		t.Fatalf("unmarshal %s: %v", text, err)
	}
	if bl.Path != "sub/B.md" || bl.Count != 1 || len(bl.Backlinks) != 1 ||
		bl.Backlinks[0].From != "A.md" || bl.Backlinks[0].Kind != "wikilink" ||
		bl.Backlinks[0].Ambiguous == nil || *bl.Backlinks[0].Ambiguous {
		t.Errorf("get_backlinks = %s", text)
	}
	text, _ = e.call("get_backlinks", map[string]any{"path": "x/Dup.md"})
	if !strings.Contains(text, `{"from":"Amb.md","kind":"wikilink","ambiguous":true}`) {
		t.Errorf("get_backlinks(x/Dup.md) = %s, want an ambiguous backlink from Amb.md", text)
	}

	// get_outgoing_links
	text, isErr = e.call("get_outgoing_links", map[string]any{"path": "a"})
	if isErr {
		t.Fatalf("get_outgoing_links: %s", text)
	}
	noBackslash("get_outgoing_links", text)
	var out struct {
		Path  string `json:"path"`
		Links []struct {
			To        string `json:"to"`
			ToKind    string `json:"to_kind"`
			Kind      string `json:"kind"`
			Ambiguous *bool  `json:"ambiguous"`
		} `json:"links"`
		Count int `json:"count"`
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("unmarshal %s: %v", text, err)
	}
	if out.Path != "A.md" || out.Count != 3 || len(out.Links) != 3 {
		t.Fatalf("get_outgoing_links = %s", text)
	}
	got := map[string]string{}
	for _, l := range out.Links {
		if l.Ambiguous == nil {
			t.Errorf("link %s has no ambiguous field", l.To)
		}
		got[l.To] = l.ToKind + "/" + l.Kind
	}
	if got["sub/B.md"] != "note/wikilink" || got["img.png"] != "attachment/embed" || got["missing"] != "ghost/wikilink" {
		t.Errorf("get_outgoing_links kinds = %v", got)
	}

	// markdown kind
	text, _ = e.call("get_outgoing_links", map[string]any{"path": "sub/B.md"})
	if !strings.Contains(text, `"kind":"markdown"`) || !strings.Contains(text, `"to":"A.md"`) {
		t.Errorf("markdown link output = %s", text)
	}

	// get_orphaned_notes
	text, isErr = e.call("get_orphaned_notes", map[string]any{})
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
	for _, tool := range []string{"get_backlinks", "get_outgoing_links"} {
		for _, arg := range []string{"nope", "../x"} {
			text, isErr := e.call(tool, map[string]any{"path": arg})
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

func TestRelationFieldInOutgoingAndBacklinks(t *testing.T) {
	e := newEnv(t)
	e.write("A.md", "---\nrelations:\n  supersedes: \"[[B]]\"\n---\nBody [[B]] and [[C]].\n")
	e.write("B.md", "")
	e.write("C.md", "")

	check := func(tool string, args map[string]any, listKey, wantTarget string, wantEdges int) {
		t.Helper()
		text, isErr := e.call(tool, args)
		if isErr {
			t.Fatalf("%s: %s", tool, text)
		}
		var res map[string]json.RawMessage
		if err := json.Unmarshal([]byte(text), &res); err != nil {
			t.Fatalf("%s: %v: %s", tool, err, text)
		}
		var items []map[string]any
		if err := json.Unmarshal(res[listKey], &items); err != nil {
			t.Fatalf("%s: %v: %s", tool, err, text)
		}
		typed, plain := 0, 0
		for _, it := range items {
			if wantTarget != "" && it["to"] != wantTarget && it["from"] != wantTarget {
				continue
			}
			if r, ok := it["relation"]; ok {
				if r != "supersedes" {
					t.Errorf("%s: relation = %v, want supersedes", tool, r)
				}
				typed++
			} else {
				plain++
			}
		}
		if typed != 1 || plain != 1 {
			t.Errorf("%s: %d typed and %d plain edges to %q, want 1 and 1: %s", tool, typed, plain, wantTarget, text)
		}
		if len(items) != wantEdges {
			t.Errorf("%s: %d items, want %d: %s", tool, len(items), wantEdges, text)
		}
	}
	check("get_outgoing_links", map[string]any{"path": "A.md"}, "links", "B.md", 3)
	check("get_backlinks", map[string]any{"path": "B.md"}, "backlinks", "A.md", 2)
	check("get_link_graph", map[string]any{}, "edges", "B.md", 3)

	// A plain link has no relation key at all.
	text, _ := e.call("get_outgoing_links", map[string]any{"path": "A.md"})
	if !strings.Contains(text, `{"to":"C.md","to_kind":"note","kind":"wikilink","ambiguous":false}`) {
		t.Errorf("plain edge changed shape: %s", text)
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
