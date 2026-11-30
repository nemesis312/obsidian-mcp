package vault

import (
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"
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
	statWalkHook = func() { n.Add(1) }
	t.Cleanup(func() { statWalkHook = nil })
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
