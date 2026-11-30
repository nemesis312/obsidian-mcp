package tools_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/nemesis312/obsidian-mcp/internal/search"
	"github.com/nemesis312/obsidian-mcp/internal/testvault"
	"github.com/nemesis312/obsidian-mcp/internal/tools"
)

func init() {
	declareSweep("query_graph", sweepConfig{
		Defaults: map[string]any{"query": "A"}, NeedsArgs: true,
	})
	declareSweep("get_neighbors", sweepConfig{
		Defaults:  map[string]any{"path": "A"},
		ChainArgs: map[string]any{"path": "hub", "direction": "in", "limit": 10}, ItemsKey: "neighbors",
	})
	// No Defaults: the sweep would then require a hostile from or to to get
	// past "note not found", which is the correct answer to a hostile name.
	declareSweep("find_path", sweepConfig{})
}

// ---- fixtures and decoding ----

// graphEnv is a small vault with links, typed relations, a ghost, an
// attachment, an ambiguous name, an island and a chain.
func graphEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	e.write("auth.md", "---\ntitle: Auth\ntags: [security]\n---\n# Auth\nToken refresh flow with login. [[tokens]] [[sessions]]\n")
	e.write("tokens.md", "# Tokens\nRefresh token rotation. [[sessions]]\n")
	e.write("sessions.md", "# Sessions\nLogin sessions. [[cookies]]\n")
	e.write("cookies.md", "# Cookies\nNothing else here.\n")
	e.write("old-auth.md", "# Old auth\nLegacy login. [[auth]]\n")
	e.write("new-auth.md", "---\nrelations:\n  supersedes: \"[[old-auth]]\"\ntags: [security]\n---\n# New auth\nReplacement flow.\n")
	e.write("island.md", "# Island\nzebra zebra\n")
	e.write("ghosty.md", "# Ghosty\nzebra [[Missing note]] ![[pic.png]]\n")
	e.write("pic.png", "png")
	e.write("a/Dup.md", "# Dup A\n")
	e.write("b/Dup.md", "# Dup B\n")
	e.write("t1.md", "---\ntags: [rare]\n---\n# T1\nuniqueone\n")
	e.write("t2.md", "---\ntags: [rare]\n---\n# T2\nuniquetwo\n")
	for i := 1; i <= 14; i++ {
		body := fmt.Sprintf("# Step %d\n", i)
		if i < 14 {
			body += fmt.Sprintf("[[step%02d]]\n", i+1)
		}
		e.write(fmt.Sprintf("chain/step%02d.md", i), body)
	}
	return e
}

type qgNode struct {
	Path     string   `json:"path"`
	Title    string   `json:"title"`
	Why      string   `json:"why"`
	Via      string   `json:"via"`
	Relation string   `json:"relation"`
	Snippet  string   `json:"snippet"`
	Depth    int      `json:"depth"`
	Score    float64  `json:"score"`
	More     int      `json:"more"`
	Tags     []string `json:"tags"`
}

type qgOut struct {
	Seeds        []string `json:"seeds"`
	SeedProblems []struct {
		Seed       string   `json:"seed"`
		Reason     string   `json:"reason"`
		Message    string   `json:"message"`
		Candidates []string `json:"candidates"`
	} `json:"seed_problems"`
	Nodes []qgNode `json:"nodes"`
	Edges []struct {
		From     string `json:"from"`
		To       string `json:"to"`
		Relation string `json:"relation"`
	} `json:"edges"`
	Visited         int      `json:"visited"`
	EstimatedTokens int      `json:"estimated_tokens"`
	OmittedNodes    int      `json:"omitted_nodes"`
	Truncated       bool     `json:"truncated"`
	Depth           int      `json:"depth"`
	FanOut          int      `json:"fanout"`
	MaxTokens       int      `json:"max_tokens"`
	VisitCapped     bool     `json:"visit_capped"`
	Notes           []string `json:"notes"`
}

func (o qgOut) paths() []string {
	var p []string
	for _, n := range o.Nodes {
		p = append(p, n.Path)
	}
	return p
}

func (o qgOut) node(path string) (qgNode, bool) {
	for _, n := range o.Nodes {
		if n.Path == path {
			return n, true
		}
	}
	return qgNode{}, false
}

func (e *env) qg(args map[string]any) (qgOut, string) {
	e.t.Helper()
	text, isErr := e.call("query_graph", args)
	if isErr {
		e.t.Fatalf("query_graph(%v): %s", args, text)
	}
	var out qgOut
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		e.t.Fatalf("query_graph(%v) is not JSON: %v\n%s", args, err, text)
	}
	return out, text
}

func (e *env) errOf(tool string, args map[string]any) string {
	e.t.Helper()
	text, isErr := e.call(tool, args)
	if !isErr {
		e.t.Fatalf("%s(%v): want an error, got %s", tool, args, text)
	}
	if strings.Contains(text, e.root) {
		e.t.Errorf("%s error leaks the root: %s", tool, text)
	}
	return text
}

type nbItem struct {
	Path        string   `json:"path"`
	PathTooLong bool     `json:"path_too_long"`
	Kind        string   `json:"kind"`
	Depth       int      `json:"depth"`
	Via         string   `json:"via"`
	Relations   []string `json:"relations"`
	Forward     bool     `json:"forward"`
}

type nbOut struct {
	Path        string   `json:"path"`
	Direction   string   `json:"direction"`
	Depth       int      `json:"depth"`
	Relation    string   `json:"relation"`
	Total       int      `json:"total"`
	Returned    int      `json:"returned"`
	Limit       int      `json:"limit"`
	VisitCapped bool     `json:"visit_capped"`
	ScanCapped  bool     `json:"scan_capped"`
	Neighbors   []nbItem `json:"neighbors"`
	Truncated   bool     `json:"truncated"`
	NextCursor  string   `json:"next_cursor"`
	Notes       []string `json:"notes"`
}

func (e *env) nb(args map[string]any) nbOut {
	e.t.Helper()
	text, isErr := e.call("get_neighbors", args)
	if isErr {
		e.t.Fatalf("get_neighbors(%v): %s", args, text)
	}
	var out nbOut
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		e.t.Fatalf("get_neighbors(%v) is not JSON: %v\n%s", args, err, text)
	}
	return out
}

func (o nbOut) paths() []string {
	var p []string
	for _, n := range o.Neighbors {
		p = append(p, n.Path)
	}
	return p
}

type fpOut struct {
	From  string   `json:"from"`
	To    string   `json:"to"`
	Found bool     `json:"found"`
	Len   int      `json:"length"`
	Path  []string `json:"path"`
	Steps []struct {
		From     string `json:"from"`
		To       string `json:"to"`
		Relation string `json:"relation"`
		Forward  bool   `json:"forward"`
	} `json:"steps"`
	Reason  string   `json:"reason"`
	Visited int      `json:"visited"`
	Notes   []string `json:"notes"`
}

func (e *env) fp(args map[string]any) fpOut {
	e.t.Helper()
	text, isErr := e.call("find_path", args)
	if isErr {
		e.t.Fatalf("find_path(%v): %s", args, text)
	}
	var out fpOut
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		e.t.Fatalf("find_path(%v) is not JSON: %v\n%s", args, err, text)
	}
	return out
}

func has(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func wireBytes(text string) int {
	b, _ := json.Marshal(mcp.NewToolResultText(text))
	return len(b)
}

// ---- query_graph ----

func TestQueryGraphTool(t *testing.T) {
	e := graphEnv(t)

	t.Run("seeded by query", func(t *testing.T) {
		out, _ := e.qg(map[string]any{"query": "refresh token"})
		if len(out.Seeds) == 0 || len(out.Nodes) < 3 {
			t.Fatalf("want seeds and a connected answer, got %+v", out.paths())
		}
		if _, ok := out.node("tokens.md"); !ok {
			t.Errorf("tokens.md should be in the answer: %v", out.paths())
		}
		s, _ := out.node(out.Seeds[0])
		if !strings.HasPrefix(s.Why, "seed: matched the query") || s.Depth != 0 {
			t.Errorf("first seed: %+v", s)
		}
		for _, n := range out.Nodes {
			if strings.TrimSpace(n.Why) == "" {
				t.Errorf("node %s has no why", n.Path)
			}
		}
		if out.Depth != 2 || out.FanOut != 20 || out.MaxTokens != 2000 {
			t.Errorf("defaults depth=%d fanout=%d max_tokens=%d", out.Depth, out.FanOut, out.MaxTokens)
		}
		if len(out.Edges) == 0 {
			t.Error("a connected answer has edges")
		}
	})

	t.Run("seeded by seeds", func(t *testing.T) {
		out, _ := e.qg(map[string]any{"seeds": []any{"sessions"}, "depth": 1})
		if strings.Join(out.Seeds, ",") != "sessions.md" {
			t.Fatalf("seeds = %v", out.Seeds)
		}
		s, _ := out.node("sessions.md")
		if s.Why != "seed: given by the caller" {
			t.Errorf("why = %q", s.Why)
		}
		if _, ok := out.node("cookies.md"); !ok {
			t.Errorf("a link out of the seed is missing: %v", out.paths())
		}
		if _, ok := out.node("tokens.md"); !ok {
			t.Errorf("a link into the seed is missing (both directions): %v", out.paths())
		}
		if _, ok := out.node("old-auth.md"); ok {
			t.Errorf("depth 1 must not reach old-auth.md: %v", out.paths())
		}
	})

	t.Run("seeds win over query", func(t *testing.T) {
		out, _ := e.qg(map[string]any{"query": "zebra", "seeds": "cookies", "depth": 1})
		if strings.Join(out.Seeds, ",") != "cookies.md" {
			t.Errorf("seeds must win over the query, got %v", out.Seeds)
		}
		if _, ok := out.node("island.md"); ok {
			t.Errorf("the query must not seed when seeds are given: %v", out.paths())
		}
	})

	t.Run("neither is an error", func(t *testing.T) {
		msg := e.errOf("query_graph", map[string]any{})
		if !strings.Contains(msg, "query") || !strings.Contains(msg, "seeds") {
			t.Errorf("the error must name both options: %s", msg)
		}
		e.errOf("query_graph", map[string]any{"query": "   "})
	})

	t.Run("typed edges are named", func(t *testing.T) {
		out, _ := e.qg(map[string]any{"seeds": []any{"new-auth"}, "depth": 1})
		n, ok := out.node("old-auth.md")
		if !ok {
			t.Fatalf("old-auth.md missing: %v", out.paths())
		}
		if !strings.Contains(n.Why, "supersedes") || n.Relation != "supersedes" {
			t.Errorf("a typed edge must be named in why and relation: %+v", n)
		}
		found := false
		for _, ed := range out.Edges {
			found = found || ed.Relation == "supersedes"
		}
		if !found {
			t.Errorf("edges must carry the relation: %+v", out.Edges)
		}
	})

	t.Run("a query that matches nothing says so", func(t *testing.T) {
		out, _ := e.qg(map[string]any{"query": "nonexistentwordxyz"})
		if len(out.Nodes) != 0 || !containsNote(out.Notes, "no note matches") {
			t.Errorf("want an explained empty answer: %+v", out)
		}
	})
}

func TestQueryGraphToolCaps(t *testing.T) {
	e := graphEnv(t)
	out, _ := e.qg(map[string]any{"query": "login", "depth": 9, "fanout": 500, "max_tokens": 99999})
	if out.Depth != 3 || out.FanOut != 50 || out.MaxTokens != 8000 {
		t.Errorf("caps: depth=%d fanout=%d max_tokens=%d", out.Depth, out.FanOut, out.MaxTokens)
	}
	for _, want := range []string{"depth", "fanout", "max_tokens"} {
		if !containsNote(out.Notes, want) {
			t.Errorf("a clamp must be said in notes (%s): %v", want, out.Notes)
		}
	}
	// A budget under the smallest is raised, with a note.
	out, _ = e.qg(map[string]any{"query": "login", "max_tokens": 5})
	if out.MaxTokens != 100 || !containsNote(out.Notes, "max_tokens") {
		t.Errorf("max_tokens 5: %d %v", out.MaxTokens, out.Notes)
	}
	// 40 seeds keep 20.
	var seeds []any
	for i := 0; i < 40; i++ {
		seeds = append(seeds, fmt.Sprintf("ghostname%02d", i))
	}
	seeds[0], seeds[39] = "cookies", "island"
	out, _ = e.qg(map[string]any{"seeds": seeds})
	if len(out.SeedProblems) != 19 || !has(out.Seeds, "cookies.md") || has(out.Seeds, "island.md") {
		t.Errorf("40 seeds must keep the first 20: seeds=%v problems=%d", out.Seeds, len(out.SeedProblems))
	}
	if !containsNote(out.Notes, "20") {
		t.Errorf("cutting the seeds must be said: %v", out.Notes)
	}
}

func TestQueryGraphToolSeedProblems(t *testing.T) {
	e := graphEnv(t)
	out, _ := e.qg(map[string]any{"seeds": []any{"cookies", "Dup", "Missing note", "pic.png", "nothere", "/etc/passwd", filepath.Join(e.root, "cookies.md")}})
	reasons := map[string]string{}
	for _, p := range out.SeedProblems {
		reasons[p.Seed] = p.Reason
		if strings.Contains(p.Seed+p.Message, e.root) {
			t.Errorf("a seed problem leaks the root: %+v", p)
		}
		if p.Reason == "ambiguous" && len(p.Candidates) != 2 {
			t.Errorf("an ambiguous seed lists its candidates: %+v", p)
		}
		if p.Reason == "not_found" && (len(p.Candidates) > 0 || strings.Contains(strings.ToLower(p.Message), "did you mean")) {
			t.Errorf("no spelling suggestions for a seed: %+v", p)
		}
	}
	for seed, want := range map[string]string{"Dup": "ambiguous", "Missing note": "unresolved_link_target", "pic.png": "attachment", "nothere": "not_found"} {
		if reasons[seed] != want {
			t.Errorf("seed %q: reason %q, want %q (all: %v)", seed, reasons[seed], want, reasons)
		}
	}
	if !containsNote(out.Notes, "seed_problems") {
		t.Errorf("unused seeds must be explained in notes: %v", out.Notes)
	}
	for _, r := range []string{"ambiguous", "not_found"} {
		if !containsNote(out.Notes, r+":") {
			t.Errorf("the note must say what to do about %s: %v", r, out.Notes)
		}
	}

	// Every seed bad is an error that names each one and says what to do.
	msg := e.errOf("query_graph", map[string]any{"seeds": []any{"nothere", "Dup", "pic.png"}})
	for _, want := range []string{"nothere", "Dup", "a/Dup.md", "b/Dup.md", "attachment", "search_notes"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error should contain %q: %s", want, msg)
		}
	}
	// A hostile seed list of 10,000 names is cheap and bounded.
	var many []any
	for i := 0; i < 10000; i++ {
		many = append(many, fmt.Sprintf("n%d", i))
	}
	start := time.Now()
	msg = e.errOf("query_graph", map[string]any{"seeds": many})
	if len(msg) > 4200 || time.Since(start) > 5*time.Second*raceFactor() {
		t.Errorf("10,000 bad seeds: %d bytes in %v", len(msg), time.Since(start))
	}
}

// hubOf returns the most connected note of the vault.
func hubOf(t *testing.T, e *env) string {
	t.Helper()
	text, isErr := e.call("get_vault_overview", map[string]any{"top": 1})
	if isErr {
		t.Fatal(text)
	}
	var o struct {
		Hubs []struct {
			Path string `json:"path"`
		} `json:"hubs"`
	}
	if err := json.Unmarshal([]byte(text), &o); err != nil || len(o.Hubs) == 0 {
		t.Fatalf("no hub: %v %s", err, text)
	}
	return o.Hubs[0].Path
}

func raceFactor() time.Duration {
	if testvault.RaceEnabled {
		return 15
	}
	return 1
}

func TestQueryGraphToolRelationFilter(t *testing.T) {
	e := graphEnv(t)
	out, _ := e.qg(map[string]any{"seeds": []any{"new-auth"}, "relation": "supersedes"})
	if strings.Join(out.paths(), ",") != "new-auth.md,old-auth.md" {
		t.Errorf("only the typed link may be followed: %v", out.paths())
	}
	out, _ = e.qg(map[string]any{"seeds": []any{"old-auth"}, "relation": "links_to", "depth": 1})
	if _, ok := out.node("new-auth.md"); ok {
		t.Errorf("links_to must not follow a typed link: %v", out.paths())
	}
	if _, ok := out.node("auth.md"); !ok {
		t.Errorf("links_to must follow a plain link: %v", out.paths())
	}
	msg := e.errOf("query_graph", map[string]any{"seeds": []any{"auth"}, "relation": "supercedes"})
	for _, want := range []string{"supercedes", "supersedes", "links_to"} {
		if !strings.Contains(msg, want) {
			t.Errorf("an unknown relation must list the vault's: %s", msg)
		}
	}
}

func TestQueryGraphToolIncludeTags(t *testing.T) {
	e := graphEnv(t)
	out, _ := e.qg(map[string]any{"seeds": []any{"t1"}})
	if len(out.Nodes) != 1 {
		t.Errorf("links only by default (decision Q3): %v", out.paths())
	}
	out, _ = e.qg(map[string]any{"seeds": []any{"t1"}, "include_tags": true})
	n, ok := out.node("t2.md")
	if !ok || !strings.Contains(n.Why, "shares tag #rare") {
		t.Errorf("include_tags must add the shared-tag hop and say so: %+v", out.Nodes)
	}
}

func TestQueryGraphToolFiltersIgnoredWithSeeds(t *testing.T) {
	e := graphEnv(t)
	out, _ := e.qg(map[string]any{"seeds": []any{"cookies"}, "folder": "nowhere"})
	if len(out.Seeds) != 1 || !containsNote(out.Notes, "filters") {
		t.Errorf("filters are ignored with seeds, and that must be said: seeds=%v notes=%v", out.Seeds, out.Notes)
	}
	out, _ = e.qg(map[string]any{"query": "zebra", "folder": "chain"})
	if len(out.Nodes) != 0 {
		t.Errorf("the folder filter must apply to seeding by query: %v", out.paths())
	}
}

func TestQueryGraphToolQueryNotes(t *testing.T) {
	e := graphEnv(t)
	var words []string
	for i := 0; i < 30; i++ {
		words = append(words, fmt.Sprintf("word%02d", i))
	}
	out, _ := e.qg(map[string]any{"query": "login " + strings.Join(words, " ")})
	if !containsNote(out.Notes, "more distinct words") {
		t.Errorf("dropped query words must be said: %v", out.Notes)
	}
	out, _ = e.qg(map[string]any{"query": "login " + strings.Repeat("abcdef ", 200)})
	if !containsNote(out.Notes, "512 bytes") {
		t.Errorf("a cut query must be said: %v", out.Notes)
	}
}

// The budget is computed on the vault's canonical encoding. Notes the tool adds
// are inside it, so the whole response text must stay within max_tokens for
// every budget, with and without argument notes, except when even the first
// seed does not fit (the vault's documented case, which says so).
func TestQueryGraphToolBudget(t *testing.T) {
	e := newEnv(t)
	testvault.Generate(t, e.root, testvault.Options{Notes: 1500, Folders: 10, Seed: 7, Linked: true})
	hub := hubOf(t, e)
	queries := []map[string]any{
		{"query": "token refresh"}, {"query": "session login"}, {"query": "design system"},
		{"query": "note"}, {"query": "password server"}, {"seeds": []any{hub}, "query": "token"},
	}
	extras := []map[string]any{
		{},
		{"depth": 9, "fanout": 500, "zz_unknown": 1, "maxtokenz": 5},
		{"seeds": []any{hub}, "folder": "folder01", "depth": 3, "fanout": 50},
		{"seeds": []any{hub, "nothere", "Missing note", "/etc/passwd"}, "depth": 3},
	}
	budgets := []int{100, 130, 200, 400, 1000, 2000, 5000, 8000}
	checked, forced, truncated, withNotes := 0, 0, 0, 0
	forcedAt := map[int]int{}
	for _, b := range budgets {
		for qi, q := range queries {
			for ei, ex := range extras {
				args := map[string]any{"max_tokens": b}
				for k, v := range q {
					args[k] = v
				}
				for k, v := range ex {
					args[k] = v
				}
				out, text := e.qg(args)
				checked++
				got := search.EstimateTokens(text)
				if len(out.Nodes) == 1 && containsNote(out.Notes, "too small for even the first seed") {
					forced++ // the documented exception
					forcedAt[b*10+ei]++
				} else if got > b {
					t.Errorf("budget %d, query %d, extras %d: the response is %d estimated tokens", b, qi, ei, got)
				}
				if out.EstimatedTokens < got || (out.EstimatedTokens > b && forced == 0) {
					t.Errorf("budget %d: estimated_tokens %d vs the real estimate %d", b, out.EstimatedTokens, got)
				}
				if containsNote(out.Notes, "size limit") {
					t.Errorf("budget %d, query %d, extras %d: notes must give way before nodes do: %v", b, qi, ei, out.Notes)
				}
				if len(text) > 4*got {
					t.Errorf("budget %d: %d bytes is more than 4 times the %d tokens", b, len(text), got)
				}
				if out.MaxTokens != max(b, 100) {
					t.Errorf("budget %d: max_tokens reports %d", b, out.MaxTokens)
				}
				if out.Truncated {
					truncated++
				}
				if ei > 0 && len(out.Notes) > 0 {
					withNotes++
				}
			}
		}
	}
	if truncated < 20 || withNotes < 20 {
		t.Errorf("the test must exercise truncation (%d) and argument notes (%d) over %d calls", truncated, withNotes, checked)
	}
	t.Logf("%d calls, %d truncated, %d with notes, %d forced-first-seed %v", checked, truncated, withNotes, forced, forcedAt)
}

// Argument notes are kept when there is room, and the vault's own "did not fit"
// note names the budget the caller sent, not the smaller one the vault worked with.
func TestQueryGraphToolNotesAndBudget(t *testing.T) {
	e := newEnv(t)
	testvault.Generate(t, e.root, testvault.Options{Notes: 1500, Folders: 10, Seed: 7, Linked: true})
	seed := []any{hubOf(t, e)}

	out, text := e.qg(map[string]any{"seeds": seed, "depth": 9, "fanout": 50, "max_tokens": 2000, "zz_unknown": 1})
	if !out.Truncated || out.OmittedNodes == 0 {
		t.Fatalf("this query must be cut by the budget: %+v", out.Notes)
	}
	if !containsNote(out.Notes, "depth") || !containsNote(out.Notes, "zz_unknown") {
		t.Errorf("argument notes must be present when they fit: %v", out.Notes)
	}
	if got := search.EstimateTokens(text); got > 2000 {
		t.Errorf("%d tokens", got)
	}
	cut := 0
	for _, n := range out.Notes {
		if strings.Contains(n, "reached notes did not fit max_tokens") {
			cut++
			if !strings.Contains(n, "max_tokens 2000") || !strings.Contains(n, "raise max_tokens (at most 8000)") {
				t.Errorf("the budget note must name the caller's budget: %q", n)
			}
		}
	}
	if cut != 1 {
		t.Errorf("want exactly one budget note, got %d: %v", cut, out.Notes)
	}

	// At the maximum the note must not suggest raising it.
	out, text = e.qg(map[string]any{"seeds": seed, "depth": 3, "fanout": 50, "max_tokens": 8000, "zz_unknown": 1})
	if !out.Truncated {
		t.Skip("the generated vault does not fill 8,000 tokens in this configuration")
	}
	for _, n := range out.Notes {
		if strings.Contains(n, "reached notes did not fit") {
			if !strings.Contains(n, "max_tokens 8000, its maximum") || strings.Contains(n, "raise max_tokens") {
				t.Errorf("at the ceiling the note must not suggest raising: %q", n)
			}
		}
	}
	if got := search.EstimateTokens(text); got > 8000 {
		t.Errorf("%d tokens at 8000", got)
	}
}

// A note made of characters that JSON escapes to six bytes would pass the size
// limit on the wire long before it passes the token budget. The tool drops the
// last notes, with their edges, and says so; the answer stays valid JSON.
func TestQueryGraphToolWireCap(t *testing.T) {
	e := newEnv(t)
	hostile := strings.Repeat("<&>", 85)
	var tags []string
	for k := 0; k < 10; k++ {
		tags = append(tags, `"`+strings.Repeat("<", 56+k)+`"`)
	}
	for i := 0; i < 150; i++ {
		var links strings.Builder
		for j := 1; j <= 5; j++ {
			fmt.Fprintf(&links, "[[w%03d]] ", (i+j)%150)
		}
		e.write(fmt.Sprintf("w%03d.md", i), fmt.Sprintf("---\ntitle: \"%s\"\ntags: [%s]\n---\nneedle %s %s\n", hostile, strings.Join(tags, ", "), hostile, links.String()))
	}
	out, text := e.qg(map[string]any{"query": "needle", "max_tokens": 8000, "depth": 3, "fanout": 50})
	if n := wireBytes(text); n > tools.HardCapBytes {
		t.Fatalf("the response is %d bytes on the wire, over %d", n, tools.HardCapBytes)
	}
	if got := search.EstimateTokens(text); got > 8000 {
		t.Errorf("%d tokens", got)
	}
	t.Logf("nodes=%d omitted=%d wire=%d tokens=%d", len(out.Nodes), out.OmittedNodes, wireBytes(text), search.EstimateTokens(text))
	if len(out.Nodes) == 0 || !out.Truncated || out.OmittedNodes == 0 {
		t.Fatalf("the vault must overflow the wire cap: nodes=%d omitted=%d", len(out.Nodes), out.OmittedNodes)
	}
	if !containsNote(out.Notes, "size limit") {
		t.Errorf("dropping notes for the size limit must be said: %v", out.Notes)
	}
	in := map[string]bool{}
	for _, n := range out.Nodes {
		in[n.Path] = true
	}
	for _, ed := range out.Edges {
		if !in[ed.From] || !in[ed.To] {
			t.Fatalf("an edge points at a node that was dropped: %+v", ed)
		}
	}
	for _, s := range out.Seeds {
		if !in[s] {
			t.Fatalf("seeds lists a node that was dropped: %s", s)
		}
	}
}

// ---- get_neighbors ----

func TestGetNeighborsTool(t *testing.T) {
	e := graphEnv(t)

	t.Run("directions", func(t *testing.T) {
		out := e.nb(map[string]any{"path": "sessions"})
		if strings.Join(out.paths(), ",") != "auth.md,cookies.md,tokens.md" {
			t.Errorf("both = %v", out.paths())
		}
		if out.Direction != "both" || out.Depth != 1 || out.Total != 3 || out.Returned != 3 || out.Truncated || out.Limit != 50 {
			t.Errorf("envelope: %+v", out)
		}
		o := e.nb(map[string]any{"path": "sessions", "direction": "out"})
		if strings.Join(o.paths(), ",") != "cookies.md" || !o.Neighbors[0].Forward {
			t.Errorf("out = %+v", o.Neighbors)
		}
		in := e.nb(map[string]any{"path": "sessions", "direction": "IN"})
		if strings.Join(in.paths(), ",") != "auth.md,tokens.md" || in.Neighbors[0].Forward {
			t.Errorf("in = %+v", in.Neighbors)
		}
		if in.Neighbors[0].Via != "sessions.md" || in.Neighbors[0].Kind != "note" || in.Neighbors[0].Depth != 1 || !has(in.Neighbors[0].Relations, "links_to") {
			t.Errorf("item = %+v", in.Neighbors[0])
		}
	})

	t.Run("depth 2", func(t *testing.T) {
		out := e.nb(map[string]any{"path": "cookies", "depth": 2})
		var d2 []string
		for _, n := range out.Neighbors {
			if n.Depth == 2 {
				d2 = append(d2, n.Path)
			}
		}
		if strings.Join(d2, ",") != "auth.md,tokens.md" {
			t.Errorf("depth 2 = %v (all %v)", d2, out.paths())
		}
		if out.Neighbors[0].Depth != 1 {
			t.Errorf("nearest first: %+v", out.Neighbors)
		}
	})

	t.Run("ghost and attachment at depth 1", func(t *testing.T) {
		out := e.nb(map[string]any{"path": "ghosty", "depth": 3})
		kinds := map[string]string{}
		for _, n := range out.Neighbors {
			kinds[n.Path] = n.Kind
			if n.Kind != "note" && n.Depth != 1 {
				t.Errorf("%+v must be at depth 1", n)
			}
		}
		if kinds["pic.png"] != "attachment" {
			t.Errorf("kinds = %v", kinds)
		}
		ghost := ""
		for p, k := range kinds {
			if k == "unresolved" {
				ghost = p
			}
		}
		if ghost == "" {
			t.Errorf("an unresolved link target must be listed with kind unresolved: %v", kinds)
		}
	})

	t.Run("relation filter", func(t *testing.T) {
		out := e.nb(map[string]any{"path": "new-auth", "relation": "supersedes"})
		if strings.Join(out.paths(), ",") != "old-auth.md" || out.Relation != "supersedes" || strings.Join(out.Neighbors[0].Relations, ",") != "supersedes" {
			t.Errorf("relation filter: %+v", out)
		}
		out = e.nb(map[string]any{"path": "new-auth", "relation": "links_to"})
		if len(out.Neighbors) != 0 || !containsNote(out.Notes, "links_to") {
			t.Errorf("no plain links: want an explained empty list, got %+v", out)
		}
		msg := e.errOf("get_neighbors", map[string]any{"path": "new-auth", "relation": "nope"})
		if !strings.Contains(msg, "supersedes") || !strings.Contains(msg, "links_to") {
			t.Errorf("an unknown relation lists the vault's: %s", msg)
		}
	})

	t.Run("no neighbors is explained", func(t *testing.T) {
		out := e.nb(map[string]any{"path": "island"})
		if out.Total != 0 || out.Neighbors == nil || len(out.Notes) == 0 {
			t.Errorf("silent emptiness: %+v", out)
		}
	})

	t.Run("limit clamp", func(t *testing.T) {
		out := e.nb(map[string]any{"path": "sessions", "limit": 9999, "depth": 9})
		if out.Limit != 200 || out.Depth != 3 || !containsNote(out.Notes, "limit") || !containsNote(out.Notes, "depth") {
			t.Errorf("clamps: limit=%d depth=%d notes=%v", out.Limit, out.Depth, out.Notes)
		}
	})

	t.Run("errors", func(t *testing.T) {
		msg := e.errOf("get_neighbors", map[string]any{"path": "Dup"})
		if !strings.Contains(msg, "a/Dup.md") || !strings.Contains(msg, "b/Dup.md") {
			t.Errorf("an ambiguous name lists candidates: %s", msg)
		}
		msg = e.errOf("get_neighbors", map[string]any{"path": "cookie"})
		if !strings.Contains(msg, "cookies") {
			t.Errorf("a missing name suggests close names: %s", msg)
		}
		e.errOf("get_neighbors", map[string]any{"path": filepath.Join(e.root, "cookies.md")})
		e.errOf("get_neighbors", map[string]any{"path": "Missing note"})
		e.errOf("get_neighbors", map[string]any{})
		msg = e.errOf("get_neighbors", map[string]any{"path": "auth", "direction": "sideways"})
		if !strings.Contains(msg, "out") || !strings.Contains(msg, "both") {
			t.Errorf("a bad direction lists the allowed ones: %s", msg)
		}
	})
}

// Pages are cut by a key (depth, path), so a note added or removed between two
// pages cannot make an entry repeat or be skipped, and a change is said.
func TestGetNeighborsPaging(t *testing.T) {
	e := newEnv(t)
	e.write("hub.md", "# hub\n")
	for i := 0; i < 25; i++ {
		e.write(fmt.Sprintf("s%02d.md", i*2), "[[hub]]\n") // even numbers; odd ones are added later
	}
	collect := func(limit int, between func(page int)) ([]string, int) {
		args := map[string]any{"path": "hub", "direction": "in", "limit": limit}
		var all []string
		pages := 0
		for {
			o := e.nb(args)
			pages++
			if o.Total == 0 || (o.Truncated && o.NextCursor == "") {
				t.Fatalf("page %d: %+v", pages, o)
			}
			all = append(all, o.paths()...)
			if o.NextCursor == "" {
				return all, pages
			}
			if len(o.Neighbors) == 0 {
				t.Fatalf("page %d is empty but offers a cursor", pages)
			}
			if between != nil {
				between(pages)
			}
			args["cursor"] = o.NextCursor
			if pages > 100 {
				t.Fatal("the chain does not end")
			}
		}
	}

	all, pages := collect(4, nil)
	if pages != 7 || len(all) != 25 || !sort.StringsAreSorted(all) {
		t.Fatalf("pages=%d items=%d sorted=%v", pages, len(all), sort.StringsAreSorted(all))
	}
	seen := map[string]bool{}
	for _, p := range all {
		if seen[p] {
			t.Fatalf("%s repeats", p)
		}
		seen[p] = true
	}

	// A note that sorts before the cursor is added between pages: nothing is
	// repeated and nothing after the cursor is skipped.
	var notes []string
	all, _ = collect(4, func(page int) {
		if page == 2 {
			e.write("s01.md", "[[hub]]\n")
		}
	})
	seen = map[string]bool{}
	for _, p := range all {
		if seen[p] {
			t.Errorf("%s repeats after a note was added between pages: %v", p, all)
		}
		seen[p] = true
	}
	for i := 0; i < 25; i++ {
		if p := fmt.Sprintf("s%02d.md", i*2); i*2 >= 8 && !seen[p] {
			t.Errorf("%s was skipped: %v", p, all)
		}
	}
	// The change is reported on the page after it.
	e.write("s03.md", "[[hub]]\n")
	o := e.nb(map[string]any{"path": "hub", "direction": "in", "limit": 4})
	e.write("s05.md", "[[hub]]\n")
	o = e.nb(map[string]any{"path": "hub", "direction": "in", "limit": 4, "cursor": o.NextCursor})
	notes = o.Notes
	if !containsNote(notes, "changed") {
		t.Errorf("a vault that changed between pages must be said: %v", notes)
	}
}

// Neighbors that carry many long relation names are cut to fit the response,
// the cut is said, and the next page starts with what was cut.
func TestGetNeighborsSizeBudget(t *testing.T) {
	e := newEnv(t)
	e.write("hub.md", "# hub\n")
	var rels strings.Builder
	for k := 0; k < 30; k++ {
		fmt.Fprintf(&rels, "  r%02d%s: \"[[hub]]\"\n", k, strings.Repeat("x", 55))
	}
	for i := 0; i < 400; i++ {
		e.write(fmt.Sprintf("n%03d.md", i), "---\nrelations:\n"+rels.String()+"---\n[[hub]]\n")
	}
	args := map[string]any{"path": "hub", "direction": "in", "limit": 200}
	seen := map[string]bool{}
	cut, pages := false, 0
	for {
		text, isErr := e.call("get_neighbors", args)
		if isErr {
			t.Fatal(text)
		}
		if n := wireBytes(text); n > tools.HardCapBytes {
			t.Fatalf("page %d is %d bytes on the wire", pages, n)
		}
		var o nbOut
		if err := json.Unmarshal([]byte(text), &o); err != nil {
			t.Fatal(err)
		}
		pages++
		cut = cut || containsNote(o.Notes, "left out to keep the response under the size limit")
		for _, n := range o.Neighbors {
			if seen[n.Path] {
				t.Fatalf("%s repeats", n.Path)
			}
			seen[n.Path] = true
			if len(n.Relations) > 10 {
				t.Errorf("%s lists %d relations, at most 10 are shown", n.Path, len(n.Relations))
			}
		}
		if o.NextCursor == "" {
			break
		}
		if len(o.Neighbors) == 0 || pages > 50 {
			t.Fatalf("page %d: %d items", pages, len(o.Neighbors))
		}
		args["cursor"] = o.NextCursor
	}
	if len(seen) != 400 || !cut {
		t.Errorf("visited %d of 400, cut said: %v", len(seen), cut)
	}
}

// A key too long for a cursor (a very deep path) still pages, by position.
func TestGetNeighborsLongPathCursor(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("paths of 800 bytes are over the Windows limit")
	}
	e := newEnv(t)
	e.write("hub.md", "# hub\n")
	deep := strings.Repeat(strings.Repeat("d", 200)+"/", 4)
	for i := 0; i < 6; i++ {
		e.write(fmt.Sprintf("%sn%d.md", deep, i), "[[hub]]\n")
	}
	args := map[string]any{"path": "hub", "direction": "in", "limit": 2}
	seen := map[string]bool{}
	for pages := 0; ; pages++ {
		o := e.nb(args)
		for _, n := range o.Neighbors {
			if seen[n.Path] {
				t.Fatalf("%s repeats", n.Path)
			}
			seen[n.Path] = true
		}
		if o.NextCursor == "" {
			break
		}
		if pages > 10 || len(o.Neighbors) == 0 {
			t.Fatalf("the chain does not advance: %+v", o)
		}
		args["cursor"] = o.NextCursor
	}
	if len(seen) != 6 {
		t.Errorf("visited %d of 6", len(seen))
	}
}

func TestGetNeighborsHub(t *testing.T) {
	if testing.Short() {
		t.Skip("writes 10,000 notes")
	}
	e := newEnv(t)
	testvault.Adversarial(t, e.root)
	limit := 20 * time.Second * raceFactor()
	e.nb(map[string]any{"path": "hubnote", "limit": 1}) // builds the index

	start := time.Now()
	first := e.nb(map[string]any{"path": "hubnote", "direction": "in", "limit": 200})
	if first.Total < 10000 || first.Returned != 200 || !first.Truncated || first.NextCursor == "" {
		t.Fatalf("hub: total=%d returned=%d truncated=%v", first.Total, first.Returned, first.Truncated)
	}
	seen := map[string]bool{}
	args := map[string]any{"path": "hubnote", "direction": "in", "limit": 200}
	cur := ""
	for page := 0; page < 8; page++ {
		if cur != "" {
			args["cursor"] = cur
		}
		o := e.nb(args)
		for _, p := range o.paths() {
			if seen[p] {
				t.Fatalf("%s repeats on page %d", p, page)
			}
			seen[p] = true
		}
		if o.NextCursor == "" || o.NextCursor == cur {
			t.Fatalf("page %d: cursor %q did not advance", page, o.NextCursor)
		}
		cur = o.NextCursor
	}
	if len(seen) != 1600 {
		t.Errorf("8 pages of 200 = %d distinct", len(seen))
	}
	if el := time.Since(start); el > limit {
		t.Errorf("hub paging took %v, want under %v", el, limit)
	}
}

// ---- find_path ----

func TestFindPathTool(t *testing.T) {
	e := graphEnv(t)

	t.Run("found", func(t *testing.T) {
		out := e.fp(map[string]any{"from": "cookies", "to": "tokens"})
		if !out.Found || out.Len != 2 || strings.Join(out.Path, ",") != "cookies.md,sessions.md,tokens.md" || len(out.Steps) != 2 {
			t.Fatalf("path: %+v", out)
		}
		if out.Steps[0].From != "cookies.md" || out.Steps[0].To != "sessions.md" || out.Steps[0].Forward || out.Steps[0].Relation != "links_to" {
			t.Errorf("step 0 = %+v (the link goes sessions -> cookies, so backwards)", out.Steps[0])
		}
		if out.Steps[1].Forward {
			t.Errorf("step 1 = %+v (tokens links to sessions, so backwards)", out.Steps[1])
		}
		if out.Reason != "" {
			t.Errorf("reason on a found path: %q", out.Reason)
		}
	})

	t.Run("direction out", func(t *testing.T) {
		if o := e.fp(map[string]any{"from": "cookies", "to": "tokens"}); !o.Found {
			t.Fatal("any must find it")
		}
		out := e.fp(map[string]any{"from": "cookies", "to": "tokens", "direction": "out"})
		if out.Found || out.Reason != "disconnected" {
			t.Fatalf("out: %+v", out)
		}
		if !containsNote(out.Notes, "direction any") {
			t.Errorf("the note must offer direction any: %v", out.Notes)
		}
		out = e.fp(map[string]any{"from": "tokens", "to": "cookies", "direction": "out"})
		if !out.Found || out.Len != 2 || !out.Steps[0].Forward {
			t.Errorf("forward path: %+v", out)
		}
	})

	t.Run("relation", func(t *testing.T) {
		out := e.fp(map[string]any{"from": "new-auth", "to": "old-auth", "relation": "supersedes"})
		if !out.Found || out.Steps[0].Relation != "supersedes" {
			t.Errorf("%+v", out)
		}
		out = e.fp(map[string]any{"from": "new-auth", "to": "old-auth", "relation": "links_to"})
		if out.Found || out.Reason != "disconnected" || !containsNote(out.Notes, "leave relation empty") {
			t.Errorf("%+v", out)
		}
		msg := e.errOf("find_path", map[string]any{"from": "new-auth", "to": "old-auth", "relation": "nope"})
		if !strings.Contains(msg, "supersedes") {
			t.Errorf("an unknown relation lists the vault's: %s", msg)
		}
	})

	t.Run("no path within depth", func(t *testing.T) {
		out := e.fp(map[string]any{"from": "step01", "to": "step14", "max_depth": 3})
		if out.Found || out.Reason != "no_path_within_depth" {
			t.Fatalf("%+v", out)
		}
		if !containsNote(out.Notes, "raise max_depth (at most 10)") || containsNote(out.Notes, "will not help") {
			t.Errorf("below the ceiling the note offers a higher max_depth: %v", out.Notes)
		}
		out = e.fp(map[string]any{"from": "step01", "to": "step14", "max_depth": 10})
		if out.Found || out.Reason != "no_path_within_depth" {
			t.Fatalf("%+v", out)
		}
		if containsNote(out.Notes, "raise max_depth") {
			t.Errorf("max_depth is already at its ceiling: %v", out.Notes)
		}
		out = e.fp(map[string]any{"from": "step01", "to": "step11", "max_depth": 99})
		if !out.Found || out.Len != 10 || !containsNote(out.Notes, "max_depth") {
			t.Errorf("max_depth 99 is clamped to 10, with a note: %+v", out)
		}
		out = e.fp(map[string]any{"from": "step01", "to": "step12", "max_depth": 99})
		if out.Found || out.Reason != "no_path_within_depth" {
			t.Errorf("11 hops is past the clamped maximum: %+v", out)
		}
	})

	t.Run("disconnected", func(t *testing.T) {
		out := e.fp(map[string]any{"from": "island", "to": "cookies"})
		if out.Found || out.Reason != "disconnected" {
			t.Fatalf("%+v", out)
		}
		if !containsNote(out.Notes, "Raising max_depth will not help") || containsNote(out.Notes, "raise max_depth (") {
			t.Errorf("disconnected: raising max_depth does not help: %v", out.Notes)
		}
	})

	t.Run("same note", func(t *testing.T) {
		out := e.fp(map[string]any{"from": "cookies", "to": "cookies.md"})
		if !out.Found || out.Len != 0 || strings.Join(out.Path, ",") != "cookies.md" || out.Steps == nil || len(out.Notes) == 0 {
			t.Errorf("%+v", out)
		}
	})

	t.Run("max_depth clamp", func(t *testing.T) {
		out := e.fp(map[string]any{"from": "step01", "to": "step02", "max_depth": 99})
		if !containsNote(out.Notes, "max_depth") {
			t.Errorf("a clamp must be said: %v", out.Notes)
		}
	})

	t.Run("endpoint errors name which one", func(t *testing.T) {
		msg := e.errOf("find_path", map[string]any{"from": "Dup", "to": "cookies"})
		if !strings.Contains(msg, "from") || !strings.Contains(msg, "a/Dup.md") || !strings.Contains(msg, "b/Dup.md") {
			t.Errorf("ambiguous from: %s", msg)
		}
		msg = e.errOf("find_path", map[string]any{"from": "cookies", "to": "Dup"})
		if !strings.Contains(msg, "to") || !strings.Contains(msg, "a/Dup.md") {
			t.Errorf("ambiguous to: %s", msg)
		}
		msg = e.errOf("find_path", map[string]any{"from": "cookies", "to": "Missing note"})
		if !strings.Contains(msg, "to") || !strings.Contains(msg, "unresolved link target") {
			t.Errorf("ghost: %s", msg)
		}
		msg = e.errOf("find_path", map[string]any{"from": "pic.png", "to": "cookies"})
		if !strings.Contains(msg, "from") || !strings.Contains(msg, "attachment") {
			t.Errorf("attachment: %s", msg)
		}
		msg = e.errOf("find_path", map[string]any{"from": "cookie", "to": "tokens"})
		if !strings.Contains(msg, "cookies") {
			t.Errorf("unknown suggests names: %s", msg)
		}
		e.errOf("find_path", map[string]any{"from": filepath.Join(e.root, "cookies.md"), "to": "tokens"})
		e.errOf("find_path", map[string]any{"from": "cookies"})
	})
}

// A search that is stopped by its limit on notes visited cannot say whether a
// path exists, and must not tell the caller to raise max_depth.
func TestFindPathSearchLimit(t *testing.T) {
	if testing.Short() {
		t.Skip("writes 20,000 notes")
	}
	e := newEnv(t)
	for h := 0; h < 2; h++ {
		e.write(fmt.Sprintf("hub%d.md", h), "# hub\n[[bridge]]\n")
		for i := 0; i < 10300; i++ {
			e.write(fmt.Sprintf("h%d/s%05d.md", h, i), fmt.Sprintf("[[hub%d]]\n", h))
		}
	}
	e.write("bridge.md", "# bridge\n[[hub0]] [[hub1]]\n")
	e.write("island.md", "# island\n")
	out := e.fp(map[string]any{"from": "h0/s00000", "to": "island", "max_depth": 10})
	if out.Found || out.Reason != "search_limit_reached" {
		t.Fatalf("%+v", out.Reason)
	}
	if len(out.Notes) == 0 || !containsNote(out.Notes, "stopped at its limit") || !containsNote(out.Notes, "Raising max_depth will not help") || containsNote(out.Notes, "raise max_depth (") {
		t.Errorf("notes: %v", out.Notes)
	}
	if !containsNote(out.Notes, "relation") {
		t.Errorf("the note must offer a relation filter: %v", out.Notes)
	}
}

// ---- all three on hostile vaults ----

func TestGraphToolsOnAdversarialVault(t *testing.T) {
	if testing.Short() {
		t.Skip("writes the adversarial vault")
	}
	e := newEnv(t)
	testvault.Adversarial(t, e.root)
	limit := 15 * time.Second * raceFactor()
	e.nb(map[string]any{"path": "selfie"}) // builds the index

	type call struct {
		name, tool string
		args       map[string]any
		check      func(t *testing.T, text string)
	}
	notEmpty := func(t *testing.T, text string) {
		if strings.TrimSpace(text) == "" {
			t.Error("empty response")
		}
	}
	calls := []call{
		{"hub query_graph", "query_graph", map[string]any{"seeds": []any{"hubnote"}, "depth": 3, "fanout": 50, "max_tokens": 8000}, func(t *testing.T, text string) {
			var o qgOut
			_ = json.Unmarshal([]byte(text), &o)
			if !o.Truncated || len(o.Nodes) == 0 || o.Visited > 2000 {
				t.Errorf("hub: truncated=%v nodes=%d visited=%d", o.Truncated, len(o.Nodes), o.Visited)
			}
			cut := false
			for _, n := range o.Nodes {
				cut = cut || n.More > 0
			}
			if !cut || !containsNote(o.Notes, "fanout") {
				t.Errorf("the hub's neighbors left out by fanout must be said: %v", o.Notes)
			}
		}},
		{"chain query_graph", "query_graph", map[string]any{"seeds": []any{"chain0000"}, "depth": 3}, func(t *testing.T, text string) {
			var o qgOut
			_ = json.Unmarshal([]byte(text), &o)
			if len(o.Nodes) != 4 {
				t.Errorf("a chain at depth 3 holds 4 notes, got %v", o.paths())
			}
		}},
		{"clique query_graph", "query_graph", map[string]any{"seeds": []any{"clique000"}, "depth": 3, "fanout": 50, "max_tokens": 8000}, notEmpty},
		{"cycle query_graph", "query_graph", map[string]any{"seeds": []any{"cyclea"}, "depth": 3}, func(t *testing.T, text string) {
			var o qgOut
			_ = json.Unmarshal([]byte(text), &o)
			if len(o.Nodes) != 2 {
				t.Errorf("a two-note cycle: %v", o.paths())
			}
		}},
		{"self query_graph", "query_graph", map[string]any{"seeds": []any{"selfie"}}, func(t *testing.T, text string) {
			var o qgOut
			_ = json.Unmarshal([]byte(text), &o)
			if len(o.Nodes) != 1 {
				t.Errorf("a self-link: %v", o.paths())
			}
		}},
		{"query by word", "query_graph", map[string]any{"query": "distinct tokens"}, notEmpty},
		{"clique neighbors", "get_neighbors", map[string]any{"path": "clique000", "depth": 3, "limit": 200}, func(t *testing.T, text string) {
			var o nbOut
			_ = json.Unmarshal([]byte(text), &o)
			if o.Total != 299 || o.Returned != 200 || o.NextCursor == "" {
				t.Errorf("clique: total=%d returned=%d", o.Total, o.Returned)
			}
		}},
		{"chain neighbors", "get_neighbors", map[string]any{"path": "chain0000", "depth": 3}, func(t *testing.T, text string) {
			var o nbOut
			_ = json.Unmarshal([]byte(text), &o)
			if o.Total != 3 {
				t.Errorf("chain depth 3 total=%d", o.Total)
			}
		}},
		{"self neighbors", "get_neighbors", map[string]any{"path": "selfie"}, func(t *testing.T, text string) {
			var o nbOut
			_ = json.Unmarshal([]byte(text), &o)
			if o.Total != 0 || len(o.Notes) == 0 {
				t.Errorf("a note that only links itself has no neighbors, and says so: %+v", o)
			}
		}},
		{"many links neighbors", "get_neighbors", map[string]any{"path": "links", "limit": 200}, func(t *testing.T, text string) {
			var o nbOut
			_ = json.Unmarshal([]byte(text), &o)
			if o.Total == 0 || !o.Truncated || !o.VisitCapped || !containsNote(o.Notes, "The walk stopped") {
				t.Errorf("100,000 links: total=%d truncated=%v visit_capped=%v notes=%v", o.Total, o.Truncated, o.VisitCapped, o.Notes)
			}
		}},
		{"chain path", "find_path", map[string]any{"from": "chain0000", "to": "chain1999", "max_depth": 10}, func(t *testing.T, text string) {
			var o fpOut
			_ = json.Unmarshal([]byte(text), &o)
			if o.Found || o.Reason != "no_path_within_depth" || containsNote(o.Notes, "raise max_depth") {
				t.Errorf("%+v", o)
			}
		}},
		{"chain path found", "find_path", map[string]any{"from": "chain0000", "to": "chain0009", "max_depth": 10}, func(t *testing.T, text string) {
			var o fpOut
			_ = json.Unmarshal([]byte(text), &o)
			if !o.Found || o.Len != 9 {
				t.Errorf("%+v", o)
			}
		}},
		{"cycle path", "find_path", map[string]any{"from": "cyclea", "to": "cycleb", "direction": "out"}, func(t *testing.T, text string) {
			var o fpOut
			_ = json.Unmarshal([]byte(text), &o)
			if !o.Found || o.Len != 1 {
				t.Errorf("%+v", o)
			}
		}},
		{"hub path", "find_path", map[string]any{"from": "spoke00001", "to": "spoke09999"}, func(t *testing.T, text string) {
			var o fpOut
			_ = json.Unmarshal([]byte(text), &o)
			if !o.Found || o.Len != 2 {
				t.Errorf("%+v", o)
			}
		}},
	}
	for _, c := range calls {
		t.Run(c.name, func(t *testing.T) {
			start := time.Now()
			text, isErr := e.call(c.tool, c.args)
			if isErr {
				t.Fatalf("%s: %s", c.tool, text)
			}
			if el := time.Since(start); el > limit {
				t.Errorf("took %v, want under %v", el, limit)
			}
			if n := wireBytes(text); n > tools.HardCapBytes {
				t.Errorf("%d bytes on the wire", n)
			}
			if strings.Contains(text, e.root) {
				t.Error("the response leaks the root")
			}
			c.check(t, text)
		})
	}
}

// The 10,000-note vault: every tool at its defaults and at its maximum stays
// under the size cap and answers in time.
func TestGraphToolsOnGeneratedVault(t *testing.T) {
	if testing.Short() {
		t.Skip("generates 10,000 notes")
	}
	e := newEnv(t)
	testvault.Generate(t, e.root, testvault.Options{Notes: 10000, Folders: 20, Seed: 3, Linked: true})
	hub := hubOf(t, e)
	limit := 10 * time.Second * raceFactor()
	e.call("get_neighbors", map[string]any{"path": hub, "limit": 1}) // builds the index

	cases := []struct {
		name, tool string
		args       map[string]any
	}{
		{"query default", "query_graph", map[string]any{"query": "token refresh"}},
		{"query max", "query_graph", map[string]any{"query": "token refresh", "depth": 3, "fanout": 50, "max_tokens": 8000}},
		{"query hub seed max", "query_graph", map[string]any{"seeds": []any{hub}, "depth": 3, "fanout": 50, "max_tokens": 8000}},
		{"neighbors default", "get_neighbors", map[string]any{"path": hub}},
		{"neighbors max", "get_neighbors", map[string]any{"path": hub, "depth": 3, "limit": 200}},
		{"neighbors in", "get_neighbors", map[string]any{"path": hub, "direction": "in", "limit": 200}},
		{"path default", "find_path", map[string]any{"from": "note00000", "to": "note09999"}},
		{"path max", "find_path", map[string]any{"from": "note00001", "to": "note09998", "max_depth": 10}},
		{"path out", "find_path", map[string]any{"from": "note00002", "to": "note09997", "direction": "out", "max_depth": 10}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			start := time.Now()
			text, isErr := e.call(c.tool, c.args)
			if isErr {
				t.Fatalf("%s: %s", c.tool, text)
			}
			if el := time.Since(start); el > limit {
				t.Errorf("took %v, want under %v", el, limit)
			}
			if n := wireBytes(text); n > tools.HardCapBytes {
				t.Errorf("%d bytes on the wire", n)
			}
			if c.tool == "query_graph" {
				var o qgOut
				_ = json.Unmarshal([]byte(text), &o)
				if len(o.Nodes) == 0 {
					t.Error("no nodes")
				}
				if got := search.EstimateTokens(text); got > o.MaxTokens {
					t.Errorf("%d tokens over max_tokens %d", got, o.MaxTokens)
				}
			}
		})
	}
}

// ---- one walk, no stdout, names ----

func TestGraphToolsOneStatWalk(t *testing.T) {
	e := graphEnv(t)
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"query_graph", map[string]any{"query": "login"}},
		{"query_graph", map[string]any{"seeds": []any{"auth", "nothere"}, "depth": 9, "zz": 1}},
		{"query_graph", map[string]any{"seeds": []any{"auth"}, "max_tokens": 100}},
		{"get_neighbors", map[string]any{"path": "auth", "depth": 2}},
		{"get_neighbors", map[string]any{"path": "auth", "limit": 1}},
		{"find_path", map[string]any{"from": "cookies", "to": "tokens"}},
		{"find_path", map[string]any{"from": "island", "to": "tokens"}},
	} {
		e.call(c.tool, c.args) // builds the index the first time
		if n := countWalks(func() { e.call(c.tool, c.args) }); n != 1 {
			t.Errorf("%s(%v) made %d stat walks, want exactly 1", c.tool, c.args, n)
		}
	}
	// A call refused before the vault is queried walks nothing.
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"query_graph", map[string]any{}},
		{"get_neighbors", map[string]any{"path": "auth", "depth": "deep"}},
		{"get_neighbors", map[string]any{"path": "auth", "cursor": "garbage"}},
		{"find_path", map[string]any{"from": "auth"}},
	} {
		if n := countWalks(func() { e.call(c.tool, c.args) }); n != 0 {
			t.Errorf("%s(%v) made %d stat walks, want 0", c.tool, c.args, n)
		}
	}
}

// Misspelt parameter names are explained on success and on failure.
func TestGraphToolsExplainUnknownParameters(t *testing.T) {
	e := graphEnv(t)
	out, _ := e.qg(map[string]any{"query": "login", "dpeth": 1})
	if !containsNote(out.Notes, "depth") {
		t.Errorf("query_graph: %v", out.Notes)
	}
	if nb := e.nb(map[string]any{"path": "auth", "limt": 1}); !containsNote(nb.Notes, "limit") {
		t.Errorf("get_neighbors: %v", nb.Notes)
	}
	if fp := e.fp(map[string]any{"from": "cookies", "to": "tokens", "maxdepth": 3}); !containsNote(fp.Notes, "max_depth") {
		t.Errorf("find_path: %v", fp.Notes)
	}
	if msg := e.errOf("get_neighbors", map[string]any{"path": "nothere", "dirction": "in"}); !strings.Contains(msg, "direction") {
		t.Errorf("an error must carry the argument note: %s", msg)
	}
}

// The tools write nothing to the vault.
func TestGraphToolsAreReadOnly(t *testing.T) {
	e := graphEnv(t)
	before := snapshot(t, e.root)
	e.qg(map[string]any{"query": "login", "include_tags": true})
	e.nb(map[string]any{"path": "auth", "depth": 3})
	e.fp(map[string]any{"from": "cookies", "to": "tokens"})
	if after := snapshot(t, e.root); after != before {
		t.Errorf("the vault changed:\n%s\n--\n%s", before, after)
	}
}

func snapshot(t *testing.T, root string) string {
	t.Helper()
	var lines []string
	_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			rel, _ := filepath.Rel(root, p)
			lines = append(lines, fmt.Sprintf("%s %d %d", rel, info.Size(), info.ModTime().UnixNano()))
		}
		return nil
	})
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}
