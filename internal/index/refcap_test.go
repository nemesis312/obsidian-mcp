package index_test

import (
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
	"github.com/nemesis312/obsidian-mcp/v2/internal/testvault"
)

// floodNote is a note of about size bytes made only of distinct wikilinks.
func floodNote(k, size int) string {
	var b strings.Builder
	b.Grow(size + 32)
	for i := 0; b.Len() < size; i++ {
		fmt.Fprintf(&b, "[[n%d_%d]] ", k, i)
	}
	return b.String()
}

func TestDistinctLinksPerNoteAreCapped(t *testing.T) {
	size := 8 << 20
	if testvaultRace() {
		size = 2 << 20
	}
	src := newFake(map[string]string{"flood.md": floodNote(0, size), "small.md": "[[a]] [[b]]"})
	ix := build(t, src)
	out, err := ix.Outgoing("flood.md")
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != index.MaxNoteRefs {
		t.Errorf("flood note has %d edges, want the cap %d", len(out), index.MaxNoteRefs)
	}
	if m, _, _ := ix.NoteMeta("flood.md"); !m.Partial {
		t.Error("a note past the link cap is not flagged Partial")
	}
	if m, _, _ := ix.NoteMeta("small.md"); m.Partial {
		t.Error("a small note is flagged Partial")
	}
}

// TestFloodNotesStayCheap checks the retained heap of 10 flood notes and the
// cost of creating a note next to them (it re-resolves every note's links).
// Before the cap: about 230 MB per flood note and 3.7 s per create.
func TestFloodNotesStayCheap(t *testing.T) {
	testvault.SkipIfShort(t, "wall-clock gate over a flood of notes")
	size := 8 << 20
	if testvaultRace() {
		size = 2 << 20
	}
	notes := map[string]string{}
	for k := 0; k < 10; k++ {
		notes[fmt.Sprintf("flood%d.md", k)] = floodNote(k, size)
	}
	src := newFake(notes)
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	ix := build(t, src)
	runtime.GC()
	runtime.GC()
	runtime.ReadMemStats(&after)
	held := int64(after.HeapAlloc) - int64(before.HeapAlloc)
	t.Logf("retained heap for 10 flood notes: %.1f MB (the fake source holds the %d MB of text)", float64(held)/1e6, 10*size>>20)
	if held > 100<<20 {
		t.Errorf("10 flood notes retain %.1f MB, want at most 100 MB", float64(held)/1e6)
	}

	src.set("brand-new.md", "x")
	start := time.Now()
	if err := ix.Update("brand-new.md"); err != nil {
		t.Fatal(err)
	}
	d := time.Since(start)
	t.Logf("create next to 10 flood notes: %v", d)
	limit := testvault.Scale(100 * time.Millisecond)
	if d > limit {
		t.Errorf("creating a note took %v with 10 flood notes, want under %v", d, limit)
	}
	runtime.KeepAlive(ix)
	runtime.KeepAlive(src)
}
