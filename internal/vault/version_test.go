package vault

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
)

func readFile(t *testing.T, v *Vault, rel string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(v.Root(), filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestVersionOf(t *testing.T) {
	re := regexp.MustCompile(`^sha256:[0-9a-f]{16}$`)
	got := VersionOf([]byte("a\n"))
	if !re.MatchString(got) {
		t.Fatalf("VersionOf = %q, want sha256:<16 hex>", got)
	}
	sum := sha256.Sum256([]byte("a\n"))
	if want := "sha256:" + hex.EncodeToString(sum[:])[:16]; got != want {
		t.Errorf("VersionOf = %q, want %q", got, want)
	}
	if VersionOf([]byte("a\n")) != got {
		t.Error("VersionOf is not deterministic")
	}
	if VersionOf([]byte("a\r\n")) == got {
		t.Error("LF and CRLF must give different versions")
	}
	if VersionOf([]byte("\uFEFFa\n")) == got {
		t.Error("a leading BOM must change the version")
	}
	if !re.MatchString(VersionOf(nil)) {
		t.Error("empty content must still give a well-formed version")
	}
}

func TestReadNoteVersioned(t *testing.T) {
	v := newTestVault(t)
	put(t, v, "sub/Deep Note.md", "body\r\n")
	snap, err := v.ReadNoteVersioned("deep note")
	if err != nil {
		t.Fatal(err)
	}
	if snap.Path != "sub/Deep Note.md" {
		t.Errorf("Path = %q, want sub/Deep Note.md", snap.Path)
	}
	if snap.Content != "body\r\n" {
		t.Errorf("Content = %q", snap.Content)
	}
	if want := VersionOf(readFile(t, v, "sub/Deep Note.md")); snap.Version != want {
		t.Errorf("Version = %q, want %q", snap.Version, want)
	}
	if _, err := v.ReadNoteVersioned("nope"); err == nil || !strings.Contains(err.Error(), "note not found: nope") {
		t.Errorf("missing note: err = %v", err)
	}
}

func TestReplaceNote(t *testing.T) {
	v := newTestVault(t)
	put(t, v, "dir/n.md", "old\n")
	cur := VersionOf([]byte("old\n"))

	if _, err := v.ReplaceNote("dir/n", "x", ""); !errors.Is(err, ErrVersionRequired) {
		t.Errorf("no token: err = %v, want ErrVersionRequired", err)
	}
	if _, err := v.ReplaceNote("dir/n", "x", "bogus"); err == nil || !strings.Contains(err.Error(), "invalid expected_version") {
		t.Errorf("bogus token: err = %v", err)
	}
	if _, err := v.ReplaceNote("dir/n", "x", "sha256:0123456789ABCDEF"); err == nil || !strings.Contains(err.Error(), "invalid expected_version") {
		t.Errorf("uppercase token: err = %v", err)
	}
	stale := VersionOf([]byte("something else"))
	_, err := v.ReplaceNote("dir/n", "x", stale)
	var ce *ConflictError
	if !errors.As(err, &ce) {
		t.Fatalf("stale token: err = %v, want *ConflictError", err)
	}
	if ce.Path != "dir/n.md" || ce.Current != cur {
		t.Errorf("conflict = %+v, want path dir/n.md current %s", ce, cur)
	}
	if msg := err.Error(); !strings.Contains(msg, "dir/n.md") || !strings.Contains(msg, cur) || strings.Contains(msg, v.Root()) {
		t.Errorf("conflict message = %q", msg)
	}
	if got := string(readFile(t, v, "dir/n.md")); got != "old\n" {
		t.Fatalf("file changed by a refused replace: %q", got)
	}

	snap, err := v.ReplaceNote("dir/n", "new\n", cur)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(readFile(t, v, "dir/n.md")); got != "new\n" {
		t.Errorf("content = %q", got)
	}
	if snap.Path != "dir/n.md" || snap.Content != "new\n" || snap.Version != VersionOf([]byte("new\n")) {
		t.Errorf("snapshot = %+v", snap)
	}

	if _, err := v.ReplaceNote("dir/missing", "x", cur); err == nil || !strings.Contains(err.Error(), "note not found: dir/missing") {
		t.Errorf("missing note: err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(v.Root(), "dir", "missing.md")); err == nil {
		t.Error("ReplaceNote created a missing note")
	}
}

func TestReplaceAfterExternalEdit(t *testing.T) {
	v := newTestVault(t)
	put(t, v, "n.md", "line one\nline two\n")
	snap, err := v.ReadNoteVersioned("n")
	if err != nil {
		t.Fatal(err)
	}
	human := []byte("line one\r\nline two\r\n") // line endings only
	if err := os.WriteFile(filepath.Join(v.Root(), "n.md"), human, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = v.ReplaceNote("n", "agent text\n", snap.Version)
	var ce *ConflictError
	if !errors.As(err, &ce) {
		t.Fatalf("err = %v, want *ConflictError", err)
	}
	if ce.Current != VersionOf(human) {
		t.Errorf("Current = %s, want %s", ce.Current, VersionOf(human))
	}
	if got := readFile(t, v, "n.md"); string(got) != string(human) {
		t.Errorf("human edit lost: %q", got)
	}
}

// A note deleted after addressing but before the locked read is reported
// by the caller's argument.
func TestReplaceNoteVanishedBeforeLock(t *testing.T) {
	v := newTestVault(t)
	put(t, v, "gone.md", "x")
	writeLockHook = func() { _ = os.Remove(filepath.Join(v.Root(), "gone.md")) }
	t.Cleanup(func() { writeLockHook = nil })
	_, err := v.ReplaceNote("gone", "y", VersionOf([]byte("x")))
	if err == nil || err.Error() != "note not found: gone" {
		t.Errorf("err = %v, want note not found: gone", err)
	}
	if _, err := os.Stat(filepath.Join(v.Root(), "gone.md")); err == nil {
		t.Error("vanished note was recreated")
	}
}

func TestDeleteNote(t *testing.T) {
	v := newTestVault(t)
	put(t, v, "a.md", "keep me")
	if _, err := v.GetOrphanedNotes(); err != nil {
		t.Fatal(err) // builds the index
	}
	if _, err := v.DeleteNote("a", ""); !errors.Is(err, ErrVersionRequired) {
		t.Errorf("no token: err = %v", err)
	}
	if _, err := v.DeleteNote("a", "nope"); err == nil || !strings.Contains(err.Error(), "invalid expected_version") {
		t.Errorf("bad token: err = %v", err)
	}
	var ce *ConflictError
	if _, err := v.DeleteNote("a", VersionOf([]byte("other"))); !errors.As(err, &ce) || ce.Current != VersionOf([]byte("keep me")) {
		t.Errorf("stale token: err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(v.Root(), "a.md")); err != nil {
		t.Fatal("file deleted despite a conflict")
	}
	p, err := v.DeleteNote("a", VersionOf([]byte("keep me")))
	if err != nil {
		t.Fatal(err)
	}
	if p != "a.md" {
		t.Errorf("path = %q, want a.md", p)
	}
	if _, err := os.Stat(filepath.Join(v.Root(), "a.md")); err == nil {
		t.Error("file still exists")
	}
	if _, ok := v.idx.Load().Canonical("a.md"); ok {
		t.Error("deleted note is still indexed")
	}
}

func TestAppendVersionOptional(t *testing.T) {
	v := newTestVault(t)
	put(t, v, "n.md", "first")
	snap, err := v.AppendToNote("n", "second", "")
	if err != nil {
		t.Fatal(err)
	}
	if want := VersionOf(readFile(t, v, "n.md")); snap.Version != want || snap.Content != "first\nsecond" {
		t.Errorf("snapshot = %+v, want version %s", snap, want)
	}
	var ce *ConflictError
	if _, err := v.AppendToNote("n", "x", VersionOf([]byte("first"))); !errors.As(err, &ce) {
		t.Errorf("stale token: err = %v", err)
	}
	if got := string(readFile(t, v, "n.md")); got != "first\nsecond" {
		t.Errorf("file changed by a refused append: %q", got)
	}
	snap, err = v.AppendToNote("n", "third", snap.Version)
	if err != nil {
		t.Fatal(err)
	}
	if want := VersionOf(readFile(t, v, "n.md")); snap.Version != want || snap.Path != "n.md" {
		t.Errorf("snapshot = %+v, want version %s", snap, want)
	}
}

func TestUpdateFrontmatterVersionOptional(t *testing.T) {
	v := newTestVault(t)
	put(t, v, "n.md", "---\nk: 1\n---\nbody\n")
	snap, err := v.UpdateFrontmatter("n", map[string]any{"k": 2}, "")
	if err != nil {
		t.Fatal(err)
	}
	if want := VersionOf(readFile(t, v, "n.md")); snap.Version != want || !strings.Contains(snap.Content, "k: 2") {
		t.Errorf("snapshot = %+v, want version %s", snap, want)
	}
	before := string(readFile(t, v, "n.md"))
	var ce *ConflictError
	if _, err := v.UpdateFrontmatter("n", map[string]any{"k": 3}, VersionOf([]byte("stale"))); !errors.As(err, &ce) {
		t.Errorf("stale token: err = %v", err)
	}
	if got := string(readFile(t, v, "n.md")); got != before {
		t.Errorf("file changed by a refused update: %q", got)
	}
	snap, err = v.UpdateFrontmatter("n", map[string]any{"k": 4}, snap.Version)
	if err != nil {
		t.Fatal(err)
	}
	if want := VersionOf(readFile(t, v, "n.md")); snap.Version != want || !strings.Contains(snap.Content, "k: 4") {
		t.Errorf("snapshot = %+v, want version %s", snap, want)
	}
}

func TestCreateNoteReturnsVersion(t *testing.T) {
	v := newTestVault(t)
	snap, err := v.CreateNote("/folder/new", "body\n", map[string]any{"title": "T"})
	if err != nil {
		t.Fatal(err)
	}
	b := readFile(t, v, "folder/new.md")
	if snap.Path != "folder/new.md" || snap.Content != string(b) || snap.Version != VersionOf(b) {
		t.Errorf("snapshot = %+v, file %q", snap, b)
	}
	if _, err := v.CreateNote(filepath.Join(v.Root(), "abs.md"), "x", nil); !errors.Is(err, ErrAbsolutePath) {
		t.Errorf("absolute path: err = %v, want ErrAbsolutePath", err)
	}
}

func TestWritesWaitForGuard(t *testing.T) {
	v := newTestVault(t)
	v.guard = newWriteGuard(v.Root(), 100*time.Millisecond)
	put(t, v, "n.md", "---\ntags: [old]\n---\nbody #old\n")
	put(t, v, "m.md", "#old here\n")
	tok := VersionOf([]byte("---\ntags: [old]\n---\nbody #old\n"))

	unlock, err := v.guard.lock()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(unlock)

	if _, err := v.CreateNote("fresh", "x", nil); !errors.Is(err, ErrBusy) {
		t.Errorf("CreateNote: err = %v, want ErrBusy", err)
	}
	if _, err := os.Stat(filepath.Join(v.Root(), "fresh.md")); err == nil {
		t.Error("CreateNote wrote while the guard was held")
	}
	if _, err := v.AppendToNote("n", "x", ""); !errors.Is(err, ErrBusy) {
		t.Errorf("AppendToNote: err = %v, want ErrBusy", err)
	}
	if _, err := v.ReplaceNote("n", "x", tok); !errors.Is(err, ErrBusy) {
		t.Errorf("ReplaceNote: err = %v, want ErrBusy", err)
	}
	if _, err := v.UpdateFrontmatter("n", map[string]any{"a": 1}, ""); !errors.Is(err, ErrBusy) {
		t.Errorf("UpdateFrontmatter: err = %v, want ErrBusy", err)
	}
	if _, err := v.DeleteNote("n", tok); !errors.Is(err, ErrBusy) {
		t.Errorf("DeleteNote: err = %v, want ErrBusy", err)
	}
	res, err := v.RenameTag("old", "new")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Renamed) != 0 || len(res.Failed) != 2 {
		t.Fatalf("RenameTag = %+v, want 2 failures", res)
	}
	for _, f := range res.Failed {
		if !strings.Contains(f.Error, "vault is busy") {
			t.Errorf("failure %+v, want vault is busy", f)
		}
	}
	if got := string(readFile(t, v, "n.md")); got != "---\ntags: [old]\n---\nbody #old\n" {
		t.Errorf("n.md changed: %q", got)
	}
	if got := string(readFile(t, v, "m.md")); got != "#old here\n" {
		t.Errorf("m.md changed: %q", got)
	}
}

func TestConcurrentAppendsInProcess(t *testing.T) {
	v := newTestVault(t)
	put(t, v, "log.md", "start\n")
	const goroutines, appends = 2, 100
	var wg sync.WaitGroup
	errs := make(chan error, goroutines*appends)
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < appends; i++ {
				if _, err := v.AppendToNote("log", fmt.Sprintf("g%d-%d\n", g, i), ""); err != nil {
					errs <- err
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	content := string(readFile(t, v, "log.md"))
	for g := 0; g < goroutines; g++ {
		for i := 0; i < appends; i++ {
			line := fmt.Sprintf("\ng%d-%d\n", g, i)
			if n := strings.Count(content, line); n != 1 {
				t.Fatalf("line %q appears %d times", strings.TrimSpace(line), n)
			}
		}
	}
}

func TestReplaceWhileReaderOpenWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows sharing violations only")
	}
	v := newTestVault(t)
	put(t, v, "n.md", "old")
	f, err := os.Open(filepath.Join(v.Root(), "n.md"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	done := make(chan error, 1)
	go func() {
		_, err := v.ReplaceNote("n", "new", VersionOf([]byte("old")))
		done <- err
	}()
	time.Sleep(100 * time.Millisecond)
	f.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ReplaceNote with a reader open: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("ReplaceNote did not return")
	}
	if got := string(readFile(t, v, "n.md")); got != "new" {
		t.Errorf("content = %q", got)
	}
}

// retarget points the symlink link at target: atomically by rename where
// the OS allows it, else (Windows, over a directory link) remove and rename.
func retarget(t *testing.T, link, target string) {
	t.Helper()
	tmp := link + ".new"
	if err := os.Symlink(target, tmp); err != nil {
		t.Errorf("symlink: %v", err)
		return
	}
	if err := os.Rename(tmp, link); err != nil {
		if err := os.Remove(link); err != nil {
			t.Errorf("remove: %v", err)
		}
		if err := os.Rename(tmp, link); err != nil {
			t.Errorf("rename: %v", err)
		}
	}
}

// A symlinked note retargeted while delete_note waits for the guard: the
// version is checked against the new target, so only that file may go.
func TestDeleteNoteResolvesUnderGuard(t *testing.T) {
	v := newTestVault(t)
	put(t, v, "a.md", "A")
	put(t, v, "b.md", "B")
	link := filepath.Join(v.Root(), "n.md")
	mustSymlink(t, "a.md", link)
	writeLockHook = func() { retarget(t, link, "b.md") }
	t.Cleanup(func() { writeLockHook = nil })

	_, err := v.DeleteNote("n.md", VersionOf([]byte("B")))
	var ce *ConflictError
	if err != nil && !errors.As(err, &ce) {
		t.Fatalf("err = %v, want nil or a ConflictError", err)
	}
	if _, serr := os.Stat(filepath.Join(v.Root(), "a.md")); serr != nil {
		t.Fatalf("a.md was deleted although b's version was checked: %v", serr)
	}
	if err == nil {
		if _, serr := os.Stat(filepath.Join(v.Root(), "b.md")); !errors.Is(serr, os.ErrNotExist) {
			t.Errorf("delete succeeded but b.md (the checked file) remains: %v", serr)
		}
	}
}

// A symlinked folder retargeted while create_note waits for the guard: the
// note is created where the folder points once the guard is held.
func TestCreateNoteResolvesUnderGuard(t *testing.T) {
	v := newTestVault(t)
	for _, d := range []string{"x", "y"} {
		if err := os.Mkdir(filepath.Join(v.Root(), d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(v.Root(), "d")
	mustSymlink(t, "x", link)
	writeLockHook = func() { retarget(t, link, "y") }
	t.Cleanup(func() { writeLockHook = nil })

	if _, err := v.CreateNote("d/n.md", "c", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(v.Root(), "x", "n.md")); err == nil {
		t.Error("note created in the folder resolved before the guard was taken")
	}
	if _, err := os.Stat(filepath.Join(v.Root(), "y", "n.md")); err != nil {
		t.Errorf("note not created in the folder the link points to under the guard: %v", err)
	}
}

// Documented behaviour (README, Security): delete_note on a symlinked note
// deletes the target file and leaves the link, now dangling.
func TestDeleteNoteThroughSymlinkDeletesTarget(t *testing.T) {
	v := newTestVault(t)
	put(t, v, "a.md", "A")
	link := filepath.Join(v.Root(), "n.md")
	mustSymlink(t, "a.md", link)
	if _, err := v.DeleteNote("n.md", VersionOf([]byte("A"))); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(v.Root(), "a.md")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("target a.md still exists: %v", err)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("link n.md was removed or replaced: %v", err)
	}
}

// update_frontmatter on a note that starts with a BOM keeps it, once.
func TestUpdateFrontmatterKeepsBOM(t *testing.T) {
	const bom = "\ufeff"
	v := newTestVault(t)
	writeRaw(t, v, "A.md", bom+"---\ntitle: T\n---\nBody\n")
	writeRaw(t, v, "B.md", bom+"Body only\n")
	for _, name := range []string{"A.md", "B.md"} {
		if _, err := v.UpdateFrontmatter(name, map[string]any{"status": "done"}, ""); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got, err := v.ReadNote(name)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(got, bom+"---\n") || strings.Count(got, bom) != 1 || !strings.Contains(got, "status: done") {
			t.Errorf("%s = %q, want one leading BOM and the update", name, got)
		}
	}
	fm, err := v.GetFrontmatter("A.md")
	if err != nil || fm["title"] != "T" || fm["status"] != "done" {
		t.Errorf("GetFrontmatter = %v, %v", fm, err)
	}
}

// pinOld sets the file's modification time to a fixed old time and returns it,
// so a later rewrite is visible even on a coarse clock.
func pinOld(t *testing.T, v *Vault, rel string) time.Time {
	t.Helper()
	old := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	if err := os.Chtimes(filepath.Join(v.Root(), filepath.FromSlash(rel)), old, old); err != nil {
		t.Fatal(err)
	}
	return old
}

func modTime(t *testing.T, v *Vault, rel string) time.Time {
	t.Helper()
	info, err := os.Stat(filepath.Join(v.Root(), filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return info.ModTime()
}

func TestUpdateFrontmatterNoOpDoesNotWrite(t *testing.T) {
	v := newTestVault(t)
	content := "---\n# keep me\nz: 1\na: 'two'\n---\nbody\n"
	put(t, v, "n.md", content)
	if _, err := v.Overview(index.Filter{}, 1); err != nil { // builds the index
		t.Fatal(err)
	}
	old := pinOld(t, v, "n.md")
	gen := v.IndexGeneration()
	for name, updates := range map[string]map[string]any{
		"same value":      {"a": "two", "z": 1},
		"null for absent": {"gone": nil},
		"empty updates":   {},
	} {
		snap, err := v.UpdateFrontmatter("n", updates, "")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if snap.Version != VersionOf([]byte(content)) || snap.Content != content {
			t.Errorf("%s: snapshot = %+v, want the current version and content", name, snap)
		}
		if got := string(readFile(t, v, "n.md")); got != content {
			t.Errorf("%s: file changed: %q", name, got)
		}
		if mt := modTime(t, v, "n.md"); !mt.Equal(old) {
			t.Errorf("%s: modification time moved from %v to %v: the file was rewritten", name, old, mt)
		}
		if g := v.IndexGeneration(); g != gen {
			t.Errorf("%s: index generation moved from %d to %d", name, gen, g)
		}
	}
	// A real change still writes.
	if _, err := v.UpdateFrontmatter("n", map[string]any{"a": "three"}, ""); err != nil {
		t.Fatal(err)
	}
	if got := string(readFile(t, v, "n.md")); got != "---\n# keep me\nz: 1\na: three\n---\nbody\n" {
		t.Errorf("file = %q", got)
	}
	if mt := modTime(t, v, "n.md"); mt.Equal(old) {
		t.Error("a real change did not write")
	}
}

func TestAppendEmptyContentDoesNotWrite(t *testing.T) {
	v := newTestVault(t)
	put(t, v, "n.md", "no newline at the end")
	old := pinOld(t, v, "n.md")
	snap, err := v.AppendToNote("n", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if snap.Version != VersionOf([]byte("no newline at the end")) {
		t.Errorf("version = %s", snap.Version)
	}
	if got := string(readFile(t, v, "n.md")); got != "no newline at the end" {
		t.Errorf("file = %q", got)
	}
	if mt := modTime(t, v, "n.md"); !mt.Equal(old) {
		t.Errorf("modification time moved: the file was rewritten")
	}
	// A stale token is still refused on a no-op.
	var ce *ConflictError
	if _, err := v.AppendToNote("n", "", VersionOf([]byte("stale"))); !errors.As(err, &ce) {
		t.Errorf("stale token on a no-op: err = %v", err)
	}
}

func TestCreateNoteFrontmatterMergeKeepsOwn(t *testing.T) {
	v := newTestVault(t)
	snap, err := v.CreateNote("n", "---\n# mine\nzeta: 'z'\nalpha: 1\n---\nbody\n", map[string]any{"alpha": 2, "new": "x"})
	if err != nil {
		t.Fatal(err)
	}
	want := "---\n# mine\nzeta: 'z'\nalpha: 2\nnew: x\n---\nbody\n"
	if got := string(readFile(t, v, "n.md")); got != want || snap.Content != want {
		t.Errorf("file = %q, want %q", got, want)
	}
}
