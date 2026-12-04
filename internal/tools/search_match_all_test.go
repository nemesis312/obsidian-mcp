package tools_test

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"
)

// search_notes with match=all is the simple "every word must appear" search.
// These tests keep the behavior the removed paths-only search pinned.

// wordRE picks the words a generated note offers as a query.
var wordRE = regexp.MustCompile(`[a-z]{4,}`)

// TestSearchNotesMatchAllEqualsEngine: on the 10,000-note vault, for 20 queries
// taken from real notes, the paths of search_notes match=all paged to the end
// are the paths of the engine's match-all search, in the same order.
func TestSearchNotesMatchAllEqualsEngine(t *testing.T) {
	if testing.Short() {
		t.Skip("generates 10,000 notes")
	}
	e := shared10kEnv(t)
	v, err := vault.New(e.root)
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	args := map[string]any{"limit": 1000}
	for {
		o := e.obj("list_vault_files", args)
		files = append(files, jstrs(t, o, "files")...)
		next := jstr(t, o, "next_cursor")
		if next == "" {
			break
		}
		args = map[string]any{"limit": 1000, "cursor": next}
	}
	queries := map[string]bool{}
	for i := 0; len(queries) < 20 && i < len(files); i += len(files) / 40 {
		b, err := os.ReadFile(filepath.Join(e.root, filepath.FromSlash(files[i])))
		if err != nil {
			t.Fatal(err)
		}
		words := wordRE.FindAllString(strings.ToLower(string(b)), -1)
		if len(words) >= 3 {
			queries[strings.Join(words[:3], " ")] = true
		}
	}
	queries["the"] = true
	if len(queries) < 15 {
		t.Fatalf("only %d queries", len(queries))
	}
	for q := range queries {
		var want []string
		for off := 0; ; {
			page, err := v.Search(t.Context(), vault.SearchRequest{Query: q, All: true, Limit: 50, Offset: off, NoSnippets: true})
			if err != nil {
				t.Fatal(err)
			}
			for _, h := range page.Hits {
				want = append(want, h.Path)
			}
			if !page.HasMore {
				break
			}
			off = page.NextOffset
		}
		var got []string
		sargs := map[string]any{"query": q, "match": "all", "limit": 50}
		for pages := 0; ; pages++ {
			o := e.search(sargs)
			got = append(got, paths(o)...)
			if o.NextCursor == "" {
				break
			}
			if pages > 40 {
				t.Fatalf("%q: the cursor chain does not end", q)
			}
			sargs = map[string]any{"query": q, "match": "all", "limit": 50, "cursor": o.NextCursor}
		}
		if strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("query %q: search_notes match=all gave %d paths, the engine %d (or another order)", q, len(got), len(want))
		}
	}
}

func TestSearchNotesMatchAllSemantics(t *testing.T) {
	e := newEnv(t)
	e.write("Apagón.md", "---\ntitle: Apagón\n---\nEl apagón dejó la ciudad sin luz.\n")
	e.write("Solar.md", "Paneles de luz solar.\n")
	e.write("Both.md", "luz solar y apagón juntos\n")
	e.write("Auth.md", "authentication tokens\n")
	for i := 0; i < 60; i++ {
		e.write(fmt.Sprintf("many/m%03d.md", i), fmt.Sprintf("common word %d\n", i))
	}

	// Every word must appear.
	o := e.search(map[string]any{"query": "luz solar", "match": "all"})
	if strings.Join(sortedCopy(paths(o)), ",") != "Both.md,Solar.md" || o.Total != 2 || o.Truncated {
		t.Errorf("luz solar: %v total %d", paths(o), o.Total)
	}
	if strings.Join(o.Terms, ",") != "luz,solar" {
		t.Errorf("terms = %v", o.Terms)
	}

	// Accents and case fold.
	for _, q := range []string{"apagon", "apagón", "APAGÓN", "apagon\u0301"} {
		o := e.search(map[string]any{"query": q, "match": "all"})
		got := sortedCopy(paths(o))
		if len(got) != 2 || got[0] != "Apagón.md" || got[1] != "Both.md" {
			t.Errorf("query %q: %v", q, got)
		}
	}

	// Whole word only: no stemming, no prefix.
	o = e.search(map[string]any{"query": "authen", "match": "all"})
	if o.Total != 0 || !containsNote(o.Notes, "No note matched") {
		t.Errorf("authen: total %d notes %v", o.Total, o.Notes)
	}
	if o := e.search(map[string]any{"query": "authentication", "match": "all"}); o.Total != 1 {
		t.Error("authentication must match")
	}

	// A word missing from the vault empties an "all" search.
	if o := e.search(map[string]any{"query": "auth zzzzabsent", "match": "all"}); o.Total != 0 {
		t.Errorf("an absent word: total %d", o.Total)
	}

	// Single CJK characters are words.
	e.write("cjk.md", "日 記")
	if o := e.search(map[string]any{"query": "日", "match": "all"}); o.Total != 1 {
		t.Errorf("日: %v", o.Notes)
	}

	// Dropped terms and a long query are said in notes.
	var words []string
	for i := 0; i < 20; i++ {
		words = append(words, fmt.Sprintf("word%02d", i))
	}
	o = e.search(map[string]any{"query": strings.Join(words, " "), "match": "all"})
	if !containsNote(o.Notes, "more distinct words") {
		t.Errorf("dropped terms not reported: %v", o.Notes)
	}
	o = e.search(map[string]any{"query": strings.Repeat("longword ", 100), "match": "all"})
	if !containsNote(o.Notes, "longer than 512 bytes") {
		t.Errorf("a long query is not reported: %v", o.Notes)
	}

	// The limit cap is 50, the default 10, and pages chain to cover the total once.
	o = e.search(map[string]any{"query": "common", "match": "all", "limit": 9999})
	if o.Returned != 50 || o.Total != 60 || !o.Truncated || o.NextCursor == "" || !containsNote(o.Notes, "50") {
		t.Errorf("limit 9999: returned %d total %d notes %v", o.Returned, o.Total, o.Notes)
	}
	seen := map[string]bool{}
	args := map[string]any{"query": "common", "match": "all"}
	for pages := 0; ; pages++ {
		o = e.search(args)
		if pages == 0 && o.Returned != 10 {
			t.Errorf("default page = %d, want 10", o.Returned)
		}
		for _, p := range paths(o) {
			if seen[p] {
				t.Fatalf("%s returned twice", p)
			}
			seen[p] = true
		}
		if o.NextCursor == "" {
			if o.Truncated {
				t.Error("truncated on the last page")
			}
			break
		}
		if pages > 10 {
			t.Fatal("the cursor chain does not end")
		}
		args = map[string]any{"query": "common", "match": "all", "cursor": o.NextCursor}
	}
	if len(seen) != 60 {
		t.Errorf("pages covered %d notes, want 60", len(seen))
	}
	if text, isErr := e.call("search_notes", map[string]any{"query": "x", "cursor": "garbage"}); !isErr || !strings.Contains(text, "cursor") {
		t.Errorf("garbage cursor: %v %q", isErr, text)
	}
}

// A search is one stat walk, however many notes match.
func TestSearchNotesMatchAllOneWalk(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 30; i++ {
		e.write(fmt.Sprintf("n%02d.md", i), "widget\n")
	}
	e.call("search_notes", map[string]any{"query": "widget", "match": "all"}) // builds the index
	if n := walkCount(func() { e.call("search_notes", map[string]any{"query": "widget", "match": "all"}) }); n != 1 {
		t.Errorf("%d stat walks, want 1", n)
	}
}

// The description carries what the removed search taught: whole words, the
// two-letter minimum, CJK, and that match=all wants every word.
func TestSearchNotesDescribesMatchAll(t *testing.T) {
	e := newEnv(t)
	d := e.s.GetTool("search_notes").Tool.Description
	for _, want := range []string{"match=all", "every word", "at least 2 letters or digits", "C++", "Chinese or Japanese character"} {
		if !strings.Contains(d, want) {
			t.Errorf("search_notes description lacks %q:\n%s", want, d)
		}
	}
}
