package vault

import (
	"context"
	"errors"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/nemesis312/obsidian-mcp/v2/internal/testvault"
)

// fragments is what randomNote draws from: ASCII, CRLF, a BOM, NUL, 2-, 3- and
// 4-byte characters, U+2028, escapes that look like surrogates, and bytes that
// are not valid UTF-8 (only when invalid is true).
var fragments = []string{
	"plain words ", "line one\r\n", "line two\n", "\xef\xbb\xbf", "\x00", "é", "ñ", "日本語", "😀", "👩‍👩‍👧",
	" ", "\\ud800", "<tag> & \"quote\"", "\t", "[[link]]", "# heading\n", "́",
}

var invalidFragments = []string{"\xff", "\xc3", "\xe2\x82", "\xf0\x9f\x98", "\x80\x80\x80", "\xed\xa0\x80"}

func randomNote(rng *rand.Rand, size int, invalid bool) []byte {
	var sb strings.Builder
	for sb.Len() < size {
		if invalid && rng.Intn(6) == 0 {
			sb.WriteString(invalidFragments[rng.Intn(len(invalidFragments))])
			continue
		}
		sb.WriteString(fragments[rng.Intn(len(fragments))])
	}
	return []byte(sb.String())
}

// readAllRanges reads note rel in windows of max bytes, as a caller that
// follows next offsets does, and returns the windows joined, the number of
// reads and the version every read reported.
func readAllRanges(t *testing.T, v *Vault, rel string, max int) (joined []byte, reads int, version string, size int) {
	t.Helper()
	offset := 0
	for {
		snap, sz, more, err := v.ReadNoteRange(context.Background(), rel, offset, max)
		if err != nil {
			t.Fatalf("ReadNoteRange(%s, %d, %d): %v", rel, offset, max, err)
		}
		reads++
		if reads > 1 && (snap.Version != version || sz != size) {
			t.Fatalf("read %d: version %s size %d, want %s %d", reads, snap.Version, sz, version, size)
		}
		version, size = snap.Version, sz
		if len(snap.Content) > max {
			t.Fatalf("window of %d bytes, max %d", len(snap.Content), max)
		}
		if len(snap.Content) == 0 && sz > 0 {
			t.Fatalf("empty window at offset %d of %d: the chain would not advance", offset, sz)
		}
		joined = append(joined, snap.Content...)
		offset += len(snap.Content)
		if more != (offset < sz) {
			t.Fatalf("truncated=%v at offset %d of %d", more, offset, sz)
		}
		if !more {
			return joined, reads, version, size
		}
	}
}

func TestReadNoteRangeReassemblesAnyNote(t *testing.T) {
	v := newTestVault(t)
	rng := rand.New(rand.NewSource(7))
	for i := 0; i < 16; i++ {
		invalid := i%2 == 1
		content := randomNote(rng, 1+rng.Intn(5000), invalid)
		rel := "n" + string(rune('a'+i)) + ".md"
		if err := os.WriteFile(filepath.Join(v.root, rel), content, 0o644); err != nil {
			t.Fatal(err)
		}
		for _, max := range []int{4, 5, 7, 64, 1000, 90000} {
			got, reads, version, size := readAllRanges(t, v, rel, max)
			if string(got) != string(content) {
				t.Fatalf("%s max %d: windows do not rebuild the note (%d bytes read, want %d)", rel, max, len(got), len(content))
			}
			if size != len(content) || version != VersionOf(content) {
				t.Fatalf("%s: size %d version %s, want %d %s", rel, size, version, len(content), VersionOf(content))
			}
			if max >= len(content) && reads != 1 {
				t.Errorf("%s: a window of %d bytes holds the whole %d-byte note but took %d reads", rel, max, len(content), reads)
			}
		}
	}
}

// A window never ends inside a valid character: with valid UTF-8 every window
// is valid UTF-8.
func TestReadNoteRangeCutsOnRuneBoundaries(t *testing.T) {
	v := newTestVault(t)
	rng := rand.New(rand.NewSource(3))
	content := randomNote(rng, 30000, false)
	if err := os.WriteFile(filepath.Join(v.root, "r.md"), content, 0o644); err != nil {
		t.Fatal(err)
	}
	for max := 4; max < 40; max++ {
		for offset := 0; offset < len(content); {
			snap, _, _, err := v.ReadNoteRange(context.Background(), "r.md", offset, max)
			if err != nil {
				t.Fatalf("max %d offset %d: %v", max, offset, err)
			}
			if !utf8.ValidString(snap.Content) {
				t.Fatalf("max %d offset %d: window %q is cut inside a character", max, offset, snap.Content)
			}
			offset += len(snap.Content)
			if offset > 4000 {
				break // the whole chain is covered by the reassembly test; this one is about the cut
			}
		}
	}
}

func TestReadNoteRangeOffsets(t *testing.T) {
	v := newTestVault(t)
	write := func(rel, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(v.root, rel), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("e.md", "")
	write("s.md", "aé😀z") // a=0 é=1-2 😀=3-6 z=7, size 8

	snap, size, more, err := v.ReadNoteRange(context.Background(), "e.md", 0, 100)
	if err != nil || snap.Content != "" || size != 0 || more || snap.Version != VersionOf(nil) {
		t.Errorf("empty note: %+v size %d more %v err %v", snap, size, more, err)
	}
	for _, c := range []struct {
		name, note string
		offset     int
		want       string
	}{
		{"empty note, offset 1", "e.md", 1, "the note is empty (0 bytes)"},
		{"offset at the end", "s.md", 8, "at the end of the note"},
		{"offset past the end", "s.md", 99, "past the end"},
		{"inside é", "s.md", 2, "inside a multi-byte character that starts at byte 1. Use offset 1"},
		{"inside the emoji, 1", "s.md", 4, "starts at byte 3"},
		{"inside the emoji, 3", "s.md", 6, "starts at byte 3"},
		{"negative", "s.md", -1, "must not be negative"},
	} {
		_, _, _, err := v.ReadNoteRange(context.Background(), c.note, c.offset, 100)
		var ae *ArgError
		if !errors.As(err, &ae) || !strings.Contains(ae.Msg, c.want) {
			t.Errorf("%s: err = %v, want an argument error with %q", c.name, err, c.want)
		}
	}
	// Every character start is accepted.
	for _, off := range []int{0, 1, 3, 7} {
		if _, _, _, err := v.ReadNoteRange(context.Background(), "s.md", off, 100); err != nil {
			t.Errorf("offset %d: %v", off, err)
		}
	}
	// Bytes that are not a character are cut and read one by one.
	write("bad.md", "a\x80\x80\x80\x80\x80b")
	for off := 0; off < 7; off++ {
		if _, _, _, err := v.ReadNoteRange(context.Background(), "bad.md", off, 4); err != nil {
			t.Errorf("invalid bytes, offset %d: %v", off, err)
		}
	}
	for _, max := range []int{0, 3, MaxRangeBytes + 1} {
		if _, _, _, err := v.ReadNoteRange(context.Background(), "s.md", 0, max); err == nil {
			t.Errorf("max %d: want an error", max)
		}
	}
}

func TestReadNoteRangeRefusesWhatReadNoteRefuses(t *testing.T) {
	v := newTestVault(t)
	ctx := context.Background()
	if _, _, _, err := v.ReadNoteRange(ctx, "missing.md", 0, 100); err == nil || !strings.Contains(err.Error(), "note not found") {
		t.Errorf("missing: %v", err)
	}
	if err := os.Mkdir(filepath.Join(v.root, "dir.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := v.ReadNoteRange(ctx, "dir.md", 0, 100); err == nil {
		t.Error("a directory: want an error")
	}
	for _, p := range []string{"../x.md", "/etc/passwd", filepath.Join(v.root, "x.md")} {
		_, _, _, err := v.ReadNoteRange(ctx, p, 0, 100)
		if err == nil || strings.Contains(err.Error(), v.root) {
			t.Errorf("%q: err = %v", p, err)
		}
	}
	outside := filepath.Join(t.TempDir(), "secret.md")
	if err := os.WriteFile(outside, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(v.root, "link.md")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	snap, _, _, err := v.ReadNoteRange(ctx, "link.md", 0, 100)
	if err == nil || strings.Contains(snap.Content, "secret") || strings.Contains(err.Error(), "secret") {
		t.Errorf("a symlink out of the vault: content %q err %v", snap.Content, err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := os.WriteFile(filepath.Join(v.root, "c.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := v.ReadNoteRange(cctx, "c.md", 0, 100); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled context: %v", err)
	}
}

// The whole-note version comes from one streaming pass: a 5 MB note is read
// without a 5 MB allocation, and one window costs little. The measured numbers
// are in the log.
func TestReadNoteRangeCostOnBigNote(t *testing.T) {
	v := newTestVault(t)
	var sb strings.Builder
	for i := 0; sb.Len() < 5<<20; i++ {
		sb.WriteString("tk")
		sb.WriteString(strings.Repeat("x", i%7))
		sb.WriteByte(' ')
	}
	content := []byte(sb.String())
	if err := os.WriteFile(filepath.Join(v.root, "big.md"), content, 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, offset := range []int{0, len(content) / 2, len(content) - 10} { // warm the file cache
		if _, _, _, err := v.ReadNoteRange(ctx, "big.md", offset, 90000); err != nil {
			t.Fatal(err)
		}
	}
	const runs = 20
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	start := time.Now()
	for i := 0; i < runs; i++ {
		if _, _, _, err := v.ReadNoteRange(ctx, "big.md", len(content)/2, 90000); err != nil {
			t.Fatal(err)
		}
	}
	per := time.Since(start) / runs
	runtime.ReadMemStats(&after)
	allocPer := (after.TotalAlloc - before.TotalAlloc) / runs

	hashStart := time.Now()
	for i := 0; i < runs; i++ {
		_ = VersionOf(content)
	}
	hash := time.Since(hashStart) / runs
	t.Logf("5 MB note: one window %v, allocating %d bytes; hashing the same bytes in memory takes %v", per, allocPer, hash)

	if allocPer > 1<<20 {
		t.Errorf("a window of a 5 MB note allocated %d bytes: the file must be streamed, not read whole", allocPer)
	}
	limit := testvault.Scale(50 * time.Millisecond)
	if per > limit {
		t.Errorf("one window of a 5 MB note took %v, want under %v", per, limit)
	}
}

// The version and the size describe the bytes that were read, so a note that
// is rewritten between two windows shows a different version in the second.
func TestReadNoteRangeVersionFollowsTheFile(t *testing.T) {
	v := newTestVault(t)
	p := filepath.Join(v.root, "w.md")
	if err := os.WriteFile(p, []byte(strings.Repeat("a", 1000)), 0o644); err != nil {
		t.Fatal(err)
	}
	s1, _, _, err := v.ReadNoteRange(context.Background(), "w.md", 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(strings.Repeat("a", 999)+"b"), 0o644); err != nil {
		t.Fatal(err)
	}
	s2, size, _, err := v.ReadNoteRange(context.Background(), "w.md", 100, 100)
	if err != nil {
		t.Fatal(err)
	}
	if s1.Version == s2.Version || size != 1000 || s2.Version != VersionOf([]byte(strings.Repeat("a", 999)+"b")) {
		t.Errorf("versions %s then %s, size %d", s1.Version, s2.Version, size)
	}
}

// NoteLinkEdges addresses the note and reads both edge lists with one stat walk.
func TestNoteLinkEdgesOneWalk(t *testing.T) {
	v := newTestVault(t)
	for rel, c := range map[string]string{"A.md": "[[B]]", "B.md": "x", "C.md": "[[A]]"} {
		if err := os.WriteFile(filepath.Join(v.root, rel), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, _, err := v.NoteLinkEdges("A"); err != nil { // builds the index
		t.Fatal(err)
	}
	walks := 0
	restore := SetStatWalkHook(func() { walks++ })
	defer restore()
	rel, out, back, err := v.NoteLinkEdges("a") // a bare name, so it is addressed through the index
	if err != nil || rel != "A.md" || len(out) != 1 || out[0].To != "B.md" || len(back) != 1 || back[0].From != "C.md" {
		t.Fatalf("NoteLinkEdges = %q %+v %+v %v", rel, out, back, err)
	}
	if walks != 1 {
		t.Errorf("%d stat walks, want 1", walks)
	}
}
