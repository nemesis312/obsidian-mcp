package index_test

import (
	"fmt"
	"math"
	"math/rand"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
)

// measure runs f and returns the time it took and the bytes it allocated.
func measure(f func()) (time.Duration, uint64) {
	runtime.GC()
	var a, b runtime.MemStats
	runtime.ReadMemStats(&a)
	start := time.Now()
	f()
	d := time.Since(start)
	runtime.ReadMemStats(&b)
	return d, b.TotalAlloc - a.TotalAlloc
}

// bigHub is the degree of the hub that must exceed MaxVisit.
func bigHub() (spokes, maxVisit int) {
	if testvaultRace() {
		return 12_000, 5_000
	}
	return 30_000, 0 // the default, 20,000
}

func TestShortestPathFindsNearTargetsBehindAHub(t *testing.T) {
	n, maxVisit := bigHub()
	ix := graphOf(t, hubNotes(n))
	last := fmt.Sprintf("s%06d.md", n-1)
	for _, c := range []struct {
		from, to string
		steps    int
	}{
		{"hub.md", last, 1}, {last, "hub.md", 1},
		{"s000001.md", last, 2}, {last, "s000001.md", 2}, {"s000000.md", last, 2},
	} {
		for _, directed := range []bool{false, true} {
			r := ix.ShortestPath(c.from, c.to, index.PathOptions{Directed: directed, MaxVisit: maxVisit})
			if directed && c.to != "hub.md" && c.from != "hub.md" {
				// Spokes only link the hub: a directed path through it needs a link out of it.
				if r.Found {
					t.Errorf("directed %s -> %s found", c.from, c.to)
				}
				continue
			}
			if directed && c.from == "hub.md" {
				if r.Found {
					t.Errorf("directed hub -> spoke found: spokes are not linked by the hub")
				}
				continue
			}
			if !r.Found || len(r.Steps) != c.steps {
				t.Errorf("%s -> %s (directed %v): found %v, steps %d, reason %q, visited %d", c.from, c.to, directed, r.Found, len(r.Steps), r.Reason, r.Visited)
			}
		}
	}
}

// A target no search can reach still reports the limit, with the work bounded.
func TestShortestPathHubLimitIsReported(t *testing.T) {
	n, _ := bigHub()
	notes := hubNotes(n)
	notes["island.md"] = ""
	ix := graphOf(t, notes)
	r := ix.ShortestPath("s000001.md", "island.md", index.PathOptions{MaxVisit: 1_000})
	if r.Found || r.Reason != index.ReasonSearchLimit || r.Visited > 1_000 {
		t.Errorf("%+v", r)
	}
}

// reference is a brute-force model of a path search over a small graph.
type reference struct {
	out, in map[int][]int
}

func (r reference) dist(from int, directed bool, n int) []int {
	d := make([]int, n)
	for i := range d {
		d[i] = -1
	}
	d[from] = 0
	q := []int{from}
	for len(q) > 0 {
		u := q[0]
		q = q[1:]
		next := append([]int(nil), r.out[u]...)
		if !directed {
			next = append(next, r.in[u]...)
		}
		for _, v := range next {
			if d[v] < 0 {
				d[v] = d[u] + 1
				q = append(q, v)
			}
		}
	}
	return d
}

// The verdict of every pair of notes on random graphs equals a brute-force
// search: found with the right length, and for the rest the right reason.
func TestShortestPathVerdictsMatchBruteForce(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	reasons := map[string]int{}
	for g := 0; g < 60; g++ {
		n := 6 + rng.Intn(8)
		density := 0.05 + rng.Float64()*0.2
		notes := map[string]string{}
		ref := reference{out: map[int][]int{}, in: map[int][]int{}}
		for u := 0; u < n; u++ {
			var targets []string
			for v := 0; v < n; v++ {
				if u != v && rng.Float64() < density {
					targets = append(targets, fmt.Sprintf("v%02d", v))
					ref.out[u] = append(ref.out[u], v)
					ref.in[v] = append(ref.in[v], u)
				}
			}
			notes[fmt.Sprintf("v%02d.md", u)] = wl(targets...)
		}
		ix := graphOf(t, notes)
		for _, directed := range []bool{false, true} {
			for from := 0; from < n; from++ {
				d := ref.dist(from, directed, n)
				ecc := 0
				for _, x := range d {
					ecc = max(ecc, x)
				}
				for to := 0; to < n; to++ {
					for maxDepth := 1; maxDepth <= 5; maxDepth++ {
						r := ix.ShortestPath(fmt.Sprintf("v%02d.md", from), fmt.Sprintf("v%02d.md", to), index.PathOptions{Directed: directed, MaxDepth: maxDepth})
						switch {
						case d[to] >= 0 && d[to] <= maxDepth:
							if !r.Found || len(r.Steps) != d[to] {
								t.Fatalf("graph %d %d->%d directed %v depth %d: found %v, %d steps, want %d", g, from, to, directed, maxDepth, r.Found, len(r.Steps), d[to])
							}
							for _, s := range r.Steps {
								if s.Forward != true && directed {
									t.Fatalf("a directed path goes backwards: %+v", s)
								}
							}
						case ecc > maxDepth:
							reasons[r.Reason]++
							if r.Found || r.Reason != index.ReasonNoPathWithinDepth {
								t.Fatalf("graph %d %d->%d directed %v depth %d: %+v, want no_path_within_depth (notes beyond the depth exist)", g, from, to, directed, maxDepth, r)
							}
						default:
							reasons[r.Reason]++
							if r.Found || r.Reason != index.ReasonDisconnected {
								t.Fatalf("graph %d %d->%d directed %v depth %d: %+v, want disconnected (the search ran out of notes)", g, from, to, directed, maxDepth, r)
							}
						}
					}
				}
			}
		}
	}
	if reasons[index.ReasonDisconnected] < 1000 || reasons[index.ReasonNoPathWithinDepth] < 1000 {
		t.Errorf("the random graphs did not exercise both reasons: %v", reasons)
	}
}

// The smallest case: A links B, the component ends exactly at MaxDepth.
func TestShortestPathComponentEndingAtMaxDepthIsDisconnected(t *testing.T) {
	ix := graphOf(t, map[string]string{"a.md": wl("b"), "b.md": "", "x.md": ""})
	if r := ix.ShortestPath("a.md", "x.md", index.PathOptions{MaxDepth: 1}); r.Reason != index.ReasonDisconnected {
		t.Errorf("reason = %q, want disconnected", r.Reason)
	}
	if r := ix.ShortestPath("a.md", "x.md", index.PathOptions{MaxDepth: 1, Directed: true}); r.Reason != index.ReasonDisconnected {
		t.Errorf("directed reason = %q", r.Reason)
	}
	long := graphOf(t, map[string]string{"a.md": wl("b"), "b.md": wl("c"), "c.md": "", "x.md": ""})
	if r := long.ShortestPath("a.md", "x.md", index.PathOptions{MaxDepth: 1}); r.Reason != index.ReasonNoPathWithinDepth {
		t.Errorf("reason = %q, want no_path_within_depth", r.Reason)
	}
}

func TestShortestPathUnknownEndpointsSayWhatTheyAre(t *testing.T) {
	ix := graphOf(t, map[string]string{"a.md": wl("Ghost") + "![[p.png]]", "b.md": ""}, "p.png")
	for _, c := range []struct {
		from, to   string
		fromK, toK index.EndpointKind
		fromS, toS string
	}{
		{"a.md", "Ghost", index.EndpointNote, index.EndpointGhost, "note", "unresolved link target"},
		{"p.png", "b.md", index.EndpointAttachment, index.EndpointNote, "attachment", "note"},
		{"nope.md", "Ghost", index.EndpointMissing, index.EndpointGhost, "missing", "unresolved link target"},
		{"a.md", "", index.EndpointNote, index.EndpointMissing, "note", "missing"},
	} {
		r := ix.ShortestPath(c.from, c.to, index.PathOptions{})
		if r.Found || r.Reason != index.ReasonUnknownNote || r.FromKind != c.fromK || r.ToKind != c.toK ||
			r.FromKind.String() != c.fromS || r.ToKind.String() != c.toS {
			t.Errorf("%q -> %q: %+v", c.from, c.to, r)
		}
	}
}

func TestExpandNaNScoresAreZero(t *testing.T) {
	notes := map[string]string{"seed.md": wl("n0", "n1", "n2", "n3"), "n0.md": "", "n1.md": "", "n2.md": "", "n3.md": ""}
	ix := graphOf(t, notes)
	nan := math.NaN()
	o := index.ExpandOptions{Depth: 1, FanOut: 2, Direction: index.DirOut, Scores: map[string]float64{"n3.md": nan, "n2.md": 1}, DefaultScore: nan}
	var first []string
	for i := 0; i < 20; i++ {
		res := ix.Expand([]index.Seed{{"seed.md", nan}}, o)
		var got []string
		for _, n := range res.Nodes {
			got = append(got, n.Path)
		}
		if i == 0 {
			first = got
		} else if !reflect.DeepEqual(got, first) {
			t.Fatalf("run %d: %v, first %v", i, got, first)
		}
		if res.Nodes[0].Score != 0 {
			t.Fatalf("a NaN seed score is %v, want 0", res.Nodes[0].Score)
		}
	}
	// n2 scores 1; the NaN ones count 0 like the default, so ties break by path.
	if want := []string{"seed.md", "n0.md", "n2.md"}; !reflect.DeepEqual(first, want) {
		t.Errorf("nodes = %v, want %v", first, want)
	}
	// DefaultScore ranks the notes absent from the map.
	res := ix.Expand([]index.Seed{{"seed.md", 1}}, index.ExpandOptions{Depth: 1, FanOut: 1, Direction: index.DirOut, Scores: map[string]float64{"n0.md": 1}, DefaultScore: 5})
	if res.Nodes[1].Path != "n1.md" {
		t.Errorf("picked %s, want n1 (the default 5 beats n0's 1)", res.Nodes[1].Path)
	}
}

func TestExpandReportsTruncationAndKeepsEdgesInside(t *testing.T) {
	ix := graphOf(t, hubNotes(10))
	res := ix.Expand([]index.Seed{{"hub.md", 1}}, index.ExpandOptions{Depth: 1, MaxVisit: 4})
	if len(res.Nodes) != 4 || !res.VisitCapped || res.ScanCapped || !res.Truncated() {
		t.Fatalf("nodes %d, visit capped %v, scan capped %v", len(res.Nodes), res.VisitCapped, res.ScanCapped)
	}
	if res.Nodes[0].More != 7 {
		t.Errorf("hub More = %d, want the 7 neighbors that were left out", res.Nodes[0].More)
	}
	have := map[string]bool{}
	for _, n := range res.Nodes {
		have[n.Path] = true
	}
	if len(res.Edges) != 3 {
		t.Errorf("edges = %d, want 3", len(res.Edges))
	}
	for _, e := range res.Edges {
		if !have[e.From] || !have[e.To] {
			t.Errorf("edge %s -> %s leaves the returned nodes", e.From, e.To)
		}
	}
	// Without a cap nothing is flagged.
	if res := ix.Expand([]index.Seed{{"hub.md", 1}}, index.ExpandOptions{Depth: 1}); res.Truncated() || res.Nodes[0].More != 0 || len(res.Edges) != 10 {
		t.Errorf("uncapped: %+v", res)
	}
}

func TestExpandFanOutIsNotSpentOnReachedNotes(t *testing.T) {
	// s -> x, x -> s and y. From x the best ranked neighbor by path is s, which
	// is reached: the only slot must go to y.
	ix := graphOf(t, map[string]string{"s.md": wl("x"), "x.md": wl("s", "y"), "y.md": ""})
	res := ix.Expand([]index.Seed{{"s.md", 1}}, index.ExpandOptions{Depth: 3, FanOut: 1})
	var got []string
	for _, n := range res.Nodes {
		got = append(got, n.Path)
	}
	if want := []string{"s.md", "x.md", "y.md"}; !reflect.DeepEqual(got, want) {
		t.Errorf("nodes = %v, want %v", got, want)
	}
	if len(res.Edges) != 3 {
		t.Errorf("edges = %v: the link back to the reached seed is kept", res.Edges)
	}
	// More counts only the notes that were not reached.
	notes := map[string]string{"c.md": wl("r1", "r2", "r3", "u1", "u2", "u3", "u4", "u5"), "r1.md": "", "r2.md": "", "r3.md": "",
		"u1.md": "", "u2.md": "", "u3.md": "", "u4.md": "", "u5.md": ""}
	res = graphOf(t, notes).Expand([]index.Seed{{"c.md", 1}, {"r1.md", 1}, {"r2.md", 1}, {"r3.md", 1}}, index.ExpandOptions{Depth: 1, FanOut: 2})
	for _, n := range res.Nodes {
		if n.Path == "c.md" && n.More != 3 {
			t.Errorf("More = %d, want 3 (5 unreached, 2 followed; the 3 reached ones are not counted)", n.More)
		}
	}
}

// Two relations to the same note are two edges and one neighbor.
func TestExpandCountsANeighborOnceWhateverTheEdges(t *testing.T) {
	ix := graphOf(t, map[string]string{
		"a.md": "---\nrelations:\n  blocks: \"[[b]]\"\n  supersedes: \"[[b]]\"\n---\n",
		"b.md": "",
		"c.md": "---\nrelations:\n  blocks: \"[[a]]\"\n---\n" + wl("a"),
	})
	res := ix.Expand([]index.Seed{{"a.md", 1}}, index.ExpandOptions{Depth: 1, FanOut: 1, Direction: index.DirOut})
	if len(res.Nodes) != 2 || res.Nodes[0].More != 0 || len(res.Edges) != 2 {
		t.Errorf("nodes %+v edges %d", res.Nodes, len(res.Edges))
	}
	// Both directions: c links a twice and a links b twice: two neighbors.
	res = ix.Expand([]index.Seed{{"a.md", 1}}, index.ExpandOptions{Depth: 1, FanOut: 1})
	if len(res.Nodes) != 2 || res.Nodes[0].More != 1 {
		t.Errorf("both directions: nodes %d, More %d, want 2 and 1", len(res.Nodes), res.Nodes[0].More)
	}
}

func TestExpandSelfLinksAreNotEdges(t *testing.T) {
	ix := graphOf(t, map[string]string{"a.md": wl("a", "b"), "b.md": wl("b")})
	res := ix.Expand([]index.Seed{{"a.md", 1}}, index.ExpandOptions{Depth: 2})
	if len(res.Nodes) != 2 || len(res.Edges) != 1 || res.Edges[0].From != "a.md" || res.Edges[0].To != "b.md" {
		t.Errorf("nodes %v edges %v", res.Nodes, res.Edges)
	}
	if res := ix.Neighbors("a.md", index.NeighborOptions{Depth: 3}); len(res.Items) != 1 {
		t.Errorf("neighbors = %v", res.Items)
	}
}

func TestExpandEdgesAreSorted(t *testing.T) {
	ix := graphOf(t, cliqueNotes(30))
	res := ix.Expand([]index.Seed{{"q003.md", 1}, {"q020.md", 1}}, index.ExpandOptions{Depth: 2, FanOut: 6})
	less := func(i, j int) bool {
		a, b := res.Edges[i], res.Edges[j]
		if a.From != b.From {
			return a.From < b.From
		}
		if a.ToKind != b.ToKind {
			return a.ToKind < b.ToKind
		}
		if a.To != b.To {
			return a.To < b.To
		}
		return a.Rel < b.Rel
	}
	if len(res.Edges) < 20 || !sort.SliceIsSorted(res.Edges, less) {
		t.Errorf("%d edges, sorted %v", len(res.Edges), sort.SliceIsSorted(res.Edges, less))
	}
}

func TestExpandReachedAgainByAHigherScoringParent(t *testing.T) {
	ix := graphOf(t, map[string]string{
		"x.md": wl("n"),
		"y.md": "---\nrelations:\n  blocks: \"[[n]]\"\n---\n",
		"n.md": "",
	})
	// x scores 1.0 and reaches n plainly (0.5); y scores 0.9 and reaches it
	// through a relation (0.54), which is higher.
	res := ix.Expand([]index.Seed{{"x.md", 1}, {"y.md", 0.9}}, index.ExpandOptions{Depth: 1, Direction: index.DirOut})
	var n index.Reached
	for _, r := range res.Nodes {
		if r.Path == "n.md" {
			n = r
		}
	}
	if n.Via != "y.md" || n.Relation != "blocks" || !n.Forward || math.Abs(n.Score-0.54) > 1e-9 {
		t.Errorf("n = %+v", n)
	}
	// A lower scoring second parent changes nothing.
	res = ix.Expand([]index.Seed{{"x.md", 1}, {"y.md", 0.5}}, index.ExpandOptions{Depth: 1, Direction: index.DirOut})
	for _, r := range res.Nodes {
		if r.Path == "n.md" && (r.Via != "x.md" || r.Score != 0.5) {
			t.Errorf("n = %+v", r)
		}
	}
}

func TestNeighborsRelationsComeFromTheParentOnly(t *testing.T) {
	ix := graphOf(t, map[string]string{
		"s.md":  wl("p1", "p2"),
		"p1.md": wl("n"),
		"p2.md": "---\nrelations:\n  blocks: \"[[n]]\"\n---\n",
		"n.md":  "",
	})
	res := ix.Neighbors("s.md", index.NeighborOptions{Direction: index.DirOut, Depth: 2})
	for _, n := range res.Items {
		if n.Path == "n.md" && (n.Via != "p1.md" || !reflect.DeepEqual(n.Relations, []string{"links_to"})) {
			t.Errorf("n = %+v: p2's relation belongs to another parent", n)
		}
	}
}

func TestShortestPathStepRespectsTheRelationFilter(t *testing.T) {
	ix := graphOf(t, map[string]string{"a.md": "---\nrelations:\n  blocks: \"[[b]]\"\n---\n" + wl("b"), "b.md": ""})
	for rel, want := range map[string]string{"": "blocks", "blocks": "blocks", "links_to": "links_to"} {
		r := ix.ShortestPath("a.md", "b.md", index.PathOptions{Relation: rl(rel)})
		if !r.Found || len(r.Steps) != 1 || r.Steps[0].Relation != want {
			t.Errorf("relation %q: %+v, want step relation %s", rel, r, want)
		}
	}
}

func TestNeighborsAtTheCapShowBothDirections(t *testing.T) {
	notes := map[string]string{}
	var outs []string
	for i := 0; i < 30; i++ {
		outs = append(outs, fmt.Sprintf("o%02d", i))
		notes[fmt.Sprintf("o%02d.md", i)] = ""
		notes[fmt.Sprintf("i%02d.md", i)] = wl("c")
	}
	notes["c.md"] = wl(outs...)
	ix := graphOf(t, notes)
	res := ix.Neighbors("c.md", index.NeighborOptions{MaxVisit: 10})
	if !res.VisitCapped || len(res.Items) != 10 {
		t.Fatalf("items %d capped %v", len(res.Items), res.VisitCapped)
	}
	var in, out int
	for _, n := range res.Items {
		if n.Forward {
			out++
		} else {
			in++
		}
	}
	if in != 5 || out != 5 {
		t.Errorf("%d backlinks and %d links out kept, want 5 and 5", in, out)
	}
	again := ix.Neighbors("c.md", index.NeighborOptions{MaxVisit: 10})
	if !reflect.DeepEqual(res, again) {
		t.Error("two calls differ")
	}
}

func TestNeighborsReportScanBudget(t *testing.T) {
	ix := graphOf(t, cliqueNotes(420)) // 176,000 edges: more than the budget
	res := ix.Neighbors("q000.md", index.NeighborOptions{Depth: 4})
	if !res.ScanCapped || !res.Truncated() || res.Scanned > 150_000 {
		t.Errorf("scan capped %v, scanned %d", res.ScanCapped, res.Scanned)
	}
	res = graphOf(t, cliqueNotes(30)).Neighbors("q000.md", index.NeighborOptions{Depth: 4})
	if res.Truncated() || len(res.Items) != 29 {
		t.Errorf("a small clique is complete: %d items, %+v", len(res.Items), res)
	}
}

// Worst cases at the ceilings. The limits are about ten times the measured
// time (50 ms, 50 MB on the development machine, see the commit), because CI
// machines are slower.
func TestExpandCostAtTheCeilings(t *testing.T) {
	o := index.ExpandOptions{Depth: index.MaxExpandDepth, FanOut: index.MaxExpandFanOut, MaxVisit: index.MaxExpandVisit, IncludeTags: true}
	check := func(name string, ix *index.Index, seeds []index.Seed) {
		var res index.ExpandResult
		d, alloc := measure(func() { res = ix.Expand(seeds, o) })
		t.Logf("%s: %v, %.1f MB, %d nodes, %d edges, scanned %d, capped visit %v scan %v", name, d, float64(alloc)/(1<<20), len(res.Nodes), len(res.Edges), res.Scanned, res.VisitCapped, res.ScanCapped)
		if d > scale(500*time.Millisecond) {
			t.Errorf("%s took %v", name, d)
		}
		if alloc > 100<<20 {
			t.Errorf("%s allocated %d MB", name, alloc>>20)
		}
		if res.Scanned > 100_000+index.TagHopMaxNotes*1000 || len(res.Nodes) > index.MaxExpandVisit || len(res.Edges) > 10_000 {
			t.Errorf("%s: scanned %d, %d nodes, %d edges", name, res.Scanned, len(res.Nodes), len(res.Edges))
		}
		if len(res.Nodes) < len(seeds) {
			t.Errorf("%s: %d nodes for %d seeds", name, len(res.Nodes), len(seeds))
		}
	}
	// A clique: every neighbor of every note is a candidate.
	const k = 500
	clique := graphOf(t, cliqueNotes(k))
	var seeds []index.Seed
	for i := 0; i < 100; i++ { // more seeds than the cap
		seeds = append(seeds, index.Seed{Path: fmt.Sprintf("q%03d.md", i), Score: 1})
	}
	check("clique", clique, seeds)
	// Complete bipartite: 250 notes that each link 250 others.
	notes := map[string]string{}
	var right []string
	for j := 0; j < 250; j++ {
		right = append(right, fmt.Sprintf("r%03d", j))
		notes[fmt.Sprintf("r%03d.md", j)] = ""
	}
	for i := 0; i < 250; i++ {
		notes[fmt.Sprintf("l%03d.md", i)] = wl(right...)
	}
	bip := graphOf(t, notes)
	check("bipartite", bip, []index.Seed{{"l000.md", 1}, {"r000.md", 1}, {"l001.md", 1}})
	// A hub with far more neighbors than the budget allows to look at.
	n, _ := bigHub()
	hub := graphOf(t, hubNotes(n))
	var res index.ExpandResult
	d, alloc := measure(func() { res = hub.Expand([]index.Seed{{"hub.md", 1}}, index.ExpandOptions{FanOut: 50}) })
	t.Logf("hub of %d: %v, %.1f MB", n, d, float64(alloc)/(1<<20))
	if len(res.Nodes) != 1+50*1 && len(res.Nodes) < 51 {
		t.Errorf("hub: %d nodes", len(res.Nodes))
	}
	if res.Nodes[0].More != n-50 {
		t.Errorf("hub More = %d, want %d", res.Nodes[0].More, n-50)
	}
	if alloc > 10<<20 {
		t.Errorf("a hub of %d neighbors allocated %.1f MB: candidates are being materialized", n, float64(alloc)/(1<<20))
	}
	if d > scale(500*time.Millisecond) {
		t.Errorf("hub took %v", d)
	}
}

func TestShortestPathCostOnADenseGraph(t *testing.T) {
	notes := cliqueNotes(450) // 200,000 edges: past the scan budget when the target is unreachable
	notes["island.md"] = ""
	ix := graphOf(t, notes)
	var r index.PathResult
	d, alloc := measure(func() { r = ix.ShortestPath("q000.md", "island.md", index.PathOptions{MaxDepth: 10}) })
	if r.Found || r.Reason != index.ReasonSearchLimit || r.Scanned > 300_000 {
		t.Errorf("%+v", r)
	}
	if d > scale(time.Second) || alloc > 100<<20 {
		t.Errorf("took %v, allocated %d MB", d, alloc>>20)
	}
	// Reachable targets are still found quickly inside the same clique.
	if r := ix.ShortestPath("q000.md", "q449.md", index.PathOptions{}); !r.Found || len(r.Steps) != 1 {
		t.Errorf("%+v", r)
	}
}

func TestGraphPageEdgeBudget(t *testing.T) {
	notes := map[string]string{}
	var targets []string
	for i := 0; i < 30; i++ {
		targets = append(targets, fmt.Sprintf("t%02d", i))
		notes[fmt.Sprintf("t%02d.md", i)] = ""
	}
	for i := 0; i < 20; i++ { // 20 notes of 30 edges each
		notes[fmt.Sprintf("n%02d.md", i)] = wl(targets...)
	}
	notes["z-big.md"] = wl(targets...) + strings.Repeat("", 0)
	ix := graphOf(t, notes)
	_, all := ix.Graph()

	// 100 edges per page: three 30-edge notes fit, a fourth would not.
	pages := allPages(t, ix, index.Scope{}, 500, 30, 100)
	var got []index.Edge
	var paths []string
	for i, p := range pages {
		if len(p.Edges) > 100 {
			t.Errorf("page %d has %d edges, budget 100", i, len(p.Edges))
		}
		if i < len(pages)-1 && len(p.Notes) != 3 {
			t.Errorf("page %d has %d notes, want 3", i, len(p.Notes))
		}
		got = append(got, p.Edges...)
		paths = append(paths, pageNotes(p)...)
	}
	if !reflect.DeepEqual(got, all) || len(paths) != len(ix.NotePaths()) {
		t.Errorf("pages hold %d edges and %d notes; Graph has %d and %d", len(got), len(paths), len(all), len(ix.NotePaths()))
	}
	// Next names the last note kept, and a resumed page starts after it.
	p := ix.GraphPage(index.Scope{}, "", 500, 30, 100)
	if p.Next != p.Notes[len(p.Notes)-1].Path || p.Next == "" {
		t.Errorf("next = %q", p.Next)
	}
	if p2 := ix.GraphPage(index.Scope{}, p.Next, 500, 30, 100); p2.Notes[0].Path <= p.Next {
		t.Errorf("page 2 starts at %s", p2.Notes[0].Path)
	}
	// A note bigger than the whole budget comes alone, cut and flagged.
	big := map[string]string{"a.md": wl(targets...), "b.md": wl(targets...)}
	for _, tgt := range targets {
		big[tgt+".md"] = ""
	}
	p = graphOf(t, big).GraphPage(index.Scope{}, "", 500, 250, 20)
	if len(p.Notes) != 1 || !p.Notes[0].EdgesTruncated || len(p.Edges) != 20 || p.Notes[0].OutTotal != 30 || p.Next != "a.md" {
		t.Errorf("notes %v edges %d next %q", p.Notes, len(p.Edges), p.Next)
	}
	// Following Next from it still reaches every note.
	var seen []string
	after := ""
	for i := 0; i < 100; i++ {
		pg := graphOf(t, big).GraphPage(index.Scope{}, after, 500, 250, 20)
		seen = append(seen, pageNotes(pg)...)
		if pg.Next == "" {
			break
		}
		after = pg.Next
	}
	if len(seen) != len(big) {
		t.Errorf("paged %d notes of %d", len(seen), len(big))
	}
}

func TestGraphPageTruncatedAtExactlyTheCap(t *testing.T) {
	ix := graphOf(t, map[string]string{"a.md": wl("x", "y", "z"), "b.md": wl("x", "y", "z", "w"), "x.md": "", "y.md": "", "z.md": "", "w.md": ""})
	p := ix.GraphPage(index.Scope{}, "", 10, 3, 0)
	flags := map[string]bool{}
	for _, n := range p.Notes {
		flags[n.Path] = n.EdgesTruncated
	}
	if flags["a.md"] || !flags["b.md"] {
		t.Errorf("flags = %v: a has exactly the cap, b one more", flags)
	}
}

func TestGraphPageSeeksInsteadOfSorting(t *testing.T) {
	notes := map[string]string{}
	for i := 0; i < 20_000; i++ {
		notes[fmt.Sprintf("n%05d.md", i)] = ""
	}
	ix := graphOf(t, notes)
	d, _ := measure(func() {
		for i := 0; i < 200; i++ {
			p := ix.GraphPage(index.Scope{}, "n10000.md", 20, 0, 0)
			if len(p.Notes) != 20 || p.Notes[0].Path != "n10001.md" {
				t.Fatalf("page = %v", pageNotes(p))
			}
		}
	})
	// 200 pages of a 20,000 note vault sorted every time would take about 1 s.
	if d > scale(300*time.Millisecond) {
		t.Errorf("200 pages took %v", d)
	}
}

func TestOverviewHubsAreNotesAndCountsAreSeparate(t *testing.T) {
	notes := map[string]string{"real.md": wl("a", "b", "c"), "a.md": "", "b.md": wl("real"), "c.md": ""}
	var embeds strings.Builder
	var atts []string
	for i := 0; i < 40; i++ {
		embeds.WriteString(fmt.Sprintf("![[img%02d.png]] ", i))
		atts = append(atts, fmt.Sprintf("img%02d.png", i))
	}
	notes["gallery.md"] = embeds.String() + wl("a", "Ghost", "Ghost2")
	ix := graphOf(t, notes, atts...)
	ov := ix.Overview(index.OverviewOptions{})
	if ov.Hubs[0].Path != "real.md" || ov.Hubs[0].Degree != 3 {
		t.Errorf("hubs = %+v: an embedded image is not a neighbor", ov.Hubs)
	}
	var g index.Hub
	for _, h := range ov.Hubs {
		if h.Path == "gallery.md" {
			g = h
		}
	}
	if g.Degree != 1 || g.Attachments != 40 {
		t.Errorf("gallery = %+v", g)
	}
	if ov.NoteLinks != 5 || ov.AttachmentLinks != 40 || ov.UnresolvedLinks != 2 || ov.UnresolvedTargets != 2 {
		t.Errorf("counts = %+v", ov)
	}
	// A plain and a typed link to the same note count once as a note link, and the typed one once more as typed.
	rel := graphOf(t, map[string]string{"a.md": "---\nrelations:\n  blocks: \"[[b]]\"\n---\n" + wl("b", "a"), "b.md": ""})
	if ov := rel.Overview(index.OverviewOptions{}); ov.NoteLinks != 1 || ov.TypedLinks != 1 {
		t.Errorf("note links %d typed %d", ov.NoteLinks, ov.TypedLinks)
	}
}

func TestUnresolvedExampleIsTheTargetText(t *testing.T) {
	ix := graphOf(t, map[string]string{
		"a.md": "[x](Ghost%20Two.md) [[Ghost Three#Heading|label]] ![[missing.png]]",
	})
	got := map[string]index.Unresolved{}
	for _, u := range ix.UnresolvedTargets(index.Scope{}) {
		got[u.Target] = u
	}
	for target, want := range map[string]string{"ghost two": "Ghost Two.md", "ghost three": "Ghost Three", "missing.png": "missing.png"} {
		u, ok := got[target]
		if !ok || u.Example != want || u.Raw == "" || strings.Contains(u.Example, "[") {
			t.Errorf("%q = %+v, want example %q", target, u, want)
		}
	}
}
