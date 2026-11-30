package index_test

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/internal/index"
	"github.com/nemesis312/obsidian-mcp/internal/testvault"
)

// graphOf builds an index over an in-memory vault.
func graphOf(tb testing.TB, notes map[string]string, atts ...string) *index.Index {
	tb.Helper()
	ix, err := index.Build(newFake(notes, atts...))
	if err != nil {
		tb.Fatal(err)
	}
	return ix
}

// wl writes wikilinks to the given names.
func wl(names ...string) string {
	var sb strings.Builder
	for _, n := range names {
		sb.WriteString("[[" + n + "]] ")
	}
	return sb.String()
}

// scale multiplies a time limit under the race detector.
func scale(d time.Duration) time.Duration {
	if testvault.RaceEnabled {
		return d * 10
	}
	return d
}

// rl parses a relation or panics.
func rl(s string) index.Relation {
	r, err := index.ParseRelation(s)
	if err != nil {
		panic(err)
	}
	return r
}

// nbr is Neighbors with the pre-fix result shape: the items and whether the
// visit limit was hit.
func nbr(ix *index.Index, path string, o index.NeighborOptions) ([]index.Neighbor, bool) {
	r := ix.Neighbors(path, o)
	return r.Items, r.VisitCapped
}

// exp is Expand with the nodes, edges and their count.
func exp(ix *index.Index, seeds []index.Seed, o index.ExpandOptions) ([]index.Reached, []index.Edge, int) {
	r := ix.Expand(seeds, o)
	return r.Nodes, r.Edges, len(r.Nodes)
}

func nbrs(items []index.Neighbor) []string {
	out := make([]string, 0, len(items))
	for _, n := range items {
		out = append(out, fmt.Sprintf("%s@%d<%s", n.Path, n.Depth, n.Via))
	}
	return out
}

// diamond-ish graph used by several tests:
//
//	a -> b, a -> c, b -> d, e -> a, f -> e
func smallGraph(t testing.TB) *index.Index {
	return graphOf(t, map[string]string{
		"a.md": wl("b", "c"), "b.md": wl("d"), "c.md": "", "d.md": "",
		"e.md": wl("a"), "f.md": wl("e"),
	})
}

func TestNeighborsDepthAndDirection(t *testing.T) {
	ix := smallGraph(t)
	cases := []struct {
		name string
		o    index.NeighborOptions
		want []string
	}{
		{"out1", index.NeighborOptions{Direction: index.DirOut}, []string{"b.md@1<a.md", "c.md@1<a.md"}},
		{"out2", index.NeighborOptions{Direction: index.DirOut, Depth: 2}, []string{"b.md@1<a.md", "c.md@1<a.md", "d.md@2<b.md"}},
		{"in1", index.NeighborOptions{Direction: index.DirIn}, []string{"e.md@1<a.md"}},
		{"in3", index.NeighborOptions{Direction: index.DirIn, Depth: 3}, []string{"e.md@1<a.md", "f.md@2<e.md"}},
		{"both1", index.NeighborOptions{}, []string{"b.md@1<a.md", "c.md@1<a.md", "e.md@1<a.md"}},
		{"both2", index.NeighborOptions{Depth: 2}, []string{"b.md@1<a.md", "c.md@1<a.md", "e.md@1<a.md", "d.md@2<b.md", "f.md@2<e.md"}},
	}
	for _, c := range cases {
		items, capped := nbr(ix, "a.md", c.o)
		if capped {
			t.Errorf("%s: capped", c.name)
		}
		if got := nbrs(items); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s = %v, want %v", c.name, got, c.want)
		}
	}
	// Forward says whether Via links to the node.
	items, _ := nbr(ix, "a.md", index.NeighborOptions{})
	for _, n := range items {
		if want := n.Path != "e.md"; n.Forward != want {
			t.Errorf("%s Forward = %v, want %v", n.Path, n.Forward, want)
		}
	}
	// The start note is found by any spelling Canonical accepts.
	if items, _ := nbr(ix, "A", index.NeighborOptions{Direction: index.DirOut}); len(items) != 2 {
		t.Errorf("Neighbors(\"A\") = %v", nbrs(items))
	}
	if items, capped := nbr(ix, "nope.md", index.NeighborOptions{}); items != nil || capped {
		t.Errorf("unknown note = %v, %v", items, capped)
	}
}

// Via is the nearest parent, and among equals the smallest path.
func TestNeighborsViaIsSmallestNearestParent(t *testing.T) {
	ix := graphOf(t, map[string]string{
		"s.md": wl("m", "n"), "m.md": wl("z"), "n.md": wl("z"), "z.md": "",
	})
	items, _ := nbr(ix, "s.md", index.NeighborOptions{Direction: index.DirOut, Depth: 2})
	want := []string{"m.md@1<s.md", "n.md@1<s.md", "z.md@2<m.md"}
	if got := nbrs(items); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func relNotes() map[string]string {
	return map[string]string{
		"a.md": "---\nrelations:\n  supersedes: \"[[b]]\"\n---\nbody " + wl("b", "c"),
		"b.md": "", "c.md": "",
		"d.md": "---\nrelations:\n  supersedes: \"[[a]]\"\n---\n",
	}
}

func TestNeighborsRelationFilter(t *testing.T) {
	ix := graphOf(t, relNotes())
	get := func(rel string, dir index.Direction) []string {
		items, _ := nbr(ix, "a.md", index.NeighborOptions{Direction: dir, Relation: rl(rel)})
		var out []string
		for _, n := range items {
			out = append(out, n.Path)
		}
		return out
	}
	if got, want := get("links_to", index.DirOut), []string{"b.md", "c.md"}; !reflect.DeepEqual(got, want) {
		t.Errorf("links_to = %v, want %v", got, want)
	}
	if got, want := get("supersedes", index.DirOut), []string{"b.md"}; !reflect.DeepEqual(got, want) {
		t.Errorf("supersedes = %v, want %v", got, want)
	}
	if got, want := get("Supersedes", index.DirBoth), []string{"b.md", "d.md"}; !reflect.DeepEqual(got, want) {
		t.Errorf("supersedes both = %v, want %v (the name is normalized, d links in)", got, want)
	}
	if got := get("no such relation", index.DirBoth); len(got) != 0 {
		t.Errorf("unknown relation = %v, want none", got)
	}
	if got := get("bad/name!", index.DirBoth); len(got) != 0 {
		t.Errorf("invalid relation = %v, want none", got)
	}
}

// links_to selects plain links only: a note reached only through a relation is
// not one of them, and a relation name selects only its own links.
func TestNeighborsLinksToExcludesTypedOnly(t *testing.T) {
	ix := graphOf(t, map[string]string{
		"a.md": "---\nrelations:\n  blocks: \"[[e]]\"\n---\n" + wl("b"),
		"b.md": "", "e.md": "",
	})
	paths := func(rel string) []string {
		items, _ := nbr(ix, "a.md", index.NeighborOptions{Direction: index.DirOut, Relation: rl(rel)})
		var out []string
		for _, n := range items {
			out = append(out, n.Path)
		}
		return out
	}
	for rel, want := range map[string][]string{"": {"b.md", "e.md"}, "links_to": {"b.md"}, "blocks": {"e.md"}, "LINKS_TO": {"b.md"}} {
		if got := paths(rel); !reflect.DeepEqual(got, want) {
			t.Errorf("relation %q = %v, want %v", rel, got, want)
		}
	}
	nodes, _, _ := exp(ix, []index.Seed{{"a.md", 1}}, index.ExpandOptions{Depth: 1, Relation: rl("links_to")})
	if len(nodes) != 2 || nodes[1].Path != "b.md" {
		t.Errorf("Expand links_to = %+v", nodes)
	}
}

func TestNeighborsMultipleRelations(t *testing.T) {
	ix := graphOf(t, relNotes())
	items, _ := nbr(ix, "a.md", index.NeighborOptions{Direction: index.DirOut})
	if len(items) != 2 || items[0].Path != "b.md" {
		t.Fatalf("items = %v", nbrs(items))
	}
	if want := []string{"links_to", "supersedes"}; !reflect.DeepEqual(items[0].Relations, want) {
		t.Errorf("b relations = %v, want %v", items[0].Relations, want)
	}
	if want := []string{"links_to"}; !reflect.DeepEqual(items[1].Relations, want) {
		t.Errorf("c relations = %v, want %v", items[1].Relations, want)
	}
}

func TestNeighborsCycleAndSelfLink(t *testing.T) {
	ix := graphOf(t, map[string]string{
		"a.md": wl("a", "b"), "b.md": wl("a", "c"), "c.md": wl("a", "b"),
	})
	items, capped := nbr(ix, "a.md", index.NeighborOptions{Depth: 10})
	if capped {
		t.Error("capped")
	}
	want := []string{"b.md@1<a.md", "c.md@1<a.md"}
	if got := nbrs(items); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v: each note once, never itself", got, want)
	}
}

func TestNeighborsGhostAndAttachmentAtDepthOne(t *testing.T) {
	ix := graphOf(t, map[string]string{
		"a.md": wl("b", "Ghost") + "![[img.png]]", "b.md": wl("Ghost2") + "![[img2.png]]",
	}, "img.png", "img2.png")
	items, _ := nbr(ix, "a.md", index.NeighborOptions{Direction: index.DirOut, Depth: 3})
	type k struct {
		p string
		n index.NodeKind
		d int
	}
	var got []k
	for _, n := range items {
		got = append(got, k{n.Path, n.Kind, n.Depth})
	}
	want := []k{{"b.md", index.NodeNote, 1}, {"img.png", index.NodeAttachment, 1}, {"ghost", index.NodeGhost, 1}}
	// Sorted by path: "b.md" < "ghost" < "img.png".
	want = []k{want[0], want[2], want[1]}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	// From b, its own ghost and attachment are depth 1, and a is reached by the
	// link in; a's ghost and attachment would be depth 2 and are left out.
	items, _ = nbr(ix, "b.md", index.NeighborOptions{Depth: 2})
	if g, want := nbrs(items), []string{"a.md@1<b.md", "ghost2@1<b.md", "img2.png@1<b.md"}; !reflect.DeepEqual(g, want) {
		t.Errorf("from b = %v, want %v", g, want)
	}
}

func hubNotes(n int) map[string]string {
	notes := map[string]string{"hub.md": "# Hub"}
	for i := 0; i < n; i++ {
		notes[fmt.Sprintf("s%06d.md", i)] = "[[hub]]"
	}
	return notes
}

func spokes() int {
	if testvault.RaceEnabled {
		return 12_000
	}
	return 50_000
}

func TestNeighborsHubBounded(t *testing.T) {
	ix := graphOf(t, hubNotes(spokes()))
	start := time.Now()
	items, capped := nbr(ix, "hub.md", index.NeighborOptions{Direction: index.DirIn, MaxVisit: 10_000})
	elapsed := time.Since(start)
	if !capped || len(items) != 10_000 {
		t.Fatalf("len = %d, capped = %v; want 10000, true", len(items), capped)
	}
	if elapsed > scale(200*time.Millisecond) {
		t.Errorf("took %v", elapsed)
	}
	// The kept notes are the smallest paths, in order.
	if items[0].Path != "s000000.md" || items[9999].Path != "s009999.md" {
		t.Errorf("first %s last %s", items[0].Path, items[9999].Path)
	}
	// Deterministic.
	again, _ := nbr(ix, "hub.md", index.NeighborOptions{Direction: index.DirIn, MaxVisit: 10_000})
	if !reflect.DeepEqual(items, again) {
		t.Error("two calls differ")
	}
	// A spoke sees the hub, and at depth 2 only the visit cap stops the rest.
	items, capped = nbr(ix, "s000000.md", index.NeighborOptions{Depth: 2, MaxVisit: 100})
	if !capped || len(items) != 100 {
		t.Errorf("depth 2 from a spoke: len = %d, capped = %v", len(items), capped)
	}
}

func TestNeighborsChainDepthIsIterative(t *testing.T) {
	const n = 10_000
	notes := map[string]string{}
	for i := 0; i < n; i++ {
		body := ""
		if i+1 < n {
			body = wl(fmt.Sprintf("c%05d", i+1))
		}
		notes[fmt.Sprintf("c%05d.md", i)] = body
	}
	ix := graphOf(t, notes)
	items, capped := nbr(ix, "c00000.md", index.NeighborOptions{Direction: index.DirOut, Depth: 10_000})
	// Depth is clamped to MaxNeighborDepth, so a deep request cannot walk the whole chain.
	if capped || len(items) != index.MaxNeighborDepth {
		t.Errorf("len = %d, capped = %v", len(items), capped)
	}
}

func pathStr(r index.PathResult) string {
	if !r.Found {
		return "!" + r.Reason
	}
	if len(r.Steps) == 0 {
		return "(none)"
	}
	parts := []string{r.Steps[0].From}
	for _, s := range r.Steps {
		arrow := "->"
		if !s.Forward {
			arrow = "<-"
		}
		if s.Relation != index.RelLinksTo {
			arrow += "[" + s.Relation + "]"
		}
		parts = append(parts, arrow, s.To)
	}
	return strings.Join(parts, " ")
}

func TestShortestPath(t *testing.T) {
	ix := graphOf(t, map[string]string{
		"a.md": wl("b"), "c.md": wl("b"), "b.md": "", "x.md": "", "y.md": wl("x"),
		"p.md": wl("q"), "q.md": wl("r"), "r.md": wl("s"), "s.md": "",
	})
	cases := []struct {
		name     string
		from, to string
		o        index.PathOptions
		want     string
	}{
		{"undirected", "a.md", "c.md", index.PathOptions{}, "a.md -> b.md <- c.md"},
		{"directed has no path", "a.md", "c.md", index.PathOptions{Directed: true}, "!disconnected"},
		{"directed forward", "a.md", "b.md", index.PathOptions{Directed: true}, "a.md -> b.md"},
		{"directed backwards", "b.md", "a.md", index.PathOptions{Directed: true}, "!disconnected"},
		{"undirected backwards", "b.md", "a.md", index.PathOptions{}, "b.md <- a.md"},
		{"disconnected", "a.md", "x.md", index.PathOptions{}, "!disconnected"},
		{"same note", "a.md", "a.md", index.PathOptions{}, "(none)"},
		{"within depth", "p.md", "s.md", index.PathOptions{MaxDepth: 3}, "p.md -> q.md -> r.md -> s.md"},
		{"too deep", "p.md", "s.md", index.PathOptions{MaxDepth: 2}, "!no_path_within_depth"},
		{"visit limit", "p.md", "s.md", index.PathOptions{MaxVisit: 2}, "!search_limit_reached"},
		{"unknown from", "nope.md", "a.md", index.PathOptions{}, "!unknown_note"},
		{"ghost endpoint", "a.md", "ghost", index.PathOptions{}, "!unknown_note"},
	}
	for _, c := range cases {
		r := ix.ShortestPath(c.from, c.to, c.o)
		if got := pathStr(r); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
		if c.want == "(none)" && (!r.Found || len(r.Steps) != 0) {
			t.Errorf("%s: from == to must be found with no steps: %+v", c.name, r)
		}
	}
}

func TestShortestPathTiesAreStable(t *testing.T) {
	// Two shortest paths a-m-z and a-n-z, and at depth 3 four through y1..y2.
	ix := graphOf(t, map[string]string{
		"a.md": wl("n", "m"), "m.md": wl("z"), "n.md": wl("z"), "z.md": "",
		"s.md": wl("t2", "t1"), "t1.md": wl("u"), "t2.md": wl("u"), "u.md": wl("e"), "e.md": "",
	})
	for i := 0; i < 20; i++ {
		if got := pathStr(ix.ShortestPath("a.md", "z.md", index.PathOptions{})); got != "a.md -> m.md -> z.md" {
			t.Fatalf("run %d: %s", i, got)
		}
		if got := pathStr(ix.ShortestPath("z.md", "a.md", index.PathOptions{})); got != "z.md <- m.md <- a.md" {
			t.Fatalf("run %d reversed: %s", i, got)
		}
		if got := pathStr(ix.ShortestPath("s.md", "e.md", index.PathOptions{})); got != "s.md -> t1.md -> u.md -> e.md" {
			t.Fatalf("run %d deep: %s", i, got)
		}
	}
}

func TestShortestPathRelationFilter(t *testing.T) {
	ix := graphOf(t, map[string]string{
		"a.md": "---\nrelations:\n  supersedes: \"[[c]]\"\n---\n" + wl("b"),
		"b.md": "",
		"c.md": "---\nrelations:\n  supersedes: \"[[b]]\"\n---\n",
	})
	if got := pathStr(ix.ShortestPath("a.md", "b.md", index.PathOptions{})); got != "a.md -> b.md" {
		t.Errorf("unfiltered = %s", got)
	}
	if got := pathStr(ix.ShortestPath("a.md", "b.md", index.PathOptions{Relation: rl("supersedes")})); got != "a.md ->[supersedes] c.md ->[supersedes] b.md" {
		t.Errorf("supersedes = %s", got)
	}
	if got := pathStr(ix.ShortestPath("a.md", "b.md", index.PathOptions{Relation: rl("links_to")})); got != "a.md -> b.md" {
		t.Errorf("links_to = %s", got)
	}
	if got := pathStr(ix.ShortestPath("a.md", "b.md", index.PathOptions{Relation: rl("blocks")})); got != "!disconnected" {
		t.Errorf("blocks = %s", got)
	}
}

// A step between two notes joined by a plain and a typed link is described by
// the typed one, and a link out beats a link in.
func TestShortestPathStepDescription(t *testing.T) {
	ix := graphOf(t, map[string]string{
		"a.md": "---\nrelations:\n  blocks: \"[[b]]\"\n---\n" + wl("b"),
		"b.md": wl("a"),
	})
	r := ix.ShortestPath("a.md", "b.md", index.PathOptions{})
	if got := pathStr(r); got != "a.md ->[blocks] b.md" {
		t.Errorf("a to b = %s", got)
	}
	r = ix.ShortestPath("b.md", "a.md", index.PathOptions{})
	if got := pathStr(r); got != "b.md <-[blocks] a.md" {
		// The typed link (a to b) outranks the plain forward link (b to a).
		t.Errorf("b to a = %s", got)
	}
}

func TestShortestPathLongChainIsIterative(t *testing.T) {
	const n = 10_000
	notes := map[string]string{}
	for i := 0; i < n; i++ {
		body := ""
		if i+1 < n {
			body = wl(fmt.Sprintf("c%05d", i+1))
		}
		notes[fmt.Sprintf("c%05d.md", i)] = body
	}
	ix := graphOf(t, notes)
	start := time.Now()
	r := ix.ShortestPath("c00000.md", fmt.Sprintf("c%05d.md", n-1), index.PathOptions{MaxDepth: n, Directed: true})
	if elapsed := time.Since(start); elapsed > scale(time.Second) {
		t.Errorf("took %v", elapsed)
	}
	if !r.Found || len(r.Steps) != n-1 {
		t.Fatalf("found = %v, steps = %d", r.Found, len(r.Steps))
	}
	if s := r.Steps[0]; s.From != "c00000.md" || s.To != "c00001.md" || !s.Forward {
		t.Errorf("first step = %+v", s)
	}
	// The default depth stops a long search.
	if got := ix.ShortestPath("c00000.md", fmt.Sprintf("c%05d.md", n-1), index.PathOptions{}); got.Reason != index.ReasonNoPathWithinDepth {
		t.Errorf("default depth: %+v", got.Reason)
	}
	// The visit limit stops a search that the depth would allow.
	if got := ix.ShortestPath("c00000.md", fmt.Sprintf("c%05d.md", n-1), index.PathOptions{MaxDepth: n, MaxVisit: 500}); got.Reason != index.ReasonSearchLimit || got.Visited > 500 {
		t.Errorf("visit limit: reason %q visited %d", got.Reason, got.Visited)
	}
}

func TestShortestPathHubBounded(t *testing.T) {
	ix := graphOf(t, hubNotes(spokes()))
	start := time.Now()
	// Two spokes meet at the hub: found in two steps without walking every spoke.
	r := ix.ShortestPath("s000001.md", "s000002.md", index.PathOptions{})
	if got := pathStr(r); got != "s000001.md -> hub.md <- s000002.md" {
		t.Errorf("got %s", got)
	}
	// A target that is not there is cut by the visit limit.
	notes := hubNotes(spokes())
	notes["island.md"] = ""
	ix = graphOf(t, notes)
	r = ix.ShortestPath("s000001.md", "island.md", index.PathOptions{MaxVisit: 1_000})
	if r.Reason != index.ReasonSearchLimit || r.Visited > 1_000 {
		t.Errorf("reason %q visited %d", r.Reason, r.Visited)
	}
	if elapsed := time.Since(start); elapsed > scale(2*time.Second) {
		t.Errorf("took %v", elapsed)
	}
}

func TestExpandBudgetOrderInputs(t *testing.T) {
	// s1 (score 2) and s2 (score 1) are seeds; s1 -> x (plain), x -> y (typed).
	ix := graphOf(t, map[string]string{
		"s1.md": wl("x"), "s2.md": "",
		"x.md": "---\nrelations:\n  blocks: \"[[y]]\"\n---\n", "y.md": "",
	})
	nodes, edges, visited := exp(ix, []index.Seed{{"s2.md", 1}, {"s1.md", 2}}, index.ExpandOptions{Depth: 3})
	var got []string
	for _, n := range nodes {
		got = append(got, fmt.Sprintf("%s d%d %.2f", n.Path, n.Depth, n.Score))
	}
	want := []string{"s1.md d0 2.00", "s2.md d0 1.00", "x.md d1 1.00", "y.md d2 0.60"}
	if !reflect.DeepEqual(got, want) || visited != 4 {
		t.Errorf("nodes = %v (visited %d), want %v", got, visited, want)
	}
	if x := nodes[2]; x.Via != "s1.md" || !x.Forward || x.Relation != index.RelLinksTo {
		t.Errorf("x = %+v", x)
	}
	if y := nodes[3]; y.Via != "x.md" || !y.Forward || y.Relation != "blocks" {
		t.Errorf("y = %+v", y)
	}
	if len(edges) != 2 || edges[0].From != "s1.md" || edges[1].Rel != "blocks" {
		t.Errorf("edges = %+v", edges)
	}
}

func TestExpandSeedsAreDedupedAndCanonical(t *testing.T) {
	ix := smallGraph(t)
	nodes, _, _ := exp(ix, []index.Seed{{"A", 1}, {"a.md", 5}, {"nope.md", 9}, {"f.md", 0.5}}, index.ExpandOptions{Depth: 1, Direction: index.DirOut})
	var got []string
	for _, n := range nodes {
		got = append(got, n.Path)
	}
	if want := []string{"a.md", "f.md", "b.md", "c.md", "e.md"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if nodes[0].Score != 1 {
		t.Errorf("the first spelling of a seed wins: score %v", nodes[0].Score)
	}
}

func TestExpandFanOutRanking(t *testing.T) {
	notes := map[string]string{"seed.md": ""}
	var names []string
	for i := 0; i < 30; i++ {
		n := fmt.Sprintf("n%02d", i)
		names = append(names, n)
		notes[n+".md"] = ""
	}
	notes["seed.md"] = wl(names...)
	// n29 has the best score, n10 and n11 are linked by 2 and 1 other notes.
	notes["w1.md"] = wl("n10", "n11")
	notes["w2.md"] = wl("n10")
	ix := graphOf(t, notes)
	scores := map[string]float64{"n29.md": 9}
	nodes, edges, _ := exp(ix, []index.Seed{{"seed.md", 1}}, index.ExpandOptions{Depth: 1, FanOut: 4, Direction: index.DirOut, Scores: scores})
	var got []string
	for _, n := range nodes[1:] {
		got = append(got, n.Path)
	}
	// The best four by score, then incoming edges (n10: 3, n11: 2), then path
	// are kept; the result is listed by path because their own scores are equal.
	if want := []string{"n00.md", "n10.md", "n11.md", "n29.md"}; !reflect.DeepEqual(got, want) {
		t.Errorf("picked %v, want %v", got, want)
	}
	if nodes[0].More != 26 {
		t.Errorf("More = %d, want 26", nodes[0].More)
	}
	if len(edges) != 4 {
		t.Errorf("edges = %d, want 4", len(edges))
	}
	for _, n := range nodes[1:] {
		if n.More != 0 {
			t.Errorf("%s at the last depth has More %d", n.Path, n.More)
		}
	}
}

func TestExpandHubFanOutAndMaxVisit(t *testing.T) {
	ix := graphOf(t, hubNotes(spokes()))
	start := time.Now()
	nodes, edges, visited := exp(ix, []index.Seed{{"hub.md", 1}}, index.ExpandOptions{Depth: 2, FanOut: 20})
	if elapsed := time.Since(start); elapsed > scale(500*time.Millisecond) {
		t.Errorf("took %v", elapsed)
	}
	// hub -> 20 spokes; each spoke's only neighbor is the hub.
	if visited != 21 || len(nodes) != 21 || len(edges) != 20 {
		t.Errorf("visited %d, nodes %d, edges %d; want 21, 21, 20", visited, len(nodes), len(edges))
	}
	if nodes[0].More != spokes()-20 {
		t.Errorf("hub More = %d, want %d", nodes[0].More, spokes()-20)
	}
	// MaxVisit is a hard limit, seeds included.
	nodes, _, visited = exp(ix, []index.Seed{{"hub.md", 1}}, index.ExpandOptions{Depth: 2, FanOut: 500, MaxVisit: 50})
	if visited != 50 || len(nodes) != 50 {
		t.Errorf("visited %d, want 50", visited)
	}
	var seeds []index.Seed
	for i := 0; i < 300; i++ {
		seeds = append(seeds, index.Seed{Path: fmt.Sprintf("s%06d.md", i), Score: float64(i)})
	}
	res := ix.Expand(seeds, index.ExpandOptions{MaxVisit: 100, Depth: 1})
	var firstSeeds []string
	for _, n := range res.Nodes {
		if n.Depth == 0 {
			firstSeeds = append(firstSeeds, n.Path)
		}
	}
	if len(firstSeeds) != index.MaxExpandSeeds || firstSeeds[0] != "s000299.md" || firstSeeds[index.MaxExpandSeeds-1] != "s000275.md" || !res.VisitCapped {
		t.Errorf("seeds are capped at %d, best first: got %d, first %s, capped %v", index.MaxExpandSeeds, len(firstSeeds), firstSeeds[0], res.VisitCapped)
	}
}

func cliqueNotes(n int) map[string]string {
	notes := map[string]string{}
	for i := 0; i < n; i++ {
		var others []string
		for j := 0; j < n; j++ {
			if j != i {
				others = append(others, fmt.Sprintf("q%03d", j))
			}
		}
		notes[fmt.Sprintf("q%03d.md", i)] = wl(others...)
	}
	return notes
}

func TestExpandCliqueIsBounded(t *testing.T) {
	const n, fan = 300, 20
	ix := graphOf(t, cliqueNotes(n))
	start := time.Now()
	res := ix.Expand([]index.Seed{{"q000.md", 1}}, index.ExpandOptions{Depth: 3, FanOut: fan})
	if elapsed := time.Since(start); elapsed > scale(time.Second) {
		t.Errorf("took %v", elapsed)
	}
	if len(res.Nodes) > n {
		t.Errorf("%d nodes", len(res.Nodes))
	}
	if len(res.Edges) > 10_000 || len(res.Edges) >= n*(n-1) {
		t.Errorf("edges = %d", len(res.Edges))
	}
	if res.Scanned > 100_000 {
		t.Errorf("scanned %d edges, the budget is 100,000", res.Scanned)
	}
	for _, nd := range res.Nodes {
		switch {
		case nd.Path == "q000.md" && nd.More != n-1-fan:
			t.Errorf("seed More = %d, want %d", nd.More, n-1-fan)
		case nd.Depth == 3 && nd.More != 0:
			t.Errorf("%s at the last depth has More %d", nd.Path, nd.More)
		}
	}
	// Every edge joins two returned nodes.
	have := map[string]bool{}
	for _, nd := range res.Nodes {
		have[nd.Path] = true
	}
	for _, e := range res.Edges {
		if !have[e.From] || !have[e.To] {
			t.Fatalf("edge %s -> %s leaves the result", e.From, e.To)
		}
	}
}

func TestExpandIncludeTags(t *testing.T) {
	notes := map[string]string{
		"seed.md":  "---\ntags: [big, small]\n---\n",
		"alone.md": "no tags",
	}
	for i := 0; i < 30; i++ { // "big" is held by 31 notes: too common to link
		notes[fmt.Sprintf("big%02d.md", i)] = "---\ntags: [big]\n---\n"
	}
	for i := 0; i < 5; i++ { // "small" is held by 6
		notes[fmt.Sprintf("sm%d.md", i)] = "---\ntags: [small]\n---\n"
	}
	ix := graphOf(t, notes)
	nodes, edges, _ := exp(ix, []index.Seed{{"seed.md", 1}}, index.ExpandOptions{Depth: 1})
	if len(nodes) != 1 || len(edges) != 0 {
		t.Fatalf("tag hops are off by default: %d nodes", len(nodes))
	}
	nodes, edges, _ = exp(ix, []index.Seed{{"seed.md", 1}}, index.ExpandOptions{Depth: 1, IncludeTags: true})
	var got []string
	for _, n := range nodes[1:] {
		if n.ViaTag != "small" || n.Relation != "" || n.Via != "seed.md" || n.Depth != 1 || n.Forward {
			t.Errorf("node = %+v", n)
		}
		if n.Score != index.TagHopFactor {
			t.Errorf("score = %v", n.Score)
		}
		got = append(got, n.Path)
	}
	if want := []string{"sm0.md", "sm1.md", "sm2.md"}; !reflect.DeepEqual(got, want) {
		t.Errorf("tag hops = %v, want the first 3 of the rare tag", got)
	}
	if len(edges) != 0 {
		t.Errorf("a tag hop has no edge: %v", edges)
	}
	// With 25 holders the tag still links; with 26 it does not.
	for i := 5; i < 24; i++ {
		notes[fmt.Sprintf("sm%d.md", i)] = "---\ntags: [small]\n---\n"
	}
	nodes, _, _ = exp(graphOf(t, notes), []index.Seed{{"seed.md", 1}}, index.ExpandOptions{Depth: 1, IncludeTags: true})
	if len(nodes) != 4 {
		t.Errorf("25 holders: %d nodes, want 4", len(nodes))
	}
	notes["sm99.md"] = "---\ntags: [small]\n---\n"
	nodes, _, _ = exp(graphOf(t, notes), []index.Seed{{"seed.md", 1}}, index.ExpandOptions{Depth: 1, IncludeTags: true})
	if len(nodes) != 1 {
		t.Errorf("26 holders: %d nodes, want 1", len(nodes))
	}
}

func TestExpandRelationAndDepth(t *testing.T) {
	ix := graphOf(t, relNotes())
	nodes, _, _ := exp(ix, []index.Seed{{"a.md", 1}}, index.ExpandOptions{Depth: 1, Direction: index.DirOut, Relation: rl("supersedes")})
	if len(nodes) != 2 || nodes[1].Path != "b.md" || nodes[1].Relation != "supersedes" || nodes[1].Score != index.TypedHopFactor {
		t.Errorf("nodes = %+v", nodes)
	}
	nodes, _, _ = exp(ix, []index.Seed{{"a.md", 1}}, index.ExpandOptions{Depth: 1, Direction: index.DirOut})
	// b has a plain and a typed link: the typed one describes and scores it.
	if len(nodes) != 3 || nodes[1].Path != "b.md" || nodes[1].Relation != "supersedes" || nodes[2].Score != index.PlainHopFactor {
		t.Errorf("nodes = %+v", nodes)
	}
	// Depth limits the walk.
	chain := graphOf(t, map[string]string{"a.md": wl("b"), "b.md": wl("c"), "c.md": wl("d"), "d.md": ""})
	for depth, want := range map[int]int{1: 2, 2: 3, 3: 4} {
		nodes, _, _ = exp(chain, []index.Seed{{"a.md", 1}}, index.ExpandOptions{Depth: depth, Direction: index.DirOut})
		if len(nodes) != want {
			t.Errorf("depth %d: %d nodes, want %d", depth, len(nodes), want)
		}
	}
}

func TestExpandIsDeterministic(t *testing.T) {
	ix := graphOf(t, cliqueNotes(40))
	first, firstEdges, _ := exp(ix, []index.Seed{{"q003.md", 1}, {"q007.md", 1}}, index.ExpandOptions{Depth: 2, FanOut: 5})
	for i := 0; i < 20; i++ {
		got, edges, _ := exp(ix, []index.Seed{{"q003.md", 1}, {"q007.md", 1}}, index.ExpandOptions{Depth: 2, FanOut: 5})
		if !reflect.DeepEqual(got, first) || !reflect.DeepEqual(edges, firstEdges) {
			t.Fatalf("run %d differs", i)
		}
	}
}

// Self-links, cycles, ghosts and attachments never make a traversal loop,
// return a node twice or list a non-note.
func TestTraversalsOnOddGraphs(t *testing.T) {
	ix := graphOf(t, map[string]string{
		"self.md": wl("self", "Ghost") + "![[p.png]]",
		"ca.md":   wl("cb"), "cb.md": wl("ca"),
	}, "p.png")
	nodes, edges, _ := exp(ix, []index.Seed{{"self.md", 1}, {"ca.md", 1}}, index.ExpandOptions{Depth: 5})
	if len(nodes) != 3 || len(edges) != 2 {
		t.Errorf("nodes %v edges %v", nodes, edges)
	}
	if got := pathStr(ix.ShortestPath("ca.md", "cb.md", index.PathOptions{})); got != "ca.md -> cb.md" {
		t.Errorf("cycle path = %s", got)
	}
	if got := pathStr(ix.ShortestPath("self.md", "cb.md", index.PathOptions{})); got != "!disconnected" {
		t.Errorf("self to cycle = %s", got)
	}
}

// The adversarial shapes together, each with a generous time limit: none of
// them may take long however the work is bounded.
func TestTraversalCostOnHostileGraphs(t *testing.T) {
	notes := hubNotes(spokes())
	for k, v := range cliqueNotes(300) {
		notes[k] = v
	}
	for i := 0; i < 5_000; i++ {
		body := ""
		if i+1 < 5_000 {
			body = wl(fmt.Sprintf("ch%05d", i+1))
		}
		notes[fmt.Sprintf("ch%05d.md", i)] = body
	}
	ix := graphOf(t, notes)
	limit := scale(time.Second)
	check := func(name string, f func()) {
		start := time.Now()
		f()
		if d := time.Since(start); d > limit {
			t.Errorf("%s took %v, limit %v", name, d, limit)
		}
	}
	check("neighbors hub both depth 3", func() {
		items, capped := nbr(ix, "hub.md", index.NeighborOptions{Depth: 3, MaxVisit: 10_000})
		if len(items) != 10_000 || !capped {
			t.Errorf("len %d capped %v", len(items), capped)
		}
	})
	check("neighbors clique depth 3", func() {
		items, _ := nbr(ix, "q000.md", index.NeighborOptions{Depth: 3})
		if len(items) != 299 {
			t.Errorf("len %d", len(items))
		}
	})
	check("path hub to chain end (disconnected)", func() {
		if r := ix.ShortestPath("hub.md", "ch04999.md", index.PathOptions{MaxDepth: 10}); r.Found || r.Visited > 20_000 {
			t.Errorf("%+v", r.Reason)
		}
	})
	check("path along the chain", func() {
		if r := ix.ShortestPath("ch00000.md", "ch00009.md", index.PathOptions{Directed: true, MaxDepth: 20}); !r.Found || len(r.Steps) != 9 {
			t.Errorf("%+v", r)
		}
	})
	check("expand from hub, clique and chain", func() {
		nodes, edges, _ := exp(ix, []index.Seed{{"hub.md", 3}, {"q001.md", 2}, {"ch00000.md", 1}}, index.ExpandOptions{Depth: 3, IncludeTags: true})
		if len(nodes) > 2000 || len(edges) > 2000*20*2 {
			t.Errorf("nodes %d edges %d", len(nodes), len(edges))
		}
	})
}
