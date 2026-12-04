package index_test

import (
	"fmt"
	"reflect"
	"sort"
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"
)

// brute recomputes an Overview of the whole vault with plain loops over the
// public API, the way the definitions read.
func brute(t *testing.T, ix *index.Index, attachments, top int) index.Overview {
	t.Helper()
	nodes, edges := ix.Graph()
	ov := index.Overview{Attachments: attachments}
	notes := map[string]bool{}
	for _, n := range nodes {
		switch n.Kind {
		case index.NodeNote:
			notes[n.ID] = true
			ov.Notes++
		case index.NodeGhost:
			ov.UnresolvedTargets++
		}
	}
	hasOut := map[string]bool{}
	hasIn := map[string]bool{}
	nb := map[string]map[string]bool{}
	in := map[string]map[string]bool{}
	out := map[string]map[string]bool{}
	atts := map[string]map[string]bool{}
	pairs := map[[3]string]bool{}
	add := func(m map[string]map[string]bool, k, v string) {
		if m[k] == nil {
			m[k] = map[string]bool{}
		}
		m[k][v] = true
	}
	rels := map[string]int{}
	for _, e := range edges {
		hasOut[e.From] = true
		if e.Rel != "" {
			ov.TypedLinks++
			rels[e.Rel]++
		}
		if e.ToKind == index.NodeNote && e.To != e.From {
			hasIn[e.To] = true
		}
		if e.To == e.From && e.ToKind == index.NodeNote {
			continue
		}
		pair := [3]string{fmt.Sprint(e.ToKind), e.From, e.To}
		if !pairs[pair] {
			pairs[pair] = true
			switch e.ToKind {
			case index.NodeNote:
				ov.NoteLinks++
			case index.NodeAttachment:
				ov.AttachmentLinks++
			case index.NodeGhost:
				ov.UnresolvedLinks++
			}
		}
		switch e.ToKind {
		case index.NodeNote:
			add(nb, e.From, e.To)
			add(out, e.From, e.To)
			add(nb, e.To, e.From)
			add(in, e.To, e.From)
		case index.NodeAttachment:
			add(atts, e.From, e.To)
		}
	}
	// A self-link makes the note linked: it is an outgoing edge.
	for p := range notes {
		if !hasOut[p] && !hasIn[p] {
			ov.Orphans++
		}
		if len(nb[p]) > 0 {
			ov.Hubs = append(ov.Hubs, index.Hub{Path: p, Degree: len(nb[p]), In: len(in[p]), Out: len(out[p]), Attachments: len(atts[p])})
		}
	}
	sort.Slice(ov.Hubs, func(i, j int) bool {
		if ov.Hubs[i].Degree != ov.Hubs[j].Degree {
			return ov.Hubs[i].Degree > ov.Hubs[j].Degree
		}
		return ov.Hubs[i].Path < ov.Hubs[j].Path
	})
	ov.Hubs = ov.Hubs[:min(top, len(ov.Hubs))]
	tags, _ := ix.TagCounts(index.Scope{}, 0, 100)
	sort.SliceStable(tags, func(i, j int) bool { return tags[i].Count > tags[j].Count })
	if len(tags) > 0 {
		ov.TopTags = tags[:min(top, len(tags))]
	}
	projects, types := map[string]int{}, map[string]int{}
	for _, p := range ix.NotePaths() {
		m, _, _ := ix.NoteMeta(p)
		if m.Project != "" {
			projects[m.Project]++
		}
		if m.Type != "" {
			types[m.Type]++
		}
		if m.Partial {
			ov.Partial++
		}
	}
	names := func(m map[string]int) []index.NameCount {
		var l []index.NameCount
		for k, v := range m {
			l = append(l, index.NameCount{Name: k, Count: v})
		}
		sort.Slice(l, func(i, j int) bool {
			if l[i].Count != l[j].Count {
				return l[i].Count > l[j].Count
			}
			return l[i].Name < l[j].Name
		})
		return l[:min(top, len(l))]
	}
	ov.Relations, ov.Projects, ov.Types = names(rels), names(projects), names(types)
	return ov
}

func countAttachments(t *testing.T, dir string) int {
	t.Helper()
	v, err := vault.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	atts, err := v.StatAttachments()
	if err != nil {
		t.Fatal(err)
	}
	return len(atts)
}

func TestOverviewMatchesBruteForce(t *testing.T) {
	linkDir := copyFixture(t)
	lv, _ := vault.New(linkDir)
	linkIx, err := index.Build(lv)
	if err != nil {
		t.Fatal(err)
	}
	relIx, relDir := buildRelvault(t)
	for name, c := range map[string]struct {
		ix  *index.Index
		dir string
	}{"linkvault": {linkIx, linkDir}, "relvault": {relIx, relDir}} {
		want := brute(t, c.ix, countAttachments(t, c.dir), 25)
		got := c.ix.Overview(index.OverviewOptions{Top: 25})
		if want.Notes == 0 || want.NoteLinks == 0 || len(want.Hubs) == 0 {
			t.Fatalf("%s: the brute-force overview is empty: %+v", name, want)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\n got %+v\nwant %+v", name, got, want)
		}
	}
	// The relvault has typed links, ghosts and an orphan or two; make sure the
	// comparison above covered them.
	ov := relIx.Overview(index.OverviewOptions{})
	if ov.TypedLinks == 0 || ov.UnresolvedTargets == 0 || len(ov.Relations) == 0 {
		t.Errorf("relvault overview has no typed links or ghosts: %+v", ov)
	}
}

func TestHubsIgnoreSelfAndGhosts(t *testing.T) {
	ix := graphOf(t, map[string]string{
		// hub: a self-link, two ghosts, one attachment, a note it links
		// plainly and through a relation, and one that links back.
		"hub.md": "---\nrelations:\n  blocks: \"[[b]]\"\n---\n" + wl("hub", "g1", "g2", "b", "c") + "![[p.png]]",
		"b.md":   wl("hub"), "c.md": "",
		// d links the hub plainly and through a relation: two edges, one neighbor.
		"d.md": "---\nrelations:\n  blocks: \"[[hub]]\"\n---\n" + wl("hub"), "e.md": wl("hub", "hub2"),
	}, "p.png")
	ov := ix.Overview(index.OverviewOptions{})
	// Out notes: b, c. In: b, d, e. Union: b, c, d, e. p.png is not a neighbor.
	want := index.Hub{Path: "hub.md", Degree: 4, In: 3, Out: 2, Attachments: 1}
	if len(ov.Hubs) == 0 || ov.Hubs[0] != want {
		t.Errorf("hub = %+v, want %+v", ov.Hubs, want)
	}
	for _, h := range ov.Hubs {
		if h.Path == "c.md" && h.Degree != 1 {
			t.Errorf("c = %+v", h)
		}
	}
	if ov.UnresolvedTargets != 3 { // g1, g2, hub2
		t.Errorf("UnresolvedTargets = %d, want 3", ov.UnresolvedTargets)
	}
}

func TestOverviewScopedByFolderAndProject(t *testing.T) {
	fm := func(project string) string { return "---\nproject: " + project + "\ntype: decision\ntags: [x]\n---\n" }
	ix := graphOf(t, map[string]string{
		"in/a.md": fm("alpha") + wl("out1", "ghost"), "in/b.md": fm("alpha") + wl("a"),
		"in/c.md": fm("beta"), // linked from outside only
		"out1.md": fm("alpha") + wl("c"), "out2.md": fm("beta") + wl("c"),
		"lonely.md": "",
	})
	all := ix.Overview(index.OverviewOptions{})
	in := ix.Overview(index.OverviewOptions{Scope: sc(t, index.Filter{Folder: "in"})})
	if all.Notes != 6 || in.Notes != 3 {
		t.Fatalf("notes: all %d, in %d", all.Notes, in.Notes)
	}
	if in.NoteLinks != 2 || in.UnresolvedLinks != 1 || in.UnresolvedTargets != 1 || in.Orphans != 0 {
		t.Errorf("in = %+v", in)
	}
	if all.Orphans != 1 {
		t.Errorf("all orphans = %d", all.Orphans)
	}
	// Degree is measured on the whole graph: c is linked from outside the
	// folder, and still a hub inside it.
	var c index.Hub
	for _, h := range in.Hubs {
		if h.Path == "in/c.md" {
			c = h
		}
	}
	if c.Degree != 2 || c.In != 2 {
		t.Errorf("c = %+v, want degree 2 from outside the folder", c)
	}
	for _, h := range in.Hubs {
		if len(h.Path) < 3 || h.Path[:3] != "in/" {
			t.Errorf("hub %s is outside the folder", h.Path)
		}
	}
	alpha := ix.Overview(index.OverviewOptions{Scope: sc(t, index.Filter{Project: "ALPHA"})})
	if alpha.Notes != 3 || len(alpha.Projects) != 1 || alpha.Projects[0] != (index.NameCount{Name: "alpha", Count: 3}) {
		t.Errorf("alpha = %+v", alpha)
	}
	if len(all.Types) != 1 || all.Types[0].Count != 5 || len(all.TopTags) != 1 || all.TopTags[0].Count != 5 {
		t.Errorf("types %+v tags %+v", all.Types, all.TopTags)
	}
}

func TestOverviewTopIsBounded(t *testing.T) {
	notes := map[string]string{}
	for i := 0; i < 60; i++ {
		notes[fmt.Sprintf("n%02d.md", i)] = "---\ntags: [t" + fmt.Sprint(i) + "]\nproject: p" + fmt.Sprint(i) + "\n---\n" + wl(fmt.Sprintf("n%02d", (i+1)%60))
	}
	ix := graphOf(t, notes)
	if ov := ix.Overview(index.OverviewOptions{Top: 1000}); len(ov.Hubs) != 25 || len(ov.TopTags) != 25 || len(ov.Projects) != 25 {
		t.Errorf("hubs %d tags %d projects %d, want 25", len(ov.Hubs), len(ov.TopTags), len(ov.Projects))
	}
	if ov := ix.Overview(index.OverviewOptions{}); len(ov.Hubs) != 10 || ov.Hubs[0].Path != "n00.md" {
		t.Errorf("default top: %d hubs, first %v", len(ov.Hubs), ov.Hubs[0])
	}
	if ov := ix.Overview(index.OverviewOptions{Top: 3}); len(ov.Hubs) != 3 || len(ov.TopTags) != 3 {
		t.Errorf("top 3: %d hubs", len(ov.Hubs))
	}
}
