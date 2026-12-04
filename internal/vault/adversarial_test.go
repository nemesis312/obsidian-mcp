package vault

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
	"github.com/nemesis312/obsidian-mcp/v2/internal/testvault"
)

// The review-focus list of the phase 4 plan, one operation each, on the
// adversarial vault: a 5 MB note of distinct tokens, a 1 MB token, a
// combining-mark flood, 100,000 headings, a note with 100,000 links, a hub with
// 10,000 backlinks, a chain of 2,000 notes, a clique of 300, a self-link and a
// cycle, 50,000 tags. Each completes in under 2 seconds (scaled under the race
// detector) with a bounded response, and the index of the whole vault stays
// under 300 MB. The cursor of 1 MB is a tool argument: TestEveryToolUnderCap10k
// in internal/tools sends it.
func TestAdversarial(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the adversarial vault")
	}
	dir := t.TempDir()
	cases := testvault.Adversarial(t, dir)
	if len(cases) < 15 {
		t.Fatalf("the adversarial vault has %d cases", len(cases))
	}
	v, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	const limit = 2 * time.Second

	var m0, m1 runtime.MemStats
	runtime.GC()
	runtime.GC()
	runtime.ReadMemStats(&m0)
	var ix *index.Index
	costWithinIO(t, "Build", limit, func() (err error) {
		ix, err = index.Build(v)
		return err
	})
	if ix == nil {
		t.Fatal("no index")
	}
	runtime.GC()
	runtime.GC()
	runtime.ReadMemStats(&m1)
	if mb := float64(int64(m1.HeapAlloc)-int64(m0.HeapAlloc)) / (1 << 20); mb > 300 {
		t.Errorf("the index of the adversarial vault retains %.0f MB, want under 300", mb)
	} else {
		t.Logf("index heap of the adversarial vault: %.0f MB", mb)
	}
	runtime.KeepAlive(ix)

	costWithinIO(t, "search_notes for the 5 MB note", limit, func() error {
		p, err := v.Search(ctx, SearchRequest{Query: "distinct tokens tk1", Limit: 10})
		if err == nil && (len(p.Hits) == 0 || len(p.Hits) > 10 || p.SnippetBytes > MaxSnippetBytes) {
			err = fmt.Errorf("%d hits, %d snippet bytes", len(p.Hits), p.SnippetBytes)
		}
		return err
	})
	costWithinIO(t, "search_notes with a 400-word query", limit, func() error {
		p, err := v.Search(ctx, SearchRequest{Query: strings.Repeat("spoke ", 200) + strings.Repeat("hubnote x1 ", 200)})
		if err == nil && (len(p.Hits) > DefaultSearchLimit || len(p.Terms) > 16) {
			err = fmt.Errorf("%d hits, %d terms", len(p.Hits), len(p.Terms))
		}
		return err
	})
	costWithin(t, "query_graph seeded on the hub", limit, func() error {
		r, err := v.QueryGraph(ctx, GraphQueryRequest{Seeds: []string{"hubnote"}, Depth: 3, FanOut: 50, MaxTokens: MaxQueryTokens})
		if err == nil && (r.Visited > queryVisit || r.EstimatedTokens > MaxQueryTokens) {
			err = fmt.Errorf("visited %d, %d tokens", r.Visited, r.EstimatedTokens)
		}
		return err
	})
	costWithin(t, "query_graph with 10,000 seeds", limit, func() error {
		seeds := make([]string, 10000)
		for i := range seeds {
			seeds[i] = fmt.Sprintf("no such note %d", i)
		}
		_, err := v.QueryGraph(ctx, GraphQueryRequest{Seeds: seeds})
		var ns *NoSeedsError
		if !errors.As(err, &ns) || len(ns.Problems) != MaxQuerySeeds {
			return fmt.Errorf("err = %v", err)
		}
		return nil
	})
	costWithin(t, "get_neighbors depth 3 on the hub", limit, func() error {
		p, err := v.Neighbors("hubnote", index.NeighborOptions{Depth: 3})
		if err == nil && (len(p.Items) == 0 || len(p.Items) > index.MaxNeighborVisit) {
			err = fmt.Errorf("%d items", len(p.Items))
		}
		return err
	})
	costWithin(t, "find_path across the chain", limit, func() error {
		p, err := v.ShortestPath("chain0000", "chain1999", index.PathOptions{MaxDepth: 10})
		if err == nil && (p.Found || p.Reason != index.ReasonNoPathWithinDepth) {
			err = fmt.Errorf("found %v reason %q", p.Found, p.Reason)
		}
		return err
	})
	costWithin(t, "find_path across the clique", limit, func() error {
		p, err := v.ShortestPath("clique000", "clique299", index.PathOptions{MaxDepth: 10})
		if err == nil && (!p.Found || len(p.Steps) != 1) {
			err = fmt.Errorf("found %v steps %d", p.Found, len(p.Steps))
		}
		return err
	})
	costWithin(t, "get_vault_overview", limit, func() error {
		o, err := v.Overview(index.Filter{}, 25)
		if err == nil && len(o.Hubs) > 25 {
			err = fmt.Errorf("%d hubs", len(o.Hubs))
		}
		return err
	})
	costWithin(t, "list_unresolved_links with the 100,000-link note", limit, func() error {
		p, err := v.UnresolvedPage(index.Filter{}, UnresolvedCursor{}, 100)
		if err == nil && (len(p.Items) == 0 || len(p.Items) > 100) {
			err = fmt.Errorf("%d items", len(p.Items))
		}
		return err
	})
	costWithin(t, "get_link_graph with the 100,000-link note", limit, func() error {
		gp, err := v.GraphPage(index.Filter{}, "", 500, 250, 5000)
		if err == nil && (len(gp.Notes) > 500 || len(gp.Edges) > index.MaxPageEdges+index.MaxPageNoteEdges) {
			err = fmt.Errorf("%d notes %d edges", len(gp.Notes), len(gp.Edges))
		}
		return err
	})
	costWithin(t, "get_orphaned_notes", limit, func() error {
		p, err := v.OrphansPage(index.Filter{}, "", 500)
		if err == nil && len(p.Paths) > 500 {
			err = fmt.Errorf("%d paths", len(p.Paths))
		}
		return err
	})
}
