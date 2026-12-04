package index_test

import (
	"runtime"
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
	"github.com/nemesis312/obsidian-mcp/v2/internal/testvault"
	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"
)

// heapGate is the budget for everything the index retains for 10,000 notes
// (plan: 120 MB). Measured when the gate was added: 74 MB, with note text
// released after parsing (it was 113 MB while link refs kept the text alive).
const heapGate = 120 << 20

// TestRetainedHeap10k builds the index of the synthetic 10,000-note vault and
// checks what stays on the heap once the build is done: the notes, their links,
// the metadata, the tag index and the search corpus, and none of the note text.
func TestRetainedHeap10k(t *testing.T) {
	if testing.Short() {
		t.Skip("generates 10,000 notes")
	}
	root := t.TempDir()
	testvault.Generate(t, root, testvault.Options{Notes: 10_000, Folders: 100, Seed: 7, Linked: true})
	v, err := vault.New(root)
	if err != nil {
		t.Fatal(err)
	}
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	ix, err := index.Build(v)
	if err != nil {
		t.Fatal(err)
	}
	runtime.GC()
	runtime.GC()
	runtime.ReadMemStats(&after)
	held := int64(after.HeapAlloc) - int64(before.HeapAlloc)
	t.Logf("retained heap: %.1f MB for %d notes (%d bytes per note); corpus %+v",
		float64(held)/1e6, len(ix.NotePaths()), held/10_000, ix.SearchStats())
	if held > heapGate {
		t.Errorf("the index retains %.1f MB for 10,000 notes, the gate is %d MB", float64(held)/1e6, heapGate>>20)
	}
	runtime.KeepAlive(ix)
}
