package vault

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
	"github.com/nemesis312/obsidian-mcp/v2/internal/testvault"
)

func wikiVault(t *testing.T, folders ...string) *Vault {
	t.Helper()
	v, err := New(t.TempDir(), WithReadOnlyFolders(folders))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// putAt writes a file and sets its modification time.
func putAt(t *testing.T, v *Vault, rel, content string, mod time.Time) {
	t.Helper()
	put(t, v, rel, content)
	if err := os.Chtimes(filepath.Join(v.Root(), rel), mod, mod); err != nil {
		t.Fatal(err)
	}
}

func staleAll(t *testing.T, v *Vault, f index.Filter, before time.Time) StalePage {
	t.Helper()
	p, err := v.StaleNotes(f, before, "", 1000)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func stalePaths(p StalePage) []string {
	var out []string
	for _, i := range p.Items {
		out = append(out, i.Path)
	}
	return out
}

var wikiNow = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

func TestStaleByUpdatedThenModified(t *testing.T) {
	v := wikiVault(t)
	old := wikiNow.AddDate(0, 0, -200)
	fresh := wikiNow.AddDate(0, 0, -5)
	// frontmatter updated is old, file time is fresh: updated wins.
	putAt(t, v, "a.md", "---\nupdated: 2026-01-01\n---\n# A\n", fresh)
	// no updated, old file time: modified.
	putAt(t, v, "b.md", "# B\n", old)
	// updated fresh, file time old: not stale.
	putAt(t, v, "c.md", "---\nupdated: 2026-11-28\n---\n# C\n", old)
	p := staleAll(t, v, index.Filter{}, wikiNow.AddDate(0, 0, -90))
	if len(p.Items) != 2 || p.Total != 2 {
		t.Fatalf("items = %v total %d", stalePaths(p), p.Total)
	}
	src := map[string]string{}
	for _, i := range p.Items {
		src[i.Path] = i.Source
	}
	if src["a.md"] != "updated" || src["b.md"] != "modified" {
		t.Errorf("sources = %v", src)
	}
	// oldest first: a (2026-01-01) is older than b (200 days before Dec 1).
	if p.Items[0].Path != "a.md" {
		t.Errorf("order = %v", stalePaths(p))
	}
	if p.Items[0].Date == "" {
		t.Error("date empty")
	}
}

func TestStaleExcludesReadOnly(t *testing.T) {
	v := wikiVault(t, "raw")
	old := wikiNow.AddDate(0, 0, -200)
	putAt(t, v, "raw/s.md", "# S\n", old)
	putAt(t, v, "wiki/w.md", "# W\n", old)
	p := staleAll(t, v, index.Filter{}, wikiNow.AddDate(0, 0, -90))
	if got := stalePaths(p); len(got) != 1 || got[0] != "wiki/w.md" {
		t.Fatalf("items = %v", got)
	}
}

func TestStaleFilters(t *testing.T) {
	v := wikiVault(t)
	old := wikiNow.AddDate(0, 0, -200)
	putAt(t, v, "x/a.md", "---\nproject: p1\ntype: bug\n---\n# A\n", old)
	putAt(t, v, "x/b.md", "---\nproject: p2\ntype: bug\n---\n# B\n", old)
	putAt(t, v, "y/c.md", "---\nproject: p1\ntype: decision\n---\n# C\n", old)
	cut := wikiNow.AddDate(0, 0, -90)
	for _, c := range []struct {
		f    index.Filter
		want int
	}{
		{index.Filter{Folder: "x"}, 2},
		{index.Filter{Project: "p1"}, 2},
		{index.Filter{Type: "bug"}, 2},
		{index.Filter{Project: "p1", Type: "bug", Folder: "x"}, 1},
	} {
		if p := staleAll(t, v, c.f, cut); p.Total != c.want || len(p.Items) != c.want {
			t.Errorf("%+v: total %d items %d, want %d", c.f, p.Total, len(p.Items), c.want)
		}
	}
}

func TestStalePagesCoverAllOnce(t *testing.T) {
	v := wikiVault(t)
	base := wikiNow.AddDate(0, 0, -300)
	for i := 0; i < 12; i++ {
		// pairs share a time, so the path breaks the tie
		putAt(t, v, fmt.Sprintf("n%02d.md", i), "# N\n", base.Add(time.Duration(i/2)*time.Hour))
	}
	cut := wikiNow.AddDate(0, 0, -90)
	seen := map[string]int{}
	after := ""
	edited := false
	for page := 0; page < 20; page++ {
		p, err := v.StaleNotes(index.Filter{}, cut, after, 5)
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range p.Items {
			seen[i.Path]++
		}
		if !edited {
			// a note already returned is edited (made fresh): no other note
			// may repeat or be skipped.
			edited = true
			putAt(t, v, p.Items[0].Path, "# edited\n", wikiNow)
		}
		if p.Next == "" {
			break
		}
		after = p.Next
	}
	for i := 0; i < 12; i++ {
		if n := seen[fmt.Sprintf("n%02d.md", i)]; n != 1 {
			t.Errorf("n%02d seen %d times", i, n)
		}
	}
}

func TestStaleDefaultCutoffShown(t *testing.T) {
	v := wikiVault(t)
	putAt(t, v, "a.md", "# A\n", wikiNow.AddDate(0, 0, -200))
	cut := wikiNow.AddDate(0, 0, -90)
	p := staleAll(t, v, index.Filter{}, cut)
	if !p.Before.Equal(cut) {
		t.Errorf("Before = %v, want %v", p.Before, cut)
	}
	if _, err := v.StaleNotes(index.Filter{}, cut, "not a cursor", 5); err == nil {
		t.Error("a bad keyset was accepted")
	}
	if _, err := v.StaleNotes(index.Filter{}, cut, "", -1); err == nil {
		t.Error("a negative limit was accepted")
	}
}

func srcPaths(p SourcePage) []string {
	var out []string
	for _, i := range p.Items {
		out = append(out, i.Path)
	}
	return out
}

func TestUningestedBasic(t *testing.T) {
	v := wikiVault(t, "raw")
	put(t, v, "raw/a.md", "# A\n")
	put(t, v, "raw/b.pdf", "pdf")
	put(t, v, "raw/c.md", "# C\n")
	put(t, v, "raw/d.png", "png")
	put(t, v, "raw/e.md", "# E\n")
	put(t, v, "raw/orphan.md", "# O\n")
	put(t, v, "raw/orphan.pdf", "pdf")
	put(t, v, "wiki/w.md", "See [[raw/a]] and ![[b.pdf]].\n")
	put(t, v, "wiki/s.md", "---\nrelations:\n  derived_from: \"[[raw/c]]\"\n---\n# S\n")
	put(t, v, "wiki/m.md", "[img](../raw/d.png) and [e](../raw/e.md)\n")
	p, err := v.UningestedSources("", "", 100)
	if err != nil {
		t.Fatal(err)
	}
	got := srcPaths(p)
	if len(got) != 2 || got[0] != "raw/orphan.md" || got[1] != "raw/orphan.pdf" {
		t.Fatalf("items = %v", got)
	}
	if !p.Items[0].Note || p.Items[1].Note || p.Items[1].Size != 3 {
		t.Errorf("items = %+v", p.Items)
	}
	if p.Total != 2 || len(p.Folders) != 1 || p.Folders[0] != "raw" {
		t.Errorf("total %d folders %v", p.Total, p.Folders)
	}
}

func TestUningestedLinkFromInsideReadOnlyDoesNotCount(t *testing.T) {
	v := wikiVault(t, "raw")
	put(t, v, "raw/a.md", "see [[raw/b]]\n")
	put(t, v, "raw/b.md", "# B\n")
	p, err := v.UningestedSources("", "", 100)
	if err != nil {
		t.Fatal(err)
	}
	if got := srcPaths(p); len(got) != 2 {
		t.Fatalf("items = %v, want both", got)
	}
}

func TestUningestedNoFolders(t *testing.T) {
	v := wikiVault(t)
	put(t, v, "a.md", "# A\n")
	p, err := v.UningestedSources("", "", 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Items) != 0 || p.Total != 0 || p.Note == "" || len(p.Folders) != 0 {
		t.Errorf("page = %+v", p)
	}
	if !strings.Contains(p.Note, "readonly") {
		t.Errorf("note does not name the setting: %q", p.Note)
	}
}

func TestUningestedFolderNarrowing(t *testing.T) {
	v := wikiVault(t, "raw", "papers/in")
	put(t, v, "raw/a.md", "# A\n")
	put(t, v, "raw/sub/b.md", "# B\n")
	put(t, v, "papers/in/c.md", "# C\n")
	p, err := v.UningestedSources("raw", "", 100)
	if err != nil || p.Total != 2 {
		t.Fatalf("raw: %+v %v", p, err)
	}
	p, err = v.UningestedSources("RAW/sub", "", 100)
	if err != nil || p.Total != 1 || p.Items[0].Path != "raw/sub/b.md" {
		t.Fatalf("raw/sub: %+v %v", p, err)
	}
	p, err = v.UningestedSources("", "", 100)
	if err != nil || p.Total != 3 || len(p.Folders) != 2 {
		t.Fatalf("all: %+v %v", p, err)
	}
	for _, bad := range []string{"wiki", "papers", "..", "/raw", "raw2"} {
		_, err := v.UningestedSources(bad, "", 100)
		if err == nil {
			t.Errorf("folder %q accepted", bad)
			continue
		}
		if !strings.Contains(err.Error(), "raw") || strings.Contains(err.Error(), v.Root()) {
			t.Errorf("folder %q: error %q", bad, err)
		}
	}
}

func TestUningestedPagesAndTotal(t *testing.T) {
	v := wikiVault(t, "raw")
	for i := 0; i < 11; i++ {
		put(t, v, fmt.Sprintf("raw/f%02d.pdf", i), "x")
	}
	var all []string
	after := ""
	for n := 0; n < 20; n++ {
		p, err := v.UningestedSources("", after, 4)
		if err != nil {
			t.Fatal(err)
		}
		if p.Total != 11 {
			t.Errorf("total = %d", p.Total)
		}
		all = append(all, srcPaths(p)...)
		if p.Next == "" {
			break
		}
		after = p.Next
	}
	if len(all) != 11 {
		t.Fatalf("got %d: %v", len(all), all)
	}
	for i, p := range all {
		if p != fmt.Sprintf("raw/f%02d.pdf", i) {
			t.Errorf("order: %v", all)
			break
		}
	}
}

func TestUningestedNoFileReads(t *testing.T) {
	v := wikiVault(t, "raw")
	put(t, v, "raw/a.md", "# A\n")
	put(t, v, "raw/b.pdf", "x")
	put(t, v, "w.md", "[[raw/a]]\n")
	if _, err := v.UningestedSources("", "", 10); err != nil { // warm the index
		t.Fatal(err)
	}
	var reads, walks atomic.Int32
	readNoteHook.set(func() { reads.Add(1) })
	t.Cleanup(func() { readNoteHook.set(nil) })
	restore := SetStatWalkHook(func() { walks.Add(1) })
	defer restore()
	if _, err := v.UningestedSources("", "", 10); err != nil {
		t.Fatal(err)
	}
	if _, err := v.StaleNotes(index.Filter{}, wikiNow, "", 10); err != nil {
		t.Fatal(err)
	}
	if reads.Load() != 0 {
		t.Errorf("%d file reads", reads.Load())
	}
	if walks.Load() != 2 {
		t.Errorf("%d stat walks for 2 calls, want one each", walks.Load())
	}
}

func TestUningested50kFiles(t *testing.T) {
	testvault.SkipIfShort(t, "50,000-file vault with wall-clock gates")
	v := wikiVault(t, "raw")
	dir := filepath.Join(v.Root(), "raw")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 50000; i++ {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%05d.pdf", i)), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put(t, v, "w.md", "[[f00007.pdf]]\n")
	if _, err := v.UningestedSources("", "", 100); err != nil { // build
		t.Fatal(err)
	}
	start := time.Now()
	p, err := v.UningestedSources("", "", 100)
	took := time.Since(start)
	t.Logf("one page of 50k sources took %v", took)
	if err != nil {
		t.Fatal(err)
	}
	if p.Total != 49999 || len(p.Items) != 100 {
		t.Errorf("total %d items %d", p.Total, len(p.Items))
	}
	testvault.CheckDuration(t, "one page of 50k sources", took, testvault.Scale(500*time.Millisecond))

	// Engine only: FilesIn and the LinkedFromOutside loop on the warmed
	// index, with no refresh and no disk, so the gate is hard.
	ix, err := v.freshIndex()
	if err != nil {
		t.Fatal(err)
	}
	ro := v.ReadOnlyFolders()
	start = time.Now()
	n := 0
	for _, fe := range ix.FilesIn(ro, nil) {
		if !ix.LinkedFromOutside(fe.Path, ro) {
			n++
		}
	}
	engine := time.Since(start)
	t.Logf("engine part took %v", engine)
	if n != 49999 {
		t.Errorf("engine counted %d un-ingested, want 49999", n)
	}
	if limit := testvault.Scale(100 * time.Millisecond); engine > limit {
		t.Errorf("engine part took %v, limit %v", engine, limit)
	}
}

func TestUningestedCanvasNotListed(t *testing.T) {
	v := wikiVault(t, "raw")
	put(t, v, "raw/board.canvas", `{"nodes":[],"edges":[]}`)
	put(t, v, "raw/a.pdf", "x")
	p, err := v.UningestedSources("", "", 100)
	if err != nil {
		t.Fatal(err)
	}
	if got := srcPaths(p); len(got) != 1 || got[0] != "raw/a.pdf" {
		t.Errorf("items = %v (a .canvas file is a documented limit: not listed)", got)
	}
}
