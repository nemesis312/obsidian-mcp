package index_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/internal/index"
	"github.com/nemesis312/obsidian-mcp/internal/testvault"
	"github.com/nemesis312/obsidian-mcp/internal/vault"
)

// Workload note. These benchmarks run on testvault.Generate. Since phase 4
// the 5k vault is NOT the one phases 1-3 measured: the text is bilingual with
// a 30,000-term vocabulary, 40% of the notes have frontmatter (12% full, 3%
// with typed relations), there are aliases, inline tags, heading and markdown
// links, code fences, nested folders, an attachments folder and about 2%
// isolated notes; note names and the seed changed too (Build5k allocates
// about 19% more). Numbers from before are not comparable: compare only with
// the baseline recorded in the phase 4 commit that introduced this generator
// (and later ones that re-measured it).
//
// Index.Orphans calls Refresh first, so BenchmarkOrphans* is dominated by the
// stat walk and cannot show a regression in the orphan computation itself.
// It reports scan-ns/op: the time per call minus a Refresh measured on the
// same index (noisy; a few ms either way). Task 5 adds a non-refreshing
// orphan listing the benchmark can time alone.
const (
	benchNotes   = 5000
	benchFolders = 50
	bigNotes     = 10000
	bigFolders   = 100
)

// genVault writes n notes across folders folders with the shared synthetic
// generator and fails the test when it wrote fewer. The seed is fixed, so
// every run sees the same vault. When linked is false the notes have no
// links and no frontmatter.
func genVault(tb testing.TB, root string, n, folders int, linked bool) testvault.Stats {
	tb.Helper()
	st := testvault.Generate(tb, root, testvault.Options{Notes: n, Folders: folders, Seed: 1, Linked: linked})
	if st.Notes != n {
		tb.Fatalf("generator wrote %d notes, want %d", st.Notes, n)
	}
	return st
}

// benchIndex generates a vault and builds its index, checking that the index
// holds every note.
func benchIndex(tb testing.TB, n, folders int, linked bool) (*index.Index, *vault.Vault, testvault.Stats, string) {
	tb.Helper()
	root := tb.TempDir()
	st := genVault(tb, root, n, folders, linked)
	v, err := vault.New(root)
	if err != nil {
		tb.Fatal(err)
	}
	ix, err := index.Build(v)
	if err != nil {
		tb.Fatal(err)
	}
	if got := len(ix.NotePaths()); got != n {
		tb.Fatalf("index holds %d notes, want %d", got, n)
	}
	return ix, v, st, root
}

func benchBuild(b *testing.B, n, folders int) {
	_, v, _, _ := benchIndex(b, n, folders, true)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ix, err := index.Build(v)
		if err != nil {
			b.Fatal(err)
		}
		if i == 0 {
			b.StopTimer()
			if got := len(ix.NotePaths()); got != n {
				b.Fatalf("index holds %d notes, want %d", got, n)
			}
			b.StartTimer()
		}
	}
}

func benchRefreshNoChange(b *testing.B, n, folders int) {
	ix, _, _, _ := benchIndex(b, n, folders, true)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := ix.Refresh(); err != nil {
			b.Fatal(err)
		}
	}
}

func benchOrphans(b *testing.B, n, folders int) {
	ix, _, st, _ := benchIndex(b, n, folders, true)
	// The generator isolates a known set of notes: no links out, none in.
	if got := len(ix.Orphans()); got != st.Orphans || got == 0 {
		b.Fatalf("Orphans() = %d notes, generator isolated %d", got, st.Orphans)
	}
	const warm = 5
	start := time.Now()
	for i := 0; i < warm; i++ {
		if err := ix.Refresh(); err != nil {
			b.Fatal(err)
		}
	}
	refresh := float64(time.Since(start).Nanoseconds()) / warm
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = ix.Orphans()
	}
	perOp := float64(b.Elapsed().Nanoseconds()) / float64(b.N)
	b.ReportMetric(max(0, perOp-refresh), "scan-ns/op")
}

func BenchmarkBuild5k(b *testing.B)           { benchBuild(b, benchNotes, benchFolders) }
func BenchmarkRefreshNoChange5k(b *testing.B) { benchRefreshNoChange(b, benchNotes, benchFolders) }
func BenchmarkOrphans5k(b *testing.B)         { benchOrphans(b, benchNotes, benchFolders) }

func BenchmarkBuild10k(b *testing.B)           { benchBuild(b, bigNotes, bigFolders) }
func BenchmarkRefreshNoChange10k(b *testing.B) { benchRefreshNoChange(b, bigNotes, bigFolders) }
func BenchmarkOrphans10k(b *testing.B)         { benchOrphans(b, bigNotes, bigFolders) }

// BenchmarkUpdate10k measures Index.Update of one changed note in a 10,000
// note index. The file is rewritten outside the timed section.
func BenchmarkUpdate10k(b *testing.B) {
	ix, _, _, root := benchIndex(b, bigNotes, bigFolders, true)
	paths := ix.NotePaths()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		p := paths[(i*7919)%len(paths)]
		full := filepath.Join(root, filepath.FromSlash(p))
		f, err := os.OpenFile(full, os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := fmt.Fprintf(f, "\nEdit %d links [[note%05d]].\n", i, (i*31)%bigNotes); err != nil {
			f.Close()
			b.Fatal(err)
		}
		if err := f.Close(); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		if err := ix.Update(p); err != nil {
			b.Fatal(err)
		}
	}
}

// TestOrphans5kLinkless guards against a regression to O(N^2): with no links
// at all, every note is an orphan, which was the worst case of the old code.
func TestOrphans5kLinkless(t *testing.T) {
	if testing.Short() {
		t.Skip("generates 5,000 notes")
	}
	ix, _, _, _ := benchIndex(t, benchNotes, benchFolders, false)
	// Warm the stat walk so the timing measures Orphans, not a cold walk.
	if err := ix.Refresh(); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	orphans := ix.Orphans()
	elapsed := time.Since(start)
	if len(orphans) != benchNotes {
		t.Fatalf("orphans = %d, want %d", len(orphans), benchNotes)
	}
	t.Logf("Orphans over %d linkless notes: %v", benchNotes, elapsed)
	limit := 2 * time.Second
	if testvault.RaceEnabled {
		limit *= 10 // the race detector slows code 5-20x
	}
	if elapsed > limit {
		t.Errorf("Orphans took %v, want under %v", elapsed, limit)
	}
}
