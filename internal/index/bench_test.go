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

const (
	benchNotes   = 5000
	benchFolders = 50
	bigNotes     = 10000
	bigFolders   = 100
)

// genVault writes n notes across folders folders with the shared synthetic
// generator. The seed is fixed, so every run sees the same vault. When
// linked is false the notes have no links and no frontmatter.
func genVault(tb testing.TB, root string, n, folders int, linked bool) {
	tb.Helper()
	testvault.Generate(tb, root, testvault.Options{Notes: n, Folders: folders, Seed: 1, Linked: linked})
}

func benchSource(tb testing.TB, n, folders int, linked bool) *vault.Vault {
	tb.Helper()
	root := tb.TempDir()
	genVault(tb, root, n, folders, linked)
	v, err := vault.New(root)
	if err != nil {
		tb.Fatal(err)
	}
	return v
}

func benchBuild(b *testing.B, n, folders int) {
	v := benchSource(b, n, folders, true)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := index.Build(v); err != nil {
			b.Fatal(err)
		}
	}
}

func benchRefreshNoChange(b *testing.B, n, folders int) {
	v := benchSource(b, n, folders, true)
	ix, err := index.Build(v)
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := ix.Refresh(); err != nil {
			b.Fatal(err)
		}
	}
}

func benchOrphans(b *testing.B, n, folders int) {
	v := benchSource(b, n, folders, true)
	ix, err := index.Build(v)
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = ix.Orphans()
	}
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
	root := b.TempDir()
	genVault(b, root, bigNotes, bigFolders, true)
	v, err := vault.New(root)
	if err != nil {
		b.Fatal(err)
	}
	ix, err := index.Build(v)
	if err != nil {
		b.Fatal(err)
	}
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
	v := benchSource(t, benchNotes, benchFolders, false)
	ix, err := index.Build(v)
	if err != nil {
		t.Fatal(err)
	}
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
	if elapsed > 2*time.Second {
		t.Errorf("Orphans took %v, want under 2s", elapsed)
	}
}
