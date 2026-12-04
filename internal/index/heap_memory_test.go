package index_test

import (
	"fmt"
	"hash/fnv"
	"runtime"
	"strings"
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
	"github.com/nemesis312/obsidian-mcp/v2/internal/testvault"
	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"
)

// memoryHeapGate is the phase 5 budget for everything the index retains for
// 10,000 notes once every note carries memory metadata (150 MB; the phase 4
// gate in heap_test.go is 120 MB and its baseline measured 70 to 77 MB).
const memoryHeapGate = 150 << 20

// memorySource serves the synthetic vault with memory metadata added to every
// note: an id, an outcome and a correction of 400 bytes, the worst a note can
// do within the 500-byte cap. A note with no frontmatter gets one with a
// project and a type, so it is a memory too.
type memorySource struct{ v *vault.Vault }

func (s memorySource) StatNotes() ([]index.FileStat, error)       { return s.v.StatNotes() }
func (s memorySource) StatAttachments() ([]index.FileStat, error) { return s.v.StatAttachments() }

func (s memorySource) ReadNote(p string) (string, error) {
	c, err := s.v.ReadNote(p)
	if err != nil {
		return "", err
	}
	h := fnv.New64a()
	h.Write([]byte(p))
	extra := fmt.Sprintf("id: mem-%016x\noutcome: corrected\ncorrection: %s\n", h.Sum64(), strings.Repeat("c", 400))
	if strings.HasPrefix(c, "---\n") {
		return "---\n" + extra + c[4:], nil
	}
	return "---\nproject: p\ntype: decision\n" + extra + "---\n" + c, nil
}

func retainedHeap(t *testing.T, src index.Source) (*index.Index, int64) {
	t.Helper()
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	ix, err := index.Build(src)
	if err != nil {
		t.Fatal(err)
	}
	runtime.GC()
	runtime.GC()
	runtime.ReadMemStats(&after)
	return ix, int64(after.HeapAlloc) - int64(before.HeapAlloc)
}

// TestIndexHeapWithMemoryMeta checks the retained heap of 10,000 notes that all
// carry memory metadata stays within the phase 5 gate, and logs what the new
// fields cost against the same vault without them.
func TestIndexHeapWithMemoryMeta(t *testing.T) {
	if testing.Short() {
		t.Skip("generates 10,000 notes")
	}
	root := t.TempDir()
	testvault.Generate(t, root, testvault.Options{Notes: 10_000, Folders: 100, Seed: 7, Linked: true})
	v, err := vault.New(root)
	if err != nil {
		t.Fatal(err)
	}
	plain, plainHeld := retainedHeap(t, v)
	runtime.KeepAlive(plain)
	plain = nil

	ix, held := retainedHeap(t, memorySource{v})
	_, lessons := ix.Lessons("p", 1)
	t.Logf("retained heap: %.1f MB with memory metadata, %.1f MB without (%+.1f MB, %d bytes per note); %d lessons for project p",
		float64(held)/1e6, float64(plainHeld)/1e6, float64(held-plainHeld)/1e6, (held-plainHeld)/10_000, lessons)
	if lessons == 0 {
		t.Error("the fixture produced no memory notes: the test measures nothing")
	}
	if held > memoryHeapGate {
		t.Errorf("the index retains %.1f MB for 10,000 notes, the gate is %d MB", float64(held)/1e6, memoryHeapGate>>20)
	}
	runtime.KeepAlive(ix)
}

// hostileSource serves the synthetic vault with the worst metadata a note can
// carry: every field at its cap, mixed case so the folded keys are new strings,
// unique per note so nothing is shared, and a correction past its cap. Odd
// notes have no id, so they also hold a triple key.
type hostileSource struct{ v *vault.Vault }

func (s hostileSource) StatNotes() ([]index.FileStat, error)       { return s.v.StatNotes() }
func (s hostileSource) StatAttachments() ([]index.FileStat, error) { return s.v.StatAttachments() }

// fill returns head followed by c repeated, n bytes in all (c is one byte).
func fill(head string, c string, n int) string { return head + strings.Repeat(c, n-len(head)) }

func (s hostileSource) ReadNote(p string) (string, error) {
	c, err := s.v.ReadNote(p)
	if err != nil {
		return "", err
	}
	h := fnv.New64a()
	h.Write([]byte(p))
	n := h.Sum64()
	var fm strings.Builder
	if n%2 == 0 {
		fmt.Fprintf(&fm, "id: %s\n", fill(fmt.Sprintf("ID%016X", n), "Q", 128))
	}
	fmt.Fprintf(&fm, "project: %s\n", fill(fmt.Sprintf("PROJ%016X", n), "P", 200))
	fmt.Fprintf(&fm, "type: %s\n", fill(fmt.Sprintf("TYPE%016X", n), "T", 200))
	fmt.Fprintf(&fm, "title: %s\n", fill(fmt.Sprintf("TITLE%016X", n), "M", 300))
	fmt.Fprintf(&fm, "outcome: %s\n", fill(fmt.Sprintf("OUTCOME%016X", n), "O", 200))
	fmt.Fprintf(&fm, "status: %s\n", fill(fmt.Sprintf("STATUS%016X", n), "S", 200))
	fmt.Fprintf(&fm, "correction: %s\n", fill(fmt.Sprintf("C%016X", n), "c", 600))
	if strings.HasPrefix(c, "---\n") {
		return "---\n" + fm.String() + c[4:], nil
	}
	return "---\n" + fm.String() + "---\n" + c, nil
}

// TestIndexHeapWithHostileMeta is the worst case of the metadata: every field
// at its cap. It must stay within the same phase 5 gate.
func TestIndexHeapWithHostileMeta(t *testing.T) {
	if testing.Short() {
		t.Skip("generates 10,000 notes")
	}
	root := t.TempDir()
	testvault.Generate(t, root, testvault.Options{Notes: 10_000, Folders: 100, Seed: 7, Linked: true})
	v, err := vault.New(root)
	if err != nil {
		t.Fatal(err)
	}
	plain, plainHeld := retainedHeap(t, v)
	runtime.KeepAlive(plain)
	plain = nil

	ix, held := retainedHeap(t, hostileSource{v})
	m, _, _ := ix.NoteMeta(ix.NotePaths()[0])
	if len(m.Title) != 300 || len(m.Project) != 200 || len(m.Type) != 200 || len(m.Correction) != 500 {
		t.Errorf("the fixture is not at the caps: title %d, project %d, type %d, correction %d", len(m.Title), len(m.Project), len(m.Type), len(m.Correction))
	}
	t.Logf("retained heap: %.1f MB hostile, %.1f MB plain (%+.1f MB, %d bytes per note)",
		float64(held)/1e6, float64(plainHeld)/1e6, float64(held-plainHeld)/1e6, (held-plainHeld)/10_000)
	if held > memoryHeapGate {
		t.Errorf("the index retains %.1f MB for 10,000 hostile notes, the gate is %d MB", float64(held)/1e6, memoryHeapGate>>20)
	}
	runtime.KeepAlive(ix)
}
