package vault

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
	"github.com/nemesis312/obsidian-mcp/v2/internal/search"
	"github.com/nemesis312/obsidian-mcp/v2/internal/testvault"
)

// rawBad reports whether s holds a character an error or a note must not
// carry raw: a control character, a newline, a bidi or zero-width format
// character, or invalid UTF-8.
func rawBad(s string) (rune, bool) {
	if !utf8.ValidString(s) {
		return 0xFFFD, true
	}
	for _, r := range s {
		switch {
		case r < 0x20, r == 0x7f, r >= 0x80 && r <= 0x9f, r >= 0x200b && r <= 0x200f, r >= 0x202a && r <= 0x202e,
			r >= 0x2060 && r <= 0x2069, r == 0xfeff, r == 0x2028, r == 0x2029, r >= 0xe0000 && r <= 0xe007f:
			return r, true
		}
	}
	return 0, false
}

// TestSearchSnippetsComeFromTheirOwnNote: with several hits of different
// content, each snippet is read from its own note.
func TestSearchSnippetsComeFromTheirOwnNote(t *testing.T) {
	v := newTestVault(t)
	words := []string{"alphaunique", "bravounique", "charlieunique", "deltaunique"}
	for i, w := range words {
		writeRaw(t, v, fmt.Sprintf("n%d.md", i), "# Note\n\nsharedterm "+strings.Repeat("sharedterm ", i)+w+" tail text\n")
	}
	page, err := v.Search(context.Background(), SearchRequest{Query: "sharedterm", Limit: 10})
	if err != nil || len(page.Hits) != 4 {
		t.Fatalf("%+v, %v", page, err)
	}
	for _, h := range page.Hits {
		i := int(h.Path[1] - '0')
		for j, w := range words {
			has := strings.Contains(h.Snippet, w)
			if (j == i) != has {
				t.Errorf("%s: snippet %q: contains %q = %v, want %v", h.Path, h.Snippet, w, has, j == i)
			}
		}
		if h.SnippetFrom != SnippetFromBody {
			t.Errorf("%s: from %q", h.Path, h.SnippetFrom)
		}
	}
}

func hostileVault(t *testing.T) *Vault {
	t.Helper()
	v := newTestVault(t)
	long := strings.Repeat("segment-", 12)
	var hub strings.Builder
	hub.WriteString("# Hub Ñandú\n\nhostile hubword text\n")
	for i := 0; i < 80; i++ {
		name := fmt.Sprintf("deep/%s/%s%03d", long, long, i)
		fmt.Fprintf(&hub, "[[%s]] ", name)
		writeRaw(t, v, name+".md", fmt.Sprintf("---\ntitle: %s\ntags: [t1, t2, t3, t4, t5, t6, t7, t8]\nrelations:\n  related: \"[[Hub]]\"\n---\n# T\n\nhostile hubword ñandú body %d %s\n", strings.Repeat("Título ñandú ", 15)+fmt.Sprint(i), i, strings.Repeat("más texto ", 30)))
	}
	writeRaw(t, v, "Hub.md", hub.String())
	return v
}

// TestQueryGraphBudgetIsHonest: the canonical encoding of the whole result,
// notes and envelope included, is never over max_tokens, for many queries and
// budgets, on a generated vault and on a hostile one. The one exception is a
// first seed that does not fit alone, and the result says so.
func TestQueryGraphBudgetIsHonest(t *testing.T) {
	gen := newTestVault(t)
	testvault.Generate(t, gen.Root(), testvault.Options{Notes: 400, Folders: 8, Seed: 3, Linked: true})
	hostile := hostileVault(t)
	ctx := context.Background()
	budgets := []int{0, 50, 100, 150, 200, 300, 500, 1000, 2000, 4000, 8000, 9999}
	cases := []struct {
		name string
		v    *Vault
		reqs []GraphQueryRequest
	}{
		{"generated", gen, []GraphQueryRequest{
			{Query: "token memory decision"},
			{Query: "token memory decision", Depth: 3, FanOut: 50},
			{Seeds: []string{"note00007", "note00100"}, Depth: 3, FanOut: 50, IncludeTags: true},
			{Query: "memory", Seeds: []string{"note00003"}, Depth: 2},
		}},
		{"hostile", hostile, []GraphQueryRequest{
			{Seeds: []string{"Hub"}, Depth: 2, FanOut: 50},
			{Query: "hubword", Depth: 3, FanOut: 50},
			{Query: "hubword", Seeds: []string{"Hub", "nope", "../x"}, IncludeTags: true},
		}},
	}
	worst := 0
	for _, c := range cases {
		for _, base := range c.reqs {
			for _, b := range budgets {
				req := base
				req.MaxTokens = b
				r, err := c.v.QueryGraph(ctx, req)
				if err != nil {
					t.Fatalf("%s %+v: %v", c.name, req, err)
				}
				body, err := r.CompactJSON()
				if err != nil {
					t.Fatal(err)
				}
				tokens := search.EstimateTokens(string(body))
				if r.EstimatedTokens != tokens {
					t.Errorf("%s budget %d: EstimatedTokens %d, the encoding measures %d", c.name, b, r.EstimatedTokens, tokens)
				}
				forced := len(r.Nodes) == 1 && strings.Contains(strings.Join(r.Notes, " "), "too small")
				if tokens > r.MaxTokens {
					worst = max(worst, tokens-r.MaxTokens)
					if !forced {
						t.Errorf("%s %+v budget %d (%d): %d tokens of JSON, %d nodes, notes %v", c.name, req.Seeds, b, r.MaxTokens, tokens, len(r.Nodes), r.Notes)
					}
				}
				if len(body) > 4*max(tokens, 1) || len(body) > 100*1024 {
					t.Errorf("%s budget %d: %d bytes for %d tokens", c.name, b, len(body), tokens)
				}
				if r.Truncated != (r.OmittedNodes > 0 || r.VisitCapped || r.ScanCapped || anyMore(r)) {
					t.Errorf("%s budget %d: truncated %v with omitted %d", c.name, b, r.Truncated, r.OmittedNodes)
				}
				// Tight: asking for exactly what it used returns about as much.
				if !forced && r.OmittedNodes > 0 && r.MaxTokens >= MinQueryTokens {
					req.MaxTokens = tokens
					r2, err := c.v.QueryGraph(ctx, req)
					if err != nil {
						t.Fatal(err)
					}
					if len(r2.Nodes) < len(r.Nodes)-1 {
						t.Errorf("%s budget %d: %d nodes, but %d tokens (what they cost) returns only %d: the fill is not tight", c.name, b, len(r.Nodes), tokens, len(r2.Nodes))
					}
				}
			}
		}
	}
	t.Logf("worst overshoot with a forced first seed: %d tokens", worst)
}

func anyMore(r GraphQueryResult) bool {
	for _, n := range r.Nodes {
		if n.More > 0 {
			return true
		}
	}
	return false
}

// The fan-out count in the hint covers the returned notes only: a neighbor
// left out of an omitted note is not "left out by fanout", the note is.
func TestQueryGraphFanoutHintCountsReturnedNotesOnly(t *testing.T) {
	v := newTestVault(t)
	var hub strings.Builder
	hub.WriteString("# Root\n\n")
	for i := 0; i < 30; i++ {
		fmt.Fprintf(&hub, "[[s%02d]] ", i)
		var sp strings.Builder
		fmt.Fprintf(&sp, "# S%02d\n\n", i)
		for j := 0; j < 30; j++ {
			fmt.Fprintf(&sp, "[[leaf%02d%02d]] ", i, j)
			writeRaw(t, v, fmt.Sprintf("leaf%02d%02d.md", i, j), "# leaf\n")
		}
		writeRaw(t, v, fmt.Sprintf("s%02d.md", i), sp.String())
	}
	writeRaw(t, v, "Root.md", hub.String())
	r, err := v.QueryGraph(context.Background(), GraphQueryRequest{Seeds: []string{"Root"}, Depth: 2, FanOut: 20, MaxTokens: 500})
	if err != nil || r.OmittedNodes == 0 {
		t.Fatalf("omitted %d, %v", r.OmittedNodes, err)
	}
	want := 0
	for _, n := range r.Nodes {
		want += n.More
	}
	if want == 0 {
		t.Fatal("no returned note has neighbors left out")
	}
	if notes := strings.Join(r.Notes, " "); !strings.Contains(notes, fmt.Sprintf("%d neighbors of the returned notes", want)) {
		t.Errorf("want a count of %d over the returned notes: %v", want, r.Notes)
	}
}

func TestQueryGraphBudgetHintsAreAccurate(t *testing.T) {
	v := hubVault(t, 400)
	ctx := context.Background()
	r, err := v.QueryGraph(ctx, GraphQueryRequest{Seeds: []string{"Hub Topic"}, Depth: 1, MaxTokens: 400})
	if err != nil || r.OmittedNodes == 0 {
		t.Fatalf("%d omitted, %v", r.OmittedNodes, err)
	}
	notes := strings.Join(r.Notes, " ")
	if !strings.Contains(notes, "raise max_tokens") {
		t.Errorf("a small budget should be told to raise it: %v", r.Notes)
	}
	// Left out by fanout is counted over the returned notes only: the hub is
	// returned (380 left out), the omitted spokes have none.
	if !strings.Contains(notes, "380 neighbors of the returned notes") {
		t.Errorf("fanout count: %v", r.Notes)
	}
	r, err = v.QueryGraph(ctx, GraphQueryRequest{Seeds: []string{"Hub Topic"}, Depth: 3, FanOut: 50, MaxTokens: MaxQueryTokens})
	if err != nil {
		t.Fatal(err)
	}
	notes = strings.Join(r.Notes, " ")
	if r.OmittedNodes > 0 && strings.Contains(notes, "raise max_tokens") {
		t.Errorf("at the maximum budget the hint must not say to raise it: %v", r.Notes)
	}
	if strings.Contains(notes, "raise fanout") {
		t.Errorf("at the maximum fanout the hint must not say to raise it: %v", r.Notes)
	}
}

// TestErrorTextIsBoundedAndClean: a huge or hostile argument never makes a
// long or raw-control-character error, whichever method reports it.
func TestErrorTextIsBoundedAndClean(t *testing.T) {
	testvault.SkipIfShort(t, "hostile-size error sweep over every vault operation")
	v := queryFixture(t)
	writeRaw(t, v, "x/Dup.md", "# Dup\n")
	writeRaw(t, v, "y/Dup.md", "# Dup\n")
	ctx := context.Background()
	if _, err := v.Overview(index.Filter{}, 1); err != nil {
		t.Fatal(err)
	}
	args := map[string]string{
		"1 MiB":   strings.Repeat("a", 1<<20),
		"1 MiB ñ": strings.Repeat("ñ", 1<<19),
		"hostile": "Au\x1b[31mth‮ De\nsign\x00​\r\t Nope",
		"nul":     "a\x00b",
		"invalid": "bad\xff\xfeutf8 name",
		"dup":     "Dup",
		"protect": ".obsidian/" + strings.Repeat("z", 5000) + "/x.md",
		"ghost":   "Missing Concept",
	}
	calls := map[string]func(a string) error{
		"Neighbors":          func(a string) error { _, err := v.Neighbors(a, index.NeighborOptions{}); return err },
		"ShortestPath from":  func(a string) error { _, err := v.ShortestPath(a, "Lonely", index.PathOptions{}); return err },
		"ShortestPath to":    func(a string) error { _, err := v.ShortestPath("Lonely", a, index.PathOptions{}); return err },
		"Mentions":           func(a string) error { _, err := v.Mentions(ctx, a, 0, 5); return err },
		"NoteBacklinks":      func(a string) error { _, _, err := v.NoteBacklinks(a); return err },
		"NoteOutgoingLinks":  func(a string) error { _, _, err := v.NoteOutgoingLinks(a); return err },
		"NoteLinkedMentions": func(a string) error { _, _, err := v.NoteLinkedMentions(a); return err },
		"AddressNote":        func(a string) error { _, err := v.AddressNote(a); return err },
		"QueryGraph seed":    func(a string) error { _, err := v.QueryGraph(ctx, GraphQueryRequest{Seeds: []string{a}}); return err },
		"Neighbors relation": func(a string) error {
			r, err := index.ParseRelation(a)
			if err != nil {
				return err
			}
			_, err = v.Neighbors("Lonely", index.NeighborOptions{Relation: r})
			return err
		},
		"QueryGraph relation": func(a string) error {
			_, err := v.QueryGraph(ctx, GraphQueryRequest{Query: "rotation", Relation: a})
			return err
		},
		"Search folder": func(a string) error {
			_, err := v.Search(ctx, SearchRequest{Query: "rotation", Filter: index.Filter{Folder: a}})
			return err
		},
		"Search tag": func(a string) error {
			_, err := v.Search(ctx, SearchRequest{Query: "rotation", Filter: index.Filter{Tags: []string{a}}})
			return err
		},
		"Overview":    func(a string) error { _, err := v.Overview(index.Filter{Folder: a}, 5); return err },
		"SearchVault": func(a string) error { _, err := v.SearchVault(a); return err },
	}
	for cname, call := range calls {
		for aname, a := range args {
			err := call(a)
			if err == nil {
				continue // a valid call (a huge query is simply not found)
			}
			msg := err.Error()
			if len(msg) > 4096 {
				t.Errorf("%s(%s): %d-byte error", cname, aname, len(msg))
			}
			if r, bad := rawBad(msg); bad {
				t.Errorf("%s(%s): error holds raw U+%04X: %q", cname, aname, r, msg)
			}
			if strings.Contains(msg, v.Root()) {
				t.Errorf("%s(%s): error leaks the root: %q", cname, aname, msg)
			}
		}
	}
	// Seed problems and the candidates of an ambiguous seed are clean too.
	r, err := v.QueryGraph(ctx, GraphQueryRequest{Seeds: []string{"Lonely", args["hostile"], args["1 MiB"][:500], "Dup", args["invalid"]}})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range r.SeedProblems {
		for _, s := range append([]string{p.Seed, p.Message}, p.Candidates...) {
			if _, bad := rawBad(s); bad || len(s) > MaxErrText+8 {
				t.Errorf("seed problem %+v holds raw text or is long", p)
			}
		}
	}
}

func TestRenameTagErrorsAreBounded(t *testing.T) {
	v := queryFixture(t)
	for _, tag := range []string{strings.Repeat("a", 1<<20), "bad\x1b[0m\u202e tag\n"} {
		_, err := v.RenameTagContext(context.Background(), tag, "new")
		if err == nil || len(err.Error()) > 1024 {
			t.Fatalf("err = %v", err)
		}
		if r, bad := rawBad(err.Error()); bad {
			t.Errorf("error holds raw U+%04X: %q", r, err)
		}
		if _, err := v.RenameTagContext(context.Background(), "old", tag); err == nil || len(err.Error()) > 1024 {
			t.Errorf("new tag: %v", err)
		}
	}
}

func TestErrTextEscapesAndClips(t *testing.T) {
	got := errText("a\x1b[0m\nb‮c\xffd")
	if got != `a\x1b[0m\nb\u202ec\xffd` {
		t.Errorf("errText = %q", got)
	}
	long := errText(strings.Repeat("é", 5000))
	if len(long) > MaxErrText+3 || !strings.HasSuffix(long, "…") || !strings.HasPrefix(long, "é") {
		t.Errorf("long text: %d bytes, %q…", len(long), long[:10])
	}
	if errText("plain note.md") != "plain note.md" {
		t.Error("plain text must pass through")
	}
}

func TestMentionsSkipText(t *testing.T) {
	v := newTestVault(t)
	writeRaw(t, v, "Auth Design.md", "---\naliases: [AuthN Guide, auth design]\n---\n# Auth Design\n")
	no := map[string]string{
		"fence.md":    "```\nauth design\n```\n",
		"fence2.md":   "~~~text\nauth design\n~~~\n",
		"inline.md":   "use `auth design` here\n",
		"double.md":   "use ``auth `x` design`` here\n",
		"url.md":      "see https://example.com/auth-design and (example.com/auth/design)\n",
		"path.md":     "open docs/auth design.md now\n", // the run "docs/auth" is a path
		"alias.md":    "[[Other Note|Auth Design]] is nice\n",
		"embed.md":    "![[Auth Design.png]] is a picture\n",
		"mdlink.md":   "[Auth Design](Other.md) and ![Auth Design](x.png)\n",
		"comment.md":  "<!-- auth design -->\n",
		"comment2.md": "<!--\nauth design\n-->\n",
		"math.md":     "$$\nauth design\n$$\n",
		"hyphen.md":   "auth-design and auth_design and auth, design and auth/design\n",
		"broken.md":   "auth `x` design\n",
		"front.md":    "---\ntitle: auth design\n---\nnothing\n",
	}
	yes := map[string]string{
		"prose.md":    "we use auth design daily\n",
		"after.md":    "```\ncode\n```\nauth design after the fence\n",
		"split.md":    "auth\n  design on two lines\n",
		"alias2.md":   "read the AuthN guide first\n",
		"caps.md":     "AUTH   DESIGN\n",
		"unclosed.md": "an unclosed ` tick and auth design\n",
		"bracket.md":  "[auth design] in brackets, not a link\n",
	}
	for name, c := range no {
		writeRaw(t, v, name, c)
	}
	for name, c := range yes {
		writeRaw(t, v, name, c)
	}
	page, err := v.Mentions(context.Background(), "Auth Design", 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Mention{}
	for _, m := range page.Items {
		got[m.Path] = m
	}
	for name := range no {
		if m, ok := got[name]; ok {
			t.Errorf("%s is not a mention of the name: %+v", name, m)
		}
	}
	for name := range yes {
		if _, ok := got[name]; !ok {
			t.Errorf("%s should be a mention", name)
		}
	}
	if m := got["alias2.md"]; m.Matched != "AuthN Guide" {
		t.Errorf("matched = %q, want the alias that was found", m.Matched)
	}
	if m := got["prose.md"]; m.Matched != "Auth Design" {
		t.Errorf("matched = %q", m.Matched)
	}
	if len(page.Names) != 2 || page.Names[0] != "Auth Design" || page.Names[1] != "AuthN Guide" {
		t.Errorf("names = %v (the duplicate alias is dropped)", page.Names)
	}
}

func TestMentionsMaskerIsLinearOnHostileText(t *testing.T) {
	// Each line is built to make a naive scanner search the rest of the line
	// again and again.
	lines := []string{
		strings.Repeat("`a", 100000),
		strings.Repeat("``a`", 50000),
		strings.Repeat("[[x ", 50000),
		strings.Repeat("[", 100000) + "]",
		strings.Repeat("[a](b ", 50000),
		strings.Repeat("![x]", 50000),
		strings.Repeat("<!-- ", 50000),
		strings.Repeat("$$ a ", 50000),
		strings.Repeat("a/", 100000),
		strings.Repeat("é́", 100000),
	}
	for i, l := range lines {
		text := l + "\n" + l + " auth design\n"
		start := time.Now()
		hasWords(text, []string{"auth", "design"})
		if d := time.Since(start); d > slow(500*time.Millisecond) {
			t.Errorf("hostile line %d (%d bytes) took %v", i, len(text), d)
		}
	}
}

func TestMentionsPagingLimitedReportsDepth(t *testing.T) {
	v := newTestVault(t)
	writeRaw(t, v, "Deep Name.md", "# Deep Name\n")
	for i := 0; i < index.MaxSearchDepth+100; i++ {
		writeRaw(t, v, fmt.Sprintf("d/n%04d.md", i), "deep and name apart\n")
	}
	ctx := context.Background()
	for _, off := range []int{index.MaxSearchDepth, index.MaxSearchDepth + 500} {
		p, err := v.Mentions(ctx, "Deep Name", off, 10)
		if err != nil {
			t.Fatal(err)
		}
		if !p.PagingLimited || p.HasMore || p.Candidates < index.MaxSearchDepth+100 || p.Stopped != StoppedDepth || len(p.Items) != 0 {
			t.Errorf("offset %d: %+v", off, p)
		}
	}
	// Walking to the depth from the start ends the same way.
	off := 0
	var last MentionsPage
	for i := 0; i < 5 && (i == 0 || last.HasMore); i++ {
		p, err := v.Mentions(ctx, "Deep Name", off, 10)
		if err != nil {
			t.Fatal(err)
		}
		last, off = p, p.NextOffset
	}
	if !last.PagingLimited || last.HasMore || last.Stopped != StoppedDepth || last.NextOffset != index.MaxSearchDepth {
		t.Errorf("end of the walk: %+v", last)
	}
}

func TestReadBudgetsAreNeverExceeded(t *testing.T) {
	v := newTestVault(t)
	writeRaw(t, v, "Big Topic.md", "# Big Topic\n")
	// 200,000 bytes each: below the read size and not a divisor of the budget,
	// so the read that crosses it would overshoot unless it is cut.
	body := "big and topic apart marker\n" + strings.Repeat("padding words and more words here. ", 200000/35) + "\n"
	for i := 0; i < 100; i++ {
		writeRaw(t, v, fmt.Sprintf("b%02d.md", i), body)
	}
	p, err := v.Mentions(context.Background(), "Big Topic", 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if p.BytesRead > MaxMentionBytes || !p.ScanCapped || p.Stopped != StoppedByteCap {
		t.Errorf("mentions: %d bytes (budget %d), capped %v, stopped %q", p.BytesRead, MaxMentionBytes, p.ScanCapped, p.Stopped)
	}
	if p.BytesRead < MaxMentionBytes-1000 {
		t.Errorf("mentions: read only %d of %d: the last read should use what is left", p.BytesRead, MaxMentionBytes)
	}
	s, err := v.Search(context.Background(), SearchRequest{Query: "marker", Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if s.SnippetBytes > MaxSnippetBytes || !s.SnippetsCapped {
		t.Errorf("search: %d bytes (budget %d), capped %v", s.SnippetBytes, MaxSnippetBytes, s.SnippetsCapped)
	}
}

func TestQueryGraphSeedProblems(t *testing.T) {
	v := queryFixture(t)
	abs := filepath.Join(v.Root(), "auth", "Auth Design.md")
	r, err := v.QueryGraph(context.Background(), GraphQueryRequest{
		Seeds: []string{"Old Auth", "Missing Concept", "img.png", "Old Auth.md", "auth/old auth", abs, "Lonely"},
	})
	if err != nil {
		t.Fatal(err)
	}
	// The caller's order, not path order: Old Auth sorts after Lonely.
	if strings.Join(r.Seeds, ",") != "auth/Old Auth.md,Lonely.md" || r.Nodes[0].Path != "auth/Old Auth.md" {
		t.Errorf("seeds = %v, first node %s", r.Seeds, r.Nodes[0].Path)
	}
	want := map[string]string{"Missing Concept": "unresolved_link_target", "img.png": "attachment", "Old Auth.md": "duplicate", "auth/old auth": "duplicate"}
	for _, p := range r.SeedProblems {
		if p.Reason == "invalid" {
			if p.Seed != "" || p.Message != ErrAbsolutePath.Error() || strings.Contains(p.Message+p.Seed, v.Root()) {
				t.Errorf("absolute path seed = %+v, want the shared message and no echo", p)
			}
			continue
		}
		if want[p.Seed] != p.Reason {
			t.Errorf("problem %+v, want reason %q", p, want[p.Seed])
		}
		delete(want, p.Seed)
	}
	if len(want) != 0 {
		t.Errorf("missing problems %v in %+v", want, r.SeedProblems)
	}
	// A query that matches nothing, with seeds: said.
	r, err = v.QueryGraph(context.Background(), GraphQueryRequest{Seeds: []string{"Lonely"}, Query: "zzzznothing"})
	if err != nil || !strings.Contains(strings.Join(r.Notes, " "), "scored none of the neighbors") {
		t.Errorf("notes = %v, %v", r.Notes, err)
	}
	// An explicit seed gets the passage of the query.
	r, err = v.QueryGraph(context.Background(), GraphQueryRequest{Seeds: []string{"Old Auth"}, Query: "tokens"})
	if err != nil || !strings.Contains(r.Nodes[0].Snippet, "**tokens**") {
		t.Errorf("explicit seed snippet = %q, %v", r.Nodes[0].Snippet, err)
	}
}

var snake = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

func walkKeys(t *testing.T, name string, v any) {
	t.Helper()
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			if !snake.MatchString(k) {
				t.Errorf("%s: key %q is not snake_case", name, k)
			}
			walkKeys(t, name+"."+k, e)
		}
	case []any:
		for _, e := range x {
			walkKeys(t, name+"[]", e)
		}
	}
}

func TestResultTypesEncodeWithSnakeCaseKeys(t *testing.T) {
	v := queryFixture(t)
	ctx := context.Background()
	writeRaw(t, v, "Sibling.md", "---\naliases: [Design Sibling]\n---\nwe use auth design and a design sibling\n")
	results := map[string]any{}
	var err error
	results["SearchPage"], err = v.Search(ctx, SearchRequest{Query: "rotation"})
	must(t, err)
	results["SearchPage date"], err = v.Search(ctx, SearchRequest{Filter: index.Filter{Project: "alpha"}})
	must(t, err)
	results["SearchVaultResult"], err = v.SearchVaultPage("rotation")
	must(t, err)
	results["GraphQueryResult"], err = v.QueryGraph(ctx, GraphQueryRequest{Query: "rotation", Depth: 2, MaxTokens: 100})
	must(t, err)
	results["GraphQueryResult seeds"], err = v.QueryGraph(ctx, GraphQueryRequest{Seeds: []string{"Auth Design", "nope"}})
	must(t, err)
	results["NeighborsPage"], err = v.Neighbors("Auth Design", index.NeighborOptions{})
	must(t, err)
	results["PathPage"], err = v.ShortestPath("Old Auth", "Session Store", index.PathOptions{})
	must(t, err)
	results["OrphansPage"], err = v.OrphansPage(index.Filter{}, "", 10)
	must(t, err)
	results["UnresolvedPage"], err = v.UnresolvedPage(index.Filter{}, UnresolvedCursor{}, 1)
	must(t, err)
	results["MentionsPage"], err = v.Mentions(ctx, "Auth Design", 0, 10)
	must(t, err)
	for name, r := range results {
		raw, err := json.Marshal(r)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var generic any
		if err := json.Unmarshal(raw, &generic); err != nil {
			t.Fatal(err)
		}
		walkKeys(t, name, generic)
	}
	// And by reflection, for the types without a custom encoder: every
	// exported field has a snake_case json tag.
	for _, typ := range []reflect.Type{
		reflect.TypeOf(SearchPage{}), reflect.TypeOf(SearchVaultResult{}), reflect.TypeOf(GraphQueryResult{}),
		reflect.TypeOf(QueryNode{}), reflect.TypeOf(QueryEdge{}), reflect.TypeOf(SeedProblem{}), reflect.TypeOf(MentionsPage{}),
		reflect.TypeOf(Mention{}), reflect.TypeOf(OrphansPage{}), reflect.TypeOf(UnresolvedCursor{}),
	} {
		for i := 0; i < typ.NumField(); i++ {
			f := typ.Field(i)
			name := strings.Split(f.Tag.Get("json"), ",")[0]
			if !f.IsExported() || f.Anonymous || !snake.MatchString(name) {
				t.Errorf("%s.%s: json tag %q is not a snake_case name", typ.Name(), f.Name, f.Tag.Get("json"))
			}
		}
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// TestWalkCountsOnErrorPaths: a call that fails validation or is cancelled
// before it reaches the index does no stat walk; one that reaches it does
// exactly one, error or not.
func TestWalkCountsOnErrorPaths(t *testing.T) {
	v := queryFixture(t)
	writeRaw(t, v, "x/Dup.md", "# Dup\n")
	writeRaw(t, v, "y/Dup.md", "# Dup\n")
	writeRaw(t, v, "A.md", "# a\n")
	ctx := context.Background()
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	abs := filepath.Join(v.Root(), "Lonely.md")
	if _, err := v.Overview(index.Filter{}, 1); err != nil { // warm
		t.Fatal(err)
	}
	typo, _ := index.ParseRelation("nosuchrel")
	cases := []struct {
		name  string
		walks int
		call  func() error
	}{
		{"Search bad filter", 0, func() error {
			_, err := v.Search(ctx, SearchRequest{Query: "x1", Filter: index.Filter{Folder: "../x"}})
			return err
		}},
		{"Search negative limit", 0, func() error { _, err := v.Search(ctx, SearchRequest{Query: "rotation", Limit: -1}); return err }},
		{"Search no words", 0, func() error { _, err := v.Search(ctx, SearchRequest{Query: "!!"}); return err }},
		{"Search nothing", 0, func() error { _, err := v.Search(ctx, SearchRequest{}); return err }},
		{"Search cancelled", 0, func() error { _, err := v.Search(cancelled, SearchRequest{Query: "rotation"}); return err }},
		{"SearchVault empty", 0, func() error { _, err := v.SearchVault(""); return err }},
		{"SearchVault symbols", 0, func() error { _, err := v.SearchVault("C++"); return err }},
		{"QueryGraph nothing", 0, func() error { _, err := v.QueryGraph(ctx, GraphQueryRequest{}); return err }},
		{"QueryGraph bad filter", 0, func() error {
			_, err := v.QueryGraph(ctx, GraphQueryRequest{Query: "rotation", Filter: index.Filter{Folder: "/x"}})
			return err
		}},
		{"QueryGraph bad relation", 0, func() error {
			_, err := v.QueryGraph(ctx, GraphQueryRequest{Query: "rotation", Relation: strings.Repeat("x", 99)})
			return err
		}},
		{"QueryGraph cancelled", 0, func() error { _, err := v.QueryGraph(cancelled, GraphQueryRequest{Query: "rotation"}); return err }},
		{"Neighbors absolute", 0, func() error { _, err := v.Neighbors(abs, index.NeighborOptions{}); return err }},
		{"Neighbors NUL", 0, func() error { _, err := v.Neighbors("a\x00b", index.NeighborOptions{}); return err }},
		{"ShortestPath absolute", 0, func() error { _, err := v.ShortestPath(abs, "Lonely", index.PathOptions{}); return err }},
		{"Mentions negative", 0, func() error { _, err := v.Mentions(ctx, "Auth Design", -1, 5); return err }},
		{"Mentions absolute", 0, func() error { _, err := v.Mentions(ctx, abs, 0, 5); return err }},
		{"Mentions cancelled", 0, func() error { _, err := v.Mentions(cancelled, "Auth Design", 0, 5); return err }},
		{"NoteBacklinks absolute", 0, func() error { _, _, err := v.NoteBacklinks(abs); return err }},
		{"NoteOutgoingLinks absolute", 0, func() error { _, _, err := v.NoteOutgoingLinks(abs); return err }},
		{"AddressNote absolute", 0, func() error { _, err := v.AddressNote(abs); return err }},
		{"OrphansIn bad filter", 0, func() error { _, err := v.OrphansIn(index.Filter{Folder: "../x"}); return err }},
		{"Overview bad filter", 0, func() error { _, err := v.Overview(index.Filter{Folder: "../x"}, 3); return err }},
		{"GraphPage negative", 0, func() error { _, err := v.GraphPage(index.Filter{}, "", -1, 0, 0); return err }},
		{"ListNotesPage negative", 0, func() error { _, _, _, err := v.ListNotesPage(index.Filter{}, "", -1); return err }},
		{"OrphansPage negative", 0, func() error { _, err := v.OrphansPage(index.Filter{}, "", -1); return err }},

		{"Neighbors missing", 1, func() error { _, err := v.Neighbors("Nothing Here", index.NeighborOptions{}); return err }},
		{"Neighbors ambiguous", 1, func() error { _, err := v.Neighbors("Dup", index.NeighborOptions{}); return err }},
		{"Neighbors ghost", 1, func() error { _, err := v.Neighbors("Missing Concept", index.NeighborOptions{}); return err }},
		{"Neighbors unknown relation", 1, func() error { _, err := v.Neighbors("Lonely", index.NeighborOptions{Relation: typo}); return err }},
		{"ShortestPath ghost", 1, func() error { _, err := v.ShortestPath("Missing Concept", "Lonely", index.PathOptions{}); return err }},
		{"ShortestPath attachment", 1, func() error { _, err := v.ShortestPath("Lonely", "img.png", index.PathOptions{}); return err }},
		{"QueryGraph no valid seed", 1, func() error {
			_, err := v.QueryGraph(ctx, GraphQueryRequest{Seeds: []string{"nope", "Dup"}})
			return err
		}},
		{"QueryGraph unknown relation", 1, func() error {
			_, err := v.QueryGraph(ctx, GraphQueryRequest{Query: "rotation", Relation: "nosuchrel"})
			return err
		}},
		{"Mentions unsearchable name", 1, func() error { _, err := v.Mentions(ctx, "A", 0, 5); return err }},
		{"Mentions missing", 1, func() error { _, err := v.Mentions(ctx, "Nothing Here", 0, 5); return err }},
		{"NoteBacklinks missing", 1, func() error { _, _, err := v.NoteBacklinks("Nothing Here"); return err }},
		{"AddressNote missing", 1, func() error { _, err := v.AddressNote("Nothing Here"); return err }},
		{"Search ok", 1, func() error { _, err := v.Search(ctx, SearchRequest{Query: "rotation"}); return err }},
		{"Search no hit", 1, func() error { _, err := v.Search(ctx, SearchRequest{Query: "zzzznohit"}); return err }},
		{"QueryGraph no hit", 1, func() error { _, err := v.QueryGraph(ctx, GraphQueryRequest{Query: "zzzznohit"}); return err }},
	}
	for _, c := range cases {
		var err error
		n := countWalks(t, func() { err = c.call() })
		if n != c.walks {
			t.Errorf("%s: %d stat walks, want %d (err %v)", c.name, n, c.walks, err)
		}
		if strings.Contains(c.name, "Search ok") || strings.Contains(c.name, "no hit") {
			if err != nil {
				t.Errorf("%s: %v", c.name, err)
			}
		} else if err == nil {
			t.Errorf("%s: want an error", c.name)
		}
	}
	// Cancelled errors really are context errors.
	if _, err := v.Mentions(cancelled, "Auth Design", 0, 5); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
}

func TestSearchVaultWrapperErrorsAndMatchAll(t *testing.T) {
	v := queryFixture(t)
	for q, want := range map[string]string{"": "must not be empty", "   ": "must not be empty", "C++": "no searchable words", "?": "no searchable words"} {
		_, err := v.SearchVault(q)
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "filter") {
			t.Errorf("SearchVault(%q) = %v, want an error about %q that does not mention a filter", q, err, want)
		}
	}
	// Match-all: both words must appear.
	got, err := v.SearchVault("auth design")
	if err != nil || strings.Join(sorted(got), ",") != "auth/Auth Design.md,notes/Daily.md,notes/Linker.md" {
		t.Errorf("SearchVault(auth design) = %v, %v", got, err)
	}
	if got, _ := v.SearchVault("auth zzzzabsent"); len(got) != 0 {
		t.Errorf("a word nobody has: %v", got)
	}
	// No stemming, said in the contract: authen does not find authentication.
	writeRaw(t, v, "Authn.md", "# Authentication\n\nauthentication flow\n")
	if got, _ := v.SearchVault("authen"); len(got) != 0 {
		t.Errorf("authen found %v", got)
	}
}

func TestSearchVaultPageSaysWhenItIsCut(t *testing.T) {
	v := newTestVault(t)
	for i := 0; i < MaxSearchVaultResults+60; i++ {
		writeRaw(t, v, fmt.Sprintf("n%03d.md", i), "common\n")
	}
	r, err := v.SearchVaultPage("common")
	if err != nil || len(r.Paths) != MaxSearchVaultResults || r.Total != MaxSearchVaultResults+60 || !r.Truncated {
		t.Errorf("%d paths, total %d, truncated %v, %v", len(r.Paths), r.Total, r.Truncated, err)
	}
	if got, _ := v.SearchVault("common"); len(got) != MaxSearchVaultResults {
		t.Errorf("SearchVault = %d", len(got))
	}
	small, err := v.SearchVaultPage("common n001")
	if err != nil || small.Truncated || small.Total != 1 {
		t.Errorf("%+v, %v", small, err)
	}
}

func TestLinkedMentionsPageCarriesTruncation(t *testing.T) {
	v := newTestVault(t)
	writeRaw(t, v, "Many Words.md", "# Many Words\n")
	for i := 0; i < MaxLinkedMentions+30; i++ {
		writeRaw(t, v, fmt.Sprintf("m%03d.md", i), "we say many words here\n")
	}
	p, err := v.NoteLinkedMentionsPage("Many Words")
	if err != nil || len(p.Items) != MaxLinkedMentions || !p.HasMore || p.Stopped != StoppedLimit {
		t.Fatalf("%d items, more %v, stopped %q, %v", len(p.Items), p.HasMore, p.Stopped, err)
	}
	if self, paths, err := v.NoteLinkedMentions("Many Words"); err != nil || self != "Many Words.md" || len(paths) != MaxLinkedMentions {
		t.Errorf("wrapper: %q %d %v", self, len(paths), err)
	}
}
