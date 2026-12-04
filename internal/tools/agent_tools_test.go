package tools_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/nemesis312/obsidian-mcp/v2/internal/tools"
	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"
)

func init() {
	declareSweep("search_notes", sweepConfig{
		Defaults: map[string]any{"query": "A"}, Echoed: []string{"query"}, NeedsArgs: true,
		ChainArgs: map[string]any{"query": "widget", "limit": 10}, ItemsKey: "results",
	})
	declareSweep("get_vault_overview", sweepConfig{})
}

type searchOut struct {
	Query      string   `json:"query"`
	Terms      []string `json:"terms"`
	Order      string   `json:"order"`
	Total      int      `json:"total"`
	Returned   int      `json:"returned"`
	Limit      int      `json:"limit"`
	Truncated  bool     `json:"truncated"`
	NextCursor string   `json:"next_cursor"`
	Notes      []string `json:"notes"`
	Results    []struct {
		Path          string   `json:"path"`
		Title         string   `json:"title"`
		Score         float64  `json:"score"`
		MatchedIn     []string `json:"matched_in"`
		Snippet       string   `json:"snippet"`
		SnippetFrom   string   `json:"snippet_from"`
		SnippetReason string   `json:"snippet_reason"`
		Tags          []string `json:"tags"`
		TagsTruncated bool     `json:"tags_truncated"`
		Project       string   `json:"project"`
		Type          string   `json:"type"`
		Status        string   `json:"status"`
		Updated       string   `json:"updated"`
		Partial       bool     `json:"partial"`
	} `json:"results"`
}

func (e *env) search(args map[string]any) searchOut {
	e.t.Helper()
	text, isErr := e.call("search_notes", args)
	if isErr {
		e.t.Fatalf("search_notes(%v): %s", args, text)
	}
	var out searchOut
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		e.t.Fatalf("search_notes(%v) is not JSON: %v\n%s", args, err, text)
	}
	return out
}

func (e *env) searchErr(args map[string]any) string {
	e.t.Helper()
	text, isErr := e.call("search_notes", args)
	if !isErr {
		e.t.Fatalf("search_notes(%v): want an error, got %s", args, text)
	}
	if strings.Contains(text, e.root) {
		e.t.Errorf("error leaks the root: %s", text)
	}
	return text
}

func paths(o searchOut) []string {
	var p []string
	for _, r := range o.Results {
		p = append(p, r.Path)
	}
	return p
}

func containsNote(notes []string, sub string) bool {
	for _, n := range notes {
		if strings.Contains(n, sub) {
			return true
		}
	}
	return false
}

func TestSearchNotesTool(t *testing.T) {
	e := newEnv(t)
	e.write("Apagón.md", "---\nproject: infra\ntype: incident\nstatus: closed\nupdated: 2025-03-01\ntags: [grid, power]\n---\n# Apagón general\nEl apagón dejó la ciudad sin luz.\n")
	e.write("Solar.md", "Paneles de luz solar y baterías.\n")
	e.write("Quiet.md", "nothing to see\n")
	e.write("Zebra.md", "---\ntags: [stripes]\n---\nplain text only\n")

	out := e.search(map[string]any{"query": "apagon"})
	if out.Total != 1 || out.Returned != 1 || out.Truncated || out.NextCursor != "" || out.Order != "relevance" || out.Limit != 10 {
		t.Fatalf("envelope = %+v", out)
	}
	if strings.Join(out.Terms, ",") != "apagon" || out.Query != "apagon" {
		t.Errorf("terms=%v query=%q", out.Terms, out.Query)
	}
	r := out.Results[0]
	if r.Path != "Apagón.md" || r.Title != "Apagón general" || r.Score <= 0 || r.Project != "infra" || r.Type != "incident" || r.Status != "closed" || r.Updated != "2025-03-01T00:00:00Z" {
		t.Errorf("result = %+v", r)
	}
	if !strings.Contains(r.Snippet, "**") || r.SnippetFrom != "body" || r.SnippetReason != "" {
		t.Errorf("snippet = %q from %q (%q)", r.Snippet, r.SnippetFrom, r.SnippetReason)
	}
	if !hasAll(r.MatchedIn, "title", "body") {
		t.Errorf("matched_in = %v", r.MatchedIn)
	}
	if strings.Join(r.Tags, ",") != "grid,power" {
		t.Errorf("tags = %v", r.Tags)
	}
	// The accent folds both ways, and the NFD form is found too.
	for _, q := range []string{"apagón", "APAGON", "Apagón"} {
		if got := e.search(map[string]any{"query": q}); got.Total != 1 {
			t.Errorf("query %q: total %d", q, got.Total)
		}
	}
	// match=all keeps only notes with every word.
	if got := e.search(map[string]any{"query": "luz solar"}); got.Total != 2 {
		t.Errorf("match=any total = %d, want 2", got.Total)
	}
	if got := e.search(map[string]any{"query": "luz solar", "match": "ALL"}); got.Total != 1 || got.Results[0].Path != "Solar.md" {
		t.Errorf("match=all = %+v", paths(got))
	}
	// A hit that matched only metadata gets the summary, with a plain reason.
	z := e.search(map[string]any{"query": "stripes"})
	if z.Total != 1 || z.Results[0].SnippetFrom != "summary" || !strings.Contains(z.Results[0].SnippetReason, "title, tags or headings") {
		t.Errorf("metadata-only hit = %+v", z.Results)
	}
	// Nothing found: an empty page that says what to try.
	none := e.search(map[string]any{"query": "qqqzzz"})
	if none.Total != 0 || none.Results == nil || len(none.Results) != 0 || !containsNote(none.Notes, "Try other word forms") || none.Truncated {
		t.Errorf("no match = %+v", none)
	}
	// Tags filter as an array and as a comma-separated string.
	for _, tags := range []any{[]any{"grid"}, "grid", "#grid, power", `["power"]`} {
		if got := e.search(map[string]any{"query": "apagon", "tags": tags}); got.Total != 1 {
			t.Errorf("tags %v: total %d", tags, got.Total)
		}
	}
	if got := e.search(map[string]any{"query": "apagon", "tags": "nope"}); got.Total != 0 {
		t.Errorf("tags=nope total %d", got.Total)
	}
	if got := e.search(map[string]any{"query": "luz", "project": "INFRA", "type": "incident", "status": "closed", "folder": ""}); got.Total != 1 {
		t.Errorf("project/type/status filter: %d", got.Total)
	}
	if got := e.search(map[string]any{"query": "apagon", "since": "2025-03-01", "until": "2025-03-01"}); got.Total != 1 {
		t.Errorf("a date-only until includes the day: %d", got.Total)
	}
	if got := e.search(map[string]any{"query": "apagon", "since": "2025-03-02"}); got.Total != 0 {
		t.Errorf("since after the date: %d", got.Total)
	}
}

func TestSearchNotesCursorChain(t *testing.T) {
	e := newEnv(t)
	want := map[string]bool{}
	for i := 0; i < 25; i++ {
		name := fmt.Sprintf("k%02d.md", i)
		e.write(name, fmt.Sprintf("needle %s\n", strings.Repeat("filler ", i)))
		want[name] = true
	}
	e.write("other.md", "no match\n")

	args := map[string]any{"query": "needle", "limit": 10}
	seen := map[string]int{}
	pages := 0
	for {
		out := e.search(args)
		pages++
		if out.Total != 25 {
			t.Fatalf("page %d: total %d", pages, out.Total)
		}
		for _, p := range paths(out) {
			seen[p]++
		}
		if out.NextCursor == "" {
			if out.Truncated || containsNote(out.Notes, "next_cursor") {
				t.Errorf("the last page must not offer another: %+v", out)
			}
			break
		}
		if !out.Truncated || !containsNote(out.Notes, "Pass next_cursor as cursor") {
			t.Errorf("page %d: truncated=%v notes=%v", pages, out.Truncated, out.Notes)
		}
		args = map[string]any{"query": "needle", "limit": 10, "cursor": out.NextCursor}
		if pages > 5 {
			t.Fatal("the chain does not end")
		}
	}
	if pages != 3 || len(seen) != 25 {
		t.Fatalf("pages=%d distinct=%d, want 3 and 25", pages, len(seen))
	}
	for p, n := range seen {
		if n != 1 || !want[p] {
			t.Errorf("%s seen %d times", p, n)
		}
	}
	// The page size may change between pages; the query may not.
	first := e.search(map[string]any{"query": "needle", "limit": 10})
	if out := e.search(map[string]any{"query": "needle", "limit": 5, "cursor": first.NextCursor}); out.Returned != 5 {
		t.Errorf("a smaller limit with the same cursor: %+v", out.Returned)
	}
	msg := e.searchErr(map[string]any{"query": "other", "cursor": first.NextCursor})
	if !strings.Contains(msg, "does not match this request") {
		t.Errorf("a cursor replayed with another query: %s", msg)
	}
	msg = e.searchErr(map[string]any{"query": "needle", "folder": "sub", "cursor": first.NextCursor})
	if !strings.Contains(msg, "does not match this request") {
		t.Errorf("a cursor replayed with another filter: %s", msg)
	}
	if msg := e.searchErr(map[string]any{"query": "needle", "cursor": strings.Repeat("A", 1<<20)}); !strings.Contains(msg, "cursor is not valid") {
		t.Errorf("a 1 MB cursor: %.200s", msg)
	}
	if msg := e.searchErr(map[string]any{"query": "needle", "cursor": "garbage"}); !strings.Contains(msg, "cursor is not valid") {
		t.Errorf("a garbage cursor: %s", msg)
	}
}

func TestSearchNotesStaleCursorNote(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 15; i++ {
		e.write(fmt.Sprintf("n%02d.md", i), "needle\n")
	}
	first := e.search(map[string]any{"query": "needle", "limit": 10})
	if first.NextCursor == "" || containsNote(first.Notes, "vault changed") {
		t.Fatalf("first page = %+v", first)
	}
	e.write("late.md", "needle again\n") // written between the pages
	second := e.search(map[string]any{"query": "needle", "limit": 10, "cursor": first.NextCursor})
	if !containsNote(second.Notes, "The vault changed since the previous page") || !containsNote(second.Notes, "15 entries then and there are 16 now") {
		t.Errorf("notes = %v", second.Notes)
	}
	if second.Total != 16 {
		t.Errorf("total = %d", second.Total)
	}
}

func TestSearchNotesLimitAndArguments(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 60; i++ {
		e.write(fmt.Sprintf("n%02d.md", i), "needle\n")
	}
	out := e.search(map[string]any{"query": "needle", "limit": 9999})
	if out.Limit != 50 || out.Returned != 50 || !containsNote(out.Notes, "above the maximum of 50") {
		t.Errorf("limit 9999: limit=%d returned=%d notes=%v", out.Limit, out.Returned, out.Notes)
	}
	out = e.search(map[string]any{"query": "needle", "limit": "3"})
	if out.Limit != 3 || out.Returned != 3 || len(out.Notes) != 1 { // only the "pass next_cursor" note
		t.Errorf("limit \"3\": %+v", out)
	}
	if out := e.search(map[string]any{"query": "needle", "limit": 0}); out.Limit != 1 || !containsNote(out.Notes, "below the minimum of 1") {
		t.Errorf("limit 0: %+v", out)
	}
	// A typo is ignored and named.
	out = e.search(map[string]any{"query": "needle", "limt": 3})
	if out.Limit != 10 || !containsNote(out.Notes, `"limt" is not a parameter of this tool and was ignored. Did you mean limit?`) {
		t.Errorf("typo: limit=%d notes=%v", out.Limit, out.Notes)
	}
	out = e.search(map[string]any{"query": "needle", "Limit": 4, "unrelated": "x"})
	if out.Limit != 4 || !containsNote(out.Notes, "was read as limit") || !containsNote(out.Notes, `"unrelated" is not a parameter of this tool and was ignored`) {
		t.Errorf("variants: limit=%d notes=%v", out.Limit, out.Notes)
	}

	// Errors say what was wrong and what to send.
	for name, tc := range map[string]struct {
		args map[string]any
		want []string
	}{
		"no query no filter": {map[string]any{}, []string{"query", "filter", "folder"}},
		"blank query":        {map[string]any{"query": "   "}, []string{"query", "filter"}},
		"invalid since":      {map[string]any{"query": "x", "since": "last week"}, []string{"since must be a date as YYYY-MM-DD or RFC 3339"}},
		"invalid until":      {map[string]any{"query": "x", "until": "2025-99-99"}, []string{"until must be a date"}},
		"since after until":  {map[string]any{"query": "x", "since": "2025-02-01", "until": "2025-01-01"}, []string{"since is after until"}},
		"unknown match":      {map[string]any{"query": "x", "match": "most"}, []string{"match must be one of: any, all"}},
		"bad limit":          {map[string]any{"query": "x", "limit": "many"}, []string{"limit: must be a whole number from 1 to 50"}},
		"absolute folder":    {map[string]any{"query": "x", "folder": "/etc"}, []string{"folder must be relative to the vault"}},
		"dotdot folder":      {map[string]any{"query": "x", "folder": "../x"}, []string{`".."`}},
		"too many tags":      {map[string]any{"query": "x", "tags": "a,b,c,d,e,f,g,h,i,j,k"}, []string{"tags accepts at most 10 items"}},
		"no words":           {map[string]any{"query": "!!! ???"}, []string{"no searchable words"}},
		"query too long":     {map[string]any{"query": strings.Repeat("a", 9000)}, []string{"query is too long"}},
	} {
		msg := e.searchErr(tc.args)
		for _, w := range tc.want {
			if !strings.Contains(msg, w) {
				t.Errorf("%s: %q does not contain %q", name, msg, w)
			}
		}
	}
	// A 400-word query and a repeated common word are answered, with a note.
	long := strings.Repeat("alpha beta gamma delta ", 100)
	if out := e.search(map[string]any{"query": long}); out.Query == "" || len(out.Query) > 600 {
		t.Errorf("the echoed query must be bounded: %d", len(out.Query))
	}
	many := ""
	for i := 0; i < 40; i++ {
		many += fmt.Sprintf("word%d ", i)
	}
	if out := e.search(map[string]any{"query": many}); !containsNote(out.Notes, "more distinct words than the 16") {
		t.Errorf("dropped terms must be noted: %v", out.Notes)
	}
}

func TestSearchNotesFilterOnly(t *testing.T) {
	e := newEnv(t)
	e.write("old.md", "---\nproject: p\nupdated: 2024-01-01\n---\nold\n")
	e.write("new.md", "---\nproject: p\nupdated: 2025-06-01\n---\nnew\n")
	e.write("mid.md", "---\nproject: p\nupdated: 2025-01-01\n---\nmid\n")
	e.write("other.md", "---\nproject: q\nupdated: 2025-12-01\n---\nother\n")
	out := e.search(map[string]any{"project": "p"})
	if out.Order != "date" || strings.Join(paths(out), ",") != "new.md,mid.md,old.md" || out.Total != 3 {
		t.Fatalf("filter-only = order %s %v", out.Order, paths(out))
	}
	if !containsNote(out.Notes, "newest first") || out.Terms == nil || len(out.Terms) != 0 {
		t.Errorf("notes=%v terms=%v", out.Notes, out.Terms)
	}
	if out.Results[0].SnippetFrom != "summary" || out.Results[0].Snippet == "" {
		t.Errorf("filter-only results carry the summary: %+v", out.Results[0])
	}
}

func TestSearchNotesSymlinkOutsideVaultNotIndexed(t *testing.T) {
	e := newEnv(t)
	seedSweepVault(t, e, filepath.Join(t.TempDir(), "outside.md"))
	if _, err := os.Lstat(filepath.Join(e.root, "out.md")); err != nil {
		t.Skip("symlinks unavailable")
	}
	if out := e.search(map[string]any{"query": sweepSecret}); out.Total != 0 {
		t.Errorf("a symlink to a file outside the vault must not be searchable: %+v", paths(out))
	}
}

type overviewOut struct {
	NoteCount             int `json:"note_count"`
	AttachmentCount       int `json:"attachment_count"`
	LinkCount             int `json:"link_count"`
	TypedLinkCount        int `json:"typed_link_count"`
	UnresolvedTargetCount int `json:"unresolved_target_count"`
	OrphanCount           int `json:"orphan_count"`
	Top                   int `json:"top"`
	Hubs                  []struct {
		Path   string `json:"path"`
		Degree int    `json:"degree"`
	} `json:"hubs"`
	TopTags []struct {
		Tag   string `json:"tag"`
		Count int    `json:"count"`
	} `json:"top_tags"`
	Relations []struct {
		Name  string `json:"name"`
		Count int    `json:"count"`
	} `json:"relations"`
	Projects []struct {
		Name  string `json:"name"`
		Count int    `json:"count"`
	} `json:"projects"`
	Hints []string `json:"hints"`
	Notes []string `json:"notes"`
}

func (e *env) overview(args map[string]any) overviewOut {
	e.t.Helper()
	text, isErr := e.call("get_vault_overview", args)
	if isErr {
		e.t.Fatalf("get_vault_overview(%v): %s", args, text)
	}
	var out overviewOut
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		e.t.Fatalf("not JSON: %v\n%s", err, text)
	}
	return out
}

func TestVaultOverviewTool(t *testing.T) {
	e := newEnv(t)
	e.write("hub.md", "---\nproject: alpha\ntags: [x]\nrelations:\n  supersedes: \"[[old]]\"\n---\n[[a]] [[b]] [[c]] [[Missing]] ![[pic.png]]\n")
	e.write("a.md", "#x [[hub]]\n")
	e.write("b.md", "[[hub]]\n")
	e.write("c.md", "---\nproject: alpha\n---\nbody\n")
	e.write("old.md", "---\nproject: beta\n---\nold\n")
	e.write("lonely.md", "alone\n")
	e.write("pic.png", "p")
	e.write("docs/d.md", "[[hub]]\n")

	out := e.overview(map[string]any{})
	if out.NoteCount != 7 || out.AttachmentCount != 1 || out.OrphanCount != 1 || out.UnresolvedTargetCount != 1 || out.TypedLinkCount != 1 || out.Top != 10 {
		t.Errorf("counts = %+v", out)
	}
	if len(out.Hubs) == 0 || out.Hubs[0].Path != "hub.md" || out.Hubs[0].Degree < 4 {
		t.Errorf("hubs = %+v", out.Hubs)
	}
	if len(out.TopTags) == 0 || out.TopTags[0].Tag != "x" || out.TopTags[0].Count != 2 {
		t.Errorf("top_tags = %+v", out.TopTags)
	}
	if len(out.Relations) != 1 || out.Relations[0].Name != "supersedes" || len(out.Projects) != 2 || out.Projects[0].Name != "alpha" {
		t.Errorf("relations=%+v projects=%+v", out.Relations, out.Projects)
	}
	joined := strings.Join(out.Hints, " ")
	for _, tool := range []string{"search_notes", "get_orphaned_notes", "get_notes_by_tag"} {
		if !strings.Contains(joined, tool) {
			t.Errorf("hints do not name %s: %v", tool, out.Hints)
		}
	}
	// A hint names only tools that are registered (the others appear once they are).
	e2 := newEnv(t)
	for _, tool := range knownToolNames {
		if e2.s.GetTool(tool) == nil && strings.Contains(joined, tool) {
			t.Errorf("a hint names %s, which is not registered: %v", tool, out.Hints)
		}
	}
	if out.Notes == nil || len(out.Notes) != 0 {
		t.Errorf("an unscoped overview has no notes: %v", out.Notes)
	}

	// top is clamped, and says so.
	out = e.overview(map[string]any{"top": 999})
	if out.Top != 25 || !containsNote(out.Notes, "above the maximum of 25") {
		t.Errorf("top 999: %+v", out)
	}
	out = e.overview(map[string]any{"top": "1"})
	if out.Top != 1 || len(out.Hubs) != 1 || len(out.Projects) != 1 {
		t.Errorf("top 1: %+v", out)
	}
	// A filter scopes the counts and says so.
	out = e.overview(map[string]any{"project": "alpha"})
	if out.NoteCount != 2 || !containsNote(out.Notes, "cover only the notes that pass the filter") {
		t.Errorf("project filter: %+v", out)
	}
	out = e.overview(map[string]any{"folder": "docs"})
	if out.NoteCount != 1 {
		t.Errorf("folder filter: %+v", out)
	}
	// An empty selection says so instead of listing hints for nothing.
	out = e.overview(map[string]any{"folder": "nothing-here"})
	if out.NoteCount != 0 || len(out.Hints) != 1 || !strings.Contains(out.Hints[0], "No notes match") {
		t.Errorf("empty selection: %+v", out)
	}
	for _, bad := range []map[string]any{{"folder": "/etc"}, {"folder": "../x"}, {"top": "lots"}} {
		text, isErr := e.call("get_vault_overview", bad)
		if !isErr || strings.Contains(text, e.root) {
			t.Errorf("%v: isErr=%v %s", bad, isErr, text)
		}
	}
}

func TestVaultOverviewSameTwice(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 30; i++ {
		e.write(fmt.Sprintf("n%02d.md", i), fmt.Sprintf("---\nproject: p%d\ntags: [t%d, u]\n---\n[[n%02d]] [[n%02d]]\n", i%4, i%5, (i+1)%30, (i+2)%30))
	}
	a, _ := e.call("get_vault_overview", map[string]any{})
	for i := 0; i < 10; i++ {
		if b, _ := e.call("get_vault_overview", map[string]any{}); b != a {
			t.Fatalf("overview output is not deterministic:\n%s\n%s", a, b)
		}
	}
}

// ---- schemas and descriptions of every tool ----

func listedTools(t *testing.T) []mcp.Tool {
	t.Helper()
	e := newEnv(t)
	var out []mcp.Tool
	for _, st := range e.s.ListTools() {
		out = append(out, st.Tool)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// legacyObjectInputs are the v1 parameters that take a mapping. They are the
// only nested inputs allowed; a new tool must not add one.
var legacyObjectInputs = map[string]bool{"create_note.frontmatter": true, "update_frontmatter.updates": true}

func TestToolSchemasFlat(t *testing.T) {
	for _, tool := range listedTools(t) {
		b := []byte(rawSchemaJSON(t, tool))
		var schema struct {
			Type       string                    `json:"type"`
			Required   []string                  `json:"required"`
			Properties map[string]map[string]any `json:"properties"`
		}
		if err := json.Unmarshal(b, &schema); err != nil {
			t.Fatal(err)
		}
		if schema.Type != "object" {
			t.Errorf("%s: input type %q", tool.Name, schema.Type)
		}
		for _, banned := range []string{`"oneOf"`, `"anyOf"`, `"allOf"`, `"$ref"`, `"patternProperties"`} {
			if strings.Contains(string(b), banned) {
				t.Errorf("%s: the input schema uses %s", tool.Name, banned)
			}
		}
		for name, p := range schema.Properties {
			where := tool.Name + "." + name
			if d, _ := p["description"].(string); strings.TrimSpace(d) == "" {
				t.Errorf("%s: no description", where)
			}
			switch p["type"] {
			case "string", "boolean":
			case "integer", "number":
				if _, ok := p["minimum"]; !ok {
					t.Errorf("%s: a number must declare minimum", where)
				}
				if _, ok := p["maximum"]; !ok {
					t.Errorf("%s: a number must declare maximum", where)
				}
			case "array":
				items, _ := p["items"].(map[string]any)
				if items["type"] != "string" {
					t.Errorf("%s: array items must be strings: %v", where, p["items"])
				}
			case "object":
				// Legacy inputs that take a whole frontmatter map; phase 6 revisits them.
				if !legacyObjectInputs[where] {
					t.Errorf("%s: an input must not be a nested object", where)
				}
			default:
				t.Errorf("%s: type %v", where, p["type"])
			}
			if enum, ok := p["enum"]; ok {
				if list, _ := enum.([]any); len(list) == 0 {
					t.Errorf("%s: empty enum", where)
				}
			}
		}
		for _, r := range schema.Required {
			if _, ok := schema.Properties[r]; !ok {
				t.Errorf("%s: required %q is not a property", tool.Name, r)
			}
		}
		if strings.TrimSpace(tool.Description) == "" {
			t.Errorf("%s: no description", tool.Name)
		}
	}
}

// Every tool's hints are pinned to its declared kind: a read tool is read-only,
// idempotent and not destructive; a write tool is none of read-only and
// idempotent; a destructive one also says so. Only get_server_version is open-world.
func TestToolAnnotationsPinned(t *testing.T) {
	type hints struct{ readOnly, destructive, idempotent bool }
	want := map[toolKind]hints{
		kindRead:        {true, false, true},
		kindWrite:       {false, false, false},
		kindDestructive: {false, true, false},
	}
	reads := 0
	for _, tool := range listedTools(t) {
		cfg, ok := sweepDecl[tool.Name]
		if !ok {
			t.Errorf("%s is not declared in the sweep, so its kind is unknown", tool.Name)
			continue
		}
		if cfg.Kind == kindRead {
			reads++
		}
		a := tool.Annotations
		if a.ReadOnlyHint == nil || a.DestructiveHint == nil || a.IdempotentHint == nil || a.OpenWorldHint == nil {
			t.Errorf("%s: every hint must be explicit: %+v", tool.Name, a)
			continue
		}
		got := hints{*a.ReadOnlyHint, *a.DestructiveHint, *a.IdempotentHint}
		if got != want[cfg.Kind] || *a.OpenWorldHint != (tool.Name == "get_server_version") {
			t.Errorf("%s: hints %+v (open world %v), want %+v for its kind", tool.Name, got, *a.OpenWorldHint, want[cfg.Kind])
		}
	}
	if reads < 16 {
		t.Errorf("only %d read tools found", reads)
	}
}

func TestDescriptionsStateLimits(t *testing.T) {
	withComma := func(n int) string {
		s := strconv.Itoa(n)
		if n >= 1000 {
			return s[:len(s)-3] + "," + s[len(s)-3:]
		}
		return s
	}
	for _, tool := range listedTools(t) {
		desc := tool.Description
		for name, def := range toolSchema(tool).Properties {
			p, _ := def.(map[string]any)
			max, ok := asInt(p["maximum"])
			if !ok {
				continue
			}
			if name == "limit" || strings.HasPrefix(name, "max_") || name == "top" {
				if !strings.Contains(desc, strconv.Itoa(max)) && !strings.Contains(desc, withComma(max)) {
					t.Errorf("%s: the description must name the cap of %s (%d): %q", tool.Name, name, max, desc)
				}
				if def, ok := asInt(p["default"]); ok && !strings.Contains(desc, strconv.Itoa(def)) && !strings.Contains(desc, withComma(def)) {
					t.Errorf("%s: the description must name the default of %s (%d)", tool.Name, name, def)
				}
			}
		}
		if _, ok := toolSchema(tool).Properties["cursor"]; ok && !strings.Contains(desc, "next_cursor") {
			t.Errorf("%s: a paged tool must say how to get the next page (next_cursor)", tool.Name)
		}
		for _, banned := range []string{"Claude", "Anthropic", "OpenAI", "GPT", "Cursor IDE", "```"} {
			if strings.Contains(desc, banned) {
				t.Errorf("%s: the description must not name a vendor or rely on markdown (%q)", tool.Name, banned)
			}
		}
	}
}

// ---- stat walks, source rules, wire format ----

// countWalks runs f and returns how many stat walks of the vault it made.
func countWalks(f func()) int {
	var n atomic.Int64
	restore := vault.SetStatWalkHook(func() { n.Add(1) })
	defer restore()
	f()
	return int(n.Load())
}

func TestOneStatWalkPerToolCall(t *testing.T) {
	e := newEnv(t)
	e.write("A.md", "---\nproject: p\ntags: [x]\n---\nneedle [[B]]\n")
	e.write("B.md", "needle\n")
	for _, name := range []string{"search_notes", "get_vault_overview"} {
		e.call(name, map[string]any{"query": "needle", "project": "p"}) // build the index
	}
	cases := []struct {
		tool string
		args map[string]any
	}{
		{"search_notes", map[string]any{"query": "needle"}},
		{"search_notes", map[string]any{"query": "needle", "limit": 1}},
		{"search_notes", map[string]any{"project": "p"}},
		{"search_notes", map[string]any{"query": "needle", "tags": "x", "since": "2000-01-01"}},
		{"search_notes", map[string]any{"query": "nothing-matches"}},
		{"get_vault_overview", map[string]any{}},
		{"get_vault_overview", map[string]any{"folder": "x", "top": 3}},
	}
	for _, c := range cases {
		if n := countWalks(func() { e.call(c.tool, c.args) }); n != 1 {
			t.Errorf("%s(%v) made %d stat walks, want exactly 1", c.tool, c.args, n)
		}
	}
	// The first call of a fresh vault builds the index: still one walk (the build's own).
	e2 := newEnv(t)
	e2.write("A.md", "needle\n")
	if n := countWalks(func() { e2.call("search_notes", map[string]any{"query": "needle"}) }); n != 1 {
		t.Errorf("a first call made %d stat walks, want 1", n)
	}
	// A call refused before the vault is queried walks nothing.
	if n := countWalks(func() { e.call("search_notes", map[string]any{"query": "x", "limit": "many"}) }); n != 0 {
		t.Errorf("a refused call made %d stat walks", n)
	}
}

func goSources(t *testing.T) map[string]string {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no sources: %v", err)
	}
	out := map[string]string{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		out[f] = string(b)
	}
	return out
}

// stdout carries only JSON-RPC: no tool code may print to it.
func TestToolsNeverWriteToStdout(t *testing.T) {
	bad := regexp.MustCompile(`\bfmt\.Print(ln|f)?\(|os\.Stdout|\bprintln\(|\bprint\(`)
	for f, src := range goSources(t) {
		if loc := bad.FindStringIndex(src); loc != nil {
			t.Errorf("%s writes to stdout: %q", f, src[loc[0]:min(loc[1]+30, len(src))])
		}
	}
}

func rpc(t *testing.T, s *server.MCPServer, method string, params any, id int) map[string]any {
	t.Helper()
	msg, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	out, err := json.Marshal(s.HandleMessage(context.Background(), msg))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("%s: %v\n%s", method, err, out)
	}
	return m
}

func TestWireFormat(t *testing.T) {
	e := newEnv(t)
	e.write("A.md", "needle in a haystack\n")
	list := rpc(t, e.s, "tools/list", map[string]any{}, 1)
	toolsArr := list["result"].(map[string]any)["tools"].([]any)
	var found bool
	for _, x := range toolsArr {
		tool := x.(map[string]any)
		if tool["name"] != "search_notes" {
			continue
		}
		found = true
		props := tool["inputSchema"].(map[string]any)["properties"].(map[string]any)
		limit := props["limit"].(map[string]any)
		if limit["type"] != "integer" || limit["maximum"] != 50.0 || limit["default"] != 10.0 {
			t.Errorf("limit schema on the wire = %v", limit)
		}
		if ann := tool["annotations"].(map[string]any); ann["readOnlyHint"] != true {
			t.Errorf("annotations on the wire = %v", ann)
		}
	}
	if !found {
		t.Fatal("search_notes is not listed")
	}
	call := func(args map[string]any) (string, bool) {
		res := rpc(t, e.s, "tools/call", map[string]any{"name": "search_notes", "arguments": args}, 2)
		if res["error"] != nil {
			t.Fatalf("protocol error for %v: %v", args, res["error"])
		}
		r := res["result"].(map[string]any)
		content := r["content"].([]any)[0].(map[string]any)
		isErr, _ := r["isError"].(bool)
		return content["text"].(string), isErr
	}
	// Numbers and booleans as strings, an array as a comma-separated string, an unknown parameter.
	text, isErr := call(map[string]any{"query": "needle", "limit": "5", "tags": "a,b", "match": "ALL", "zzz": true})
	if isErr || !strings.Contains(text, `"limit":5`) || !strings.Contains(text, "is not a parameter of this tool") {
		t.Errorf("string-typed arguments: isErr=%v %s", isErr, text)
	}
	if text, isErr := call(map[string]any{"query": "needle", "limit": "five"}); !isErr || !strings.Contains(text, "limit: must be a whole number") {
		t.Errorf("a bad argument must be a tool error with a sentence: %v %s", isErr, text)
	}
	// Arguments that are not an object are a tool error too, not a crash.
	res := rpc(t, e.s, "tools/call", map[string]any{"name": "search_notes", "arguments": "query=needle"}, 3)
	if res["error"] == nil {
		if r := res["result"].(map[string]any); r["isError"] != true {
			t.Errorf("string arguments: %v", res)
		}
	}
}

// A handler that tries to return too much, registered the way every tool is,
// is stopped by the guard on every call path (the cap sweep of Task 12 reuses
// this shape on the real tools).
func TestGuardFailsClosedOnTheWire(t *testing.T) {
	s := server.NewMCPServer("t", "0", tools.ServerOptions()...)
	tools.AddToolForTest(s, "flood", func() string { return strings.Repeat("x", 3*tools.HardCapBytes) })
	res := rpc(t, s, "tools/call", map[string]any{"name": "flood", "arguments": map[string]any{}}, 1)
	r := res["result"].(map[string]any)
	text := r["content"].([]any)[0].(map[string]any)["text"].(string)
	if r["isError"] != true || len(text) > 1024 || !strings.Contains(text, "not returned") {
		t.Errorf("flood = isError=%v len=%d %.200s", r["isError"], len(text), text)
	}
}

func TestNoAbsolutePathsInDescriptions(t *testing.T) {
	e := newEnv(t)
	for _, tool := range listedTools(t) {
		b, _ := json.Marshal(tool)
		if strings.Contains(string(b), e.root) || strings.Contains(string(b), "/Users/") {
			t.Errorf("%s: the tool definition holds a local path", tool.Name)
		}
	}
}

func hasAll(list []string, want ...string) bool {
	for _, w := range want {
		found := false
		for _, x := range list {
			found = found || x == w
		}
		if !found {
			return false
		}
	}
	return true
}
