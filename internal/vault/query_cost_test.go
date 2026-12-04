package vault

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
	"github.com/nemesis312/obsidian-mcp/v2/internal/testvault"
)

// The adversarial vault is built once per test binary: it holds a 10,000-note
// hub, a 2,000-note chain, a 300-note clique, 5 MB and 1 MB notes and floods
// of tags, headings and links (see testvault.Adversarial).
var (
	advOnce sync.Once
	advDir  string
	advErr  error
)

func adversarialVault(t testing.TB) *Vault {
	t.Helper()
	advOnce.Do(func() {
		advDir, advErr = os.MkdirTemp("", "obsidian-mcp-adv-")
		if advErr == nil {
			testvault.Adversarial(t, advDir)
		}
	})
	if advErr != nil {
		t.Fatal(advErr)
	}
	v, err := New(advDir)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestMain(m *testing.M) {
	code := m.Run()
	if advDir != "" {
		os.RemoveAll(advDir)
	}
	os.Exit(code)
}

// costWithin runs fn and fails when it takes longer than limit (scaled under the
// race detector and on Windows).
func costWithin(t *testing.T, name string, limit time.Duration, fn func() error) {
	t.Helper()
	costRun(t, name, limit, fn, false)
}

// costWithinIO is costWithin for a gate dominated by file reads: on Windows an
// overrun is logged, not failed (see testvault.CheckDuration). The fn's own
// correctness and boundedness checks still fail everywhere.
func costWithinIO(t *testing.T, name string, limit time.Duration, fn func() error) {
	t.Helper()
	costRun(t, name, limit, fn, true)
}

func costRun(t *testing.T, name string, limit time.Duration, fn func() error, diskBound bool) {
	t.Helper()
	start := time.Now()
	if err := fn(); err != nil {
		t.Errorf("%s: %v", name, err)
		return
	}
	d := time.Since(start)
	if diskBound {
		testvault.CheckDuration(t, name, d, slow(limit))
	} else if d > slow(limit) {
		t.Errorf("%s took %v, limit %v", name, d, slow(limit))
	}
}

func TestAdversarialQueryCosts(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the adversarial vault")
	}
	v := adversarialVault(t)
	ctx := context.Background()
	if _, err := v.Overview(index.Filter{}, 5); err != nil { // build
		t.Fatal(err)
	}

	costWithinIO(t, "search for a term in 10,000 notes", time.Second, func() error {
		p, err := v.Search(ctx, SearchRequest{Query: "spoke see hubnote", Limit: MaxSearchPage})
		if err == nil && (len(p.Hits) != MaxSearchPage || p.Total < 10000 || p.SnippetBytes > MaxSnippetBytes) {
			err = fmt.Errorf("hits %d total %d bytes %d", len(p.Hits), p.Total, p.SnippetBytes)
		}
		return err
	})
	costWithinIO(t, "search for a term of the 5 MB note", time.Second, func() error {
		p, err := v.Search(ctx, SearchRequest{Query: "distinct tokens tk1", Limit: 10})
		if err == nil && len(p.Hits) == 0 {
			err = fmt.Errorf("no hits")
		}
		return err
	})
	costWithinIO(t, "search for 400 terms", time.Second, func() error {
		p, err := v.Search(ctx, SearchRequest{Query: strings.Repeat("spoke ", 100) + strings.Repeat("hub x1 ", 50)})
		if err == nil && (p.QueryTruncated != true || len(p.Hits) == 0) {
			err = fmt.Errorf("truncated %v hits %d", p.QueryTruncated, len(p.Hits))
		}
		return err
	})
	costWithin(t, "query_graph from the hub", time.Second, func() error {
		r, err := v.QueryGraph(ctx, GraphQueryRequest{Seeds: []string{"hubnote"}, Depth: 3, FanOut: 50, MaxTokens: MaxQueryTokens})
		if err == nil && (r.Visited > queryVisit || !r.Truncated || len(r.Nodes) == 0) {
			err = fmt.Errorf("visited %d truncated %v nodes %d", r.Visited, r.Truncated, len(r.Nodes))
		}
		return err
	})
	costWithin(t, "query_graph over the clique", time.Second, func() error {
		r, err := v.QueryGraph(ctx, GraphQueryRequest{Seeds: []string{"clique000"}, Depth: 3, FanOut: 50, MaxTokens: MaxQueryTokens})
		if err == nil && (r.Visited > queryVisit || len(r.Nodes) == 0) {
			err = fmt.Errorf("visited %d nodes %d", r.Visited, len(r.Nodes))
		}
		return err
	})
	costWithin(t, "query_graph along the chain", time.Second, func() error {
		r, err := v.QueryGraph(ctx, GraphQueryRequest{Query: "chain 1000", Depth: 3})
		if err == nil && len(r.Nodes) == 0 {
			err = fmt.Errorf("no nodes")
		}
		return err
	})
	costWithin(t, "query_graph over a self-link and a cycle", time.Second, func() error {
		r, err := v.QueryGraph(ctx, GraphQueryRequest{Seeds: []string{"selfie", "cyclea"}, Depth: 3})
		if err == nil && len(r.Nodes) != 3 {
			err = fmt.Errorf("nodes %v", nodePaths(r))
		}
		return err
	})
	costWithin(t, "query_graph with 10,000 bad seeds", time.Second, func() error {
		seeds := make([]string, 10000)
		for i := range seeds {
			seeds[i] = fmt.Sprintf("no such note %d", i)
		}
		seeds[9999] = "hubnote" // past the 20 used: ignored
		_, err := v.QueryGraph(ctx, GraphQueryRequest{Seeds: seeds})
		var ns *NoSeedsError
		if !errors.As(err, &ns) || len(ns.Problems) != MaxQuerySeeds {
			return fmt.Errorf("err = %v", err)
		}
		return nil
	})
	costWithin(t, "neighbors of the hub", time.Second, func() error {
		p, err := v.Neighbors("hubnote", index.NeighborOptions{Depth: 2})
		if err == nil && (len(p.Items) == 0 || len(p.Items) > index.MaxNeighborVisit) {
			err = fmt.Errorf("%d items", len(p.Items))
		}
		return err
	})
	costWithin(t, "path along the chain", time.Second, func() error {
		p, err := v.ShortestPath("chain0000", "chain1999", index.PathOptions{MaxDepth: 10})
		if err == nil && (p.Found || p.Reason != index.ReasonNoPathWithinDepth) {
			err = fmt.Errorf("found %v reason %q", p.Found, p.Reason)
		}
		return err
	})
	costWithinIO(t, "mentions of the hub", time.Second, func() error {
		p, err := v.Mentions(ctx, "hubnote", 0, 20)
		if err == nil && p.Scanned > MaxMentionReads {
			err = fmt.Errorf("scanned %d", p.Scanned)
		}
		return err
	})
	costWithinIO(t, "mentions of a name every long note has", time.Second, func() error {
		p, err := v.Mentions(ctx, "paragraph", 0, 20)
		if err == nil && p.BytesRead > MaxMentionBytes+MentionHeadBytes {
			err = fmt.Errorf("read %d bytes", p.BytesRead)
		}
		return err
	})
	costWithin(t, "overview, orphans, unresolved, graph page", 2*time.Second, func() error {
		if _, err := v.Overview(index.Filter{}, 25); err != nil {
			return err
		}
		if _, err := v.OrphansPage(index.Filter{}, "", 500); err != nil {
			return err
		}
		if _, err := v.UnresolvedPage(index.Filter{}, UnresolvedCursor{}, 500); err != nil {
			return err
		}
		gp, err := v.GraphPage(index.Filter{}, "", 500, 250, 5000)
		if err == nil && len(gp.Edges) > index.MaxPageEdges+index.MaxPageNoteEdges {
			err = fmt.Errorf("%d edges", len(gp.Edges))
		}
		return err
	})
}

const (
	benchNotes   = 10000
	benchFolders = 100
)

// benchVault builds a 10,000-note vault and its index. The
// floor every call pays (one stat walk) is measured by measured.
func benchVault(b *testing.B) *Vault {
	b.Helper()
	root := b.TempDir()
	st := testvault.Generate(b, root, testvault.Options{Notes: benchNotes, Folders: benchFolders, Seed: 1, Linked: true})
	if st.Notes != benchNotes {
		b.Fatalf("generator wrote %d notes", st.Notes)
	}
	v, err := New(root)
	if err != nil {
		b.Fatal(err)
	}
	if _, err := v.freshIndex(); err != nil {
		b.Fatal(err)
	}
	return v
}

// measured runs call b.N times. Around each call it also times one bare
// refresh, so the stat-walk floor is measured under the same conditions, and
// reports the medians: the call end to end, the floor, and the engine (their
// difference). The plan states two numbers, engine and end to end.
func measured(b *testing.B, v *Vault, call func() error) {
	b.Helper()
	calls := make([]time.Duration, 0, b.N)
	floors := make([]time.Duration, 0, b.N)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		start := time.Now()
		if err := call(); err != nil {
			b.Fatal(err)
		}
		calls = append(calls, time.Since(start))
		b.StopTimer()
		start = time.Now()
		if _, err := v.freshIndex(); err != nil {
			b.Fatal(err)
		}
		floors = append(floors, time.Since(start))
		b.StartTimer()
	}
	med := func(d []time.Duration) time.Duration {
		sort.Slice(d, func(i, j int) bool { return d[i] < d[j] })
		return d[len(d)/2]
	}
	total, floor := med(calls), med(floors)
	b.ReportMetric(float64(total.Nanoseconds()), "total-ns/op")
	b.ReportMetric(float64(floor.Nanoseconds()), "refresh-ns/op")
	b.ReportMetric(float64(max(0, total-floor).Nanoseconds()), "engine-ns/op")
}

func BenchmarkVaultRefreshFloor10k(b *testing.B) {
	v := benchVault(b)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := v.freshIndex(); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkVaultSearch10k(b *testing.B) {
	v := benchVault(b)
	ctx := context.Background()
	check, err := v.Search(ctx, SearchRequest{Query: "token memory decision", Limit: 10})
	if err != nil || len(check.Hits) == 0 || check.Hits[0].Snippet == "" {
		b.Fatalf("no results to measure: %+v, %v", check, err)
	}
	measured(b, v, func() error {
		_, err := v.Search(ctx, SearchRequest{Query: "token memory decision", Limit: 10})
		return err
	})
}

func BenchmarkVaultQueryGraph10k(b *testing.B) {
	v := benchVault(b)
	ctx := context.Background()
	check, err := v.QueryGraph(ctx, GraphQueryRequest{Query: "token memory decision"})
	if err != nil || len(check.Nodes) < 3 {
		b.Fatalf("no results to measure: %d nodes, %v", len(check.Nodes), err)
	}
	measured(b, v, func() error {
		_, err := v.QueryGraph(ctx, GraphQueryRequest{Query: "token memory decision"})
		return err
	})
}

func BenchmarkVaultMentions10k(b *testing.B) {
	v := benchVault(b)
	ctx := context.Background()
	// A note named with two common words: thousands of candidates hold both,
	// few say them in a row, so the call scans up to its read cap.
	writeRaw(b, v, "Memory Decision.md", "# Memory Decision\n")
	check, err := v.Mentions(ctx, "Memory Decision", 0, 20)
	if err != nil || check.Candidates < 100 || check.Scanned == 0 {
		b.Fatalf("no work to measure: %+v, %v", check, err)
	}
	measured(b, v, func() error {
		_, err := v.Mentions(ctx, "Memory Decision", 0, 20)
		return err
	})
}

func BenchmarkVaultNeighbors10k(b *testing.B) {
	v := benchVault(b)
	check, err := v.Neighbors("note00007", index.NeighborOptions{Depth: 2})
	if err != nil || len(check.Items) == 0 {
		b.Fatalf("no results to measure: %+v, %v", check, err)
	}
	measured(b, v, func() error {
		_, err := v.Neighbors("note00007", index.NeighborOptions{Depth: 2})
		return err
	})
}

func BenchmarkVaultOverview10k(b *testing.B) {
	v := benchVault(b)
	check, err := v.Overview(index.Filter{}, 10)
	if err != nil || check.Notes != benchNotes || len(check.Hubs) == 0 {
		b.Fatalf("no results to measure: %+v, %v", check, err)
	}
	measured(b, v, func() error {
		_, err := v.Overview(index.Filter{}, 10)
		return err
	})
}

func BenchmarkVaultGetOrphanedNotes10k(b *testing.B) {
	v := benchVault(b)
	check, err := v.GetOrphanedNotes()
	if err != nil || len(check) == 0 {
		b.Fatalf("no results to measure: %d, %v", len(check), err)
	}
	measured(b, v, func() error {
		_, err := v.GetOrphanedNotes()
		return err
	})
}
