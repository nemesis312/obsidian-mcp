package vault

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
	"github.com/nemesis312/obsidian-mcp/v2/internal/testvault"
)

// sparse creates a file of size bytes that holds head at its start and zeros
// (a hole, so no disk is used) after it.
func sparse(t *testing.T, v *Vault, rel, head string, size int64) {
	t.Helper()
	p := filepath.Join(v.root, rel)
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(head); err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(size); err != nil {
		t.Fatal(err)
	}
}

func allocDuring(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// The frontmatter of a huge note is read from its head: memory does not follow
// the size of the note. The same holds for the pass that gives the metadata
// tool the version and the head.
func TestFrontmatterReadsAreBoundedOnHugeNotes(t *testing.T) {
	v := newTestVault(t)
	head := "---\ntitle: Big\ntags: [a]\n---\n# Body\n"
	sparse(t, v, "huge.md", head, 1<<30) // 1 GiB, sparse
	var fm map[string]any
	alloc := allocDuring(func() {
		var err error
		fm, err = v.GetFrontmatter("huge.md")
		if err != nil {
			t.Fatal(err)
		}
	})
	if fm["title"] != "Big" {
		t.Errorf("frontmatter = %v", fm)
	}
	t.Logf("GetFrontmatter on a 1 GiB note allocated %d bytes", alloc)
	if alloc > 3<<20 {
		t.Errorf("GetFrontmatter allocated %d bytes on a 1 GiB note, want under 3 MB", alloc)
	}

	sparse(t, v, "big.md", head, MaxNoteBytes) // the largest note that is read
	var size int
	var content string
	alloc = allocDuring(func() {
		snap, sz, _, err := v.ReadNoteRange(context.Background(), "big.md", 0, FrontmatterHeadBytes)
		if err != nil {
			t.Fatal(err)
		}
		size, content = sz, snap.Content
	})
	if size != MaxNoteBytes || !strings.HasPrefix(content, head) {
		t.Errorf("size %d, head %.20q", size, content)
	}
	t.Logf("a metadata pass on a %d MiB note allocated %d bytes", MaxNoteBytes>>20, alloc)
	if alloc > 3<<20 {
		t.Errorf("the metadata pass allocated %d bytes on a %d MiB note, want under 3 MB", alloc, MaxNoteBytes>>20)
	}
}

// A frontmatter that does not close inside the head is reported as such, not
// parsed as a truncated block; a frontmatter that closes there is read.
func TestFrontmatterHeadUnterminated(t *testing.T) {
	v := newTestVault(t)
	writeRaw(t, v, "open.md", "---\n"+strings.Repeat("k: v\n", FrontmatterHeadBytes/5)+"not closed\n")
	_, err := v.GetFrontmatter("open.md")
	if err == nil || !strings.Contains(err.Error(), "frontmatter too large or not closed") {
		t.Errorf("err = %v", err)
	}
	// An unclosed block in a short note keeps the parser's own message.
	writeRaw(t, v, "short.md", "---\ntitle: x\n")
	if _, err := v.GetFrontmatter("short.md"); err == nil || !strings.Contains(err.Error(), "unclosed") {
		t.Errorf("short unclosed: %v", err)
	}
	// A frontmatter of the largest accepted size, followed by a long body.
	fm := "---\npad: " + strings.Repeat("a", markdown.MaxFrontmatterBytes-20) + "\n---\n"
	writeRaw(t, v, "edge.md", fm+strings.Repeat("body\n", 100000))
	got, err := v.GetFrontmatter("edge.md")
	if err != nil || len(got["pad"].(string)) != markdown.MaxFrontmatterBytes-20 {
		t.Errorf("edge: %d %v", len(got), err)
	}
	// No frontmatter in a note longer than the head.
	writeRaw(t, v, "plain.md", strings.Repeat("text\n", FrontmatterHeadBytes))
	if got, err := v.GetFrontmatter("plain.md"); err != nil || len(got) != 0 {
		t.Errorf("plain: %v %v", got, err)
	}
}

// Both sides of the size limit, with sparse files.
func TestReadNoteRangeSizeLimit(t *testing.T) {
	v := newTestVault(t)
	ctx := context.Background()
	sparse(t, v, "max.md", "start", MaxNoteBytes)
	start := time.Now()
	snap, size, truncated, err := v.ReadNoteRange(ctx, "max.md", MaxNoteBytes-10, 90000)
	t.Logf("a note of exactly %d bytes: one call took %v", MaxNoteBytes, time.Since(start))
	if err != nil || size != MaxNoteBytes || truncated || len(snap.Content) != 10 {
		t.Fatalf("at the limit: size %d truncated %v len %d err %v", size, truncated, len(snap.Content), err)
	}
	// Every offset the tool can hand out is accepted, the last included.
	if _, _, _, err := v.ReadNoteRange(ctx, "max.md", MaxNoteBytes-1, 90000); err != nil {
		t.Errorf("the last offset: %v", err)
	}

	sparse(t, v, "over.md", "start", MaxNoteBytes+1)
	start = time.Now()
	_, _, _, err = v.ReadNoteRange(ctx, "over.md", 0, 90000)
	if err == nil {
		t.Fatal("a note over the limit must be refused")
	}
	for _, want := range []string{"67108865 bytes", "67108864 bytes", "64 MiB", "get_frontmatter"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error must name %q: %v", want, err)
		}
	}
	if d := time.Since(start); d > testvault.Scale(50*time.Millisecond) {
		t.Errorf("a note over the limit must be refused without reading it (took %v)", d)
	}
	sparse(t, v, "gib3.md", "", 3<<30)
	if _, _, _, err := v.ReadNoteRange(ctx, "gib3.md", 2147483647, 90000); err == nil || !strings.Contains(err.Error(), "3221225472 bytes") {
		t.Errorf("3 GiB note: %v", err)
	}
}

// The version is that of the bytes read in the same pass, even when the file
// is rewritten (same size, other bytes) after the note was addressed.
func TestReadNoteRangeVersionIsOfTheBytesRead(t *testing.T) {
	v := newTestVault(t)
	old := strings.Repeat("a", 200000)
	next := strings.Repeat("b", 200000)
	writeRaw(t, v, "w.md", old)
	restore := setReadNoteHook(func() { writeRaw(t, v, "w.md", next) })
	defer restore()
	snap, size, _, err := v.ReadNoteRange(context.Background(), "w.md", 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Content != next[:100] || size != len(next) {
		t.Errorf("content %.10q size %d: not the rewritten note", snap.Content, size)
	}
	if want := VersionOf([]byte(next)); snap.Version != want {
		t.Errorf("version %s is not the version of the bytes read (%s)", snap.Version, want)
	}
}

// A note that changes size while it is read is read again once; one that does
// so twice is an error that says so.
func TestReadNoteRangeChangedWhileRead(t *testing.T) {
	v := newTestVault(t)
	writeRaw(t, v, "w.md", strings.Repeat("a", 1000))
	appendTo := func() {
		f, err := os.OpenFile(filepath.Join(v.root, "w.md"), os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Error(err)
			return
		}
		defer f.Close()
		_, _ = f.WriteString("more")
	}

	calls := 0
	restore := setAfterStreamHook(func() {
		calls++
		if calls == 1 {
			appendTo()
		}
	})
	snap, size, _, err := v.ReadNoteRange(context.Background(), "w.md", 0, 100)
	restore()
	if err != nil || size != 1004 || snap.Version != VersionOf([]byte(strings.Repeat("a", 1000)+"more")) {
		t.Errorf("one change: size %d err %v version %s", size, err, snap.Version)
	}
	if calls != 2 {
		t.Errorf("the note must be read twice, was read %d times", calls)
	}

	restore = setAfterStreamHook(appendTo)
	_, _, _, err = v.ReadNoteRange(context.Background(), "w.md", 0, 100)
	restore()
	if err == nil || !strings.Contains(err.Error(), "changed while it was being read") {
		t.Errorf("a note that keeps changing: %v", err)
	}
}

func setReadNoteHook(f func()) (restore func()) {
	prev := readNoteHook.get()
	readNoteHook.set(f)
	return func() { readNoteHook.set(prev) }
}

func setAfterStreamHook(f func()) (restore func()) {
	prev := readNoteAfterStreamHook.get()
	readNoteAfterStreamHook.set(f)
	return func() { readNoteAfterStreamHook.set(prev) }
}
