package tools_test

import (
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
	"github.com/nemesis312/obsidian-mcp/v2/internal/links"
	"github.com/nemesis312/obsidian-mcp/v2/internal/testvault"
	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"
)

// raceScale is the multiplier of every time gate (race detector, Windows).
func raceScale() time.Duration { return time.Duration(testvault.Factor()) }

// graphOf joins pages of get_link_graph the way a viewer does.
type graphOf struct {
	nodes map[string]map[string]any // by kind\x00id
	edges []string                  // from|to|to_kind|kind|ambiguous|relation
	notes []string                  // source notes in page order
}

func joinGraph(t *testing.T, pages []gpage) graphOf {
	t.Helper()
	g := graphOf{nodes: map[string]map[string]any{}}
	for _, p := range pages {
		onPage := map[string]bool{}
		for _, n := range p.items(t, "nodes") {
			k := n["kind"].(string) + "\x00" + n["id"].(string)
			if onPage[k] {
				t.Fatalf("node %v is listed twice on one page", n)
			}
			onPage[k] = true
			if old, dup := g.nodes[k]; dup {
				if n["kind"] == "note" {
					t.Fatalf("source note %v is on two pages (%v)", n["id"], old)
				}
				continue
			}
			g.nodes[k] = n
			if n["kind"] == "note" {
				g.notes = append(g.notes, n["id"].(string))
			}
		}
		for _, e := range p.items(t, "edges") {
			rel, _ := e["relation"].(string)
			g.edges = append(g.edges, fmt.Sprintf("%v|%v|%v|%v|%v|%s", e["from"], e["to"], e["to_kind"], e["kind"], e["ambiguous"], rel))
		}
	}
	return g
}

// oracleGraph is what the vault says the whole graph is.
func oracleGraph(t *testing.T, v *vault.Vault) (nodes map[string]bool, edges []string) {
	t.Helper()
	gn, ge, err := v.BuildLinkGraph()
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[index.NodeKind]string{index.NodeNote: "note", index.NodeAttachment: "attachment", index.NodeGhost: "ghost"}
	nodes = map[string]bool{}
	for _, n := range gn {
		nodes[kinds[n.Kind]+"\x00"+n.ID] = true
	}
	for _, ed := range ge {
		kind := "wikilink"
		switch ed.Kind {
		case links.KindEmbed:
			kind = "embed"
		case links.KindMarkdown:
			kind = "markdown"
		}
		edges = append(edges, fmt.Sprintf("%s|%s|%s|%s|%v|%s", ed.From, ed.To, kinds[ed.ToKind], kind, ed.Ambiguous, ed.Rel))
	}
	return nodes, edges
}

func TestLinkGraphToolPages(t *testing.T) {
	e := newEnv(t)
	e.write("A.md", "---\nproject: alpha\ntype: decision\nrelations:\n  supersedes: \"[[B]]\"\n---\n[[B]] ![[img.png]] [[Missing]] [[Amb]]\n")
	e.write("sub/B.md", "[x](../A.md)\n")
	e.write("img.png", "p")
	e.write("Lonely.md", "")
	e.write("x/Amb.md", "")
	e.write("y/Amb.md", "[[A]]")
	e.write("Z.md", "[[Missing]] [[Other Missing]]\n")
	var hub strings.Builder
	for i := 0; i < 150; i++ {
		fmt.Fprintf(&hub, "[[ghost%03d]] ", i)
	}
	e.write("Hub.md", hub.String())
	v := oracleVault(t, e)
	wantNodes, wantEdges := oracleGraph(t, v)

	for _, limit := range []int{1, 2, 3, 100} {
		pages := e.chain("get_link_graph", map[string]any{"limit": limit}, 50)
		g := joinGraph(t, pages)
		for _, p := range pages {
			if f := p.str("format"); f != "obsidian-mcp-graph/1" {
				t.Errorf("format = %q", f)
			}
			if p.num("total_notes") != 7 || p.num("node_count") != len(p.items(t, "nodes")) || p.num("edge_count") != len(p.items(t, "edges")) {
				t.Errorf("counts: nodes %d/%d edges %d/%d total_notes %d", p.num("node_count"), len(p.items(t, "nodes")), p.num("edge_count"), len(p.items(t, "edges")), p.num("total_notes"))
			}
		}
		// Every note once; the nodes are the vault's.
		if len(g.notes) != 7 || !sort.StringsAreSorted(g.notes) {
			t.Errorf("limit %d: source notes %v", limit, g.notes)
		}
		// The hub keeps its first 100 edges (ghost000 to ghost099), so the 50
		// ghosts only its other edges reach are not on any page.
		wantCount := 0
		for k := range wantNodes {
			var n int
			if _, err := fmt.Sscanf(k, "ghost\x00ghost%d", &n); err == nil && n >= 100 {
				continue
			}
			wantCount++
			if g.nodes[k] == nil {
				t.Errorf("limit %d: node %q is missing", limit, strings.ReplaceAll(k, "\x00", " "))
			}
		}
		if len(g.nodes) != wantCount {
			t.Errorf("limit %d: %d nodes, want %d", limit, len(g.nodes), wantCount)
		}
		// Every edge except the ones the hub lost to its per-note cap.
		cut := 0
		for _, ed := range wantEdges {
			if strings.HasPrefix(ed, "Hub.md|") {
				cut++
				continue
			}
		}
		var gotNoHub, wantNoHub []string
		for _, ed := range g.edges {
			if !strings.HasPrefix(ed, "Hub.md|") {
				gotNoHub = append(gotNoHub, ed)
			}
		}
		for _, ed := range wantEdges {
			if !strings.HasPrefix(ed, "Hub.md|") {
				wantNoHub = append(wantNoHub, ed)
			}
		}
		sameList(t, fmt.Sprintf("limit %d edges", limit), sortedCopy(gotNoHub), sortedCopy(wantNoHub))
		if len(g.edges)-len(gotNoHub) != 100 || cut != 150 {
			t.Errorf("limit %d: the hub kept %d of %d edges, want 100 of 150", limit, len(g.edges)-len(gotNoHub), cut)
		}
		hub := g.nodes["note\x00Hub.md"]
		if hub["edges_truncated"] != true || hub["out_total"] != float64(150) {
			t.Errorf("limit %d: hub node = %v, want edges_truncated and out_total 150", limit, hub)
		}
		if other := g.nodes["note\x00A.md"]; other["edges_truncated"] != nil || other["out_total"] != nil {
			t.Errorf("A.md lost no edge: %v", other)
		}
	}
	// project and type are on the note nodes; the typed edge shows its relation.
	p := e.page("get_link_graph", map[string]any{})
	g := joinGraph(t, []gpage{p})
	a := g.nodes["note\x00A.md"]
	if a["project"] != "alpha" || a["type"] != "decision" {
		t.Errorf("A.md node = %v", a)
	}
	if g.nodes["ghost\x00missing"] == nil || g.nodes["attachment\x00img.png"] == nil {
		t.Errorf("ghost and attachment nodes missing: %v", g.nodes)
	}
	typed := 0
	for _, ed := range g.edges {
		if strings.HasSuffix(ed, "|supersedes") && strings.HasPrefix(ed, "A.md|sub/B.md|") {
			typed++
		}
	}
	if typed != 1 || !p.hasNote("edges_truncated") {
		t.Errorf("typed edges = %d, notes = %v", typed, p.notes())
	}
	// The page says how to continue.
	first := e.page("get_link_graph", map[string]any{"limit": 2})
	if !first.flag("truncated") || first.str("next_cursor") == "" {
		t.Errorf("first page = %v", first.obj)
	}
	// folder: only the notes in it are source notes.
	f := e.page("get_link_graph", map[string]any{"folder": "sub"})
	if f.num("total_notes") != 1 || len(f.items(t, "nodes")) != 1 || len(f.items(t, "edges")) != 1 {
		t.Errorf("folder sub: %v", f.obj)
	}
}

// Notes added between two pages neither repeat nor skip a note after the cursor.
func TestLinkGraphInsertBetweenPages(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 30; i++ {
		e.write(spoke(i), "[[hub]]\n")
	}
	e.write("hub.md", "x\n")
	first := e.page("get_link_graph", map[string]any{"limit": 10})
	e.write("a-before.md", "[[hub]]\n")
	e.write("zz-after.md", "[[hub]]\n")
	rest := e.chain("get_link_graph", map[string]any{"limit": 10, "cursor": first.str("next_cursor")}, 10)
	g1 := joinGraph(t, []gpage{first})
	g2 := joinGraph(t, rest)
	all := append(append([]string(nil), g1.notes...), g2.notes...)
	noRepeats(t, "source notes", all)
	if len(g1.notes) != 10 || len(all) != 10+(31-10)+1 || all[len(all)-1] != "zz-after.md" {
		t.Errorf("notes = %v", all)
	}
	for _, n := range g2.notes {
		if n == "a-before.md" {
			t.Errorf("a note that sorts before the cursor must not appear on the next page")
		}
	}
}

// A page is cut on a note boundary when it would be too large, and the next
// cursor starts at the first note that was not returned.
func TestLinkGraphShrinksToFit(t *testing.T) {
	e := newEnv(t)
	dir := strings.Repeat("d", 200) + "/" + strings.Repeat("e", 200)
	const n = 30
	for i := 0; i < n; i++ {
		var sb strings.Builder
		for j := 0; j < 20; j++ {
			fmt.Fprintf(&sb, "[[%s/t%03d]] ", dir, (i*7+j)%n)
		}
		e.write(fmt.Sprintf("%s/t%03d.md", dir, i), sb.String())
	}
	pages := e.chain("get_link_graph", map[string]any{"limit": 500}, 100)
	if len(pages) < 5 {
		t.Fatalf("%d pages: dense notes with long paths must be cut to fit (wire %d, %d edges, notes %v)", len(pages), pages[0].wire, pages[0].num("edge_count"), pages[0].notes())
	}
	g := joinGraph(t, pages)
	if len(g.notes) != n || !sort.StringsAreSorted(g.notes) {
		t.Fatalf("%d notes over the pages, want %d in order", len(g.notes), n)
	}
	noRepeats(t, "edges", g.edges)
	if len(g.edges) != n*20 {
		t.Errorf("%d edges, want %d (no note has more than 100)", len(g.edges), n*20)
	}
	for i, p := range pages {
		if p.wire > 52*1024 {
			t.Errorf("page %d is %d bytes on the wire, want about 48 KB at most", i, p.wire)
		}
		if i < len(pages)-1 && !p.hasNote("left out") {
			t.Errorf("page %d was cut and says nothing: %v", i, p.notes())
		}
	}
}

// One note whose own edges are over the page budget keeps the edges that fit.
func TestLinkGraphFirstNoteOverBudget(t *testing.T) {
	e := newEnv(t)
	dir := strings.Repeat("d", 230) + "/" + strings.Repeat("e", 230) + "/" + strings.Repeat("f", 230)
	var sb strings.Builder
	for j := 0; j < 100; j++ {
		fmt.Fprintf(&sb, "[[%s/t%03d]] ", dir, j)
		e.write(fmt.Sprintf("%s/t%03d.md", dir, j), "x\n")
	}
	e.write(dir+"/a-src.md", sb.String())
	e.write("zz.md", "[[zz2]]\n")
	e.write("zz2.md", "x\n")
	pages := e.chain("get_link_graph", map[string]any{"folder": dir, "limit": 10}, 200)
	first := pages[0]
	nodes := first.items(t, "nodes")
	var src map[string]any
	for _, n := range nodes {
		if strings.HasSuffix(n["id"].(string), "a-src.md") {
			src = n
		}
	}
	edges := first.items(t, "edges")
	if src == nil || src["edges_truncated"] != true || src["out_total"] != float64(100) || len(edges) >= 100 || len(edges) == 0 {
		t.Fatalf("source node = %v with %d edges", src, len(edges))
	}
	if !first.hasNote("left out") || first.wire > 60*1024 {
		t.Errorf("notes = %v wire = %d", first.notes(), first.wire)
	}
}

func TestLinkGraphTwoThousandNotesPagesUnder48KB(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 2000; i++ {
		var sb strings.Builder
		for j := 1; j <= 8; j++ {
			fmt.Fprintf(&sb, "[[folder%02d/note%04d]] ", (i+j)%20, (i*13+j*17)%2000)
		}
		e.write(fmt.Sprintf("folder%02d/note%04d.md", i%20, i), sb.String())
	}
	start := time.Now()
	pages := e.chain("get_link_graph", map[string]any{"limit": 500}, 100)
	g := joinGraph(t, pages)
	if len(g.notes) != 2000 {
		t.Fatalf("%d notes", len(g.notes))
	}
	maxWire := 0
	for _, p := range pages {
		maxWire = max(maxWire, p.wire)
		if p.wire > 50*1024 {
			t.Errorf("a page is %d bytes", p.wire)
		}
	}
	t.Logf("2,000 notes: %d pages, largest %d bytes, %v", len(pages), maxWire, time.Since(start))
	if time.Since(start) > 30*time.Second*raceScale() {
		t.Errorf("took %v", time.Since(start))
	}
}

// The generated 10,000-note vault pages whole, within the cap on every page.
func TestLinkGraphTenThousandNotes(t *testing.T) {
	if testing.Short() {
		t.Skip("generates a 10,000-note vault")
	}
	e := shared10kEnv(t)
	st := shared10k.stats
	v := shared10k.oracleOf(t)
	wantNodes, wantEdges := oracleGraph(t, v)

	start := time.Now()
	pages := e.chain("get_link_graph", map[string]any{}, 1000)
	elapsed := time.Since(start)
	g := joinGraph(t, pages)
	maxWire := 0
	for i, p := range pages {
		maxWire = max(maxWire, p.wire)
		if p.wire > 60*1024 {
			t.Errorf("page %d is %d bytes on the wire", i, p.wire)
		}
		if p.num("total_notes") != st.Notes {
			t.Fatalf("total_notes = %d", p.num("total_notes"))
		}
	}
	if len(g.notes) != st.Notes || !sort.StringsAreSorted(g.notes) {
		t.Fatalf("%d source notes, want %d in order", len(g.notes), st.Notes)
	}
	if len(g.nodes) != len(wantNodes) {
		t.Errorf("%d nodes, want %d", len(g.nodes), len(wantNodes))
	}
	truncated := 0
	for _, n := range g.nodes {
		if n["edges_truncated"] == true {
			truncated++
		}
	}
	if truncated == 0 && len(g.edges) != len(wantEdges) {
		t.Errorf("%d edges, want %d", len(g.edges), len(wantEdges))
	}
	want := map[string]bool{}
	for _, ed := range wantEdges {
		want[ed] = true
	}
	for _, ed := range g.edges {
		if !want[ed] {
			t.Fatalf("an edge that is not in the vault: %s", ed)
		}
	}
	t.Logf("10,000 notes, %d edges: %d pages of at most %d bytes on the wire, %v (%d notes lost edges to the per-note cap)",
		len(g.edges), len(pages), maxWire, elapsed, truncated)
	// Wall time is logged, not asserted: it depends on the machine and on what
	// else runs, and the checks above are what proves the paging is right.
	if len(pages) > 1000 {
		t.Errorf("%d pages for %d notes", len(pages), st.Notes)
	}
}

// ---- the adversarial vault ----

func TestGraphToolsAdversarialVault(t *testing.T) {
	testvault.SkipIfShort(t, "graph tools over the adversarial vault")
	e := sharedAdversarialEnv(t)
	v := sharedAdv.oracleOf(t)

	// Pages of the largest size (200): the default size of 50 would take 200
	// calls, each with its own stat walk of the vault, for no extra coverage;
	// the default limit pages are followed by TestRepeatedPagingIsStable.
	t.Run("hub backlinks page through 50 pages", func(t *testing.T) {
		start := time.Now()
		pages := e.chain("get_neighbors", map[string]any{"path": "adv-hub/hubnote.md", "direction": "in", "limit": 200}, 200)
		if len(pages) != 50 {
			t.Fatalf("%d pages, want 50", len(pages))
		}
		got := collect(t, pages, "neighbors", "path")
		_, edges, _ := v.NoteBacklinks("adv-hub/hubnote.md")
		var want []string
		for _, ed := range edges {
			want = append(want, ed.From)
		}
		if len(got) != 10_000 {
			t.Fatalf("%d backlinks", len(got))
		}
		sameList(t, "backlinks", got, want)
		noRepeats(t, "backlinks", got)
		if !sortedStrings(got) {
			t.Error("backlinks are not sorted")
		}
		if last := pages[len(pages)-1]; last.flag("visit_capped") || last.flag("truncated") || last.num("total") != 10_000 {
			t.Errorf("the last page: visit_capped %v truncated %v total %d", last.flag("visit_capped"), last.flag("truncated"), last.num("total"))
		}
		if time.Since(start) > 60*time.Second*raceScale() {
			t.Errorf("took %v", time.Since(start))
		}
	})
	t.Run("a note with 100,000 (10,000 indexed) links pages", func(t *testing.T) {
		// Each page is a pass over the 10,000 indexed links, so follow the first 10 pages.
		args := map[string]any{"path": "adv-links/links.md", "direction": "out", "limit": 200}
		var got []string
		for i := 0; i < 10; i++ {
			p := e.page("get_neighbors", args)
			if p.num("total") != 10_000 || p.num("count") != 200 || !p.flag("truncated") || p.flag("visit_capped") {
				t.Fatalf("page %d: total %d returned %d", i, p.num("total"), p.num("count"))
			}
			got = append(got, collect(t, []gpage{p}, "neighbors", "path")...)
			args["cursor"] = p.str("next_cursor")
		}
		noRepeats(t, "links", got)
		if len(got) != 2000 || !sortedStrings(got) {
			t.Errorf("links are not the first 2,000 by path: %d, first %q last %q", len(got), got[0], got[len(got)-1])
		}
	})
	t.Run("the clique pages under the cap", func(t *testing.T) {
		args := map[string]any{"folder": "adv-clique", "limit": 500}
		var notes []string
		for i := 0; i < 6; i++ {
			p := e.page("get_link_graph", args)
			if p.wire > 52*1024 || p.num("total_notes") != 300 || !p.flag("truncated") {
				t.Fatalf("page %d: %d bytes, total_notes %d", i, p.wire, p.num("total_notes"))
			}
			for _, n := range p.items(t, "nodes") {
				if n["edges_truncated"] != true || n["out_total"] != float64(299) {
					t.Fatalf("a clique note kept all its edges? %v", n)
				}
				notes = append(notes, n["id"].(string))
			}
			args["cursor"] = p.str("next_cursor")
		}
		noRepeats(t, "notes", notes)
		if !sortedStrings(notes) {
			t.Error("source notes are not in order")
		}
	})
	t.Run("the note with 100,000 links is cut at 100 edges", func(t *testing.T) {
		p := e.page("get_link_graph", map[string]any{"folder": "adv-links"})
		if len(p.items(t, "edges")) != 100 || p.num("total_notes") != 1 || !p.hasNote("get_neighbors") {
			t.Errorf("page = %d edges, total_notes %d, notes %v", len(p.items(t, "edges")), p.num("total_notes"), p.notes())
		}
	})
	t.Run("orphans and unresolved links are bounded", func(t *testing.T) {
		orphans := e.chain("get_orphaned_notes", map[string]any{"limit": 500}, 50)
		if got := strList(t, orphans, "orphans"); len(got) != orphans[0].num("total") {
			t.Errorf("%d orphans over the pages, total %d", len(got), orphans[0].num("total"))
		}
		want, _ := v.UnresolvedTargets(index.Filter{})
		first := e.page("list_unresolved_links", map[string]any{"limit": 100})
		if first.num("total") != len(want) || first.num("count") != 100 || len(want) < 10_000 {
			t.Errorf("total %d (vault says %d), count %d", first.num("total"), len(want), first.num("count"))
		}
		// Follow the cursor a few pages (each call lists all 10,000 targets).
		cur := first.str("next_cursor")
		seen := collect(t, []gpage{first}, "unresolved", "target")
		for i := 0; i < 4; i++ {
			p := e.page("list_unresolved_links", map[string]any{"limit": 100, "cursor": cur})
			seen = append(seen, collect(t, []gpage{p}, "unresolved", "target")...)
			cur = p.str("next_cursor")
		}
		noRepeats(t, "targets", seen)
		if len(seen) != 500 {
			t.Errorf("%d targets over 5 pages", len(seen))
		}
		for i, tg := range seen {
			if tg != want[i].Target {
				t.Fatalf("target %d = %q, want %q", i, tg, want[i].Target)
			}
		}
	})
	t.Run("mentions of a note in the clique are bounded", func(t *testing.T) {
		p := e.page("get_linked_mentions", map[string]any{"path": "adv-chain/chain0000.md"})
		if p.num("candidates") < 1 || p.str("stopped") == "" {
			t.Errorf("page = %v", p.obj)
		}
	})
}

func sortedStrings(s []string) bool { return sort.StringsAreSorted(s) }

// A path too long to be a cursor key does not end the paging: the cursor counts
// notes instead, says so, and every note of the vault still appears exactly
// once, whatever folder the pages are limited to.
func TestLinkGraphCursorKeyTooLong(t *testing.T) {
	long := "zz/" + strings.Repeat(strings.Repeat("d", 140)+"/", 4) + "end.md"
	if len(long) < 500 {
		t.Fatalf("the fixture path is %d bytes, too short to prove anything", len(long))
	}
	build := func(e *env) []string {
		var want []string
		for i := 0; i < 5; i++ {
			p := fmt.Sprintf("n%d.md", i)
			e.write(p, "[[n0]]\n")
			want = append(want, p)
		}
		e.write(long, "[[n1]]\n")
		e.write("zz2/after.md", "x\n")
		e.write("zzz.md", "x\n")
		want = append(want, long, "zz2/after.md", "zzz.md")
		sort.Strings(want)
		return want
	}
	t.Run("whole vault", func(t *testing.T) {
		e := newEnv(t)
		want := build(e)
		pages := e.chain("get_link_graph", map[string]any{"limit": 1}, 20)
		for i, p := range pages {
			if p.flag("truncated") && p.str("next_cursor") == "" {
				t.Errorf("page %d is truncated and has no next_cursor", i)
			}
		}
		g := joinGraph(t, pages)
		sameList(t, "source notes", g.notes, want)
		noRepeats(t, "source notes", g.notes)
		counted := false
		for _, p := range pages {
			counted = counted || p.hasNote("counts items instead")
		}
		if !counted {
			// The file system limits how long a fixture path can be. When the
			// cursor format can carry it, the ordinal fallback is not used
			// here; it is covered by TestGraphPageFromOrdinal in the index.
			t.Log("the long path fits in a cursor: the ordinal fallback was not exercised at tool level")
		}
	})
	t.Run("folder", func(t *testing.T) {
		e := newEnv(t)
		build(e)
		longQ := "q/" + strings.Repeat(strings.Repeat("e", 140)+"/", 4) + "b.md"
		e.write("q/a.md", "x\n")
		e.write(longQ, "x\n")
		e.write("q/c.md", "x\n")
		e.write("q/z.md", "x\n")
		want := []string{"q/a.md", longQ, "q/c.md", "q/z.md"}
		sort.Strings(want)
		pages := e.chain("get_link_graph", map[string]any{"folder": "q", "limit": 1}, 20)
		g := joinGraph(t, pages)
		sameList(t, "notes of the folder", g.notes, want)
		noRepeats(t, "notes of the folder", g.notes)
		if pages[0].num("total_notes") != 4 {
			t.Errorf("total_notes = %d, want 4", pages[0].num("total_notes"))
		}
	})
	t.Run("pages of three", func(t *testing.T) {
		e := newEnv(t)
		want := build(e)
		pages := e.chain("get_link_graph", map[string]any{"limit": 3}, 20)
		g := joinGraph(t, pages)
		sameList(t, "source notes", g.notes, want)
		noRepeats(t, "source notes", g.notes)
	})
	t.Run("a counting cursor on a changed vault says it may repeat or skip", func(t *testing.T) {
		e := newEnv(t)
		build(e)
		pages := e.chain("get_link_graph", map[string]any{"limit": 1}, 20)
		cursor := ""
		for _, p := range pages {
			if p.hasNote("counts items instead") && cursor == "" {
				cursor = p.str("next_cursor")
			}
		}
		if cursor == "" {
			t.Skip("the long path fits in a cursor: no counting cursor is issued")
		}
		e.write("zzzz0.md", "x\n")
		p := e.page("get_link_graph", map[string]any{"limit": 1, "cursor": cursor})
		if !p.hasNote("changed since the previous page") || !p.hasNote("may repeat or skip") {
			t.Errorf("notes = %v", p.notes())
		}
	})
}
