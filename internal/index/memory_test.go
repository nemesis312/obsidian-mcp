package index_test

import (
	"fmt"
	"math/rand"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
)

func metaOf(t *testing.T, ix *index.Index, p string) index.Meta {
	t.Helper()
	m, _, ok := ix.NoteMeta(p)
	if !ok {
		t.Fatalf("NoteMeta(%q): not found", p)
	}
	return m
}

func TestMetaMemoryFields(t *testing.T) {
	long := strings.Repeat("é", 400) // 800 bytes
	src := newFake(map[string]string{
		"full.md":   "---\nid: api-auth\nproject: api\ntype: decision\noutcome: corrected\ncorrection: \"  use\\n  RS256 \\u200b now \"\n---\nbody\n",
		"num.md":    "---\nid: 42\nproject: api\ntype: bug\n---\nbody\n",
		"proj.md":   "---\nid: x1\nproject: api\n---\nbody\n",
		"typ.md":    "---\nid: x2\ntype: bug\n---\nbody\n",
		"none.md":   "body\n",
		"long.md":   "---\nproject: p\ntype: t\ncorrection: " + long + "\n---\nbody\n",
		"ctl.md":    "---\nid: \"a\\u0007b\\u202ec\"\nproject: p\ntype: t\n---\nbody\n",
		"list.md":   "---\nid: [a, b]\nproject: p\ntype: t\noutcome: [x]\n---\nbody\n",
		"spaces.md": "---\nid: \"  keep  me \"\nproject: p\ntype: t\n---\nbody\n",
	})
	ix := build(t, src)

	m := metaOf(t, ix, "full.md")
	if m.ID != "api-auth" || m.Outcome != "corrected" || m.Correction != "use RS256 now" || !m.Memory {
		t.Errorf("full: %+v", m)
	}
	if m := metaOf(t, ix, "num.md"); m.ID != "42" || !m.Memory {
		t.Errorf("number id: %+v", m)
	}
	for _, p := range []string{"proj.md", "typ.md", "none.md"} {
		if metaOf(t, ix, p).Memory {
			t.Errorf("%s is a memory without both project and type", p)
		}
	}
	if m := metaOf(t, ix, "proj.md"); m.ID != "x1" {
		t.Errorf("proj.md id = %q", m.ID)
	}
	if got := metaOf(t, ix, "long.md").Correction; len(got) > 500 || len(got) < 490 || !strings.HasPrefix(got, "é") {
		t.Errorf("long correction: %d bytes", len(got))
	}
	if got := metaOf(t, ix, "ctl.md").ID; got != "abc" {
		t.Errorf("control and bidi characters kept in id: %q", got)
	}
	if m := metaOf(t, ix, "list.md"); m.ID != "" || m.Outcome != "" {
		t.Errorf("a list is not text: %+v", m)
	}
	if got := metaOf(t, ix, "spaces.md").ID; got != "keep me" {
		t.Errorf("id = %q", got)
	}
}

func TestByIDCaseAndDuplicates(t *testing.T) {
	src := newFake(map[string]string{
		"a/one.md":   "---\nid: Api-Auth\nproject: p\ntype: t\n---\n",
		"b/two.md":   "---\nid: api-auth\nproject: p\ntype: t\n---\n",
		"c/three.md": "---\nid: other\n---\n",
		"d/four.md":  "no frontmatter",
	})
	ix := build(t, src)
	if got, want := ix.ByID("API-AUTH"), []string{"a/one.md", "b/two.md"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("ByID = %v, want %v", got, want)
	}
	if got := ix.ByID("other"); !reflect.DeepEqual(got, []string{"c/three.md"}) {
		t.Errorf("a note with an id and no project is still found: %v", got)
	}
	if got := ix.ByID(""); len(got) != 0 {
		t.Errorf("ByID(\"\") = %v", got)
	}
	if got := ix.ByID("missing"); len(got) != 0 {
		t.Errorf("ByID(missing) = %v", got)
	}
	// A returned slice is a copy.
	got := ix.ByID("api-auth")
	got[0] = "zzz"
	if again := ix.ByID("api-auth"); again[0] != "a/one.md" {
		t.Errorf("ByID hands out its own slice: %v", again)
	}

	// A removed note leaves the map; an edited id moves.
	src.del("a/one.md")
	ix.Remove("a/one.md")
	if got := ix.ByID("api-auth"); !reflect.DeepEqual(got, []string{"b/two.md"}) {
		t.Errorf("after Remove: %v", got)
	}
	src.set("b/two.md", "---\nid: renamed\nproject: p\ntype: t\n---\n")
	if err := ix.Update("b/two.md"); err != nil {
		t.Fatal(err)
	}
	if got := ix.ByID("api-auth"); len(got) != 0 {
		t.Errorf("after the id changed the old id still finds %v", got)
	}
	if got := ix.ByID("RENAMED"); !reflect.DeepEqual(got, []string{"b/two.md"}) {
		t.Errorf("new id: %v", got)
	}
	// An external delete found by Refresh leaves the map too.
	src.del("b/two.md")
	if err := ix.Refresh(); err != nil {
		t.Fatal(err)
	}
	if got := ix.ByID("renamed"); len(got) != 0 {
		t.Errorf("after Refresh: %v", got)
	}
}

func TestByTripleOnlyWithoutID(t *testing.T) {
	src := newFake(map[string]string{
		"m/a.md":    "---\nproject: API\ntype: Decision\ntitle: Use JWT\n---\n",
		"m/b.md":    "---\nid: has-id\nproject: api\ntype: decision\ntitle: Use JWT\n---\n",
		"m/c.md":    "---\nproject: api\ntype: bug\ntitle: Use JWT\n---\n",
		"m/d.md":    "---\nproject: other\ntype: decision\ntitle: Use JWT\n---\n",
		"m/e.md":    "---\nproject: api\ntype: decision\n---\n# use jwt\n",
		"m/f.md":    "---\nproject: api\ntitle: Use JWT\n---\n", // no type: not a memory
		"m/Use.md":  "no frontmatter",
		"m/Cafe.md": "---\nproject: api\ntype: decision\ntitle: Caf\u00e9\n---\n",
	})
	ix := build(t, src)
	want := []string{"m/a.md", "m/e.md"}
	if got := ix.ByTriple("api", "decision", "USE JWT"); !reflect.DeepEqual(got, want) {
		t.Fatalf("ByTriple = %v, want %v", got, want)
	}
	if got := ix.ByTriple("api", "decision", "Cafe\u0301"); !reflect.DeepEqual(got, []string{"m/Cafe.md"}) {
		t.Errorf("NFD title: %v", got)
	}
	if got := ix.ByTriple("api", "decision", "nothing"); len(got) != 0 {
		t.Errorf("no match: %v", got)
	}
	if got := ix.ByTriple("", "", ""); len(got) != 0 {
		t.Errorf("empty triple: %v", got)
	}
	// Gaining an id takes the note out of the triple map.
	src.set("m/a.md", "---\nid: now-has-id\nproject: API\ntype: Decision\ntitle: Use JWT\n---\n")
	if err := ix.Update("m/a.md"); err != nil {
		t.Fatal(err)
	}
	if got := ix.ByTriple("api", "decision", "use jwt"); !reflect.DeepEqual(got, []string{"m/e.md"}) {
		t.Errorf("after gaining an id: %v", got)
	}
	ix.Remove("m/e.md")
	if got := ix.ByTriple("api", "decision", "use jwt"); len(got) != 0 {
		t.Errorf("after Remove: %v", got)
	}
}

// wiredVault has four categories of note, each with an orphan and a note that
// links one unresolved target.
func wiredVault() (map[string]string, map[string][]string) {
	cats := []struct{ name, folder, fm string }{
		{"c0", "mem", "project: p\ntype: decision\nstatus: active\n"},
		{"c1", "mem", "project: p\ntype: bug\nstatus: resolved\n"},
		{"c2", "raw", "project: p\nstatus: superseded\n"},
		{"c3", "raw", ""},
	}
	notes := map[string]string{}
	by := map[string][]string{}
	for _, c := range cats {
		fm := ""
		if c.fm != "" {
			fm = "---\n" + c.fm + "---\n"
		}
		o, l := c.folder+"/"+c.name+"-orphan.md", c.folder+"/"+c.name+"-link.md"
		notes[o] = fm + "orphan text\n"
		notes[l] = fm + "links [[ghost-" + c.name + "]]\n"
		by[c.name] = []string{o, l}
	}
	return notes, by
}

func TestFilterNewFieldsAreWired(t *testing.T) {
	notes, by := wiredVault()
	ix := build(t, newFake(notes))

	tests := []struct {
		field  string
		filter index.Filter
		cats   []string
	}{
		{"Memory", index.Filter{Memory: true}, []string{"c0", "c1"}},
		{"Types", index.Filter{Types: []string{"DECISION", "bug"}}, []string{"c0", "c1"}},
		{"NotStatuses", index.Filter{NotStatuses: []string{"Resolved", "superseded"}}, []string{"c0", "c3"}},
		{"ExcludeFolders", index.Filter{ExcludeFolders: []string{"RAW"}}, []string{"c0", "c1"}},
	}
	all := len(notes)
	for _, tc := range tests {
		t.Run(tc.field, func(t *testing.T) {
			s := sc(t, tc.filter)
			if s.IsZero() {
				t.Fatal("Scope.IsZero is true: the field is missing from IsZero")
			}
			if tc.filter.IsZero() {
				t.Fatal("Filter.IsZero is true for a set field")
			}
			var wantAll, wantOrphans, wantGhosts []string
			for _, c := range tc.cats {
				wantAll = append(wantAll, by[c]...)
				wantOrphans = append(wantOrphans, by[c][0])
				wantGhosts = append(wantGhosts, "ghost-"+c)
			}
			sort.Strings(wantAll)
			sort.Strings(wantOrphans)
			sort.Strings(wantGhosts)
			if len(wantAll) >= all {
				t.Fatal("the case does not narrow anything")
			}

			got, total := ix.ListNotes(s, false, 0, 100)
			if total != len(wantAll) || !reflect.DeepEqual(got, wantAll) {
				t.Errorf("ListNotes = %v (%d), want %v", got, total, wantAll)
			}
			if got, _ := ix.ListNotes(s, true, 0, 100); !reflect.DeepEqual(sorted(got), wantAll) {
				t.Errorf("ListNotes newest first = %v", got)
			}
			res := ix.Search(index.SearchOptions{Scope: s, Limit: 100})
			if res.Total != len(wantAll) || !reflect.DeepEqual(sorted(paths(res)), wantAll) {
				t.Errorf("Search (no query) = %v (%d)", paths(res), res.Total)
			}
			res = ix.Search(index.SearchOptions{Query: "text links", Scope: s, Limit: 100})
			if res.Total != len(wantAll) {
				t.Errorf("Search (query) total = %d, want %d", res.Total, len(wantAll))
			}
			if got := ix.OrphansIn(s); !reflect.DeepEqual(got, wantOrphans) {
				t.Errorf("OrphansIn = %v, want %v", got, wantOrphans)
			}
			var ghosts []string
			for _, u := range ix.UnresolvedTargets(s) {
				ghosts = append(ghosts, u.Target)
			}
			sort.Strings(ghosts)
			if !reflect.DeepEqual(ghosts, wantGhosts) {
				t.Errorf("UnresolvedTargets = %v, want %v", ghosts, wantGhosts)
			}
			if ov := ix.Overview(index.OverviewOptions{Scope: s}); ov.Notes != len(wantAll) {
				t.Errorf("Overview.Notes = %d, want %d", ov.Notes, len(wantAll))
			}
		})
	}
}

func TestFilterNormalizeNewFields(t *testing.T) {
	cases := []struct {
		name string
		f    index.Filter
		bad  bool
	}{
		{"types ok", index.Filter{Types: make([]string, 0)}, false},
		{"ten types", index.Filter{Types: names("t", 10)}, false},
		{"eleven types", index.Filter{Types: names("t", 11)}, true},
		{"ten statuses", index.Filter{NotStatuses: names("s", 10)}, false},
		{"eleven statuses", index.Filter{NotStatuses: names("s", 11)}, true},
		{"twenty folders", index.Filter{ExcludeFolders: names("f", 20)}, false},
		{"twenty-one folders", index.Filter{ExcludeFolders: names("f", 21)}, true},
		{"dotdot", index.Filter{ExcludeFolders: []string{"a/../b"}}, true},
		{"absolute", index.Filter{ExcludeFolders: []string{"/raw"}}, true},
		{"drive", index.Filter{ExcludeFolders: []string{"C:/raw"}}, true},
		{"backslash ok", index.Filter{ExcludeFolders: []string{`raw\sub`}}, false},
	}
	for _, c := range cases {
		_, err := c.f.Normalize()
		if (err != nil) != c.bad {
			t.Errorf("%s: err = %v, want error %v", c.name, err, c.bad)
		}
	}
	// Empty entries are dropped, so they do not make a non-zero filter.
	s := sc(t, index.Filter{Types: []string{"", "  "}, NotStatuses: []string{" "}, ExcludeFolders: []string{"", "./", " "}})
	if !s.IsZero() {
		t.Errorf("blank entries made a non-zero scope: %+v", s.Filter())
	}
	// The scope hands out its own slices.
	s = sc(t, index.Filter{Types: []string{"a"}, NotStatuses: []string{"b"}, ExcludeFolders: []string{"c"}})
	f := s.Filter()
	f.Types[0], f.NotStatuses[0], f.ExcludeFolders[0] = "x", "x", "x"
	if g := s.Filter(); g.Types[0] != "a" || g.NotStatuses[0] != "b" || g.ExcludeFolders[0] != "c" {
		t.Errorf("Scope.Filter shares its slices: %+v", g)
	}
	if (index.Filter{}).IsZero() != true || (index.Filter{Memory: true}).IsZero() {
		t.Error("Filter.IsZero")
	}
}

func names(p string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("%s%d", p, i)
	}
	return out
}

func TestExcludeFoldersWholeSegments(t *testing.T) {
	src := newFake(map[string]string{
		"raw/a.md":          "x",
		"raw/sub/b.md":      "x",
		"raw2/c.md":         "x",
		"raw.md":            "x",
		"notes/raw/d.md":    "x",
		"Caf\u00e9/e.md":    "x",
		"other/raw-x.md":    "x",
		"rawer/sub/f.md":    "x",
		"notes/n.md":        "x",
		"raw/sub2/g.md":     "x",
		"raw/sub/deep/h.md": "x",
	})
	ix := build(t, src)
	list := func(ex ...string) []string {
		got, _ := ix.ListNotes(sc(t, index.Filter{ExcludeFolders: ex}), false, 0, 100)
		return got
	}
	has := func(got []string, p string) bool {
		for _, g := range got {
			if g == p {
				return true
			}
		}
		return false
	}
	got := list("RAW")
	for _, gone := range []string{"raw/a.md", "raw/sub/b.md", "raw/sub2/g.md", "raw/sub/deep/h.md"} {
		if has(got, gone) {
			t.Errorf("RAW left %s in", gone)
		}
	}
	for _, kept := range []string{"raw2/c.md", "raw.md", "notes/raw/d.md", "other/raw-x.md", "rawer/sub/f.md", "notes/n.md"} {
		if !has(got, kept) {
			t.Errorf("RAW took %s out: a folder matches whole segments only", kept)
		}
	}
	got = list("raw/sub")
	if has(got, "raw/sub/b.md") || has(got, "raw/sub/deep/h.md") || !has(got, "raw/sub2/g.md") || !has(got, "raw/a.md") {
		t.Errorf("nested exclusion: %v", got)
	}
	if got := list("cafe\u0301"); has(got, "Caf\u00e9/e.md") {
		t.Errorf("NFD setting does not exclude an NFC folder: %v", got)
	}
	if got := list("raw", "raw2", "notes"); has(got, "raw2/c.md") || has(got, "notes/n.md") || !has(got, "raw.md") {
		t.Errorf("several folders: %v", got)
	}
}

func TestTypesAnyOf(t *testing.T) {
	src := newFake(map[string]string{
		"a.md": "---\ntype: decision\n---\n",
		"b.md": "---\ntype: Bug\n---\n",
		"c.md": "---\ntype: note\n---\n",
		"d.md": "plain",
	})
	ix := build(t, src)
	list := func(f index.Filter) []string {
		got, _ := ix.ListNotes(sc(t, f), false, 0, 100)
		return got
	}
	if got := list(index.Filter{Types: []string{"bug", "decision"}}); !reflect.DeepEqual(got, []string{"a.md", "b.md"}) {
		t.Errorf("any of: %v", got)
	}
	// Type (all of) and Types (any of) are ANDed.
	if got := list(index.Filter{Type: "note", Types: []string{"bug", "decision"}}); len(got) != 0 {
		t.Errorf("Type AND Types: %v", got)
	}
	if got := list(index.Filter{Type: "bug", Types: []string{"bug", "decision"}}); !reflect.DeepEqual(got, []string{"b.md"}) {
		t.Errorf("Type AND Types: %v", got)
	}
}

func TestNotStatuses(t *testing.T) {
	src := newFake(map[string]string{
		"a.md": "---\nstatus: active\n---\n",
		"b.md": "---\nstatus: Superseded\n---\n",
		"c.md": "---\nstatus: resolved\n---\n",
		"d.md": "plain",
	})
	ix := build(t, src)
	got, _ := ix.ListNotes(sc(t, index.Filter{NotStatuses: []string{"superseded", "RESOLVED"}}), false, 0, 100)
	if want := []string{"a.md", "d.md"}; !reflect.DeepEqual(got, want) {
		t.Errorf("NotStatuses = %v, want %v (a note with no status is kept)", got, want)
	}
	// Status and NotStatuses together.
	got, _ = ix.ListNotes(sc(t, index.Filter{Status: "active", NotStatuses: []string{"active"}}), false, 0, 100)
	if len(got) != 0 {
		t.Errorf("Status and NotStatuses: %v", got)
	}
}

func lessonNote(project, typ, status, outcome, correction, title, updated string) string {
	var b strings.Builder
	b.WriteString("---\n")
	if project != "" {
		b.WriteString("project: " + project + "\n")
	}
	if typ != "" {
		b.WriteString("type: " + typ + "\n")
	}
	if status != "" {
		b.WriteString("status: " + status + "\n")
	}
	if outcome != "" {
		b.WriteString("outcome: " + outcome + "\n")
	}
	if correction != "" {
		b.WriteString("correction: " + correction + "\n")
	}
	if title != "" {
		b.WriteString("title: " + title + "\n")
	}
	if updated != "" {
		b.WriteString("updated: \"" + updated + "\"\n")
	}
	b.WriteString("---\nSummary of " + title + ".\n")
	return b.String()
}

func TestLessonsRanking(t *testing.T) {
	src := newFake(map[string]string{
		"l1.md":  lessonNote("P", "decision", "active", "corrected", "use RS256", "Old choice", "2026-03-01"),
		"l2.md":  lessonNote("p", "bug", "resolved", "dead_end", "", "Retry loop", "2026-04-01"),
		"l3.md":  lessonNote("p", "decision", "superseded", "corrected", "gone", "Superseded one", "2026-05-01"),
		"l4.md":  lessonNote("p", "decision", "active", "useful", "", "Useful one", "2026-05-02"),
		"l5.md":  lessonNote("p", "decision", "active", "corrected", "", "No correction text", "2026-02-01"),
		"l6.md":  lessonNote("other", "decision", "active", "corrected", "elsewhere", "Other project", "2026-06-01"),
		"l7.md":  lessonNote("p", "", "active", "corrected", "no type", "Not a memory", "2026-06-02"),
		"l8.md":  lessonNote("p", "note", "active", "Dead_End", "", "Upper case outcome", "2026-04-01"),
		"l9.md":  lessonNote("p", "note", "Superseded", "dead_end", "", "Upper case status", "2026-06-03"),
		"l10.md": lessonNote("p", "note", "active", "", "", "No outcome", "2026-06-04"),
	})
	ix := build(t, src)
	items, total := ix.Lessons("P", 10)
	var got []string
	for _, l := range items {
		got = append(got, l.Path)
	}
	// Newest first; l2 and l8 tie on 2026-04-01 and are ordered by path.
	if want := []string{"l2.md", "l8.md", "l1.md", "l5.md"}; !reflect.DeepEqual(got, want) || total != 4 {
		t.Fatalf("Lessons = %v (total %d), want %v", got, total, want)
	}
	byPath := map[string]index.Lesson{}
	for _, l := range items {
		byPath[l.Path] = l
	}
	if l := byPath["l1.md"]; l.Text != "use RS256" || l.Outcome != "corrected" || l.Title != "Old choice" || !l.Date.Equal(time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("l1 = %+v", l)
	}
	if l := byPath["l5.md"]; l.Text != "No correction text" {
		t.Errorf("a corrected lesson with no correction uses the title: %+v", l)
	}
	if l := byPath["l2.md"]; l.Text != "Retry loop: Summary of Retry loop." || l.Outcome != "dead_end" {
		t.Errorf("a dead end is its title and summary: %+v", l)
	}

	items, total = ix.Lessons("p", 2)
	if len(items) != 2 || total != 4 || items[0].Path != "l2.md" {
		t.Errorf("limit 2: %d items, total %d", len(items), total)
	}
	if items, total = ix.Lessons("p", 0); len(items) != 0 || total != 4 {
		t.Errorf("limit 0 gives the total only: %d, %d", len(items), total)
	}
	if items, total = ix.Lessons("", 10); len(items) != 0 || total != 0 {
		t.Errorf("an empty project has no lessons: %d, %d", len(items), total)
	}
	if items, total = ix.Lessons("nobody", 10); len(items) != 0 || total != 0 {
		t.Errorf("unknown project: %d, %d", len(items), total)
	}
}

func TestLessonsCapAndDateless(t *testing.T) {
	notes := map[string]string{}
	for i := 0; i < 60; i++ {
		notes[fmt.Sprintf("n%02d.md", i)] = lessonNote("p", "bug", "resolved", "corrected", fmt.Sprintf("fix %d", i), fmt.Sprintf("T%d", i), fmt.Sprintf("2025-01-%02d", 1+i%28))
	}
	src := newFake(notes)
	ix := build(t, src)
	items, total := ix.Lessons("p", 1000)
	if len(items) != index.MaxLessons || total != 60 || index.MaxLessons != 50 {
		t.Errorf("cap: %d items, total %d, MaxLessons %d", len(items), total, index.MaxLessons)
	}
	// A note with no "updated" is dated by its file time, so it ranks.
	src.set("zz.md", lessonNote("p", "bug", "resolved", "corrected", "late", "Late", ""))
	if err := ix.Refresh(); err != nil {
		t.Fatal(err)
	}
	items, _ = ix.Lessons("p", 1)
	if len(items) != 1 || items[0].Path != "zz.md" || items[0].Date.IsZero() {
		t.Errorf("a note dated by its file time ranks first: %+v", items)
	}
}

// memoryNote builds a random note for the drift tests, with a small set of
// ids, projects, types, titles and outcomes so collisions are common.
func memoryNote(r *rand.Rand) string {
	var b strings.Builder
	if r.Intn(5) == 0 {
		return "plain text without frontmatter\n"
	}
	b.WriteString("---\n")
	if r.Intn(2) == 0 {
		fmt.Fprintf(&b, "id: ID%d\n", r.Intn(6))
	}
	if r.Intn(5) > 0 {
		fmt.Fprintf(&b, "project: p%d\n", r.Intn(3))
	}
	if r.Intn(5) > 0 {
		fmt.Fprintf(&b, "type: %s\n", []string{"decision", "bug", "note"}[r.Intn(3)])
	}
	fmt.Fprintf(&b, "title: Title %d\n", r.Intn(5))
	fmt.Fprintf(&b, "status: %s\n", []string{"active", "open", "resolved", "superseded"}[r.Intn(4)])
	if r.Intn(2) == 0 {
		fmt.Fprintf(&b, "outcome: %s\n", []string{"corrected", "dead_end", "useful"}[r.Intn(3)])
	}
	if r.Intn(2) == 0 {
		fmt.Fprintf(&b, "correction: fix %d\n", r.Intn(9))
	}
	if r.Intn(2) == 0 {
		fmt.Fprintf(&b, "updated: \"2026-0%d-1%d\"\n", 1+r.Intn(6), r.Intn(10))
	}
	b.WriteString("---\nbody text\n")
	if r.Intn(3) == 0 {
		fmt.Fprintf(&b, "[[n%d]] ![[f%d.pdf]]\n", r.Intn(30), r.Intn(4))
	}
	return b.String()
}

// churn applies a random mix of Update, Remove and external edits to an index
// and returns it with a fresh Build of the same final state.
func churn(t *testing.T, seq int) (ix, fresh *index.Index) {
	t.Helper()
	r := rand.New(rand.NewSource(int64(seq)))
	src := newFake(nil, "raw/f0.pdf", "raw/f1.pdf")
	name := func(i int) string { return fmt.Sprintf("d%d/n%d.md", i%3, i) }
	for i := 0; i < 20; i++ {
		src.set(name(i), memoryNote(r))
	}
	ix = build(t, src)
	for op := 0; op < 25; op++ {
		i := r.Intn(30)
		switch r.Intn(7) {
		case 0, 1:
			src.set(name(i), memoryNote(r))
			_ = ix.Update(name(i))
		case 2:
			src.set(name(i), memoryNote(r))
		case 3:
			src.del(name(i))
			ix.Remove(name(i))
		case 4:
			src.del(name(i))
		case 5:
			src.touchAtt(fmt.Sprintf("raw/f%d.pdf", r.Intn(4)), int64(1+r.Intn(5)))
		case 6:
			src.delAtt(fmt.Sprintf("raw/f%d.pdf", r.Intn(4)))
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
	return ix, build(t, src)
}

func TestLessonsIncremental(t *testing.T) {
	nonEmpty := 0
	for seq := 0; seq < 100; seq++ {
		ix, fresh := churn(t, seq)
		for _, p := range []string{"p0", "P1", "p2", "p3"} {
			gi, gt := ix.Lessons(p, 50)
			wi, wt := fresh.Lessons(p, 50)
			if gt != wt || !reflect.DeepEqual(gi, wi) {
				t.Fatalf("seq %d Lessons(%s):\nincremental %+v (%d)\nrebuild     %+v (%d)", seq, p, gi, gt, wi, wt)
			}
			nonEmpty += len(gi)
		}
	}
	if nonEmpty < 100 {
		t.Errorf("only %d lessons seen over 100 sequences: the check is too weak", nonEmpty)
	}
}

func TestIncrementalEqualsRebuildWithMemoryFields(t *testing.T) {
	ids := []string{"id0", "ID1", "id2", "id3", "id4", "id5", "nope"}
	titles := []string{"Title 0", "title 1", "TITLE 2", "Title 3", "Title 4"}
	seen := 0
	for seq := 0; seq < 100; seq++ {
		ix, fresh := churn(t, seq)
		for _, p := range ix.NotePaths() {
			a, ad, _ := ix.NoteMeta(p)
			b, bd, ok := fresh.NoteMeta(p)
			if !ok || !reflect.DeepEqual(a, b) || !ad.Equal(bd) {
				t.Fatalf("seq %d %s: meta %+v vs %+v", seq, p, a, b)
			}
		}
		for _, id := range ids {
			if got, want := ix.ByID(id), fresh.ByID(id); !reflect.DeepEqual(got, want) {
				t.Fatalf("seq %d ByID(%s): %v vs %v", seq, id, got, want)
			}
			seen += len(ix.ByID(id))
		}
		for pi := 0; pi < 3; pi++ {
			for _, typ := range []string{"decision", "bug", "note"} {
				for _, title := range titles {
					got, want := ix.ByTriple(fmt.Sprintf("p%d", pi), typ, title), fresh.ByTriple(fmt.Sprintf("p%d", pi), typ, title)
					if !reflect.DeepEqual(got, want) {
						t.Fatalf("seq %d ByTriple: %v vs %v", seq, got, want)
					}
					seen += len(got)
				}
			}
		}
		for _, f := range []index.Filter{
			{Memory: true},
			{Types: []string{"bug", "note"}},
			{NotStatuses: []string{"resolved", "superseded"}},
			{ExcludeFolders: []string{"d1"}, Memory: true},
		} {
			s := sc(t, f)
			gp, gt := ix.ListNotes(s, true, 0, 100)
			wp, wt := fresh.ListNotes(s, true, 0, 100)
			if gt != wt || !reflect.DeepEqual(gp, wp) {
				t.Fatalf("seq %d ListNotes(%+v): %v vs %v", seq, f, gp, wp)
			}
		}
		folders := []string{"RAW", "d0"}
		if got, want := ix.FilesIn(folders, nil), fresh.FilesIn(folders, nil); !reflect.DeepEqual(got, want) {
			t.Fatalf("seq %d FilesIn:\n%+v\n%+v", seq, got, want)
		}
		for _, p := range []string{"raw/f0.pdf", "raw/f1.pdf", "d0/n0.md", "d1/n1.md"} {
			if got, want := ix.LinkedFromOutside(p, []string{"raw", "d0"}), fresh.LinkedFromOutside(p, []string{"raw", "d0"}); got != want {
				t.Fatalf("seq %d LinkedFromOutside(%s): %v vs %v", seq, p, got, want)
			}
		}
	}
	if seen < 500 {
		t.Errorf("only %d identity matches seen: the check is too weak", seen)
	}
}
