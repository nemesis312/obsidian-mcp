package index_test

import (
	"errors"
	"fmt"
	"math/rand"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
	"github.com/nemesis312/obsidian-mcp/v2/internal/testvault"
)

func paths(r index.SearchResult) []string {
	out := make([]string, 0, len(r.Hits))
	for _, h := range r.Hits {
		out = append(out, h.Path)
	}
	return out
}

func sorted(s []string) []string {
	out := append([]string{}, s...)
	sort.Strings(out)
	return out
}

func TestSearchFoldsAccents(t *testing.T) {
	src := newFake(map[string]string{
		"a.md": "El apagón duró horas.\n",
		"b.md": "Un apagon sin tilde.\n",
		"c.md": "Otro apago\u0301n en NFD.\n",
		"d.md": "Nada que ver con esto.\n",
		"e.md": "Pasó el año entero.\n",
	})
	ix := build(t, src)
	want := []string{"a.md", "b.md", "c.md"}
	for _, q := range []string{"apagon", "apagón", "APAGÓN", "apago\u0301n"} {
		res := ix.Search(index.SearchOptions{Query: q})
		if got := sorted(paths(res)); !reflect.DeepEqual(got, want) {
			t.Errorf("Search(%q) = %v, want %v", q, got, want)
		}
		if res.Total != 3 {
			t.Errorf("Search(%q).Total = %d, want 3", q, res.Total)
		}
	}
	// Q5: every diacritic folds, so año and ano find each other.
	for _, q := range []string{"ano", "año"} {
		if got := paths(ix.Search(index.SearchOptions{Query: q})); !reflect.DeepEqual(got, []string{"e.md"}) {
			t.Errorf("Search(%q) = %v, want [e.md]", q, got)
		}
	}
}

func TestSearchFieldWeights(t *testing.T) {
	src := newFake(map[string]string{
		"t.md": "---\ntitle: Zebra\n---\nplain text here\n",
		"g.md": "---\ntitle: Plain\ntags: [zebra]\n---\nplain text here\n",
		"h.md": "---\ntitle: Plain\n---\n## Zebra\nplain text here\n",
		"b.md": "---\ntitle: Plain\n---\nzebra plain text here\n",
		"x.md": "---\ntitle: Plain\n---\nnothing text here\n",
		"y.md": "---\ntitle: Plain\n---\nnothing text here too\n",
	})
	ix := build(t, src)
	res := ix.Search(index.SearchOptions{Query: "zebra"})
	want := []string{"t.md", "g.md", "h.md", "b.md"}
	if got := paths(res); !reflect.DeepEqual(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
	fields := map[string][]string{"t.md": {"title"}, "g.md": {"tags"}, "h.md": {"headings"}, "b.md": {"body"}}
	for _, h := range res.Hits {
		// A heading's text is also body text, so "headings" comes with "body".
		if !contains(h.Fields, fields[h.Path][0]) {
			t.Errorf("%s fields = %v, want %v among them", h.Path, h.Fields, fields[h.Path])
		}
		if h.Score <= 0 {
			t.Errorf("%s score = %v", h.Path, h.Score)
		}
	}
}

func TestSearchMatchAllAndPaging(t *testing.T) {
	notes := map[string]string{}
	for i := 0; i < 25; i++ {
		notes[fmt.Sprintf("n%02d.md", i)] = "alpha beta"
	}
	notes["only-alpha.md"] = "alpha gamma"
	ix := build(t, newFake(notes))
	all := ix.Search(index.SearchOptions{Query: "alpha beta", All: true, Limit: 100})
	if all.Total != 25 {
		t.Errorf("all: total = %d, want 25", all.Total)
	}
	anyRes := ix.Search(index.SearchOptions{Query: "alpha beta", Limit: 100})
	if anyRes.Total != 26 {
		t.Errorf("any: total = %d, want 26", anyRes.Total)
	}
	p1 := ix.Search(index.SearchOptions{Query: "alpha", Limit: 10})
	p2 := ix.Search(index.SearchOptions{Query: "alpha", Limit: 10, Offset: 10})
	p3 := ix.Search(index.SearchOptions{Query: "alpha", Limit: 10, Offset: 20})
	var joined []string
	for _, p := range []index.SearchResult{p1, p2, p3} {
		joined = append(joined, paths(p)...)
	}
	full := ix.Search(index.SearchOptions{Query: "alpha", Limit: 100})
	if !reflect.DeepEqual(joined, paths(full)) || len(joined) != 26 || p1.Total != 26 {
		t.Errorf("pages do not concatenate to the full result: %d hits, total %d", len(joined), p1.Total)
	}
	if res := ix.Search(index.SearchOptions{Query: "alpha", Offset: 5000}); len(res.Hits) != 0 || res.Total != 26 {
		t.Errorf("deep offset: %d hits, total %d", len(res.Hits), res.Total)
	}
	long := strings.Repeat("term ", 400)
	if res := ix.Search(index.SearchOptions{Query: long}); !res.QueryTruncated {
		t.Error("a 2,000 byte query should be reported as truncated")
	}
}

func TestSearchNothing(t *testing.T) {
	ix := build(t, newFake(map[string]string{"a.md": "alpha"}))
	for _, q := range []string{"", "   ", "...", "zzz"} {
		res := ix.Search(index.SearchOptions{Query: q})
		if len(res.Hits) != 0 || res.Total != 0 || res.Order != index.OrderRelevance {
			t.Errorf("Search(%q) = %+v, want nothing", q, res)
		}
	}
}

func TestSearchFilters(t *testing.T) {
	src := newFake(map[string]string{
		"memory/api/a.md":     "---\nproject: Alpha\ntype: decision\nstatus: active\ntags: [Auth, jwt/refresh]\nupdated: \"2026-01-10\"\n---\ntoken rotation\n",
		"memory/api2/b.md":    "---\nproject: beta\ntype: note\nstatus: draft\ntags: [auth]\nupdated: 2026-03-01T08:00:00Z\n---\ntoken\n",
		"docs/c.md":           "---\nproject: alpha\ntype: note\nstatus: active\ntags: [jwt]\nupdated: \"2026-02-01T10:00:00Z\"\n---\ntoken\n",
		"d.md":                "token without frontmatter\n",
		"mémoire/e.md":        "---\ntags: [x]\n---\ntoken\n",
		"memory/api/sub/f.md": "---\nproject: alpha\ntags: [jwt/refresh/deep]\nupdated: \"2026-01-20\"\n---\ntoken\n",
	})
	ix := build(t, src)

	date := func(s string, end bool) time.Time {
		tm, err := index.ParseFilterTime(s, end)
		if err != nil {
			t.Fatal(err)
		}
		return tm
	}
	tests := []struct {
		name string
		f    index.Filter
		want []string
	}{
		{"none", index.Filter{}, []string{"d.md", "docs/c.md", "memory/api/a.md", "memory/api/sub/f.md", "memory/api2/b.md", "mémoire/e.md"}},
		{"folder case", index.Filter{Folder: "Memory/API"}, []string{"memory/api/a.md", "memory/api/sub/f.md"}},
		{"folder trailing slash", index.Filter{Folder: "memory/api/"}, []string{"memory/api/a.md", "memory/api/sub/f.md"}},
		{"folder backslash", index.Filter{Folder: `memory\api`}, []string{"memory/api/a.md", "memory/api/sub/f.md"}},
		{"folder api2 is not api", index.Filter{Folder: "memory/api2"}, []string{"memory/api2/b.md"}},
		{"folder prefix of a segment", index.Filter{Folder: "memory/ap"}, nil},
		{"folder NFD matches NFC", index.Filter{Folder: "me\u0301moire"}, []string{"mémoire/e.md"}},
		{"project case", index.Filter{Project: "ALPHA"}, []string{"docs/c.md", "memory/api/a.md", "memory/api/sub/f.md"}},
		{"type", index.Filter{Type: "note"}, []string{"docs/c.md", "memory/api2/b.md"}},
		{"status", index.Filter{Status: "Active"}, []string{"docs/c.md", "memory/api/a.md"}},
		{"tag case matters, as in rename_tag", index.Filter{Tags: []string{"AUTH"}}, nil},
		{"tag exact case", index.Filter{Tags: []string{"Auth"}}, []string{"memory/api/a.md"}},
		{"tag hash prefix", index.Filter{Tags: []string{"#auth"}}, []string{"memory/api2/b.md"}},
		{"tag trailing slash", index.Filter{Tags: []string{"jwt/"}}, []string{"docs/c.md", "memory/api/a.md", "memory/api/sub/f.md"}},
		{"tag hierarchical", index.Filter{Tags: []string{"jwt"}}, []string{"docs/c.md", "memory/api/a.md", "memory/api/sub/f.md"}},
		{"tag child only", index.Filter{Tags: []string{"jwt/refresh"}}, []string{"memory/api/a.md", "memory/api/sub/f.md"}},
		{"tag is not a string prefix", index.Filter{Tags: []string{"jw"}}, nil},
		{"two tags are an AND", index.Filter{Tags: []string{"Auth", "jwt"}}, []string{"memory/api/a.md"}},
		{"since", index.Filter{Since: date("2026-02-01", false)}, []string{"docs/c.md", "memory/api2/b.md"}},
		{"until covers the whole day", index.Filter{Until: date("2026-01-10", true)}, []string{"d.md", "memory/api/a.md", "mémoire/e.md"}},
		{"since and until", index.Filter{Since: date("2026-01-10", false), Until: date("2026-01-20", true)}, []string{"memory/api/a.md", "memory/api/sub/f.md"}},
		{"mod time fallback", index.Filter{Until: date("2026-01-02", true), Since: date("2025-12-31", false)}, []string{"d.md", "mémoire/e.md"}},
		{"combined", index.Filter{Project: "alpha", Tags: []string{"jwt"}, Since: date("2026-01-15", false)}, []string{"docs/c.md", "memory/api/sub/f.md"}},
		{"folder with a colon is a name", index.Filter{Folder: "a:b"}, nil},
		{"folder segments are trimmed", index.Filter{Folder: " memory / api "}, []string{"memory/api/a.md", "memory/api/sub/f.md"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scope := sc(t, tt.f)
			res := ix.Search(index.SearchOptions{Query: "token", Scope: scope, Limit: 100})
			if got := sorted(paths(res)); !reflect.DeepEqual(got, sorted(tt.want)) && !(len(got) == 0 && len(tt.want) == 0) {
				t.Errorf("query: got %v, want %v", got, tt.want)
			}
			if res.Total != len(tt.want) {
				t.Errorf("query: total = %d, want %d", res.Total, len(tt.want))
			}
			// The same filter with an empty query lists the same notes by date.
			if scope.IsZero() {
				return
			}
			res = ix.Search(index.SearchOptions{Scope: scope, Limit: 100})
			if got := sorted(paths(res)); !reflect.DeepEqual(got, sorted(tt.want)) && !(len(got) == 0 && len(tt.want) == 0) {
				t.Errorf("empty query: got %v, want %v", got, tt.want)
			}
			if res.Order != index.OrderDate {
				t.Errorf("empty query: order = %q, want date", res.Order)
			}
			list, total := ix.ListNotes(scope, false, 0, 100)
			if !reflect.DeepEqual(list, sorted(tt.want)) && !(len(list) == 0 && len(tt.want) == 0) || total != len(tt.want) {
				t.Errorf("ListNotes = %v (%d), want %v", list, total, tt.want)
			}
		})
	}
}

func TestSearchFilterOnlyIsNewestFirst(t *testing.T) {
	src := newFake(map[string]string{
		"a.md": "---\nproject: p\nupdated: \"2026-01-10\"\n---\nx\n",
		"b.md": "---\nproject: p\nupdated: 2026-03-01T08:00:00Z\n---\nx\n",
		"c.md": "---\nproject: p\nupdated: \"2026-02-01T10:00:00Z\"\n---\nx\n",
		"d.md": "---\nproject: p\n---\nx\n", // file modification time: 2026-01-01
		"e.md": "---\nproject: q\n---\nx\n",
	})
	ix := build(t, src)
	res := ix.Search(index.SearchOptions{Scope: sc(t, index.Filter{Project: "p"})})
	if got, want := paths(res), []string{"b.md", "c.md", "a.md", "d.md"}; !reflect.DeepEqual(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
	if res.Hits[0].Date.Format("2006-01-02") != "2026-03-01" || res.Hits[3].Date.Format("2006-01-02") != "2026-01-01" {
		t.Errorf("dates = %v ... %v", res.Hits[0].Date, res.Hits[3].Date)
	}
	paged := ix.Search(index.SearchOptions{Scope: sc(t, index.Filter{Project: "p"}), Limit: 2, Offset: 1})
	if got, want := paths(paged), []string{"c.md", "a.md"}; !reflect.DeepEqual(got, want) || paged.Total != 4 {
		t.Errorf("page = %v total %d", got, paged.Total)
	}
	newest, total := ix.ListNotes(sc(t, index.Filter{Project: "p"}), true, 0, 2)
	if !reflect.DeepEqual(newest, []string{"b.md", "c.md"}) || total != 4 {
		t.Errorf("ListNotes newest = %v (%d)", newest, total)
	}
	if none, total := ix.ListNotes(sc(t, index.Filter{Project: "p"}), true, 0, 0); none != nil || total != 4 {
		t.Errorf("ListNotes limit 0 = %v (%d), want only the total", none, total)
	}
}

var searchWords = []string{"alpha", "beta", "gamma", "delta", "épsilon", "zeta", "token", "auth", "año", "refresh"}

func randomNote(r *rand.Rand, i int) string {
	var b strings.Builder
	if r.Intn(2) == 0 {
		b.WriteString("---\n")
		if r.Intn(2) == 0 {
			fmt.Fprintf(&b, "title: %s %s\n", searchWords[r.Intn(len(searchWords))], searchWords[r.Intn(len(searchWords))])
		}
		fmt.Fprintf(&b, "project: p%d\n", r.Intn(3))
		fmt.Fprintf(&b, "tags: [%s, %s]\n", searchWords[r.Intn(len(searchWords))], searchWords[r.Intn(len(searchWords))])
		if r.Intn(2) == 0 {
			fmt.Fprintf(&b, "updated: \"2026-0%d-1%d\"\n", 1+r.Intn(6), r.Intn(10))
		}
		b.WriteString("---\n")
	}
	if r.Intn(3) == 0 {
		fmt.Fprintf(&b, "# %s\n", searchWords[r.Intn(len(searchWords))])
	}
	for j, n := 0, 3+r.Intn(20); j < n; j++ {
		b.WriteString(searchWords[r.Intn(len(searchWords))])
		b.WriteByte(' ')
	}
	if r.Intn(3) == 0 {
		fmt.Fprintf(&b, "[[n%d]]", r.Intn(30))
	}
	return b.String()
}

func randomQuery(t testing.TB, r *rand.Rand) index.SearchOptions {
	var f index.Filter
	o := index.SearchOptions{All: r.Intn(3) == 0, Limit: 100}
	for j, n := 0, r.Intn(4); j < n; j++ {
		o.Query += searchWords[r.Intn(len(searchWords))] + " "
	}
	switch r.Intn(5) {
	case 0:
		f.Project = fmt.Sprintf("p%d", r.Intn(3))
	case 1:
		f.Tags = []string{searchWords[r.Intn(len(searchWords))]}
	case 2:
		f.Folder = fmt.Sprintf("d%d", r.Intn(3))
	case 3:
		f.Since = time.Date(2026, time.Month(1+r.Intn(5)), 1, 0, 0, 0, 0, time.UTC)
	}
	o.Scope = sc(t, f)
	return o
}

// TestSearchIncrementalEqualsRebuild is the drift check: after any mix of
// Update, Remove and external edits, an index that was kept up to date answers
// every query exactly as a fresh Build of the final state does.
func TestSearchIncrementalEqualsRebuild(t *testing.T) {
	nonEmpty := 0
	for seq := 0; seq < 100; seq++ {
		r := rand.New(rand.NewSource(int64(seq)))
		src := newFake(nil)
		name := func(i int) string { return fmt.Sprintf("d%d/n%d.md", i%3, i) }
		for i := 0; i < 20; i++ {
			src.set(name(i), randomNote(r, i))
		}
		ix := build(t, src)
		for op := 0; op < 25; op++ {
			i := r.Intn(30)
			switch r.Intn(5) {
			case 0, 1: // the server writes a note, then updates the index
				src.set(name(i), randomNote(r, i))
				_ = ix.Update(name(i))
			case 2: // an external edit, found by Refresh
				src.set(name(i), randomNote(r, i))
			case 3: // the server deletes a note
				src.del(name(i))
				ix.Remove(name(i))
			case 4: // an external delete
				src.del(name(i))
			}
			if r.Intn(4) == 0 {
				if err := ix.Refresh(); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := ix.Refresh(); err != nil {
			t.Fatal(err)
		}
		fresh := build(t, src)
		for q := 0; q < 30; q++ {
			o := randomQuery(t, r)
			got, want := ix.Search(o), fresh.Search(o)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("seq %d query %+v:\nincremental %+v\nrebuild     %+v", seq, o, got, want)
			}
			if len(got.Hits) > 0 {
				nonEmpty++
			}
		}
		for _, tag := range searchWords {
			if got, want := ix.NotesByTag(tag), fresh.NotesByTag(tag); !reflect.DeepEqual(got, want) {
				t.Fatalf("seq %d NotesByTag(%q): %v vs %v", seq, tag, got, want)
			}
		}
		if got, want := allTagCounts(ix), allTagCounts(fresh); !reflect.DeepEqual(got, want) {
			t.Fatalf("seq %d TagCounts: %v vs %v", seq, got, want)
		}
		if got, want := ix.SearchStats().Docs, len(ix.NotePaths()); got != want {
			t.Fatalf("seq %d: corpus holds %d docs for %d notes", seq, got, want)
		}
	}
	if nonEmpty < 1000 {
		t.Errorf("only %d of 3000 queries found anything: the check is too weak", nonEmpty)
	}
}

func TestSearchAfterMoveAndDelete(t *testing.T) {
	src := newFake(map[string]string{
		"old/a.md": "---\ntags: [moving]\n---\nunique-sentinel here\n",
		"b.md":     "other\n",
	})
	ix := build(t, src)
	if got := paths(ix.Search(index.SearchOptions{Query: "sentinel"})); !reflect.DeepEqual(got, []string{"old/a.md"}) {
		t.Fatalf("before: %v", got)
	}
	// A move: the new path appears, the old one goes.
	src.set("new/a.md", "---\ntags: [moving]\n---\nunique-sentinel here\n")
	src.del("old/a.md")
	_ = ix.Update("new/a.md")
	ix.Remove("old/a.md")
	if err := ix.Refresh(); err != nil {
		t.Fatal(err)
	}
	if got := paths(ix.Search(index.SearchOptions{Query: "sentinel"})); !reflect.DeepEqual(got, []string{"new/a.md"}) {
		t.Errorf("after move: %v", got)
	}
	if got := ix.NotesByTag("moving"); !reflect.DeepEqual(got, []string{"new/a.md"}) {
		t.Errorf("NotesByTag after move = %v", got)
	}
	if _, _, ok := ix.NoteMeta("old/a.md"); ok {
		t.Error("NoteMeta still finds the old path")
	}
	src.del("new/a.md")
	if err := ix.Refresh(); err != nil {
		t.Fatal(err)
	}
	res := ix.Search(index.SearchOptions{Query: "sentinel"})
	if res.Total != 0 || len(ix.NotesByTag("moving")) != 0 || len(allTagCounts(ix)) != 0 {
		t.Errorf("after delete: %+v, tags %v", res, allTagCounts(ix))
	}
}

func TestUnreadableNoteIsSearchableByName(t *testing.T) {
	src := newFake(map[string]string{"x/Hidden Note.md": "secret content", "a.md": "other"})
	src.setFail("x/Hidden Note.md", errors.New("permission denied"))
	ix := build(t, src)
	res := ix.Search(index.SearchOptions{Query: "hidden"})
	if got := paths(res); !reflect.DeepEqual(got, []string{"x/Hidden Note.md"}) {
		t.Fatalf("hits = %v", got)
	}
	if res.Hits[0].Meta.Title != "Hidden Note" || !reflect.DeepEqual(res.Hits[0].Fields, []string{"title"}) {
		t.Errorf("hit = %+v", res.Hits[0])
	}
	if n := len(ix.Search(index.SearchOptions{Query: "secret"}).Hits); n != 0 {
		t.Errorf("content of an unreadable note was indexed: %d hits", n)
	}
	// When the read heals, the content is searchable.
	src.setFail("x/Hidden Note.md", nil)
	if err := ix.Refresh(); err != nil {
		t.Fatal(err)
	}
	if n := len(ix.Search(index.SearchOptions{Query: "secret"}).Hits); n != 1 {
		t.Errorf("after the heal: %d hits for secret, want 1", n)
	}
}

func TestMetaTitleOrder(t *testing.T) {
	src := newFake(map[string]string{
		"fm.md":      "---\ntitle: From Frontmatter\n---\n# Heading One\nbody\n",
		"h1.md":      "intro\n# Real Title #\n## Sub\n",
		"fenced.md":  "```\n# Not a title\n```\n~~~\n# Nor this\n~~~\n# After Fences\n",
		"none.md":    "just text\n## only h2\n",
		"empty.md":   "",
		"num.md":     "---\ntitle: 42\n---\n# H\n",
		"blank.md":   "---\ntitle: \"  \"\n---\n#\n# Next\n",
		"hash.md":    "#tag is not a heading\n#   \n",
		"deep/ab.MD": "x",
	})
	ix := build(t, src)
	want := map[string]string{
		"fm.md": "From Frontmatter", "h1.md": "Real Title", "fenced.md": "After Fences",
		"none.md": "none", "empty.md": "empty", "num.md": "42", "blank.md": "Next", "hash.md": "hash", "deep/ab.MD": "ab",
	}
	for p, title := range want {
		m, _, ok := ix.NoteMeta(p)
		if !ok || m.Title != title {
			t.Errorf("%s: title = %q (found %v), want %q", p, m.Title, ok, title)
		}
	}
	// The file name is searchable even when the title differs.
	if got := paths(ix.Search(index.SearchOptions{Query: "fenced"})); !reflect.DeepEqual(got, []string{"fenced.md"}) {
		t.Errorf("search by file name = %v", got)
	}
	// NoteMeta resolves like Canonical.
	if _, _, ok := ix.NoteMeta("FM"); !ok {
		t.Error("NoteMeta should accept a name without .md in any case")
	}
}

func TestMetaSummary(t *testing.T) {
	long := strings.Repeat("palabra ", 60)
	src := newFake(map[string]string{
		"a.md": "---\ntitle: T\n---\n\n# Heading\n\n## Another\n  First   line\twith  spaces.\nSecond line.\n",
		"b.md": "# only heading\n",
		"c.md": long,
		"d.md": strings.Repeat("é", 150) + "\n", // 300 bytes: must cut on a rune boundary
		"e.md": "#tag line is body text\n",
	})
	ix := build(t, src)
	get := func(p string) string { m, _, _ := ix.NoteMeta(p); return m.Summary }
	if got, want := get("a.md"), "First line with spaces. Second line."; got != want {
		t.Errorf("a.md summary = %q, want %q", got, want)
	}
	if got := get("b.md"); got != "" {
		t.Errorf("b.md summary = %q, want empty", got)
	}
	if got := get("c.md"); len(got) > 200 || !strings.HasPrefix(got, "palabra palabra") {
		t.Errorf("c.md summary = %q (%d bytes)", got, len(got))
	}
	if got := get("d.md"); len(got) > 200 || !utf8.ValidString(got) || len(got) < 198 {
		t.Errorf("d.md summary = %d bytes, valid %v", len(got), utf8.ValidString(got))
	}
	if got := get("e.md"); got != "#tag line is body text" {
		t.Errorf("e.md summary = %q", got)
	}
}

func TestMetaFrontmatterFields(t *testing.T) {
	src := newFake(map[string]string{
		"a.md": "---\nproject: \"  alpha \"\ntype: decision\nstatus: 7\ntags: [x]\naliases: [Other Name]\n---\nbody\n",
		"b.md": "---\nproject: a\nproject: b\n---\nbody\n", // repeated key: the whole frontmatter is refused
	})
	ix := build(t, src)
	m, _, _ := ix.NoteMeta("a.md")
	if m.Project != "alpha" || m.Type != "decision" || m.Status != "7" || !reflect.DeepEqual(m.Tags, []string{"x"}) || m.Partial {
		t.Errorf("a.md meta = %+v", m)
	}
	if got := paths(ix.Search(index.SearchOptions{Query: "other name"})); !reflect.DeepEqual(got, []string{"a.md"}) {
		t.Errorf("alias search = %v", got)
	}
	if mb, _, _ := ix.NoteMeta("b.md"); mb.Project != "" {
		t.Errorf("b.md meta = %+v, want none", mb)
	}
	// The frontmatter text is not body text.
	if n := len(ix.Search(index.SearchOptions{Query: "decision"}).Hits); n != 0 {
		t.Errorf("frontmatter values were indexed as body: %d hits", n)
	}
}

func TestMetaDateForms(t *testing.T) {
	src := newFake(map[string]string{
		"rfc.md":      "---\nupdated: \"2026-05-04T10:30:00+02:00\"\n---\nx",
		"nano.md":     "---\nupdated: \"2026-05-04T10:30:00.123456789Z\"\n---\nx",
		"dateonly.md": "---\nupdated: \"2026-05-04\"\n---\nx",
		"yaml.md":     "---\nupdated: 2026-05-04T10:30:00Z\n---\nx",
		"yamldate.md": "---\nupdated: 2026-05-04\n---\nx",
		"bad.md":      "---\nupdated: yesterday\n---\nx",
		"slashes.md":  "---\nupdated: \"2026/05/04\"\n---\nx",
		"number.md":   "---\nupdated: 20260504\n---\nx",
		"none.md":     "x",
	})
	ix := build(t, src)
	modTime := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	want := map[string]time.Time{
		"rfc.md":      time.Date(2026, 5, 4, 8, 30, 0, 0, time.UTC),
		"nano.md":     time.Date(2026, 5, 4, 10, 30, 0, 123456789, time.UTC),
		"dateonly.md": time.Date(2026, 5, 4, 0, 0, 0, 0, time.UTC),
		"yaml.md":     time.Date(2026, 5, 4, 10, 30, 0, 0, time.UTC),
		"yamldate.md": time.Date(2026, 5, 4, 0, 0, 0, 0, time.UTC),
	}
	for _, p := range []string{"rfc.md", "nano.md", "dateonly.md", "yaml.md", "yamldate.md", "bad.md", "slashes.md", "number.md", "none.md"} {
		m, date, ok := ix.NoteMeta(p)
		if !ok {
			t.Fatalf("%s missing", p)
		}
		if w, has := want[p]; has {
			if !m.Updated.Equal(w) || !date.Equal(w) {
				t.Errorf("%s: updated %v date %v, want %v", p, m.Updated, date, w)
			}
			continue
		}
		if !m.Updated.IsZero() || !date.Equal(modTime) {
			t.Errorf("%s: updated %v date %v, want zero and the file modification time", p, m.Updated, date)
		}
	}
}

func TestParseFilterTime(t *testing.T) {
	start, err := index.ParseFilterTime("2026-05-04", false)
	if err != nil || !start.Equal(time.Date(2026, 5, 4, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("start = %v, %v", start, err)
	}
	end, err := index.ParseFilterTime("2026-05-04", true)
	if err != nil || !end.Equal(time.Date(2026, 5, 4, 23, 59, 59, 999999999, time.UTC)) {
		t.Errorf("end = %v, %v", end, err)
	}
	exact, err := index.ParseFilterTime("2026-05-04T10:00:00Z", true)
	if err != nil || !exact.Equal(time.Date(2026, 5, 4, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("exact = %v, %v", exact, err)
	}
	if zero, err := index.ParseFilterTime("  ", true); err != nil || !zero.IsZero() {
		t.Errorf("empty = %v, %v", zero, err)
	}
	if _, err := index.ParseFilterTime("May 4", false); err == nil {
		t.Error("want an error for a bad date")
	}
}

func TestFilterNormalizeRejects(t *testing.T) {
	bad := map[string]index.Filter{
		"dotdot":           {Folder: "a/../b"},
		"leading dotdot":   {Folder: ".."},
		"absolute":         {Folder: "/etc"},
		"absolute windows": {Folder: `C:\Users`},
		"unc":              {Folder: `\\host\share`},
		"eleven tags":      {Tags: strings.Split("a b c d e f g h i j k", " ")},
		"bad date order":   {Since: time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC), Until: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)},
	}
	for name, f := range bad {
		if _, err := f.Normalize(); err == nil {
			t.Errorf("%s: Normalize accepted %+v", name, f)
		}
	}
	goodScope, err := index.Filter{
		Folder: " ./a//b/ ", Project: " p ", Type: " t ", Status: " s ",
		Tags: []string{" #x ", "", "#", "y", "z/"},
	}.Normalize()
	if err != nil {
		t.Fatal(err)
	}
	want := index.Filter{Folder: "a/b", Project: "p", Type: "t", Status: "s", Tags: []string{"x", "y", "z"}}
	if got := goodScope.Filter(); !reflect.DeepEqual(got, want) {
		t.Errorf("Normalize = %+v, want %+v", got, want)
	}
	if ten := strings.Split("a b c d e f g h i j", " "); func() bool { _, err := (index.Filter{Tags: ten}).Normalize(); return err != nil }() {
		t.Error("ten tags should be accepted")
	}
	for _, ok := range []string{"a:b", "ab:", "x:y/z", "1:/x", "memory"} {
		if _, err := (index.Filter{Folder: ok}).Normalize(); err != nil {
			t.Errorf("folder %q should be accepted: %v", ok, err)
		}
	}
	for _, drive := range []string{"C:", "c:/x", `D:\x`} {
		if _, err := (index.Filter{Folder: drive}).Normalize(); err == nil {
			t.Errorf("drive form %q should be rejected", drive)
		}
	}
	if !(index.Scope{}).IsZero() {
		t.Error("the zero Scope selects every note")
	}
	if z, err := (index.Filter{Folder: " / "}).Normalize(); err == nil {
		t.Errorf("a lone slash is absolute-looking, got %+v", z)
	}
	if z, err := (index.Filter{Folder: " . "}).Normalize(); err != nil || !z.IsZero() {
		t.Errorf("a dot folder is the whole vault: %+v %v", z, err)
	}
}

// allTagCounts pages TagCounts to the end.
func allTagCounts(ix *index.Index) []index.TagCount {
	var out []index.TagCount
	for {
		page, total := ix.TagCounts(index.Scope{}, len(out), 7)
		out = append(out, page...)
		if len(page) == 0 || len(out) >= total {
			return out
		}
	}
}

func TestTagCountsAndNotesByTag(t *testing.T) {
	src := newFake(map[string]string{
		"a/1.md": "---\ntags: [Auth, jwt]\n---\nText #inline and #acción. `#code`\n",
		"a/2.md": "---\ntags: auth\n---\nText #inline\n```\n#fenced\n```\n",
		"b/3.md": "Only #inline here, #123 is not a tag\n",
	})
	ix := build(t, src)
	counts := allTagCounts(ix)
	want := []index.TagCount{{"Auth", 1}, {"acción", 1}, {"auth", 1}, {"inline", 3}, {"jwt", 1}}
	if !reflect.DeepEqual(counts, want) {
		t.Errorf("TagCounts = %v, want %v", counts, want)
	}
	scoped, scopedTotal := ix.TagCounts(sc(t, index.Filter{Folder: "a"}), 0, 100)
	if scopedTotal != len(scoped) {
		t.Errorf("scoped total = %d for %d tags", scopedTotal, len(scoped))
	}
	wantScoped := []index.TagCount{{"Auth", 1}, {"acción", 1}, {"auth", 1}, {"inline", 2}, {"jwt", 1}}
	if !reflect.DeepEqual(scoped, wantScoped) {
		t.Errorf("TagCounts(a) = %v, want %v", scoped, wantScoped)
	}
	if got := ix.NotesByTag("inline"); !reflect.DeepEqual(got, []string{"a/1.md", "a/2.md", "b/3.md"}) {
		t.Errorf("NotesByTag(inline) = %v", got)
	}
	if got := ix.NotesByTag("#Auth"); !reflect.DeepEqual(got, []string{"a/1.md"}) {
		t.Errorf("NotesByTag(#Auth) = %v (exact, case-sensitive)", got)
	}
	if got := ix.NotesByTag("fenced"); len(got) != 0 || got == nil {
		t.Errorf("NotesByTag(fenced) = %#v, want empty non-nil", got)
	}
	// An edit moves the note between tags.
	src.set("a/1.md", "---\ntags: [other]\n---\nx\n")
	if err := ix.Update("a/1.md"); err != nil {
		t.Fatal(err)
	}
	if got := ix.NotesByTag("Auth"); len(got) != 0 {
		t.Errorf("stale tag after Update: %v", got)
	}
	if got := ix.NotesByTag("other"); !reflect.DeepEqual(got, []string{"a/1.md"}) {
		t.Errorf("NotesByTag(other) = %v", got)
	}
}

// boundedFake is a fakeSource that can read the head of a note.
type boundedFake struct {
	*fakeSource
	heads atomic.Int64
}

func (b *boundedFake) ReadNoteHead(p string, max int) (string, bool, error) {
	b.heads.Add(1)
	c, err := b.fakeSource.ReadNote(p)
	if err != nil {
		return "", false, err
	}
	if len(c) <= max {
		return c, false, nil
	}
	n := max
	for n > 0 && !utf8.RuneStart(c[n]) {
		n--
	}
	return c[:n], true, nil
}

func TestPartialNoteIsFlagged(t *testing.T) {
	filler := strings.Repeat("filler words go here. ", (index.MaxReadBytes/22)+100)
	big := "---\ntitle: Big\n---\nEarly [[Target]] link. needle\n" + filler + "\nLate [[Beyond]] link.\n"
	if len(big) <= index.MaxReadBytes {
		t.Fatalf("test note is only %d bytes", len(big))
	}
	src := &boundedFake{fakeSource: newFake(map[string]string{"big.md": big, "Target.md": "t", "Beyond.md": "b", "small.md": "needle"})}
	ix := build(t, src)
	if src.heads.Load() != 4 {
		t.Errorf("ReadNoteHead calls = %d, want 4 (every read is bounded)", src.heads.Load())
	}
	m, _, _ := ix.NoteMeta("big.md")
	if !m.Partial || m.Title != "Big" {
		t.Errorf("big.md meta = %+v, want Partial", m)
	}
	if ms, _, _ := ix.NoteMeta("small.md"); ms.Partial {
		t.Error("small.md flagged partial")
	}
	out, err := ix.Outgoing("big.md")
	if err != nil {
		t.Fatal(err)
	}
	var to []string
	for _, e := range out {
		to = append(to, e.To)
	}
	if !reflect.DeepEqual(to, []string{"Target.md"}) {
		t.Errorf("links of the partial note = %v, want only the one before the cut", to)
	}
	if got := sorted(paths(ix.Search(index.SearchOptions{Query: "needle"}))); !reflect.DeepEqual(got, []string{"big.md", "small.md"}) {
		t.Errorf("needle = %v", got)
	}
	if n := ix.SearchStats().PartialDocs; n != 1 {
		t.Errorf("PartialDocs = %d, want 1", n)
	}
	// A partial note keeps its real stat: it is not re-read by every Refresh.
	before := src.heads.Load()
	if err := ix.Refresh(); err != nil {
		t.Fatal(err)
	}
	if src.heads.Load() != before {
		t.Errorf("Refresh re-read an unchanged partial note")
	}
}

func TestParseOutsideLock(t *testing.T) {
	testvault.SkipIfShort(t, "wall-clock reader-latency gate, flaky on shared runners")
	base := map[string]string{}
	for i := 0; i < 300; i++ {
		base[fmt.Sprintf("d%d/base%d.md", i%10, i)] = fmt.Sprintf("---\ntags: [t%d]\n---\n# Base %d\nword%d [[base%d]]\n", i%7, i, i%50, (i+1)%300)
	}
	src := newFake(base)
	ix := build(t, src)
	for i := 0; i < 2000; i++ {
		src.set(fmt.Sprintf("new%d/n%d.md", i%20, i), fmt.Sprintf("---\ntags: [x%d, y]\n---\n# New %d\nword%d another%d text body [[base%d]] %s\n", i%9, i, i%50, i, i%300, strings.Repeat("filler ", 80)))
	}

	d1 := sc(t, index.Filter{Folder: "d1"})
	var done atomic.Bool
	var worst atomic.Int64
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for !done.Load() {
				start := time.Now()
				switch g % 3 {
				case 0:
					ix.Search(index.SearchOptions{Query: "word3 body"})
				case 1:
					ix.NoteMeta("d1/base1.md")
				default:
					ix.ListNotes(d1, true, 0, 5)
				}
				d := time.Since(start).Nanoseconds()
				for {
					w := worst.Load()
					if d <= w || worst.CompareAndSwap(w, d) {
						break
					}
				}
			}
		}(g)
	}
	start := time.Now()
	if err := ix.Refresh(); err != nil {
		t.Fatal(err)
	}
	refresh := time.Since(start)
	done.Store(true)
	wg.Wait()

	limit := testvault.Scale(100 * time.Millisecond)
	t.Logf("Refresh of 2,000 new notes: %v; longest wait of a reader: %v", refresh, time.Duration(worst.Load()))
	if time.Duration(worst.Load()) > limit {
		t.Errorf("a reader waited %v, want under %v", time.Duration(worst.Load()), limit)
	}
	if n := len(ix.NotePaths()); n != 2300 {
		t.Errorf("notes = %d, want 2300", n)
	}
}
