package vault

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/internal/index"
	"github.com/nemesis312/obsidian-mcp/internal/testvault"
)

// budgetScale multiplies every time gate: the race detector slows code 5-20x
// and Windows runners have slow file systems. It is the only way a gate moves.
func budgetScale() time.Duration {
	n := time.Duration(1)
	if raceEnabled {
		n *= 10
	}
	if runtime.GOOS == "windows" {
		n *= 3
	}
	return n
}

// budgetRow is one operation of the phase 4 budget table (plan, Task 12). Run
// does one call; Setup, when set, runs before each call and is not timed.
type budgetRow struct {
	Name         string
	Target, Gate time.Duration
	Runs         int // 0 means 15
	Setup        func(i int) error
	Run          func() error
	// Engine subtracts the stat walk every query pays (a Refresh measured
	// right after the call) from the call.
	Engine bool
}

func median(d []time.Duration) time.Duration {
	sort.Slice(d, func(i, j int) bool { return d[i] < d[j] })
	return d[len(d)/2]
}

// The budgets of the plan on a 10,000-note vault: the median of 15 runs of
// each operation (3 for the cold Build, which takes seconds under the race
// detector) must stay under its gate. The table is logged for the PR.
func TestBudgets10k(t *testing.T) {
	if testing.Short() {
		t.Skip("generates 10,000 notes")
	}
	root := t.TempDir()
	st := testvault.Generate(t, root, testvault.Options{Notes: benchNotes, Folders: benchFolders, Seed: 1, Linked: true})
	if st.Notes != benchNotes || len(st.Hubs) == 0 {
		t.Fatalf("generator wrote %d notes and %d hubs", st.Notes, len(st.Hubs))
	}
	v, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// Heap first: nothing else of this test is alive yet. Two GCs before and
	// after, HeapAlloc of the retained index.
	var m0, m1 runtime.MemStats
	runtime.GC()
	runtime.GC()
	runtime.ReadMemStats(&m0)
	ix, err := index.Build(v)
	if err != nil {
		t.Fatal(err)
	}
	runtime.GC()
	runtime.GC()
	runtime.ReadMemStats(&m1)
	heapMB := float64(int64(m1.HeapAlloc)-int64(m0.HeapAlloc)) / (1 << 20)
	if got := len(ix.NotePaths()); got != benchNotes {
		t.Fatalf("index holds %d notes", got)
	}

	if _, err := v.freshIndex(); err != nil { // warm the vault's own index
		t.Fatal(err)
	}
	from, to := farPair(t, v)
	hub := st.Hubs[0]
	paths := ix.NotePaths()
	var seeds []index.Seed
	for _, h := range ix.Search(index.SearchOptions{Query: "token memory decision", Limit: 5}).Hits {
		seeds = append(seeds, index.Seed{Path: h.Path, Score: h.Score})
	}
	if len(seeds) != 5 {
		t.Fatalf("%d seeds", len(seeds))
	}
	ms := time.Millisecond
	var updPath string
	rows := []budgetRow{
		{Name: "Build, cold, with the search corpus", Target: 1200 * ms, Gate: 6000 * ms, Runs: 3, Run: func() error { _, err := index.Build(v); return err }},
		{Name: "Refresh, nothing changed", Target: 50 * ms, Gate: 250 * ms, Run: ix.Refresh},
		{Name: "Update of one note", Target: 15 * ms, Gate: 75 * ms,
			Setup: func(i int) error {
				updPath = paths[(i*7919)%len(paths)]
				return appendTo(filepath.Join(root, filepath.FromSlash(updPath)), fmt.Sprintf("\nEdit %d links [[note%05d]].\n", i, (i*31)%benchNotes))
			},
			Run: func() error { return ix.Update(updPath) }},
		{Name: "search, 3 terms, limit 10, engine", Target: 5 * ms, Gate: 50 * ms, Run: func() error {
			return need(ix.Search(index.SearchOptions{Query: "token memory decision", Limit: 10}).Total > 0, "no hits")
		}},
		{Name: "search, 16 common terms, engine", Target: 10 * ms, Gate: 100 * ms, Run: func() error {
			return need(ix.Search(index.SearchOptions{Query: sixteenTerms, Limit: 10}).Total > 0, "no hits")
		}},
		{Name: "search, end to end with snippets", Target: 80 * ms, Gate: 300 * ms, Run: func() error {
			p, err := v.Search(ctx, SearchRequest{Query: "token memory decision", Limit: 10})
			if err == nil {
				err = need(len(p.Hits) > 0 && p.Hits[0].Snippet != "", "no snippet")
			}
			return err
		}},
		{Name: "query_graph, 5 seeds, depth 2, 2,000 tokens, engine", Target: 15 * ms, Gate: 100 * ms, Engine: true, Run: func() error {
			r, err := v.QueryGraph(ctx, GraphQueryRequest{Query: "token memory decision", Depth: 2, MaxTokens: 2000})
			if err == nil {
				err = need(len(r.Nodes) >= 5 && len(r.Seeds) == 5, fmt.Sprintf("%d nodes %d seeds", len(r.Nodes), len(r.Seeds)))
			}
			return err
		}},
		{Name: "query_graph, end to end", Target: 90 * ms, Gate: 400 * ms, Run: func() error {
			_, err := v.QueryGraph(ctx, GraphQueryRequest{Query: "token memory decision", Depth: 2, MaxTokens: 2000})
			return err
		}},
		{Name: "get_neighbors, depth 2, engine", Target: 5 * ms, Gate: 50 * ms, Run: func() error {
			return need(len(ix.Neighbors(hub, index.NeighborOptions{Depth: 2}).Items) > 0, "no neighbors")
		}},
		{Name: "find_path, max_depth 6, engine", Target: 10 * ms, Gate: 75 * ms, Run: func() error {
			return need(ix.ShortestPath(from, to, index.PathOptions{MaxDepth: 6}).Found, "no path")
		}},
		{Name: "get_vault_overview, engine", Target: 10 * ms, Gate: 75 * ms, Run: func() error {
			return need(ix.Overview(index.OverviewOptions{Top: 10}).Notes == benchNotes, "overview")
		}},
		{Name: "get_orphaned_notes, one page, engine", Target: 10 * ms, Gate: 75 * ms, Run: func() error {
			return need(len(ix.OrphansIn(index.Scope{})) > 0, "no orphans")
		}},
		{Name: "list_unresolved_links, one page, engine", Target: 10 * ms, Gate: 75 * ms, Run: func() error {
			return need(len(ix.UnresolvedTargets(index.Scope{})) > 0, "no unresolved targets")
		}},
		{Name: "get_link_graph, one page, engine", Target: 10 * ms, Gate: 75 * ms, Run: func() error {
			return need(len(ix.GraphPage(index.Scope{}, "", 100, 250, 5000).Notes) == 100, "no page")
		}},
	}
	scale := budgetScale()
	var table strings.Builder
	fmt.Fprintf(&table, "\n%-56s %10s %10s %10s\n", "operation (10,000 notes)", "median", "target", "gate")
	var failed []string
	for _, row := range rows {
		runs := row.Runs
		if runs == 0 {
			runs = 15
		}
		var got []time.Duration
		for i := 0; i < runs; i++ {
			if row.Setup != nil {
				if err := row.Setup(i); err != nil {
					t.Fatalf("%s: %v", row.Name, err)
				}
			}
			start := time.Now()
			if err := row.Run(); err != nil {
				t.Fatalf("%s: %v", row.Name, err)
			}
			d := time.Since(start)
			if row.Engine {
				s := time.Now()
				if _, err := v.freshIndex(); err != nil {
					t.Fatal(err)
				}
				d = max(0, d-time.Since(s))
			}
			got = append(got, d)
		}
		med := median(got)
		gate := row.Gate * scale
		fmt.Fprintf(&table, "%-56s %10s %10s %10s\n", row.Name, med.Round(10*time.Microsecond), row.Target, gate)
		if med > gate {
			failed = append(failed, fmt.Sprintf("%s: median %v over the gate %v", row.Name, med, gate))
		}
	}
	fmt.Fprintf(&table, "%-56s %9.1fM %10s %10s\n", "retained heap of the index after a GC", heapMB, "70M", "150M")
	t.Log(table.String())
	for _, f := range failed {
		t.Error(f)
	}
	if heapMB > 150 {
		t.Errorf("the index retains %.1f MB, gate 150 MB", heapMB)
	}
	runtime.KeepAlive(ix)
}

func need(ok bool, what string) error {
	if !ok {
		return fmt.Errorf("%s", what)
	}
	return nil
}
