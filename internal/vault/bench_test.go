package vault

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
)

// The benchmarks of Task 12 that the vault-level benchmarks of
// query_cost_test.go do not already cover (search with 16 common terms, find
// path, one page of orphans, unresolved targets and the graph, cold Build and
// Update through the index). Together they are the `make bench` table of the
// phase 4 budgets; TestBudgets10k asserts the same operations.

// sixteenTerms are the sixteen most common words of the generated vault.
const sixteenTerms = "the and with note system design token refresh session login password server client request response error"

func BenchmarkVaultSearch16Terms10k(b *testing.B) {
	v := benchVault(b)
	ctx := context.Background()
	check, err := v.Search(ctx, SearchRequest{Query: sixteenTerms, Limit: 10})
	if err != nil || len(check.Hits) == 0 {
		b.Fatalf("no results to measure: %+v, %v", check, err)
	}
	measured(b, v, func() error {
		_, err := v.Search(ctx, SearchRequest{Query: sixteenTerms, Limit: 10})
		return err
	})
}

func BenchmarkVaultFindPath10k(b *testing.B) {
	v := benchVault(b)
	from, to := farPair(b, v)
	check, err := v.ShortestPath(from, to, index.PathOptions{MaxDepth: 6})
	if err != nil || !check.Found {
		b.Fatalf("no path to measure: %+v, %v", check, err)
	}
	measured(b, v, func() error {
		_, err := v.ShortestPath(from, to, index.PathOptions{MaxDepth: 6})
		return err
	})
}

func BenchmarkVaultOrphansPage10k(b *testing.B) {
	v := benchVault(b)
	check, err := v.OrphansPage(index.Filter{}, "", 100)
	if err != nil || len(check.Paths) == 0 {
		b.Fatalf("no results to measure: %+v, %v", check, err)
	}
	measured(b, v, func() error {
		_, err := v.OrphansPage(index.Filter{}, "", 100)
		return err
	})
}

func BenchmarkVaultUnresolvedPage10k(b *testing.B) {
	v := benchVault(b)
	check, err := v.UnresolvedPage(index.Filter{}, UnresolvedCursor{}, 50)
	if err != nil || len(check.Items) == 0 {
		b.Fatalf("no results to measure: %+v, %v", check, err)
	}
	measured(b, v, func() error {
		_, err := v.UnresolvedPage(index.Filter{}, UnresolvedCursor{}, 50)
		return err
	})
}

func BenchmarkVaultGraphPage10k(b *testing.B) {
	v := benchVault(b)
	check, err := v.GraphPage(index.Filter{}, "", 100, 250, 5000)
	if err != nil || len(check.Notes) != 100 {
		b.Fatalf("no results to measure: %d notes, %v", len(check.Notes), err)
	}
	measured(b, v, func() error {
		_, err := v.GraphPage(index.Filter{}, "", 100, 250, 5000)
		return err
	})
}

func BenchmarkVaultBuild10k(b *testing.B) {
	v := benchVault(b)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := index.Build(v); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkVaultUpdate10k(b *testing.B) {
	v := benchVault(b)
	ix, err := index.Build(v)
	if err != nil {
		b.Fatal(err)
	}
	paths := ix.NotePaths()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		p := paths[(i*7919)%len(paths)]
		if err := appendTo(filepath.Join(v.Root(), filepath.FromSlash(p)), fmt.Sprintf("\nEdit %d links [[note%05d]].\n", i, (i*31)%benchNotes)); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		if err := ix.Update(p); err != nil {
			b.Fatal(err)
		}
	}
}

// appendTo appends text to the file at path.
func appendTo(path, text string) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(text); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// farPair returns two notes of the generated vault that are connected by a
// path of at least two hops and at most six.
func farPair(tb testing.TB, v *Vault) (from, to string) {
	tb.Helper()
	ix, err := index.Build(v)
	if err != nil {
		tb.Fatal(err)
	}
	paths := ix.NotePaths()
	for i := 0; i < len(paths); i++ {
		f, t := paths[i], paths[len(paths)-1-(i*37)%len(paths)]
		if r := ix.ShortestPath(f, t, index.PathOptions{MaxDepth: 6}); r.Found && len(r.Steps) >= 2 {
			return f, t
		}
	}
	tb.Fatal("no connected pair in the generated vault")
	return "", ""
}
