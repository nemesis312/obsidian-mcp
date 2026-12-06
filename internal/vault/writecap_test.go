package vault

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/testvault"
)

// sparseNote writes prefix at the start of rel and extends the file to size
// bytes without storing them (the rest reads as NUL bytes).
func sparseNote(t *testing.T, v *Vault, rel, prefix string, size int64) {
	t.Helper()
	p := filepath.Join(v.Root(), filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(prefix); err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(size); err != nil {
		t.Fatal(err)
	}
}

func sizeOf(t *testing.T, v *Vault, rel string) int64 {
	t.Helper()
	info, err := os.Stat(filepath.Join(v.Root(), filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return info.Size()
}

// wantTooBig checks err is the refusal of an oversize write: it names the
// limit, and the file is the size it was.
func wantTooBig(t *testing.T, err error, v *Vault, rel string, size int64) {
	t.Helper()
	var ae *ArgError
	if err == nil || !errors.As(err, &ae) {
		t.Fatalf("err = %v, want an argument error", err)
	}
	for _, want := range []string{"67108864", "64 MiB", "unchanged"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}
	if got := sizeOf(t, v, rel); got != size {
		t.Errorf("%s is %d bytes, was %d: the refused write changed it", rel, got, size)
	}
}

func TestWritesRefuseAResultOverTheLimit(t *testing.T) {
	v := newTestVault(t)
	const size = MaxNoteBytes - 5
	sparseNote(t, v, "big.md", "# H\n", size)

	_, err := v.AppendToNote("big.md", strings.Repeat("x", 100), "")
	wantTooBig(t, err, v, "big.md", size)

	_, err = v.EditSection("big.md", "H", SectionAppend, strings.Repeat("x", 100), "")
	wantTooBig(t, err, v, "big.md", size)

	_, err = v.UpdateFrontmatter("big.md", map[string]any{"status": "draft"}, "")
	wantTooBig(t, err, v, "big.md", size)

	// A small append that fits is still written.
	if _, err := v.AppendToNote("big.md", "x", ""); err != nil {
		t.Fatalf("an append that fits: %v", err)
	}
}

func TestReplaceAndCreateRefuseAnOversizeResult(t *testing.T) {
	v := newTestVault(t)
	put(t, v, "n.md", "small")
	snap, err := v.ReadNoteVersioned("n.md")
	if err != nil {
		t.Fatal(err)
	}
	huge := strings.Repeat("x", MaxNoteBytes+1)
	_, err = v.ReplaceNote("n.md", huge, snap.Version)
	wantTooBig(t, err, v, "n.md", 5)

	_, err = v.CreateNote("new.md", huge, nil)
	var ae *ArgError
	if !errors.As(err, &ae) || !strings.Contains(err.Error(), "64 MiB") {
		t.Fatalf("create: err = %v", err)
	}
	if _, serr := os.Stat(filepath.Join(v.Root(), "new.md")); !os.IsNotExist(serr) {
		t.Errorf("a refused create left a file: %v", serr)
	}
	// Frontmatter that pushes the note over the limit counts too.
	_, err = v.CreateNote("fm.md", strings.Repeat("x", MaxNoteBytes), map[string]any{"a": "b"})
	if !errors.As(err, &ae) {
		t.Fatalf("create with frontmatter: err = %v", err)
	}
}

func TestRenameTagBoundsReadsAndWrites(t *testing.T) {
	testvault.SkipIfShort(t, "renames tags across 64 MiB sparse notes")
	v := newTestVault(t)
	put(t, v, "ok.md", "#old\n")
	// Over the limit: never read whole.
	sparseNote(t, v, "huge.md", "#old\n", MaxNoteBytes+1)
	// Within the limit, but the rename would push it over.
	sparseNote(t, v, "edge.md", strings.Repeat("#old ", 50), MaxNoteBytes-10)

	res, err := v.RenameTag("old", "a-much-longer-tag-name")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Renamed) != 1 || res.Renamed[0] != "ok.md" {
		t.Errorf("renamed = %v, want only ok.md", res.Renamed)
	}
	failed := map[string]string{}
	for _, f := range res.Failed {
		failed[f.Path] = f.Error
	}
	for _, p := range []string{"huge.md", "edge.md"} {
		if !strings.Contains(failed[p], "64 MiB") && !strings.Contains(failed[p], "67108864") {
			t.Errorf("%s: failure %q does not name the limit", p, failed[p])
		}
	}
	if sizeOf(t, v, "huge.md") != MaxNoteBytes+1 || sizeOf(t, v, "edge.md") != MaxNoteBytes-10 {
		t.Error("a refused note was modified")
	}
}

func TestFrontmatterTheReadSideRefusesIsNotWritten(t *testing.T) {
	v := newTestVault(t)
	put(t, v, "n.md", "---\ntitle: a\n---\nbody\n")
	before := get(t, v, "n.md")
	_, err := v.UpdateFrontmatter("n.md", map[string]any{"<<": "str"}, "")
	if err == nil || !strings.Contains(err.Error(), "nothing was written") {
		t.Fatalf("err = %v", err)
	}
	if got := get(t, v, "n.md"); got != before {
		t.Errorf("a refused update changed the file: %q", got)
	}
	_, err = v.CreateNote("c.md", "body", map[string]any{"<<": "str"})
	if err == nil {
		t.Fatal("create: want an error")
	}
	if _, serr := os.Stat(filepath.Join(v.Root(), "c.md")); !os.IsNotExist(serr) {
		t.Errorf("a refused create left a file: %v", serr)
	}
}

func TestWritesRefuseAReadOnlyNote(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("permissions are not enforced here")
	}
	v := newTestVault(t)
	put(t, v, "ro.md", "# H\nbody\n")
	p := filepath.Join(v.Root(), "ro.md")
	if err := os.Chmod(p, 0o444); err != nil {
		t.Fatal(err)
	}
	_, err := v.AppendToNote("ro.md", "more", "")
	var ae *ArgError
	if !errors.As(err, &ae) || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("append: err = %v, want a read-only refusal", err)
	}
	if _, err := v.EditSection("ro.md", "H", SectionAppend, "more", ""); err == nil {
		t.Error("edit_section changed a read-only note")
	}
	if _, err := v.UpdateFrontmatter("ro.md", map[string]any{"a": "b"}, ""); err == nil {
		t.Error("update_frontmatter changed a read-only note")
	}
	if got := get(t, v, "ro.md"); got != "# H\nbody\n" {
		t.Errorf("a refused write changed the note: %q", got)
	}
	info, err := os.Stat(p)
	if err != nil || info.Mode().Perm() != 0o444 {
		t.Errorf("mode = %v, %v: want it left at 0444", info.Mode().Perm(), err)
	}
	// Once writable again, the write goes through.
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := v.AppendToNote("ro.md", "more", ""); err != nil {
		t.Errorf("append after chmod u+w: %v", err)
	}
}

func TestMoveBoundsLinkerReadsAndRewrites(t *testing.T) {
	v := newTestVault(t)
	put(t, v, "Old.md", "# H\nbody\n")
	long := strings.Repeat("n", 200)
	// A linker already over the limit is never read whole: it is reported.
	sparseNote(t, v, "huge.md", "[[Old]]\n", MaxNoteBytes+1)
	put(t, v, "small.md", "[[Old]]\n")
	// A linker whose rewrite would pass the limit makes the move refuse.
	sparseNote(t, v, "edge.md", "[[Old]]\n", MaxNoteBytes-50)

	_, err := v.MoveNote(context.Background(), "Old", "arch/"+long, "", false)
	if err == nil || !strings.Contains(err.Error(), "edge.md") || !strings.Contains(err.Error(), "64 MiB") {
		t.Fatalf("err = %v, want a refusal naming edge.md and the limit", err)
	}
	if sizeOf(t, v, "edge.md") != MaxNoteBytes-50 {
		t.Error("a refused linker was modified")
	}
	if _, serr := os.Stat(filepath.Join(v.Root(), "Old.md")); serr != nil {
		t.Errorf("the refused move still moved the note: %v", serr)
	}

	if err := os.Remove(filepath.Join(v.Root(), "edge.md")); err != nil {
		t.Fatal(err)
	}
	res, err := v.MoveNote(context.Background(), "Old", "arch/"+long, "", false)
	if err != nil {
		t.Fatal(err)
	}
	var got string
	for _, f := range res.Failed {
		if f.Path == "huge.md" {
			got = f.Error
		}
	}
	if !strings.Contains(got, "64 MiB") {
		t.Errorf("huge.md failure %q does not name the limit (failed: %v)", got, res.Failed)
	}
	if sizeOf(t, v, "huge.md") != MaxNoteBytes+1 {
		t.Error("an oversize linker was modified")
	}
	if s := get(t, v, "small.md"); !strings.Contains(s, long) {
		t.Errorf("small.md was not rewritten: %q", s)
	}
}
