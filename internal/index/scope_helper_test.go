package index_test

import (
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
)

// sc normalizes f or fails the test.
func sc(tb testing.TB, f index.Filter) index.Scope {
	tb.Helper()
	s, err := f.Normalize()
	if err != nil {
		tb.Fatalf("Normalize(%+v): %v", f, err)
	}
	return s
}
