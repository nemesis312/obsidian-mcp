package vault

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
	"github.com/nemesis312/obsidian-mcp/v2/internal/search"
)

func nodePaths(r GraphQueryResult) []string {
	var out []string
	for _, n := range r.Nodes {
		out = append(out, n.Path)
	}
	return out
}

func nodeByPath(t *testing.T, r GraphQueryResult, p string) QueryNode {
	t.Helper()
	for _, n := range r.Nodes {
		if n.Path == p {
			return n
		}
	}
	t.Fatalf("%s not in %v", p, nodePaths(r))
	return QueryNode{}
}

func TestQueryGraphSeedsFromQuery(t *testing.T) {
	v := queryFixture(t)
	r, err := v.QueryGraph(context.Background(), GraphQueryRequest{Query: "rotation"})
	if err != nil {
		t.Fatal(err)
	}
	// Both notes that say "rotation" are seeds; the graph around them follows.
	if got := strings.Join(sorted(r.Seeds), ","); got != "auth/Auth Design.md,auth/Old Auth.md" {
		t.Fatalf("seeds = %v", r.Seeds)
	}
	seed := nodeByPath(t, r, "auth/Auth Design.md")
	if seed.Depth != 0 || !strings.HasPrefix(seed.Why, "seed: matched the query in ") || !strings.Contains(seed.Why, "(score ") {
		t.Errorf("seed = %+v", seed)
	}
	if !strings.Contains(seed.Snippet, "**rotation**") {
		t.Errorf("a searched seed has the matching passage, got %q", seed.Snippet)
	}
	if r.Depth != DefaultQueryDepth || r.FanOut != DefaultQueryFanOut || r.MaxTokens != DefaultQueryTokens || r.QueryTotal != 2 {
		t.Errorf("effective %d/%d/%d total %d", r.Depth, r.FanOut, r.MaxTokens, r.QueryTotal)
	}
	if got := nodeByPath(t, r, "Session Store.md"); got.Depth != 1 || got.Via != "auth/Auth Design.md" {
		t.Errorf("Session Store = %+v", got)
	}
	// A query nobody matches is an explained empty answer, not an error.
	r, err = v.QueryGraph(context.Background(), GraphQueryRequest{Query: "nonexistentword"})
	if err != nil || len(r.Nodes) != 0 || len(r.Notes) == 0 || r.Nodes == nil || r.Seeds == nil {
		t.Errorf("no match: %+v, %v", r, err)
	}
	// The filter shrinks the seeding.
	r, err = v.QueryGraph(context.Background(), GraphQueryRequest{Query: "rotation", Filter: index.Filter{Project: "alpha"}, Depth: 1})
	if err != nil || strings.Join(r.Seeds, ",") != "auth/Auth Design.md" {
		t.Errorf("filtered seeds = %v, %v", r.Seeds, err)
	}
	// Input errors.
	for name, req := range map[string]GraphQueryRequest{
		"nothing":           {},
		"no words":          {Query: "?!"},
		"bad filter":        {Query: "rotation", Filter: index.Filter{Folder: "../x"}},
		"negative depth":    {Query: "rotation", Depth: -1},
		"bad relation name": {Query: "rotation", Relation: strings.Repeat("x", 100)},
		"unknown relation":  {Query: "rotation", Relation: "nosuchrel"},
	} {
		if _, err := v.QueryGraph(context.Background(), req); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestQueryGraphExplicitSeeds(t *testing.T) {
	v := queryFixture(t)
	writeRaw(t, v, "x/Dup.md", "# Dup\n")
	writeRaw(t, v, "y/Dup.md", "# Dup\n")
	secret := "/abs/" + strings.Repeat("z", 300)
	r, err := v.QueryGraph(context.Background(), GraphQueryRequest{
		Seeds: []string{"Auth Design", "auth/Old Auth.md", "auth design", "Dup", "Nope Nope", "", "Img.png", secret, strings.Repeat("q", 600)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(r.Seeds, ",") != "auth/Auth Design.md,auth/Old Auth.md" {
		t.Errorf("seeds = %v (the duplicate spelling counts once)", r.Seeds)
	}
	reasons := map[string]SeedProblem{}
	for _, p := range r.SeedProblems {
		reasons[p.Reason+":"+p.Seed] = p
		if len(p.Seed) > MaxErrText+4 {
			t.Errorf("problem echoes %d bytes", len(p.Seed))
		}
	}
	if p, ok := reasons["ambiguous:Dup"]; !ok || strings.Join(p.Candidates, ",") != "x/Dup.md,y/Dup.md" {
		t.Errorf("ambiguous seed: %+v", r.SeedProblems)
	}
	if _, ok := reasons["not_found:Nope Nope"]; !ok {
		t.Errorf("missing seed: %+v", r.SeedProblems)
	}
	if _, ok := reasons["empty:"]; !ok {
		t.Errorf("empty seed: %+v", r.SeedProblems)
	}
	if _, ok := reasons["attachment:Img.png"]; !ok {
		t.Errorf("an attachment is not a seed: %+v", r.SeedProblems)
	}
	for _, p := range r.SeedProblems {
		if p.Reason == "not_found" && len(p.Candidates) != 0 {
			t.Errorf("a missing seed carries suggestions: %+v", p)
		}
	}
	if n := nodeByPath(t, r, "auth/Auth Design.md"); n.Why != "seed: given by the caller" || n.Depth != 0 {
		t.Errorf("seed node = %+v", n)
	}

	// None valid is an error that names the problems.
	_, err = v.QueryGraph(context.Background(), GraphQueryRequest{Seeds: []string{"Nope", "Dup"}})
	var ns *NoSeedsError
	if !errors.As(err, &ns) || len(ns.Problems) != 2 {
		t.Errorf("no valid seed: %v", err)
	}

	// More than MaxQuerySeeds: the rest are reported, not silently dropped.
	var many []string
	for i := 0; i < 30; i++ {
		many = append(many, fmt.Sprintf("auth/Old Auth.md%d", i))
	}
	many[0] = "Lonely"
	r, err = v.QueryGraph(context.Background(), GraphQueryRequest{Seeds: many})
	if err != nil || r.SeedsIgnored != 10 || len(r.SeedProblems) != 19 {
		t.Errorf("30 seeds: ignored %d problems %d, %v", r.SeedsIgnored, len(r.SeedProblems), err)
	}
}

func TestQueryGraphWhy(t *testing.T) {
	v := queryFixture(t)
	writeRaw(t, v, "Tag One.md", "---\ntags: [rare]\n---\n# Tag One\n\nbody\n")
	writeRaw(t, v, "Tag Two.md", "---\ntags: [rare]\n---\n# Tag Two\n\nbody\n")
	ctx := context.Background()
	r, err := v.QueryGraph(ctx, GraphQueryRequest{Seeds: []string{"Auth Design"}})
	if err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]string{
		"Session Store.md":    "auth/Auth Design.md links to this note",
		"notes/Linker.md":     "this note links to auth/Auth Design.md",
		"auth/Old Auth.md":    "auth/Auth Design.md --supersedes--> this note",
		"auth/Auth Design.md": "seed: given by the caller",
	} {
		n := nodeByPath(t, r, p)
		if n.Why != want {
			t.Errorf("why(%s) = %q, want %q", p, n.Why, want)
		}
	}
	if n := nodeByPath(t, r, "auth/Old Auth.md"); n.Relation != "supersedes" || n.Via != "auth/Auth Design.md" {
		t.Errorf("typed node = %+v", n)
	}
	// Seen from the other end, the typed link names the direction the other way.
	r, err = v.QueryGraph(ctx, GraphQueryRequest{Seeds: []string{"Old Auth"}, Depth: 1})
	if err != nil {
		t.Fatal(err)
	}
	if n := nodeByPath(t, r, "auth/Auth Design.md"); n.Why != "this note --supersedes--> auth/Old Auth.md" || n.Relation != "supersedes" {
		t.Errorf("reverse typed node = %+v", n)
	}
	// Tags hops are off by default and say so when on.
	r, err = v.QueryGraph(ctx, GraphQueryRequest{Seeds: []string{"Tag One"}})
	if err != nil || len(r.Nodes) != 1 {
		t.Fatalf("without include_tags: %v, %v", nodePaths(r), err)
	}
	r, err = v.QueryGraph(ctx, GraphQueryRequest{Seeds: []string{"Tag One"}, IncludeTags: true})
	if err != nil {
		t.Fatal(err)
	}
	if n := nodeByPath(t, r, "Tag Two.md"); n.Why != "shares tag #rare with Tag One.md" || n.Relation != "" {
		t.Errorf("tag hop = %+v", n)
	}
	// The sentence for a plain link out of the seed.
	r, err = v.QueryGraph(ctx, GraphQueryRequest{Query: "rotation", Depth: 1})
	if err != nil {
		t.Fatal(err)
	}
	if n := nodeByPath(t, r, "auth/Auth Design.md"); !strings.HasPrefix(n.Why, "seed: matched the query in ") || !strings.Contains(n.Why, "body") {
		t.Errorf("seed why = %q", n.Why)
	}
}

func TestQueryGraphRelationAndDepth(t *testing.T) {
	v := queryFixture(t)
	ctx := context.Background()
	r, err := v.QueryGraph(ctx, GraphQueryRequest{Seeds: []string{"Auth Design"}, Relation: "Supersedes"})
	if err != nil || strings.Join(nodePaths(r), ",") != "auth/Auth Design.md,auth/Old Auth.md" {
		t.Errorf("relation: %v, %v", nodePaths(r), err)
	}
	r, err = v.QueryGraph(ctx, GraphQueryRequest{Seeds: []string{"Auth Design"}, Relation: "links_to", Depth: 1})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(nodePaths(r), ",") != "auth/Auth Design.md,Session Store.md,notes/Linker.md" && strings.Join(nodePaths(r), ",") != "auth/Auth Design.md,notes/Linker.md,Session Store.md" {
		t.Errorf("links_to: %v", nodePaths(r))
	}
	// Depth 1 versus 2: Old Auth is one hop away, Session Store's other neighbors two.
	r1, _ := v.QueryGraph(ctx, GraphQueryRequest{Seeds: []string{"Old Auth"}, Depth: 1})
	r2, _ := v.QueryGraph(ctx, GraphQueryRequest{Seeds: []string{"Old Auth"}, Depth: 2})
	if len(r1.Nodes) != 2 || len(r2.Nodes) != 4 {
		t.Errorf("depth 1: %v; depth 2: %v", nodePaths(r1), nodePaths(r2))
	}
	// A cap is applied and said.
	r, err = v.QueryGraph(ctx, GraphQueryRequest{Seeds: []string{"Old Auth"}, Depth: 9, FanOut: 500, MaxTokens: 99999})
	if err != nil || r.Depth != MaxQueryDepth || r.FanOut != MaxQueryFanOut || r.MaxTokens != MaxQueryTokens || len(r.Notes) != 3 {
		t.Errorf("caps: %d/%d/%d notes %v, %v", r.Depth, r.FanOut, r.MaxTokens, r.Notes, err)
	}
	// Edges join returned nodes only, and each carries its relation.
	r, _ = v.QueryGraph(ctx, GraphQueryRequest{Seeds: []string{"Auth Design"}, Depth: 1})
	in := map[string]bool{}
	for _, n := range r.Nodes {
		in[n.Path] = true
	}
	var typed bool
	for _, e := range r.Edges {
		if !in[e.From] || !in[e.To] || e.Relation == "" {
			t.Errorf("edge %+v leaves the node set or has no relation", e)
		}
		typed = typed || e.Relation == "supersedes"
	}
	if !typed {
		t.Errorf("the typed edge is missing: %+v", r.Edges)
	}
}

func hubVault(t *testing.T, spokes int) *Vault {
	t.Helper()
	v := newTestVault(t)
	var sb strings.Builder
	sb.WriteString("# Hub Topic\n\nhubword is the topic.\n")
	for i := 0; i < spokes; i++ {
		fmt.Fprintf(&sb, "[[spoke%05d]] ", i)
		writeRaw(t, v, fmt.Sprintf("s/spoke%05d.md", i), fmt.Sprintf("# Spoke %d\n\nspokeword number %d\n", i, i))
	}
	writeRaw(t, v, "Hub Topic.md", sb.String())
	return v
}

func TestQueryGraphHubFanOut(t *testing.T) {
	v := hubVault(t, 5000)
	r, err := v.QueryGraph(context.Background(), GraphQueryRequest{Seeds: []string{"Hub Topic"}, Depth: 1, MaxTokens: MaxQueryTokens})
	if err != nil {
		t.Fatal(err)
	}
	hub := nodeByPath(t, r, "Hub Topic.md")
	if hub.More != 4980 {
		t.Errorf("hub more = %d, want 4980", hub.More)
	}
	if r.Visited != 21 || !r.Truncated {
		t.Errorf("visited %d truncated %v; want the hub and its 20 best, truncated", r.Visited, r.Truncated)
	}
	joined := strings.Join(r.Notes, " ")
	if !strings.Contains(joined, "4980 neighbors of the returned notes were left out by fanout 20") {
		t.Errorf("notes = %v", r.Notes)
	}
	// A query that scores the spokes picks the best ones (by score), not the first.
	r, err = v.QueryGraph(context.Background(), GraphQueryRequest{Query: "hubword", Depth: 1})
	if err != nil || r.Seeds[0] != "Hub Topic.md" {
		t.Fatalf("%v, %v", r.Seeds, err)
	}
	// The expansion bound is visible: depth 2 over a hub cannot pass 2,000.
	r, err = v.QueryGraph(context.Background(), GraphQueryRequest{Seeds: []string{"Hub Topic"}, Depth: 3, FanOut: 50})
	if err != nil || r.Visited > queryVisit {
		t.Errorf("visited %d, %v", r.Visited, err)
	}
}

func TestQueryGraphBudget(t *testing.T) {
	v := newTestVault(t)
	// A seed with 40 neighbors, each with a long title and summary.
	var sb strings.Builder
	sb.WriteString("# Center\n\ncenterword\n")
	for i := 0; i < 40; i++ {
		fmt.Fprintf(&sb, "[[Neighbor %02d]] ", i)
		writeRaw(t, v, fmt.Sprintf("Neighbor %02d.md", i), fmt.Sprintf("# Neighbor %02d\n\n%s\n", i, strings.Repeat("a long summary sentence for the budget ", 8)))
	}
	writeRaw(t, v, "Center.md", sb.String())
	writeRaw(t, v, "Other Seed.md", "# Other Seed\n\ncenterword centerword centerword centerword\n")
	ctx := context.Background()

	var prev int
	for _, budget := range []int{200, 2000, 8000} {
		r, err := v.QueryGraph(ctx, GraphQueryRequest{Query: "centerword", Depth: 1, FanOut: 50, MaxTokens: budget})
		if err != nil {
			t.Fatal(err)
		}
		if r.EstimatedTokens > budget {
			t.Errorf("budget %d: estimated %d", budget, r.EstimatedTokens)
		}
		// The estimate is honest: the real JSON of what is returned is no bigger.
		body, _ := json.Marshal(struct {
			N []QueryNode
			E []QueryEdge
		}{r.Nodes, r.Edges})
		if got := search.EstimateTokens(string(body)); got > r.EstimatedTokens {
			t.Errorf("budget %d: the nodes and edges cost %d tokens, more than the estimate %d", budget, got, r.EstimatedTokens)
		}
		if len(r.Nodes) == 0 || len(r.Seeds) == 0 || r.Nodes[0].Depth != 0 {
			t.Fatalf("budget %d: nodes %v", budget, nodePaths(r))
		}
		seedsFirst := true
		for i, n := range r.Nodes {
			if n.Depth == 0 && i > 0 && r.Nodes[i-1].Depth != 0 {
				seedsFirst = false
			}
		}
		if !seedsFirst {
			t.Errorf("budget %d: a seed after a non-seed: %v", budget, nodePaths(r))
		}
		if r.OmittedNodes+len(r.Nodes) != r.Visited {
			t.Errorf("budget %d: omitted %d + returned %d != visited %d", budget, r.OmittedNodes, len(r.Nodes), r.Visited)
		}
		if (r.OmittedNodes > 0) != r.Truncated && r.OmittedNodes > 0 {
			t.Errorf("budget %d: omitted %d but truncated %v", budget, r.OmittedNodes, r.Truncated)
		}
		if r.OmittedNodes > 0 && !strings.Contains(strings.Join(r.Notes, " "), "max_tokens") {
			t.Errorf("budget %d: no hint in %v", budget, r.Notes)
		}
		if len(r.Nodes) < prev {
			t.Errorf("budget %d returned fewer nodes (%d) than a smaller budget (%d)", budget, len(r.Nodes), prev)
		}
		prev = len(r.Nodes)
		// A node's via is always returned too: the answer is connected.
		have := map[string]bool{}
		for _, n := range r.Nodes {
			if n.Via != "" && !have[n.Via] {
				t.Errorf("budget %d: %s is via %s, which is not returned before it", budget, n.Path, n.Via)
			}
			have[n.Path] = true
		}
	}
	// 200 tokens cut it; 8000 holds all 42.
	small, _ := v.QueryGraph(ctx, GraphQueryRequest{Query: "centerword", Depth: 1, FanOut: 50, MaxTokens: 200})
	big, _ := v.QueryGraph(ctx, GraphQueryRequest{Query: "centerword", Depth: 1, FanOut: 50, MaxTokens: 8000})
	if !small.Truncated || small.OmittedNodes == 0 || big.OmittedNodes != 0 || len(big.Nodes) != 42 {
		t.Errorf("small: omitted %d truncated %v; big: %d nodes omitted %d", small.OmittedNodes, small.Truncated, len(big.Nodes), big.OmittedNodes)
	}
	// A budget below the smallest is raised and said.
	r, err := v.QueryGraph(ctx, GraphQueryRequest{Seeds: []string{"Center"}, MaxTokens: 5})
	if err != nil || r.MaxTokens != MinQueryTokens || len(r.Nodes) == 0 {
		t.Errorf("tiny budget: %d, %d nodes, %v", r.MaxTokens, len(r.Nodes), err)
	}
}

func TestQueryGraphFirstSeedAlwaysReturned(t *testing.T) {
	v := newTestVault(t)
	var tags []string
	for i := 0; i < 8; i++ {
		tags = append(tags, fmt.Sprintf("tag%d", i))
	}
	writeRaw(t, v, "Big Seed.md", "---\ntitle: "+strings.Repeat("Ñandú ", 30)+"\ntags: ["+strings.Join(tags, ", ")+"]\n---\n"+strings.Repeat("ñandú summary ", 40)+"\n")
	r, err := v.QueryGraph(context.Background(), GraphQueryRequest{Seeds: []string{"Big Seed"}, MaxTokens: MinQueryTokens})
	if err != nil || len(r.Nodes) != 1 {
		t.Fatalf("%+v, %v", r, err)
	}
	if !strings.Contains(strings.Join(r.Notes, " "), "too small") {
		t.Errorf("notes = %v", r.Notes)
	}
}

func TestQueryGraphNoFileReadsForNonSeeds(t *testing.T) {
	v := hubVault(t, 300)
	if _, err := v.QueryGraph(context.Background(), GraphQueryRequest{Seeds: []string{"Hub Topic"}}); err != nil { // builds the index
		t.Fatal(err)
	}
	var reads atomic.Int32
	readNoteHook.set(func() { reads.Add(1) })
	t.Cleanup(func() { readNoteHook.set(nil) })

	r, err := v.QueryGraph(context.Background(), GraphQueryRequest{Seeds: []string{"Hub Topic"}, Depth: 2, MaxTokens: MaxQueryTokens})
	if err != nil || len(r.Nodes) < 20 {
		t.Fatalf("%d nodes, %v", len(r.Nodes), err)
	}
	if n := reads.Load(); n != 0 {
		t.Errorf("explicit seeds with no query: %d reads, want 0 (summaries only)", n)
	}
	reads.Store(0)
	r, err = v.QueryGraph(context.Background(), GraphQueryRequest{Query: "hubword", Depth: 2, MaxTokens: MaxQueryTokens})
	if err != nil || len(r.Nodes) < 20 {
		t.Fatalf("%d nodes, %v", len(r.Nodes), err)
	}
	if n, seeds := int(reads.Load()), len(r.Seeds); n > seeds || n == 0 {
		t.Errorf("%d reads for %d seeds and %d nodes, want at most one per seed", n, seeds, len(r.Nodes))
	}
}

func TestQueryGraphSnippetsAreClean(t *testing.T) {
	v := newTestVault(t)
	writeRaw(t, v, "Evil.md", "# Evil\n\nneedle \x1b[2J ‮hidden\n")
	r, err := v.QueryGraph(context.Background(), GraphQueryRequest{Query: "needle"})
	if err != nil || len(r.Nodes) != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	if s := r.Nodes[0].Snippet; strings.ContainsAny(s, "\x1b‮") || !strings.Contains(s, "**needle**") {
		t.Errorf("snippet = %q", s)
	}
}

func TestQueryGraphCancelled(t *testing.T) {
	v := queryFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := v.QueryGraph(ctx, GraphQueryRequest{Query: "rotation"}); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
}
