package index_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
	"github.com/nemesis312/obsidian-mcp/v2/internal/testvault"
	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"
)

// Workload note. These benchmarks run on testvault.Generate. Since phase 4
// the 5k vault is NOT the one phases 1-3 measured: the text is bilingual with
// a 30,000-term vocabulary, 40% of the notes have frontmatter (12% full, 3%
// with typed relations), there are aliases, inline tags, heading and markdown
// links, code fences, nested folders, an attachments folder and about 2%
// isolated notes; note names and the seed changed too (Build5k allocates
// about 19% more). Numbers from before are not comparable: compare only with
// the baseline recorded in the phase 4 commit that introduced this generator
// (and later ones that re-measured it).
//
// Index.Orphans calls Refresh first, so BenchmarkOrphans* is dominated by the
// stat walk and cannot show a regression in the orphan computation itself.
// It reports scan-ns/op: the time per call minus a Refresh measured on the
// same index (noisy; a few ms either way). BenchmarkOrphansIn10k times the
// non-refreshing listing alone. The graph benchmarks below (Neighbors,
// ShortestPath, Overview, Unresolved, GraphPage) never refresh either.
const (
	benchNotes   = 5000
	benchFolders = 50
	bigNotes     = 10000
	bigFolders   = 100
)

// genVault writes n notes across folders folders with the shared synthetic
// generator and fails the test when it wrote fewer. The seed is fixed, so
// every run sees the same vault. When linked is false the notes have no
// links and no frontmatter.
func genVault(tb testing.TB, root string, n, folders int, linked bool) testvault.Stats {
	tb.Helper()
	st := testvault.Generate(tb, root, testvault.Options{Notes: n, Folders: folders, Seed: 1, Linked: linked})
	if st.Notes != n {
		tb.Fatalf("generator wrote %d notes, want %d", st.Notes, n)
	}
	return st
}

// benchIndex generates a vault and builds its index, checking that the index
// holds every note.
func benchIndex(tb testing.TB, n, folders int, linked bool) (*index.Index, *vault.Vault, testvault.Stats, string) {
	tb.Helper()
	root := tb.TempDir()
	st := genVault(tb, root, n, folders, linked)
	v, err := vault.New(root)
	if err != nil {
		tb.Fatal(err)
	}
	ix, err := index.Build(v)
	if err != nil {
		tb.Fatal(err)
	}
	if got := len(ix.NotePaths()); got != n {
		tb.Fatalf("index holds %d notes, want %d", got, n)
	}
	return ix, v, st, root
}

func benchBuild(b *testing.B, n, folders int) {
	_, v, _, _ := benchIndex(b, n, folders, true)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ix, err := index.Build(v)
		if err != nil {
			b.Fatal(err)
		}
		if i == 0 {
			b.StopTimer()
			if got := len(ix.NotePaths()); got != n {
				b.Fatalf("index holds %d notes, want %d", got, n)
			}
			b.StartTimer()
		}
	}
}

func benchRefreshNoChange(b *testing.B, n, folders int) {
	ix, _, _, _ := benchIndex(b, n, folders, true)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := ix.Refresh(); err != nil {
			b.Fatal(err)
		}
	}
}

func benchOrphans(b *testing.B, n, folders int) {
	ix, _, st, _ := benchIndex(b, n, folders, true)
	// The generator isolates a known set of notes: no links out, none in.
	if got := len(ix.Orphans()); got != st.Orphans || got == 0 {
		b.Fatalf("Orphans() = %d notes, generator isolated %d", got, st.Orphans)
	}
	const warm = 5
	start := time.Now()
	for i := 0; i < warm; i++ {
		if err := ix.Refresh(); err != nil {
			b.Fatal(err)
		}
	}
	refresh := float64(time.Since(start).Nanoseconds()) / warm
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = ix.Orphans()
	}
	perOp := float64(b.Elapsed().Nanoseconds()) / float64(b.N)
	b.ReportMetric(max(0, perOp-refresh), "scan-ns/op")
}

func BenchmarkBuild5k(b *testing.B)           { benchBuild(b, benchNotes, benchFolders) }
func BenchmarkRefreshNoChange5k(b *testing.B) { benchRefreshNoChange(b, benchNotes, benchFolders) }
func BenchmarkOrphans5k(b *testing.B)         { benchOrphans(b, benchNotes, benchFolders) }

func BenchmarkBuild10k(b *testing.B)           { benchBuild(b, bigNotes, bigFolders) }
func BenchmarkRefreshNoChange10k(b *testing.B) { benchRefreshNoChange(b, bigNotes, bigFolders) }
func BenchmarkOrphans10k(b *testing.B)         { benchOrphans(b, bigNotes, bigFolders) }

// BenchmarkOrphansIn10k times the orphan listing without the stat walk.
func BenchmarkOrphansIn10k(b *testing.B) {
	ix, _, st, _ := benchIndex(b, bigNotes, bigFolders, true)
	if got := len(ix.OrphansIn(index.Scope{})); got != st.Orphans || got == 0 {
		b.Fatalf("OrphansIn = %d notes, generator isolated %d", got, st.Orphans)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = ix.OrphansIn(index.Scope{})
	}
}

// BenchmarkNeighbors10k walks two hops around the most linked note of the
// vault, in both directions.
func BenchmarkNeighbors10k(b *testing.B) {
	ix, _, st, _ := benchIndex(b, bigNotes, bigFolders, true)
	if len(st.Hubs) == 0 {
		b.Fatal("the generator wrote no hub")
	}
	hub := st.Hubs[0]
	o := index.NeighborOptions{Depth: 2, MaxVisit: 10_000}
	items := ix.Neighbors(hub, o).Items
	back, err := ix.Backlinks(hub)
	if err != nil {
		b.Fatal(err)
	}
	if len(items) < 500 || len(items) < len(back) {
		b.Fatalf("%d neighbors for a hub with %d backlinks", len(items), len(back))
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = ix.Neighbors(hub, o)
	}
}

// BenchmarkShortestPath10k finds undirected paths between notes far apart in
// the generated graph.
func BenchmarkShortestPath10k(b *testing.B) {
	ix, _, _, _ := benchIndex(b, bigNotes, bigFolders, true)
	paths := ix.NotePaths()
	type pair struct{ from, to string }
	var pairs []pair
	for i := 0; len(pairs) < 20 && i < len(paths); i++ {
		p := pair{paths[i], paths[len(paths)-1-(i*37)%len(paths)]}
		if r := ix.ShortestPath(p.from, p.to, index.PathOptions{MaxDepth: 10}); r.Found && len(r.Steps) >= 2 {
			pairs = append(pairs, p)
		}
	}
	if len(pairs) < 20 {
		b.Fatalf("only %d connected pairs found in a 10,000 note vault", len(pairs))
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		p := pairs[i%len(pairs)]
		_ = ix.ShortestPath(p.from, p.to, index.PathOptions{MaxDepth: 10})
	}
}

// BenchmarkExpand10k grows seeds taken from the hubs of the vault, as
// query_graph does at its caps: depth 3, fanout 50, 2,000 nodes, tag hops on.
func BenchmarkExpand10k(b *testing.B) {
	ix, _, st, _ := benchIndex(b, bigNotes, bigFolders, true)
	var seeds []index.Seed
	for i, h := range st.Hubs {
		if i == 5 {
			break
		}
		seeds = append(seeds, index.Seed{Path: h, Score: float64(10 - i)})
	}
	paths := ix.NotePaths()
	for i := 0; i < 15; i++ {
		seeds = append(seeds, index.Seed{Path: paths[(i*997)%len(paths)], Score: 1})
	}
	o := index.ExpandOptions{Depth: 3, FanOut: 50, MaxVisit: 2000, IncludeTags: true}
	res := ix.Expand(seeds, o)
	if len(res.Nodes) < 500 || len(res.Edges) < 500 || res.Scanned == 0 {
		b.Fatalf("expansion of the 10k vault looks empty: %d nodes, %d edges", len(res.Nodes), len(res.Edges))
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = ix.Expand(seeds, o)
	}
}

func BenchmarkOverview10k(b *testing.B) {
	ix, _, st, _ := benchIndex(b, bigNotes, bigFolders, true)
	ov := ix.Overview(index.OverviewOptions{Top: 25})
	if ov.Notes != bigNotes || ov.Orphans != st.Orphans || ov.NoteLinks < bigNotes/2 || ov.TypedLinks == 0 ||
		len(ov.Hubs) != 25 || len(ov.TopTags) == 0 || ov.UnresolvedTargets == 0 {
		b.Fatalf("overview of the 10k vault looks empty: %+v", ov)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = ix.Overview(index.OverviewOptions{Top: 25})
	}
}

func BenchmarkUnresolved10k(b *testing.B) {
	ix, _, st, _ := benchIndex(b, bigNotes, bigFolders, true)
	got := ix.UnresolvedTargets(index.Scope{})
	if st.Ghosts == 0 || len(got) == 0 || len(got) > st.Ghosts {
		b.Fatalf("%d unresolved targets, generator linked %d ghosts", len(got), st.Ghosts)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = ix.UnresolvedTargets(index.Scope{})
	}
}

// BenchmarkGraphPage10k pages the whole 10,000 note graph, 500 notes at a time.
func BenchmarkGraphPage10k(b *testing.B) {
	ix, _, _, _ := benchIndex(b, bigNotes, bigFolders, true)
	walk := func() (notes, edges int) {
		after := ""
		for {
			p := ix.GraphPage(index.Scope{}, after, 500, 100, 5000)
			notes += len(p.Notes)
			edges += len(p.Edges)
			if p.Next == "" {
				return notes, edges
			}
			after = p.Next
		}
	}
	if notes, edges := walk(); notes != bigNotes || edges < bigNotes {
		b.Fatalf("paged %d notes and %d edges", notes, edges)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = walk()
	}
}

// BenchmarkUpdate10k measures Index.Update of one changed note in a 10,000
// note index. The file is rewritten outside the timed section.
func BenchmarkUpdate10k(b *testing.B) {
	ix, _, _, root := benchIndex(b, bigNotes, bigFolders, true)
	paths := ix.NotePaths()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		p := paths[(i*7919)%len(paths)]
		full := filepath.Join(root, filepath.FromSlash(p))
		f, err := os.OpenFile(full, os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := fmt.Fprintf(f, "\nEdit %d links [[note%05d]].\n", i, (i*31)%bigNotes); err != nil {
			f.Close()
			b.Fatal(err)
		}
		if err := f.Close(); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		if err := ix.Update(p); err != nil {
			b.Fatal(err)
		}
	}
}

// TestOrphans5kLinkless guards against a regression to O(N^2): with no links
// at all, every note is an orphan, which was the worst case of the old code.
func TestOrphans5kLinkless(t *testing.T) {
	testvault.SkipIfShort(t, "wall-clock gate over a 5k-note vault")
	if testing.Short() {
		t.Skip("generates 5,000 notes")
	}
	ix, _, _, _ := benchIndex(t, benchNotes, benchFolders, false)
	// Warm the stat walk so the timing measures Orphans, not a cold walk.
	if err := ix.Refresh(); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	orphans := ix.Orphans()
	elapsed := time.Since(start)
	if len(orphans) != benchNotes {
		t.Fatalf("orphans = %d, want %d", len(orphans), benchNotes)
	}
	t.Logf("Orphans over %d linkless notes: %v", benchNotes, elapsed)
	limit := testvault.Scale(2 * time.Second)
	if elapsed > limit {
		t.Errorf("Orphans took %v, want under %v", elapsed, limit)
	}
}
