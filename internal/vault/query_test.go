package vault

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/internal/index"
	"github.com/nemesis312/obsidian-mcp/internal/testvault"
)

// slow scales a time limit under the race detector.
func slow(d time.Duration) time.Duration {
	if raceEnabled || testvault.RaceEnabled {
		return d * 10
	}
	return d
}

// queryFixture writes a small vault that exercises search, the graph and
// mentions. Its shape:
//
//	auth/Auth Design.md  typed "supersedes" Old Auth, links Session Store
//	auth/Old Auth.md     linked by nobody but the typed edge
//	Session Store.md     inline tag, linked by Auth Design
//	notes/Daily.md       says "Auth Design" in text, links nothing
//	notes/Linker.md      links Auth Design (so it is not a mention)
//	Ghosty.md            links a missing note and an attachment
//	Lonely.md            an orphan
//	img.png              an attachment
func queryFixture(t *testing.T) *Vault {
	t.Helper()
	v := newTestVault(t)
	writeRaw(t, v, "auth/Auth Design.md", "---\ntitle: Auth Design\nproject: alpha\ntype: decision\ntags: [security]\nrelations:\n  supersedes: \"[[Old Auth]]\"\n---\n# Auth Design\n\nToken rotation and the apagón incident. See [[Session Store]].\n")
	writeRaw(t, v, "auth/Old Auth.md", "# Old Auth\n\nLegacy tokens with no rotation at all.\n")
	writeRaw(t, v, "Session Store.md", "# Session Store\n\nStores sessions in redis. #security\n")
	writeRaw(t, v, "notes/Daily.md", "# Daily\n\nTalked about the auth design with the team, again.\n")
	writeRaw(t, v, "notes/Linker.md", "# Linker\n\nRead [[Auth Design]] today. auth design is good.\n")
	writeRaw(t, v, "Ghosty.md", "# Ghosty\n\nNeeds [[Missing Concept]] and ![[img.png]].\n")
	writeRaw(t, v, "Lonely.md", "# Lonely\n\nnothing here at all\n")
	writeRaw(t, v, "img.png", "png")
	return v
}

// countWalks counts the stat walks made while fn runs.
func countWalks(t *testing.T, fn func()) int {
	t.Helper()
	var n atomic.Int32
	statWalkHook.set(func() { n.Add(1) })
	defer func() { statWalkHook.set(nil) }()
	fn()
	return int(n.Load())
}

func TestOneStatWalkPerCall(t *testing.T) {
	ctx := context.Background()
	calls := map[string]func(v *Vault) error{
		"Search": func(v *Vault) error { _, err := v.Search(ctx, SearchRequest{Query: "rotation"}); return err },
		"Search by date": func(v *Vault) error {
			_, err := v.Search(ctx, SearchRequest{Filter: index.Filter{Project: "alpha"}})
			return err
		},
		"SearchVault":      func(v *Vault) error { _, err := v.SearchVault("rotation"); return err },
		"QueryGraph query": func(v *Vault) error { _, err := v.QueryGraph(ctx, GraphQueryRequest{Query: "rotation"}); return err },
		"QueryGraph seeds": func(v *Vault) error {
			_, err := v.QueryGraph(ctx, GraphQueryRequest{Seeds: []string{"Auth Design"}})
			return err
		},
		"Neighbors by name": func(v *Vault) error { _, err := v.Neighbors("Auth Design", index.NeighborOptions{}); return err },
		"Neighbors by path": func(v *Vault) error {
			_, err := v.Neighbors("auth/Auth Design.md", index.NeighborOptions{})
			return err
		},
		"ShortestPath": func(v *Vault) error {
			_, err := v.ShortestPath("Auth Design", "Old Auth", index.PathOptions{})
			return err
		},
		"Overview":              func(v *Vault) error { _, err := v.Overview(index.Filter{}, 5); return err },
		"OrphansIn":             func(v *Vault) error { _, err := v.OrphansIn(index.Filter{}); return err },
		"OrphansPage":           func(v *Vault) error { _, err := v.OrphansPage(index.Filter{}, "", 10); return err },
		"UnresolvedTargets":     func(v *Vault) error { _, err := v.UnresolvedTargets(index.Filter{}); return err },
		"UnresolvedPage":        func(v *Vault) error { _, err := v.UnresolvedPage(index.Filter{}, UnresolvedCursor{}, 10); return err },
		"GraphPage":             func(v *Vault) error { _, err := v.GraphPage(index.Filter{}, "", 10, 0, 0); return err },
		"ListNotesPage":         func(v *Vault) error { _, _, _, err := v.ListNotesPage(index.Filter{}, "", 10); return err },
		"Mentions":              func(v *Vault) error { _, err := v.Mentions(ctx, "Auth Design", 0, 10); return err },
		"Mentions by path":      func(v *Vault) error { _, err := v.Mentions(ctx, "auth/Auth Design.md", 0, 10); return err },
		"NoteBacklinks":         func(v *Vault) error { _, _, err := v.NoteBacklinks("Auth Design"); return err },
		"NoteBacklinks by path": func(v *Vault) error { _, _, err := v.NoteBacklinks("auth/Auth Design.md"); return err },
		"NoteOutgoingLinks":     func(v *Vault) error { _, _, err := v.NoteOutgoingLinks("Auth Design"); return err },
		"GetOrphanedNotes":      func(v *Vault) error { _, err := v.GetOrphanedNotes(); return err },
		"BuildLinkGraph":        func(v *Vault) error { _, _, err := v.BuildLinkGraph(); return err },
		"NoteLinkedMentions":    func(v *Vault) error { _, _, err := v.NoteLinkedMentions("Auth Design"); return err },
		"AddressNote by name":   func(v *Vault) error { _, err := v.AddressNote("Auth Design"); return err },
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			v := queryFixture(t)
			// Cold: the first call builds the index, which is the one walk.
			var err error
			if n := countWalks(t, func() { err = call(v) }); n != 1 || err != nil {
				t.Errorf("cold call: %d stat walks, err %v; want 1 and nil", n, err)
			}
			// Warm: a refresh, and nothing else.
			if n := countWalks(t, func() { err = call(v) }); n != 1 || err != nil {
				t.Errorf("warm call: %d stat walks, err %v; want 1 and nil", n, err)
			}
		})
	}
}

func TestVaultSearchSnippet(t *testing.T) {
	v := queryFixture(t)
	writeRaw(t, v, "Tagged.md", "---\ntags: [zebra]\n---\nplain words only\n")
	writeRaw(t, v, "Quokka Notes.md", "unrelated words here\n")
	ctx := context.Background()

	page, err := v.Search(ctx, SearchRequest{Query: "ROTATION"})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 2 || len(page.Hits) != 2 {
		t.Fatalf("rotation: total %d hits %d, want 2 and 2", page.Total, len(page.Hits))
	}
	byPath := map[string]SearchHitOut{}
	for _, h := range page.Hits {
		byPath[h.Path] = h
	}
	h := byPath["auth/Auth Design.md"]
	if h.Path == "" || h.SnippetFrom != SnippetFromBody || !strings.Contains(h.Snippet, "**rotation**") {
		t.Errorf("first hit = %q from %q: %q, want Auth Design with a marked body snippet", h.Path, h.SnippetFrom, h.Snippet)
	}
	if strings.Contains(h.Snippet, "title:") || strings.Contains(h.Snippet, "---") {
		t.Errorf("snippet holds frontmatter: %q", h.Snippet)
	}
	if page.SnippetReads != 2 || page.SnippetBytes == 0 {
		t.Errorf("reads %d bytes %d, want 2 reads of some bytes", page.SnippetReads, page.SnippetBytes)
	}

	// A match only in the tags (and only in the title) falls back to the
	// summary and says why; it reads no file.
	for _, c := range []struct{ q, path string }{{"zebra", "Tagged.md"}, {"quokka", "Quokka Notes.md"}} {
		page, err := v.Search(ctx, SearchRequest{Query: c.q})
		if err != nil || len(page.Hits) != 1 || page.Hits[0].Path != c.path {
			t.Fatalf("%s: %+v, %v", c.q, page, err)
		}
		h := page.Hits[0]
		if h.SnippetFrom != SnippetFromSummary || h.SnippetReason != ReasonMetadataOnly || h.Snippet != h.Meta.Summary {
			t.Errorf("%s: snippet from %q (%q) reason %q, want the summary because of metadata_only", c.q, h.SnippetFrom, h.Snippet, h.SnippetReason)
		}
		if page.SnippetReads != 0 {
			t.Errorf("%s: %d reads for a metadata match", c.q, page.SnippetReads)
		}
	}

	// Accents fold: apagon finds apagón, and the marked word is as written.
	page, err = v.Search(ctx, SearchRequest{Query: "apagon"})
	if err != nil || len(page.Hits) != 1 || !strings.Contains(page.Hits[0].Snippet, "**apagón**") {
		t.Errorf("apagon: %+v, %v", page.Hits, err)
	}

	// With no filter and no query terms the search is by date: no reads.
	page, err = v.Search(ctx, SearchRequest{Filter: index.Filter{Project: "alpha"}})
	if err != nil || page.Order != index.OrderDate || len(page.Hits) != 1 || page.Hits[0].SnippetReason != ReasonDateOrder || page.SnippetReads != 0 {
		t.Errorf("date order: %+v, %v", page, err)
	}
	page, err = v.Search(ctx, SearchRequest{Query: "rotation", NoSnippets: true})
	if err != nil || page.SnippetReads != 0 || page.Hits[0].SnippetReason != ReasonDisabled {
		t.Errorf("NoSnippets: %+v, %v", page, err)
	}
}

func TestVaultSearchSnippetIsClean(t *testing.T) {
	v := newTestVault(t)
	writeRaw(t, v, "evil.md", "# Evil\n\nbefore \x1b[31mred\x1b[0m ‮needle‬ ​zero⁣width needle after\n")
	page, err := v.Search(context.Background(), SearchRequest{Query: "needle"})
	if err != nil || len(page.Hits) != 1 {
		t.Fatalf("%+v, %v", page, err)
	}
	s := page.Hits[0].Snippet
	for _, r := range s {
		if r < 0x20 && r != '\t' || r == 0x7f || r >= 0x80 && r <= 0x9f || r >= 0x200b && r <= 0x200f || r >= 0x202a && r <= 0x202e || r >= 0x2060 && r <= 0x2069 {
			t.Fatalf("snippet holds U+%04X: %q", r, s)
		}
	}
	if !strings.Contains(s, "**needle**") {
		t.Errorf("snippet lost its marks: %q", s)
	}
}

func TestVaultSearchPagesCoverAll(t *testing.T) {
	v := newTestVault(t)
	for i := 0; i < 23; i++ {
		writeRaw(t, v, fmt.Sprintf("n%02d.md", i), "# Note\n\nshared word"+strings.Repeat(" shared", i)+"\n")
	}
	ctx := context.Background()
	big, err := v.Search(ctx, SearchRequest{Query: "shared", Limit: 100})
	if err != nil || len(big.Hits) != 23 || big.HasMore {
		t.Fatalf("big page: %d hits, more %v, %v", len(big.Hits), big.HasMore, err)
	}
	var got []string
	off := 0
	for pages := 0; pages < 20; pages++ {
		p, err := v.Search(ctx, SearchRequest{Query: "shared", Limit: 5, Offset: off})
		if err != nil {
			t.Fatal(err)
		}
		if p.Total != 23 || p.Limit != 5 || p.Offset != off {
			t.Fatalf("page at %d: total %d limit %d offset %d", off, p.Total, p.Limit, p.Offset)
		}
		for _, h := range p.Hits {
			got = append(got, h.Path)
		}
		if !p.HasMore {
			if p.NextOffset != 0 {
				t.Errorf("last page has NextOffset %d", p.NextOffset)
			}
			break
		}
		if p.NextOffset != off+len(p.Hits) {
			t.Fatalf("NextOffset = %d, want %d", p.NextOffset, off+len(p.Hits))
		}
		off = p.NextOffset
	}
	var want []string
	for _, h := range big.Hits {
		want = append(want, h.Path)
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("pages concatenate to\n%v\nwant\n%v", got, want)
	}
	// An offset past the end is an empty page, not an error.
	if p, err := v.Search(ctx, SearchRequest{Query: "shared", Offset: 500}); err != nil || len(p.Hits) != 0 || p.Total != 23 {
		t.Errorf("offset past the end: %+v, %v", p, err)
	}
}

func TestVaultSearchSkipsOutsideSymlink(t *testing.T) {
	v := queryFixture(t)
	outside := filepath.Join(t.TempDir(), "secret.md")
	if err := os.WriteFile(outside, []byte("# Out\n\nsecret secret secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustSymlink(t, outside, filepath.Join(v.Root(), "out.md"))
	page, err := v.Search(context.Background(), SearchRequest{Query: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Hits) != 0 {
		t.Errorf("search for the outside text found %+v", page.Hits)
	}
	for _, p := range []string{"out", "Out"} { // the symlink is there, it just has no text
		page, err := v.Search(context.Background(), SearchRequest{Query: p})
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range page.Hits {
			if strings.Contains(h.Snippet, "secret") {
				t.Errorf("snippet of %s leaks the outside file: %q", h.Path, h.Snippet)
			}
		}
	}
	// Mentions never read it either.
	mp, err := v.Mentions(context.Background(), "Auth Design", 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range mp.Items {
		if strings.Contains(m.Snippet, "secret") {
			t.Errorf("mention snippet leaks: %q", m.Snippet)
		}
	}
}

func TestSearchSnippetReadIsBounded(t *testing.T) {
	v := newTestVault(t)
	var sb strings.Builder
	sb.WriteString("# Huge\n\nneedleword at the start\n")
	for sb.Len() < 30<<20 {
		sb.WriteString("filler words and more filler words go on here\n")
	}
	writeRaw(t, v, "huge.md", sb.String())
	if _, err := v.Search(context.Background(), SearchRequest{Query: "needleword"}); err != nil { // builds the index
		t.Fatal(err)
	}
	start := time.Now()
	page, err := v.Search(context.Background(), SearchRequest{Query: "needleword"})
	took := time.Since(start)
	if err != nil || len(page.Hits) != 1 {
		t.Fatalf("%+v, %v", page, err)
	}
	if page.SnippetBytes > SnippetHeadBytes {
		t.Errorf("read %d bytes of a 30 MB note, want at most %d", page.SnippetBytes, SnippetHeadBytes)
	}
	if page.Hits[0].SnippetFrom != SnippetFromBody {
		t.Errorf("snippet from %q", page.Hits[0].SnippetFrom)
	}
	if took > slow(100*time.Millisecond) {
		t.Errorf("search of a 30 MB note took %v", took)
	}
	// A term that is only past the window: the summary, and the reason.
	var tail strings.Builder
	tail.WriteString("# Tail\n\n")
	for tail.Len() < SnippetHeadBytes+1000 {
		tail.WriteString("padding padding padding padding\n")
	}
	tail.WriteString("farterm\n")
	writeRaw(t, v, "tail.md", tail.String())
	page, err = v.Search(context.Background(), SearchRequest{Query: "farterm"})
	if err != nil || len(page.Hits) != 1 {
		t.Fatalf("%+v, %v", page, err)
	}
	if h := page.Hits[0]; h.SnippetFrom != SnippetFromSummary || h.SnippetReason != ReasonBeyondWindow {
		t.Errorf("term past the window: from %q reason %q, want summary and %s", h.SnippetFrom, h.SnippetReason, ReasonBeyondWindow)
	}
}

func TestSearchReadBudget(t *testing.T) {
	v := newTestVault(t)
	// 70 notes of about 300 KiB each: the window is 256 KiB, so after 64 reads
	// MaxSnippetBytes is spent and the rest get their summary.
	body := "# N\n\nmarker\n" + strings.Repeat("filler text words. ", 300<<10/19)
	for i := 0; i < 70; i++ {
		writeRaw(t, v, fmt.Sprintf("n%02d.md", i), body)
	}
	page, err := v.Search(context.Background(), SearchRequest{Query: "marker", Limit: 70})
	if err != nil {
		t.Fatal(err)
	}
	if !page.SnippetsCapped || page.SnippetBytes > MaxSnippetBytes+SnippetHeadBytes {
		t.Fatalf("capped %v, bytes %d", page.SnippetsCapped, page.SnippetBytes)
	}
	capped := 0
	for _, h := range page.Hits {
		if h.SnippetReason == ReasonReadBudget {
			capped++
			if h.Snippet != h.Meta.Summary || h.SnippetFrom != SnippetFromSummary {
				t.Errorf("a budget-cut hit has %q from %q", h.Snippet, h.SnippetFrom)
			}
		}
	}
	if capped == 0 || capped == len(page.Hits) {
		t.Errorf("%d of %d hits were cut by the read budget", capped, len(page.Hits))
	}
}

func TestSearchCancelled(t *testing.T) {
	v := queryFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := v.Search(ctx, SearchRequest{Query: "rotation"}); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled before: %v", err)
	}
	// Cancelled between two snippet reads.
	for i := 0; i < 5; i++ {
		writeRaw(t, v, fmt.Sprintf("c%d.md", i), "# C\n\ncancelword here\n")
	}
	ctx, cancel = context.WithCancel(context.Background())
	if _, err := v.Search(context.Background(), SearchRequest{Query: "cancelword"}); err != nil {
		t.Fatal(err)
	}
	var reads atomic.Int32
	readNoteHook.set(func() {
		if reads.Add(1) == 2 {
			cancel()
		}
	})
	t.Cleanup(func() { readNoteHook.set(nil) })
	if _, err := v.Search(ctx, SearchRequest{Query: "cancelword", Limit: 5}); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled between reads: %v", err)
	}
	if n := reads.Load(); n != 2 {
		t.Errorf("%d reads after cancel, want it to stop at 2", n)
	}
}

func TestSearchInvalidInputIsAnError(t *testing.T) {
	v := queryFixture(t)
	ctx := context.Background()
	for name, r := range map[string]SearchRequest{
		"no query, no filter": {},
		"only punctuation":    {Query: "!!! ???"},
		"one-letter words":    {Query: "a b"},
		"absolute folder":     {Query: "rotation", Filter: index.Filter{Folder: "/etc"}},
		"dotdot folder":       {Query: "rotation", Filter: index.Filter{Folder: "../x"}},
		"since after until":   {Query: "rotation", Filter: index.Filter{Since: time.Now(), Until: time.Now().Add(-time.Hour)}},
		"negative limit":      {Query: "rotation", Limit: -1},
		"negative offset":     {Query: "rotation", Offset: -1},
	} {
		if page, err := v.Search(ctx, r); err == nil {
			t.Errorf("%s: no error, got %+v", name, page)
		} else if strings.Contains(err.Error(), v.Root()) {
			t.Errorf("%s: error leaks the root: %v", name, err)
		}
	}
	// The filter error is the user-facing message.
	_, err := v.Search(ctx, SearchRequest{Query: "x1", Filter: index.Filter{Folder: "../x"}})
	var ae *ArgError
	if !errors.As(err, &ae) || !strings.Contains(err.Error(), "..") {
		t.Errorf("filter error = %v, want an *ArgError that names the problem", err)
	}
}

func TestSearchFlagsReachTheCaller(t *testing.T) {
	v := newTestVault(t)
	for i := 0; i < 5; i++ {
		writeRaw(t, v, fmt.Sprintf("n%d.md", i), "# N\n\nwordone wordtwo\n")
	}
	var q []string
	for i := 0; i < 20; i++ {
		q = append(q, fmt.Sprintf("term%02d", i))
	}
	page, err := v.Search(context.Background(), SearchRequest{Query: "wordone " + strings.Join(q, " ")})
	if err != nil {
		t.Fatal(err)
	}
	if page.DroppedTerms != 5 || len(page.Terms) != 16 {
		t.Errorf("dropped %d, terms %d; want 5 dropped of 21 and 16 used", page.DroppedTerms, len(page.Terms))
	}
	page, err = v.Search(context.Background(), SearchRequest{Query: strings.Repeat("wordone ", 100)})
	if err != nil || !page.QueryTruncated {
		t.Errorf("QueryTruncated = %v, %v for a 800-byte query", page.QueryTruncated, err)
	}
	page, err = v.Search(context.Background(), SearchRequest{Query: "wordone", Limit: 5000})
	if err != nil || !page.LimitClamped || page.Limit != MaxSearchPage {
		t.Errorf("limit 5000: clamped %v, limit %d, %v", page.LimitClamped, page.Limit, err)
	}
}

func TestSearchPagingLimitedAndPartialDocs(t *testing.T) {
	v := newTestVault(t)
	for i := 0; i < index.MaxSearchDepth+30; i++ {
		writeRaw(t, v, fmt.Sprintf("d/n%04d.md", i), "common\n")
	}
	var huge strings.Builder
	huge.WriteString("# Huge\n\ncommon\n")
	for huge.Len() < index.MaxReadBytes+1<<20 { // over the index's read cap
		huge.WriteString("pad pad pad pad pad pad pad pad pad pad pad pad\n")
	}
	writeRaw(t, v, "huge.md", huge.String())
	page, err := v.Search(context.Background(), SearchRequest{Query: "common", Limit: 200, Offset: 900, NoSnippets: true})
	if err != nil {
		t.Fatal(err)
	}
	if !page.PagingLimited || len(page.Hits) != 100 || page.HasMore {
		t.Errorf("paging limited %v, %d hits, more %v; want limited, the last 100 ranks, no next", page.PagingLimited, len(page.Hits), page.HasMore)
	}
	if page.PartialDocs != 1 {
		t.Errorf("PartialDocs = %d, want the one huge note", page.PartialDocs)
	}
	page, err = v.Search(context.Background(), SearchRequest{Query: "common", Offset: 2000, NoSnippets: true})
	if err != nil || len(page.Hits) != 0 || !page.PagingLimited {
		t.Errorf("offset past the depth: %d hits, limited %v, %v", len(page.Hits), page.PagingLimited, err)
	}
}

func TestNeighborsAmbiguousName(t *testing.T) {
	v := queryFixture(t)
	writeRaw(t, v, "x/Dup.md", "# Dup\n")
	writeRaw(t, v, "y/Dup.md", "# Dup\n")
	_, err := v.Neighbors("Dup", index.NeighborOptions{})
	var amb *AmbiguousNoteError
	if !errors.As(err, &amb) || strings.Join(amb.Candidates, ",") != "x/Dup.md,y/Dup.md" {
		t.Errorf("Neighbors(Dup) = %v, want an ambiguity error with both candidates", err)
	}
	if _, err := v.ShortestPath("Auth Design", "Dup", index.PathOptions{}); !errors.As(err, &amb) || !strings.HasPrefix(err.Error(), "to: ") {
		t.Errorf("ShortestPath to Dup = %v, want a labelled ambiguity error", err)
	}
	if _, err := v.Mentions(context.Background(), "Dup", 0, 10); !errors.As(err, &amb) {
		t.Errorf("Mentions(Dup) = %v", err)
	}
	_, err = v.Neighbors("Auht Design", index.NeighborOptions{})
	if err == nil || !strings.Contains(err.Error(), "did you mean") {
		t.Errorf("Neighbors(typo) = %v, want suggestions", err)
	}
}

func TestNeighborsAndRelations(t *testing.T) {
	v := queryFixture(t)
	page, err := v.Neighbors("auth design", index.NeighborOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, n := range page.Items {
		got = append(got, n.Path+"("+strings.Join(n.Relations, "+")+")")
	}
	want := "Session Store.md(links_to),auth/Old Auth.md(supersedes),notes/Linker.md(links_to)"
	if page.Path != "auth/Auth Design.md" || strings.Join(got, ",") != want {
		t.Errorf("Neighbors = %s %v, want\n%s", page.Path, got, want)
	}
	rel, err := index.ParseRelation("supersedes")
	if err != nil {
		t.Fatal(err)
	}
	page, err = v.Neighbors("auth design", index.NeighborOptions{Relation: rel})
	if err != nil || len(page.Items) != 1 || page.Items[0].Path != "auth/Old Auth.md" {
		t.Errorf("supersedes neighbors = %+v, %v", page.Items, err)
	}
	// A relation nobody uses is an error that names the ones in use.
	typo, _ := index.ParseRelation("supersedez")
	_, err = v.Neighbors("auth design", index.NeighborOptions{Relation: typo})
	var ure *UnknownRelationError
	if !errors.As(err, &ure) || !strings.Contains(err.Error(), "supersedes") || !strings.Contains(err.Error(), "links_to") {
		t.Errorf("unknown relation: %v, want an *UnknownRelationError listing supersedes and links_to", err)
	}
	if _, err := v.ShortestPath("Auth Design", "Old Auth", index.PathOptions{Relation: typo}); !errors.As(err, &ure) {
		t.Errorf("ShortestPath with an unknown relation: %v", err)
	}
	// Truncation flags travel with the page.
	page, err = v.Neighbors("auth design", index.NeighborOptions{MaxVisit: 1})
	if err != nil || !page.VisitCapped || !page.Truncated() || len(page.Items) != 1 {
		t.Errorf("MaxVisit 1: %+v, %v", page, err)
	}
}

func TestShortestPathGhostEndpoint(t *testing.T) {
	v := queryFixture(t)
	for _, c := range []struct{ from, to, want string }{
		{"Missing Concept", "Auth Design", "unresolved link target"},
		{"Auth Design", "missing concept", "unresolved link target"},
		{"Auth Design", "img.png", "attachment"},
	} {
		_, err := v.ShortestPath(c.from, c.to, index.PathOptions{})
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("ShortestPath(%q, %q) = %v, want an error saying %q", c.from, c.to, err, c.want)
		}
	}
	_, err := v.ShortestPath("Auth Design", "Nonexistent Thing", index.PathOptions{})
	if err == nil || !strings.Contains(err.Error(), "note not found") {
		t.Errorf("missing endpoint: %v", err)
	}
	if _, err := v.Neighbors("Missing Concept", index.NeighborOptions{}); err == nil || !strings.Contains(err.Error(), "unresolved link target") {
		t.Errorf("Neighbors of a ghost: %v", err)
	}
	// A real path, both ways, with canonical endpoints.
	pp, err := v.ShortestPath("old auth", "SESSION STORE", index.PathOptions{})
	if err != nil || !pp.Found || pp.From != "auth/Old Auth.md" || pp.To != "Session Store.md" || len(pp.Steps) != 2 {
		t.Errorf("path = %+v, %v", pp, err)
	}
	same, err := v.ShortestPath("Lonely", "lonely.md", index.PathOptions{})
	if err != nil || !same.Found || len(same.Steps) != 0 {
		t.Errorf("same note = %+v, %v", same, err)
	}
	none, err := v.ShortestPath("Lonely", "Auth Design", index.PathOptions{})
	if err != nil || none.Found || none.Reason != index.ReasonDisconnected {
		t.Errorf("disconnected = %+v, %v", none, err)
	}
}

func TestOverviewNoReads(t *testing.T) {
	v := queryFixture(t)
	if _, err := v.Overview(index.Filter{}, 5); err != nil { // builds the index
		t.Fatal(err)
	}
	var reads atomic.Int32
	readNoteHook.set(func() { reads.Add(1) })
	t.Cleanup(func() { readNoteHook.set(nil) })
	ov, err := v.Overview(index.Filter{}, 5)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.OrphansIn(index.Filter{}); err != nil {
		t.Fatal(err)
	}
	if _, err := v.UnresolvedTargets(index.Filter{}); err != nil {
		t.Fatal(err)
	}
	if _, err := v.GraphPage(index.Filter{}, "", 0, 0, 0); err != nil {
		t.Fatal(err)
	}
	if n := reads.Load(); n != 0 {
		t.Errorf("%d note reads for index-only calls, want 0", n)
	}
	if ov.Notes != 7 || ov.Attachments != 1 || ov.UnresolvedTargets != 1 || ov.Orphans != 2 || ov.TypedLinks != 1 {
		t.Errorf("overview = %+v", ov)
	}
	// A bad filter is an error, not an empty overview.
	if _, err := v.Overview(index.Filter{Folder: "/x"}, 5); err == nil {
		t.Error("absolute folder: want an error")
	}
}

func TestListsAreKeysetPaged(t *testing.T) {
	v := newTestVault(t)
	for i := 0; i < 12; i++ {
		writeRaw(t, v, fmt.Sprintf("o%02d.md", i), "orphan\n")
	}
	for i := 0; i < 7; i++ { // 7 ghosts, linked 1..7 times
		var sb strings.Builder
		for j := 0; j <= i; j++ {
			fmt.Fprintf(&sb, "[[ghost%d]]\n", j)
		}
		writeRaw(t, v, fmt.Sprintf("g%d.md", i), sb.String())
	}
	var all []string
	after := ""
	for {
		p, err := v.OrphansPage(index.Filter{}, after, 5)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, p.Paths...)
		if p.Next == "" {
			break
		}
		after = p.Next
		// A note added between pages neither repeats nor skips one.
		if len(all) == 5 {
			writeRaw(t, v, "o000-new.md", "orphan\n")
		}
	}
	full, _ := v.OrphansIn(index.Filter{})
	for _, p := range all {
		if p == "o000-new.md" {
			t.Errorf("a note inserted before the cursor reappeared: %v", all)
		}
	}
	if len(all) != 12 || len(full) != 13 {
		t.Errorf("paged %d, full %d", len(all), len(full))
	}
	seen := map[string]bool{}
	for _, p := range all {
		if seen[p] {
			t.Errorf("%s repeated", p)
		}
		seen[p] = true
	}

	var targets []string
	cur := UnresolvedCursor{}
	for {
		p, err := v.UnresolvedPage(index.Filter{}, cur, 3)
		if err != nil {
			t.Fatal(err)
		}
		if p.Total != 7 {
			t.Errorf("total = %d", p.Total)
		}
		for _, u := range p.Items {
			targets = append(targets, u.Target)
		}
		if !p.HasMore {
			break
		}
		cur = p.Next
	}
	if strings.Join(targets, ",") != "ghost0,ghost1,ghost2,ghost3,ghost4,ghost5,ghost6" {
		t.Errorf("targets = %v, want most-linked first (ghost0 is linked by every note)", targets)
	}

	paths, total, next, err := v.ListNotesPage(index.Filter{Folder: ""}, "", 10)
	if err != nil || total != 20 || len(paths) != 10 || next != paths[9] {
		t.Fatalf("ListNotesPage = %v total %d next %q, %v", paths, total, next, err)
	}
	rest, _, next2, err := v.ListNotesPage(index.Filter{}, next, 100)
	if err != nil || len(rest) != 10 || next2 != "" || rest[0] <= next {
		t.Errorf("second page = %v next %q, %v", rest, next2, err)
	}
	if _, _, _, err := v.ListNotesPage(index.Filter{}, "", -1); err == nil {
		t.Error("negative limit: want an error")
	}
}

func TestSearchVaultIsRanked(t *testing.T) {
	v := queryFixture(t)
	got, err := v.SearchVault("rotation")
	if err != nil || len(got) != 2 || strings.Join(sorted(got), ",") != "auth/Auth Design.md,auth/Old Auth.md" {
		t.Errorf("SearchVault = %v, %v", got, err)
	}
	if _, err := v.SearchVault("!!"); err == nil {
		t.Error("a query with no words: want an error, not no matches")
	}
}

func TestGetLinkedMentionsIsWholeWordAndUnlinked(t *testing.T) {
	v := queryFixture(t)
	self, got, err := v.NoteLinkedMentions("Auth Design")
	if err != nil || self != "auth/Auth Design.md" || strings.Join(got, ",") != "notes/Daily.md" {
		t.Errorf("NoteLinkedMentions = %q %v, %v; want only Daily (Linker links the target)", self, got, err)
	}
}
