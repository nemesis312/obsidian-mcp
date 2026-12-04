package vault

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/search"
)

func hasNote(notes []string, sub string) bool {
	for _, n := range notes {
		if strings.Contains(n, sub) {
			return true
		}
	}
	return false
}

// The notes about the arguments are paid for before any node and always
// returned, at every budget, and the response is within the budget unless it says
// it is over it.
func TestQueryGraphExtraNotesAreAlwaysReturned(t *testing.T) {
	v := newTestVault(t)
	writeRaw(t, v, "A.md", "# A\n[[B]] [[C]]\n")
	writeRaw(t, v, "B.md", "# B\n[[C]]\n")
	writeRaw(t, v, "C.md", "# C\n")
	extras := []string{
		`"dpeth" is not a parameter of this tool and was ignored. Did you mean depth?`,
		"depth was 9, above the maximum of 3; 3 was used.",
		"The folder parameter was ignored: it only chooses start notes from a query, and seeds were given.",
		"5 of the 25 seeds were not used: only the first 20 are used in one call. Call again with the other 5 seeds to cover them.",
	}
	for _, budget := range []int{100, 150, 599, 600, 601, 2000, 8000} {
		r, err := v.QueryGraph(context.Background(), GraphQueryRequest{Seeds: []string{"A"}, Depth: 2, MaxTokens: budget, ExtraNotes: extras})
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"dpeth", "depth was 9", "folder parameter", "5 of the 25"} {
			if !hasNote(r.Notes, want) {
				t.Errorf("budget %d: note %q lost: %v", budget, want, r.Notes)
			}
		}
		got := tokensOf(r)
		if got > budget && !r.OverBudget {
			t.Errorf("budget %d: %d tokens without over_budget", budget, got)
		}
		if got <= budget && r.OverBudget {
			t.Errorf("budget %d: over_budget with %d tokens", budget, got)
		}
		if r.EstimatedTokens < got {
			t.Errorf("budget %d: estimated %d < real %d", budget, r.EstimatedTokens, got)
		}
		if budget <= 150 && len(r.Nodes) > 1 {
			t.Errorf("budget %d: %d nodes returned next to the notes", budget, len(r.Nodes))
		}
		if budget == 8000 && (len(r.Nodes) != 3 || r.OverBudget || r.Truncated) {
			t.Errorf("a roomy budget holds everything: %+v", r.Nodes)
		}
	}
}

// The worst case of the exception: a first seed whose path is the longest a tool
// returns (1,024 bytes of two-byte letters), a long title and tags. It comes back as
// its path alone, the cost has a fixed bound and the response says so.
func TestQueryGraphFirstSeedExceptionIsBounded(t *testing.T) {
	path := strings.Repeat("é", 512)
	if len(path) != 1024 {
		t.Fatal(len(path))
	}
	node := QueryNode{Path: path, Title: strings.Repeat("ñ", 100), Why: "seed: matched the query in title, body (score 8.41)",
		Snippet: strings.Repeat("ñandú ", 40), Tags: []string{"a", "b", "c", "d", "e", "f", "g", "h"}, Score: 8.41}
	pathTokens := search.EstimateTokens(path)
	for _, budget := range []int{100, 150, 599, 600, 601, 700} {
		for _, extras := range [][]string{nil, {"depth was 9, above the maximum of 3; 3 was used."}} {
			res := GraphQueryResult{Visited: 3, MaxTokens: budget, Depth: 2, FanOut: 20, Notes: extras,
				SeedProblems: []SeedProblem{{Seed: "x", Reason: "not_found"}}}
			finishQuery(&res, []QueryNode{node}, []int{0}, nil, queryCtx{})
			b, _ := res.CompactJSON()
			got := search.EstimateTokens(string(b))
			if len(res.Nodes) != 1 || res.Nodes[0].Path != path {
				t.Fatalf("budget %d: the path is the identity and must be returned: %+v", budget, res.Nodes)
			}
			if n := res.Nodes[0]; n.Title != "" || n.Snippet != "" || len(n.Tags) != 0 || len(res.Seeds) != 0 || len(res.SeedProblems) != 0 || len(res.Edges) != 0 {
				t.Errorf("budget %d: more than the path: %+v", budget, res)
			}
			if got > pathTokens+250 {
				t.Errorf("budget %d: %d tokens, the bound is the path (%d) plus a fixed %d", budget, got, pathTokens, 250)
			}
			if res.OverBudget != (got > budget) || res.EstimatedTokens < got {
				t.Errorf("budget %d: over_budget=%v, %d real, %d stated", budget, res.OverBudget, got, res.EstimatedTokens)
			}
			if !hasNote(res.Notes, "too small") || !hasNote(res.Notes, "Send max_tokens") {
				t.Errorf("budget %d: notes %v", budget, res.Notes)
			}
			if len(extras) > 0 && !hasNote(res.Notes, "depth was 9") {
				t.Errorf("budget %d: the argument note was lost", budget)
			}
		}
	}
}

// Counts and notes describe the nodes that are returned, also when the caller's
// size check drops some, and the seeds list follows.
func TestQueryGraphFitsDropsAreCountedAndPruned(t *testing.T) {
	v := newTestVault(t)
	var sb strings.Builder
	for i := 0; i < 10; i++ {
		fmt.Fprintf(&sb, "[[N%d]] ", i)
		writeRaw(t, v, fmt.Sprintf("N%d.md", i), fmt.Sprintf("# N%d\n", i))
	}
	writeRaw(t, v, "Hub.md", "# Hub\n"+sb.String())
	writeRaw(t, v, "S2.md", "# S2\n[[Hub]]\n")
	limit := 1500
	r, err := v.QueryGraph(context.Background(), GraphQueryRequest{Seeds: []string{"Hub", "S2"}, Depth: 1, FanOut: 50, MaxTokens: 8000,
		Fits: func(b []byte) bool { return len(b) <= limit }})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := r.CompactJSON()
	if len(b) > limit || r.OmittedNodes+len(r.Nodes) != r.Visited || !hasNote(r.Notes, "size limit") || strings.Contains(strings.Join(r.Notes, " "), "did not fit max_tokens") {
		t.Fatalf("%d bytes, omitted %d + %d of %d, notes %v", len(b), r.OmittedNodes, len(r.Nodes), r.Visited, r.Notes)
	}
	// A limit so small that one seed is left prunes the other from seeds.
	limit = 700
	r, _ = v.QueryGraph(context.Background(), GraphQueryRequest{Seeds: []string{"Hub", "S2"}, Depth: 1, FanOut: 50, MaxTokens: 8000,
		Fits: func(b []byte) bool { return len(b) <= limit }})
	in := map[string]bool{}
	for _, n := range r.Nodes {
		in[n.Path] = true
	}
	for _, s := range r.Seeds {
		if !in[s] {
			t.Errorf("seed %s listed but dropped", s)
		}
	}
	depth0 := 0
	for _, n := range r.Nodes {
		if n.Depth == 0 {
			depth0++
		}
	}
	if len(r.Seeds) != depth0 {
		t.Errorf("seeds %v vs %d depth-0 nodes", r.Seeds, depth0)
	}
	// The fanout count comes from the returned nodes.
	r, _ = v.QueryGraph(context.Background(), GraphQueryRequest{Seeds: []string{"Hub"}, Depth: 1, FanOut: 3, MaxTokens: 8000})
	more := 0
	for _, n := range r.Nodes {
		more += n.More
	}
	if more != 8 || !hasNote(r.Notes, "8 neighbors of the returned notes were left out by fanout 3") {
		t.Errorf("more=%d notes=%v", more, r.Notes)
	}
}

func TestQueryGraphSeedLimitsAndMessages(t *testing.T) {
	v := newTestVault(t)
	writeRaw(t, v, "A.md", "# A\n")
	long1024 := strings.Repeat("x", 1021) + ".md"
	long1025 := strings.Repeat("x", 1022) + ".md"
	r, err := v.QueryGraph(context.Background(), GraphQueryRequest{Seeds: []string{"A", long1024, long1025, "a\x00b"}})
	if err != nil {
		t.Fatal(err)
	}
	reasons := map[string]SeedProblem{}
	for _, p := range r.SeedProblems {
		reasons[p.Reason] = p
	}
	if reasons["too_long"].Reason == "" || reasons["not_found"].Reason == "" {
		t.Errorf("1,024 bytes is a name (not_found here), 1,025 is too_long: %+v", r.SeedProblems)
	}
	if m := reasons["invalid"].Message; m != "invalid path" {
		t.Errorf("the internal code must not be shown: %q", m)
	}
	if !hasNote(r.Notes, "3 seeds were not used") {
		t.Errorf("notes: %v", r.Notes)
	}
	r, _ = v.QueryGraph(context.Background(), GraphQueryRequest{Seeds: []string{"A", "nope"}})
	if !hasNote(r.Notes, "1 seed was not used") {
		t.Errorf("grammar: %v", r.Notes)
	}
}

// finishQuery derives the seeds list, the fanout count and the notes from the
// nodes that are left, whatever drops the others (the token budget or Fits).
func TestFinishQueryDerivesEverythingFromTheReturnedNodes(t *testing.T) {
	mk := func(p string, depth, more int) QueryNode {
		return QueryNode{Path: p, Why: "seed: given by the caller", Depth: depth, More: more}
	}
	nodes := []QueryNode{mk("a.md", 0, 3), mk("b.md", 0, 0), mk("c.md", 1, 5), mk("d.md", 1, 4)}
	counts := []int{0, 0, 0, 0}
	run := func(budget int, fits func([]byte) bool) GraphQueryResult {
		res := GraphQueryResult{Visited: 4, MaxTokens: budget, Depth: 2, FanOut: 2}
		finishQuery(&res, nodes, counts, nil, queryCtx{fits: fits})
		return res
	}
	// Fits drops c.md and d.md: the 9 neighbors they lost are not counted.
	res := run(8000, func(b []byte) bool { return !strings.Contains(string(b), `"c.md"`) })
	if len(res.Nodes) != 2 || res.OmittedNodes != 2 || !hasNote(res.Notes, "3 neighbors of the returned notes were left out by fanout 2") || !hasNote(res.Notes, "2 more reached notes were left out") {
		t.Errorf("%+v", res)
	}
	// Fits drops b.md too: b is a seed and leaves the seeds list.
	res = run(8000, func(b []byte) bool { return !strings.Contains(string(b), `"b.md"`) })
	if len(res.Nodes) != 1 || len(res.Seeds) != 1 || res.Seeds[0] != "a.md" {
		t.Errorf("seeds %v nodes %d", res.Seeds, len(res.Nodes))
	}
	// The same under the token budget alone.
	res = run(100, nil)
	if len(res.Nodes) > 1 || len(res.Seeds) > len(res.Nodes) {
		t.Errorf("seeds %v nodes %d", res.Seeds, len(res.Nodes))
	}
	if len(res.Nodes) == 1 && hasNote(res.Notes, "neighbors of the returned notes") && !hasNote(res.Notes, "3 neighbors of the returned notes") {
		t.Errorf("notes %v", res.Notes)
	}
}
