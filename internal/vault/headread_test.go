package vault

import (
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
)

func TestReadNoteHead(t *testing.T) {
	v := newTestVault(t)
	root := v.root
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("small.md", "hello")
	write("exact.md", "12345")
	write("long.md", "123456789")
	write("utf8.md", "ab"+strings.Repeat("é", 10)) // 2 + 20 bytes

	tests := []struct {
		name        string
		max         int
		wantContent string
		wantPartial bool
	}{
		{"small.md", 10, "hello", false},
		{"exact.md", 5, "12345", false},
		{"long.md", 4, "1234", true},
		{"utf8.md", 5, "abé", true}, // 5 would split the second é: backs up to 4
		{"utf8.md", 1 << 20, "ab" + strings.Repeat("é", 10), false},
	}
	for _, tt := range tests {
		got, partial, err := v.ReadNoteHead(tt.name, tt.max)
		if err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		if got != tt.wantContent || partial != tt.wantPartial {
			t.Errorf("ReadNoteHead(%s, %d) = %q, %v; want %q, %v", tt.name, tt.max, got, partial, tt.wantContent, tt.wantPartial)
		}
		if !utf8.ValidString(got) {
			t.Errorf("%s: cut inside a rune: %q", tt.name, got)
		}
	}
	if _, _, err := v.ReadNoteHead("missing.md", 10); err == nil {
		t.Error("missing note: want an error")
	}
	if _, _, err := v.ReadNoteHead("../outside.md", 10); err == nil {
		t.Error("path outside the vault: want an error")
	}
}

func TestStatWalkHookCountsWalks(t *testing.T) {
	v := newTestVault(t)
	var n atomic.Int32
	statWalkHook.set(func() { n.Add(1) })
	t.Cleanup(func() { statWalkHook.set(nil) })
	if _, err := v.StatNotes(); err != nil {
		t.Fatal(err)
	}
	if _, err := v.StatNotes(); err != nil {
		t.Fatal(err)
	}
	if n.Load() != 2 {
		t.Errorf("hook ran %d times, want 2", n.Load())
	}
}

func TestReadNoteHeadNeedsAPositiveMax(t *testing.T) {
	v := newTestVault(t)
	if err := os.WriteFile(filepath.Join(v.root, "a.md"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, max := range []int{0, -1} {
		if got, _, err := v.ReadNoteHead("a.md", max); err == nil || got != "" {
			t.Errorf("ReadNoteHead(max=%d) = %q, %v; want an error, not the whole file", max, got, err)
		}
	}
}

func TestStatNote(t *testing.T) {
	v := newTestVault(t)
	if err := os.WriteFile(filepath.Join(v.root, "a.md"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	if err := os.Chtimes(filepath.Join(v.root, "a.md"), want, want); err != nil {
		t.Fatal(err)
	}
	st, err := v.StatNote("a.md")
	if err != nil || st.Path != "a.md" || st.Size != 5 || !st.ModTime.Equal(want) {
		t.Errorf("StatNote = %+v, %v", st, err)
	}
	// It is what the stat walk reports for the same note.
	all, err := v.StatNotes()
	if err != nil || len(all) != 1 || all[0] != st {
		t.Errorf("StatNotes = %+v, %v; StatNote = %+v", all, err, st)
	}
	for _, p := range []string{"missing.md", "../outside.md", "a.txt"} {
		if _, err := v.StatNote(p); err == nil {
			t.Errorf("StatNote(%q): want an error", p)
		}
	}
}

// A note written through the vault is dated at once: the index stats it in
// Update, so a date filter right after the write finds it.
func TestWrittenNoteIsDatedAtOnce(t *testing.T) {
	v := newTestVault(t)
	if err := v.writeNote("fresh.md", "word"); err != nil {
		t.Fatal(err)
	}
	ix, err := index.Build(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := v.writeNote("later.md", "word"); err != nil {
		t.Fatal(err)
	}
	if err := ix.Update("later.md"); err != nil {
		t.Fatal(err)
	}
	_, d, ok := ix.NoteMeta("later.md")
	if !ok || d.IsZero() || time.Since(d) > time.Hour {
		t.Errorf("date of a note just written = %v", d)
	}
}
