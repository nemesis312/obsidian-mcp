package index_test

import (
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/nemesis312/obsidian-mcp/internal/index"
)

func numberedNotes(n int, body string) map[string]string {
	notes := make(map[string]string, n)
	for i := 0; i < n; i++ {
		notes[fmt.Sprintf("n%04d.md", i)] = body
	}
	return notes
}

func TestSearchPagingStopsAtDepth(t *testing.T) {
	notes := numberedNotes(1500, "---\nproject: p\n---\nword\n")
	ix := build(t, newFake(notes))
	for _, byDate := range []bool{false, true} {
		o := index.SearchOptions{Query: "word"}
		if byDate {
			o = index.SearchOptions{Scope: sc(t, index.Filter{Project: "p"})}
		}
		first := o
		first.Limit = 5
		r := ix.Search(first)
		if len(r.Hits) != 5 || r.Total != 1500 || r.PagingLimited {
			t.Fatalf("date=%v: first page: %d hits, total %d, limited %v", byDate, len(r.Hits), r.Total, r.PagingLimited)
		}
		// The last reachable page is cut at rank 1,000 and says why.
		o.Offset, o.Limit = 990, 50
		r = ix.Search(o)
		if len(r.Hits) != 10 || !r.PagingLimited || r.Total != 1500 {
			t.Errorf("date=%v: offset 990: %d hits, limited %v, total %d; want 10, true, 1500", byDate, len(r.Hits), r.PagingLimited, r.Total)
		}
		// Past the depth there is nothing, whatever the offset: no page repeats.
		for _, off := range []int{1000, 1001, 1400, 1499, 1500, 5000, 1 << 40} {
			o.Offset = off
			r = ix.Search(o)
			if len(r.Hits) != 0 || r.Total != 1500 || !r.PagingLimited {
				t.Errorf("date=%v: offset %d: %d hits, total %d, limited %v; want none, 1500, true", byDate, off, len(r.Hits), r.Total, r.PagingLimited)
			}
		}
		// Pages are disjoint and cover the first 1,000 results.
		seen := map[string]bool{}
		for off := 0; off < 1000; off += 100 {
			o.Offset, o.Limit = off, 100
			for _, h := range ix.Search(o).Hits {
				if seen[h.Path] {
					t.Fatalf("date=%v: %s is on two pages", byDate, h.Path)
				}
				seen[h.Path] = true
			}
		}
		if len(seen) != 1000 {
			t.Errorf("date=%v: pages hold %d notes, want 1000", byDate, len(seen))
		}
	}
}

func TestSearchOffsetAtTotalIsEmpty(t *testing.T) {
	ix := build(t, newFake(numberedNotes(30, "---\nproject: p\n---\nword\n")))
	for _, o := range []index.SearchOptions{{Query: "word"}, {Scope: sc(t, index.Filter{Project: "p"})}} {
		o.Limit = 10
		for off, want := range map[int]int{20: 10, 25: 5, 29: 1, 30: 0, 31: 0, 900: 0} {
			o.Offset = off
			r := ix.Search(o)
			if len(r.Hits) != want || r.Total != 30 || r.PagingLimited {
				t.Errorf("offset %d: %d hits (want %d), total %d, limited %v", off, len(r.Hits), want, r.Total, r.PagingLimited)
			}
		}
	}
	// ListNotes agrees on offsets; it differs on limit: 0 asks for the total only.
	for off, want := range map[int]int{25: 5, 30: 0, 31: 0} {
		paths, total := ix.ListNotes(index.Scope{}, false, off, 10)
		if len(paths) != want || total != 30 {
			t.Errorf("ListNotes offset %d: %d paths (want %d), total %d", off, len(paths), want, total)
		}
	}
	if paths, total := ix.ListNotes(index.Scope{}, false, 0, 0); paths != nil || total != 30 {
		t.Errorf("ListNotes limit 0 = %v, %d; want only the total", paths, total)
	}
	if r := ix.Search(index.SearchOptions{Query: "word"}); len(r.Hits) != 10 {
		t.Errorf("Search limit 0 gives %d hits, want the default 10", len(r.Hits))
	}
}

// gatedSource parks the read of one note until released, so a test can look at
// the index while a Refresh is in the middle of reading.
type gatedSource struct {
	*fakeSource
	gate    string
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (g *gatedSource) ReadNote(p string) (string, error) {
	if p == g.gate {
		g.once.Do(func() { close(g.entered) })
		<-g.release
	}
	return g.fakeSource.ReadNote(p)
}

// While Refresh is parked reading a note, the index must still answer: reads
// and the parse of notes happen outside the lock that readers take.
func TestRefreshReadsOutsideLock(t *testing.T) {
	src := newFake(map[string]string{"a.md": "alpha word", "b.md": "beta word"})
	g := &gatedSource{fakeSource: src, gate: "slow.md", entered: make(chan struct{}), release: make(chan struct{})}
	ix := build(t, g)
	src.set("slow.md", "slow word")
	src.set("c.md", "gamma word")

	refreshed := make(chan error, 1)
	go func() { refreshed <- ix.Refresh() }()
	select {
	case <-g.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("Refresh never reached the read")
	}

	answered := make(chan struct{})
	go func() {
		defer close(answered)
		if r := ix.Search(index.SearchOptions{Query: "word"}); r.Total != 2 {
			t.Errorf("Search while a read is parked: total %d, want 2", r.Total)
		}
		ix.NoteMeta("a.md")
		ix.ListNotes(index.Scope{}, true, 0, 5)
		ix.TagCounts(index.Scope{}, 0, 5)
		ix.NotesByTag("x")
	}()
	select {
	case <-answered:
	case <-time.After(5 * time.Second):
		t.Fatal("readers are blocked while Refresh reads a note: the read runs under the index lock")
	}
	close(g.release)
	if err := <-refreshed; err != nil {
		t.Fatal(err)
	}
	if r := ix.Search(index.SearchOptions{Query: "word"}); r.Total != 4 {
		t.Errorf("after the refresh: total %d, want 4", r.Total)
	}
}

func TestMetaTitleAndKeysAreBoundedAndClean(t *testing.T) {
	huge := strings.Repeat("h", 900_000)
	src := newFake(map[string]string{
		"h1.md":    "# " + huge + "\nbody\n",
		"fm.md":    "---\ntitle: " + strings.Repeat("é", 100_000) + "\nproject: " + strings.Repeat("p", 5000) + "\ntype: " + strings.Repeat("t", 300) + "\nstatus: " + strings.Repeat("s", 129) + "\n---\nbody",
		"esc.md":   "---\ntitle: \"A\\e[31mred\\e[0m\\u2028B\\u0085C\\u00a0D\\u202eevil\\u200bhidden\\u2066x\\ufeffy\"\nproject: \"a\\nb\\tc\"\n---\nbody",
		"sum.md":   "line one\u2028two\u0007bell \x1b[2Jclear \u202etxt\u00a0end\n",
		"names.md": "x",
	})
	ix := build(t, src)
	check := func(label, s string, max int) {
		t.Helper()
		if len(s) > max {
			t.Errorf("%s is %d bytes, want at most %d", label, len(s), max)
		}
		if !utf8.ValidString(s) {
			t.Errorf("%s is not valid UTF-8", label)
		}
		for _, r := range s {
			if r < 0x20 && r != ' ' || r == 0x7f || r >= 0x80 && r <= 0x9f || r == 0x2028 || r == 0x2029 || r == 0xa0 ||
				r >= 0x200b && r <= 0x200f || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069 || r == 0xfeff {
				t.Errorf("%s holds %U: %q", label, r, s)
			}
		}
	}
	m, _, _ := ix.NoteMeta("h1.md")
	check("h1 title", m.Title, 256)
	if len(m.Title) != 256 {
		t.Errorf("a long H1 should fill the title: %d bytes", len(m.Title))
	}
	m, _, _ = ix.NoteMeta("fm.md")
	check("fm title", m.Title, 256)
	check("project", m.Project, 128)
	check("type", m.Type, 128)
	check("status", m.Status, 128)
	if len(m.Type) != 128-0 && len(m.Type) != 128 || len(m.Status) != 128 {
		t.Errorf("type %d bytes, status %d bytes: both should be cut to 128", len(m.Type), len(m.Status))
	}
	m, _, _ = ix.NoteMeta("esc.md")
	check("esc title", m.Title, 256)
	if want := "A[31mred[0m B C Devilhiddenxy"; m.Title != want {
		t.Errorf("esc title = %q, want %q", m.Title, want)
	}
	if m.Project != "a b c" {
		t.Errorf("project = %q, want %q", m.Project, "a b c")
	}
	m, _, _ = ix.NoteMeta("sum.md")
	check("summary", m.Summary, 200)
	if want := "line one twobell [2Jclear txt end"; m.Summary != want {
		t.Errorf("summary = %q, want %q", m.Summary, want)
	}
	// The cleaned values are what a search hit carries.
	if r := ix.Search(index.SearchOptions{Query: "bell"}); len(r.Hits) != 1 || r.Hits[0].Meta.Summary != m.Summary {
		t.Errorf("hit = %+v", r.Hits)
	}
}

func TestMetaScalarsAreStringified(t *testing.T) {
	src := newFake(map[string]string{
		"a.md": "---\nproject: 123\ntype: 1.5\nstatus: true\n---\nx",
		"b.md": "---\nproject: [a, b]\ntype: {k: v}\nstatus: null\n---\nx",
		"c.md": "---\nproject: 007\nstatus: \"no\"\n---\nx",
	})
	ix := build(t, src)
	a, _, _ := ix.NoteMeta("a.md")
	if a.Project != "123" || a.Type != "1.5" || a.Status != "true" {
		t.Errorf("a = %+v", a)
	}
	b, _, _ := ix.NoteMeta("b.md")
	if b.Project != "" || b.Type != "" || b.Status != "" {
		t.Errorf("b = %+v, want empty for a list, a map and null", b)
	}
	if got := paths(ix.Search(index.SearchOptions{Scope: sc(t, index.Filter{Project: "123"})})); !reflect.DeepEqual(got, []string{"a.md"}) {
		t.Errorf("project 123 = %v", got)
	}
	if got := paths(ix.Search(index.SearchOptions{Scope: sc(t, index.Filter{Status: "TRUE"})})); !reflect.DeepEqual(got, []string{"a.md"}) {
		t.Errorf("status true = %v", got)
	}
}

func TestMetaUpdatedZoneLessForms(t *testing.T) {
	src := newFake(map[string]string{
		"t1.md":  "---\nupdated: \"2026-03-05T10:00:00\"\n---\nx",
		"t2.md":  "---\nupdated: \"2026-03-05T10:00\"\n---\nx",
		"t3.md":  "---\nupdated: \"2026-03-05 10:00:00\"\n---\nx",
		"t4.md":  "---\nupdated: \"2026-03-05 10:00\"\n---\nx",
		"t5.md":  "---\nupdated: 2026-03-05 10:00:00\n---\nx", // YAML reads this one as a timestamp
		"bad.md": "---\nupdated: \"2026-13-45T10:00:00\"\n---\nx",
	})
	ix := build(t, src)
	want := time.Date(2026, 3, 5, 10, 0, 0, 0, time.UTC)
	for _, p := range []string{"t1.md", "t2.md", "t3.md", "t4.md", "t5.md"} {
		m, d, _ := ix.NoteMeta(p)
		if !m.Updated.Equal(want) || !d.Equal(want) {
			t.Errorf("%s: updated %v date %v, want %v", p, m.Updated, d, want)
		}
	}
	m, d, _ := ix.NoteMeta("bad.md")
	if !m.Updated.IsZero() || d.IsZero() {
		t.Errorf("garbage: updated %v date %v, want zero and the file time", m.Updated, d)
	}
	for _, s := range []string{"2026-03-05T10:00:00", "2026-03-05 10:00", "2026-03-05T10:00:00Z"} {
		got, err := index.ParseFilterTime(s, true)
		if err != nil || !got.Equal(want) {
			t.Errorf("ParseFilterTime(%q) = %v, %v; want %v", s, got, err, want)
		}
	}
}

func TestMetaTagsAreACopy(t *testing.T) {
	ix := build(t, newFake(map[string]string{"a.md": "---\ntags: [b, a, c]\n---\nword"}))
	m, _, _ := ix.NoteMeta("a.md")
	m.Tags[0] = "changed"
	sortStrings(m.Tags)
	hit := ix.Search(index.SearchOptions{Query: "word"}).Hits[0]
	hit.Meta.Tags[1] = "changed"
	if again, _, _ := ix.NoteMeta("a.md"); !reflect.DeepEqual(again.Tags, []string{"b", "a", "c"}) {
		t.Errorf("a caller changed the index's tags: %v", again.Tags)
	}
	if got := ix.NotesByTag("changed"); len(got) != 0 {
		t.Errorf("NotesByTag(changed) = %v", got)
	}
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

func TestTagIndexCapIsVaultWide(t *testing.T) {
	// 170 notes with 128 distinct tags each: 21,760 tags against a cap of 20,000.
	notes := map[string]string{}
	for i := 0; i < 170; i++ {
		var b strings.Builder
		b.WriteString("---\ntags: [")
		for j := 0; j < 128; j++ {
			if j > 0 {
				b.WriteString(", ")
			}
			fmt.Fprintf(&b, "t%d_%d", i, j)
		}
		b.WriteString("]\n---\nword\n")
		notes[fmt.Sprintf("n%03d.md", i)] = b.String()
	}
	src := newFake(notes)
	ix := build(t, src)
	_, total := ix.TagCounts(index.Scope{}, 0, 0)
	if total != index.MaxIndexedTags {
		t.Errorf("distinct tags = %d, want the cap %d", total, index.MaxIndexedTags)
	}
	page, _ := ix.TagCounts(index.Scope{}, 0, 1_000_000)
	if len(page) != index.MaxTagCountsPage {
		t.Errorf("a page holds %d tags, want at most %d", len(page), index.MaxTagCountsPage)
	}
	partial := 0
	for p := range notes {
		if m, _, _ := ix.NoteMeta(p); m.Partial {
			partial++
		}
	}
	if partial == 0 || partial == len(notes) {
		t.Errorf("%d of %d notes flagged partial: the notes past the cap should be, the first ones not", partial, len(notes))
	}
	if n := ix.SearchStats().PartialDocs; n != partial {
		t.Errorf("PartialDocs = %d, want %d", n, partial)
	}
	// A tag the index kept is still found; a note never lists a tag it was refused.
	checked := 0
	for p := range notes {
		m, _, _ := ix.NoteMeta(p)
		for _, tag := range m.Tags[:min(len(m.Tags), 2)] {
			checked++
			if !contains(ix.NotesByTag(tag), p) {
				t.Fatalf("%s lists %s but NotesByTag does not", p, tag)
			}
		}
	}
	if checked < 100 {
		t.Errorf("only %d tags checked", checked)
	}
	// Deleting a note that kept its tags frees their slots for a new tag.
	var victim string
	for p := range notes {
		if m, _, _ := ix.NoteMeta(p); !m.Partial {
			victim = p
			break
		}
	}
	src.del(victim)
	src.set("new.md", "---\ntags: [brandnew]\n---\nx")
	if err := ix.Refresh(); err != nil {
		t.Fatal(err)
	}
	if got := ix.NotesByTag("brandnew"); !reflect.DeepEqual(got, []string{"new.md"}) {
		t.Errorf("a tag freed by a deleted note could not be used: %v", got)
	}
}

func TestUpdateRefusesUncleanPaths(t *testing.T) {
	src := newFake(map[string]string{"a.md": "x", "sub/b.md": "y"})
	ix := build(t, src)
	for _, p := range []string{"../x.md", "/etc/passwd", "/a.md", "a/../../x.md", "C:/x.md", `C:\x.md`, "x.txt", "", ".obsidian/x.md", "a//b.md", "./a.md", "sub/", "nul\x00.md", "noext"} {
		if err := ix.Update(p); err == nil {
			t.Errorf("Update(%q) was accepted", p)
		}
	}
	if n := len(ix.NotePaths()); n != 2 {
		t.Errorf("the index lists %d notes after refused updates, want 2: %v", n, ix.NotePaths())
	}
	// A clean path of a note that does not exist is the usual not-exist error.
	if err := ix.Update("new.md"); err == nil || !strings.Contains(err.Error(), "does not exist") && !strings.Contains(err.Error(), "not exist") {
		t.Errorf("Update(new.md) = %v, want a not-exist error", err)
	}
	// Known notes are found by their canonical form.
	if err := ix.Update("SUB/B"); err != nil {
		t.Errorf("Update(SUB/B): %v", err)
	}
}

// statFake adds StatNote to the fake, as the vault has it.
type statFake struct{ *fakeSource }

func (s statFake) StatNote(p string) (index.FileStat, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, ok := s.notes[p]
	if !ok {
		return index.FileStat{}, fmt.Errorf("stat %s: not exist", p)
	}
	return index.FileStat{Path: p, Size: int64(len(n.content)), ModTime: n.mod}, nil
}

func TestUpdateDatesTheNoteAtOnce(t *testing.T) {
	src := newFake(map[string]string{"old.md": "x"})
	st := statFake{src}
	ix := build(t, st)
	src.set("new.md", "fresh word")
	if err := ix.Update("new.md"); err != nil {
		t.Fatal(err)
	}
	_, d, ok := ix.NoteMeta("new.md")
	if !ok || d.IsZero() {
		t.Fatalf("a note passed to Update has no date: %v", d)
	}
	since := sc(t, index.Filter{Since: d})
	if got, total := ix.ListNotes(since, true, 0, 10); !reflect.DeepEqual(got, []string{"new.md"}) || total != 1 {
		t.Errorf("a date filter right after the write = %v (%d)", got, total)
	}
	// The stat matches the file, so the next Refresh does not read it again.
	src.reads.Store(0)
	if err := ix.Refresh(); err != nil {
		t.Fatal(err)
	}
	if n := src.reads.Load(); n != 0 {
		t.Errorf("Refresh re-read %d notes after Update", n)
	}
}

func TestUnreadableNoteHasADate(t *testing.T) {
	src := newFake(map[string]string{"x.md": "secret", "ok.md": "fine"})
	src.setFail("x.md", fmt.Errorf("permission denied"))
	ix := build(t, statFake{src})
	if _, d, _ := ix.NoteMeta("x.md"); d.IsZero() {
		t.Error("an unreadable note found by the stat walk has no date")
	}
	src.set("x.md", "secret two")
	if err := ix.Update("x.md"); err == nil {
		t.Fatal("Update of an unreadable note should report the error")
	}
	if _, d, _ := ix.NoteMeta("x.md"); d.IsZero() {
		t.Error("an unreadable note passed to Update has no date")
	}
	// It is still retried by the next Refresh.
	src.reads.Store(0)
	_ = ix.Refresh()
	if src.reads.Load() != 1 {
		t.Errorf("reads = %d, want 1: the unreadable note must be retried", src.reads.Load())
	}
}
