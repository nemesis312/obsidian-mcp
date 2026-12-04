package vault

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestReadOnlyFoldedSpellings is the security review's table: the folder
// the setting names exists on disk, and a differently folded spelling must
// not reach it. On a file system that folds (APFS, NTFS) the spelling is
// the same folder and the writes are refused by identity; elsewhere the
// folded name key refuses them (over-matching a case-sensitive file system
// is the safe side). Either way nothing may change.
func TestReadOnlyFoldedSpellings(t *testing.T) {
	cases := []struct{ name, setting, disk, spell string }{
		{"long s", "sources", "sources", "ſources"},
		{"long s and capitals", "Sources", "sources", "ſOURCES"},
		{"sharp s", "strasse", "strasse", "straße"},
		{"sharp s setting", "straße", "straße", "STRASSE"},
		{"ligature", "raw/ff", "raw/ff", "raw/ﬀ"},
		{"final sigma", "σ", "σ", "ς"},
		{"capital sigma", "σ", "σ", "Σ"},
		{"nfd", "Café", "Café", "Café"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			v, err := New(root, WithReadOnlyFolders([]string{c.setting}))
			if err != nil {
				t.Fatal(err)
			}
			put(t, v, c.disk+"/a.md", "# A\n")
			put(t, v, "notes/x.md", "# X\n")
			before := snapshotDir(t, filepath.Join(root, filepath.FromSlash(c.disk)))

			if !v.IsReadOnly(c.spell+"/new.md") || !v.IsReadOnly(c.spell) {
				t.Errorf("IsReadOnly(%q) = false", c.spell)
			}
			_, err = v.CreateNote(c.spell+"/new.md", "INJECTED", nil)
			wantReadOnly(t, v, "create", err)
			_, err = v.MoveNote(context.Background(), "notes/x.md", c.spell+"/moved.md", "", false)
			wantReadOnly(t, v, "move into", err)

			// The note is reachable through the spelling only where the file
			// system folds; there the refusal must be the read-only one.
			_, err = v.AppendToNote(c.spell+"/a.md", "INJECTED", "")
			if err == nil {
				t.Error("append through a folded spelling succeeded")
			} else if _, serr := os.Stat(filepath.Join(root, filepath.FromSlash(c.spell), "a.md")); serr == nil {
				wantReadOnly(t, v, "append", err)
			}

			if after := snapshotDir(t, filepath.Join(root, filepath.FromSlash(c.disk))); after != before {
				t.Errorf("the read-only folder changed:\nbefore %s\nafter  %s", before, after)
			}
			if get(t, v, "notes/x.md") != "# X\n" {
				t.Error("the source note was moved or changed")
			}
		})
	}
}

// snapshotDir lists a folder's files and contents, for before/after
// comparisons.
func snapshotDir(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		b.WriteString(filepath.ToSlash(rel))
		if !d.IsDir() {
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			b.WriteString("=" + string(data))
		}
		b.WriteString(";")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestReadOnlyKeyFolds(t *testing.T) {
	same := [][]string{
		{"sources", "ſources", "SOURCES"},
		{"strasse", "straße", "STRASSE"},
		{"ff", "ﬀ", "FF"},
		{"σ", "ς", "Σ"},
		{"café", "café", "CAFÉ"},
	}
	for _, g := range same {
		want := readOnlyKey(g[0])
		for _, s := range g[1:] {
			if got := readOnlyKey(s); got != want {
				t.Errorf("readOnlyKey(%q) = %q, readOnlyKey(%q) = %q; want equal", s, got, g[0], want)
			}
		}
	}
	if readOnlyKey("raw") == readOnlyKey("raw2") || readOnlyKey("raw") == readOnlyKey("rawx") {
		t.Error("readOnlyKey must keep different names apart")
	}
}

// TestReadOnlyMatcherByIdentity: a spelling the name key does not know is
// still the folder when the file system says it is (a symlink here; an
// 8.3 name or a folding spelling elsewhere).
func TestReadOnlyMatcherByIdentity(t *testing.T) {
	v := roVault(t, "raw")
	mustSymlink(t, filepath.Join(v.Root(), "raw"), filepath.Join(v.Root(), "alias"))
	m := v.NewReadOnlyMatcher()
	for _, p := range []string{"alias/a.md", "alias/new/deep.md", "alias"} {
		if got := m.Folder(p); got != "raw" {
			t.Errorf("Folder(%q) = %q, want raw", p, got)
		}
		if !v.IsReadOnly(p) {
			t.Errorf("IsReadOnly(%q) = false", p)
		}
	}
	for _, p := range []string{"b.md", "alias2/x.md", ""} {
		if m.IsReadOnly(p) {
			t.Errorf("IsReadOnly(%q) = true", p)
		}
	}
	// The identity is read when the matcher is made: a folder replaced
	// later is seen by a new matcher only.
	if err := os.Rename(filepath.Join(v.Root(), "raw"), filepath.Join(v.Root(), "raw-old")); err != nil {
		t.Skipf("rename: %v", err)
	}
	if err := os.Mkdir(filepath.Join(v.Root(), "raw"), 0o755); err != nil {
		t.Fatal(err)
	}
	if !v.NewReadOnlyMatcher().IsReadOnly("raw/x.md") {
		t.Error("the recreated folder is not read-only by name")
	}
	if v.NewReadOnlyMatcher().IsReadOnly("raw-old/a.md") {
		t.Error("the old folder is no longer the read-only one")
	}
}

// swapSubForLinkToRaw replaces the folder notes/sub with a symlink to raw
// the first time a write is about to start, the way a concurrent local actor
// would between the final check and the write.
func swapSubForLinkToRaw(t *testing.T, v *Vault) {
	t.Helper()
	swapped := false
	preWriteHook = func(string) {
		if swapped {
			return
		}
		swapped = true
		_ = os.RemoveAll(filepath.Join(v.Root(), "notes", "sub"))
		if err := os.Symlink(filepath.Join("..", "raw"), filepath.Join(v.Root(), "notes", "sub")); err != nil {
			t.Errorf("symlink: %v", err)
		}
	}
	t.Cleanup(func() { preWriteHook = nil })
}

func TestReadOnlyFolderSwappedAfterTheCheck(t *testing.T) {
	setup := func(t *testing.T) *Vault {
		v := roVault(t, "raw")
		put(t, v, "notes/sub/q.md", "# Q\n")
		probe := filepath.Join(v.Root(), "probe")
		if err := os.Symlink("raw", probe); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		_ = os.Remove(probe)
		return v
	}
	rawBefore := func(v *Vault) string { return snapshotDir(t, filepath.Join(v.Root(), "raw")) }

	t.Run("append", func(t *testing.T) {
		v := setup(t)
		before := rawBefore(v)
		swapSubForLinkToRaw(t, v)
		_, err := v.AppendToNote("notes/sub/q.md", "PWNED", "")
		if err == nil {
			t.Fatal("append through a swapped folder succeeded")
		}
		wantReadOnly(t, v, "append", err)
		if after := rawBefore(v); after != before {
			t.Errorf("raw changed:\n%s\n%s", before, after)
		}
	})
	t.Run("create", func(t *testing.T) {
		v := setup(t)
		before := rawBefore(v)
		swapSubForLinkToRaw(t, v)
		_, err := v.CreateNote("notes/sub/new.md", "PWNED", nil)
		wantReadOnly(t, v, "create", err)
		if after := rawBefore(v); after != before {
			t.Errorf("raw changed:\n%s\n%s", before, after)
		}
	})
	t.Run("create in a new folder", func(t *testing.T) {
		v := setup(t)
		before := rawBefore(v)
		swapSubForLinkToRaw(t, v)
		_, err := v.CreateNote("notes/sub/deeper/new.md", "PWNED", nil)
		if err == nil {
			t.Fatal("create through a swapped folder succeeded")
		}
		if after := rawBefore(v); after != before {
			t.Errorf("raw changed:\n%s\n%s", before, after)
		}
	})
	t.Run("delete", func(t *testing.T) {
		v := setup(t)
		put(t, v, "raw/q.md", "# Q\n") // the same name as the note below
		before := rawBefore(v)
		swapSubForLinkToRaw(t, v)
		_, err := v.DeleteNote("notes/sub/q.md", VersionOf([]byte("# Q\n")))
		wantReadOnly(t, v, "delete", err)
		if after := rawBefore(v); after != before {
			t.Errorf("raw changed:\n%s\n%s", before, after)
		}
	})
	t.Run("move destination", func(t *testing.T) {
		v := setup(t)
		put(t, v, "notes/m.md", "# M\n")
		before := rawBefore(v)
		swapSubForLinkToRaw(t, v)
		_, err := v.MoveNote(context.Background(), "notes/m.md", "notes/sub/m.md", "", false)
		if err == nil {
			t.Fatal("move through a swapped folder succeeded")
		}
		if after := rawBefore(v); after != before {
			t.Errorf("raw changed:\n%s\n%s", before, after)
		}
		if get(t, v, "notes/m.md") != "# M\n" {
			t.Error("the source note was lost")
		}
	})
}

// TestReadOnlyWriteRolledBackWhenTheFolderMovesAfterward covers the
// detective control: the folder is swapped (or moved into the read-only
// folder) after the pinned write, and the write is undone.
func TestReadOnlyWriteRolledBackWhenTheFolderMovesAfterward(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a folder held open cannot be renamed on Windows")
	}
	for _, mode := range []string{"replaced by a link", "moved into raw"} {
		for _, op := range []string{"append", "create"} {
			t.Run(mode+"/"+op, func(t *testing.T) {
				v := roVault(t, "raw")
				put(t, v, "notes/sub/q.md", "# Q\n")
				moved := filepath.Join(v.Root(), "notes", "sub-moved")
				if mode == "moved into raw" {
					moved = filepath.Join(v.Root(), "raw", "sub")
				}
				hit := false
				postWriteHook = func(string) {
					if hit {
						return
					}
					hit = true
					if err := os.Rename(filepath.Join(v.Root(), "notes", "sub"), moved); err != nil {
						t.Errorf("rename: %v", err)
						return
					}
					if mode == "replaced by a link" {
						if err := os.Symlink(filepath.Join("..", "raw"), filepath.Join(v.Root(), "notes", "sub")); err != nil {
							t.Errorf("symlink: %v", err)
						}
					}
				}
				t.Cleanup(func() { postWriteHook = nil })

				var err error
				if op == "append" {
					_, err = v.AppendToNote("notes/sub/q.md", "PWNED", "")
				} else {
					_, err = v.CreateNote("notes/sub/new.md", "PWNED", nil)
				}
				if err == nil {
					t.Fatal("the write was reported as done although its folder moved")
				}
				if !hit {
					t.Fatal("the post-write hook did not run")
				}
				if b, rerr := os.ReadFile(filepath.Join(moved, "q.md")); rerr != nil || string(b) != "# Q\n" {
					t.Errorf("q.md = %q, %v; want it restored", b, rerr)
				}
				if _, serr := os.Stat(filepath.Join(moved, "new.md")); serr == nil {
					t.Error("the created note was left behind")
				}
				ents, _ := os.ReadDir(moved)
				for _, e := range ents {
					if strings.HasSuffix(e.Name(), ".tmp") {
						t.Errorf("temp file left behind: %s", e.Name())
					}
				}
			})
		}
	}
}

func TestMultipleReadOnlyOptionsAdd(t *testing.T) {
	v, err := New(t.TempDir(), WithReadOnlyFolders([]string{"a"}), WithReadOnlyFolders([]string{"b", "A"}))
	if err != nil {
		t.Fatal(err)
	}
	got := v.ReadOnlyFolders()
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Errorf("ReadOnlyFolders = %q, want [a b]", got)
	}
	if !v.IsReadOnly("a/x.md") || !v.IsReadOnly("b/x.md") {
		t.Error("both options must protect their folders")
	}
	if _, err := New(t.TempDir(), WithReadOnlyFolders([]string{".."}), WithReadOnlyFolders([]string{"b"})); err == nil {
		t.Error("an invalid entry in the first option must still fail New")
	}
	if _, err := New(t.TempDir(), WithReadOnlyFolders([]string{"a"}), WithReadOnlyFolders([]string{".."})); err == nil {
		t.Error("an invalid entry in the second option must fail New")
	}
}

func TestReadOnlyEntryLimits(t *testing.T) {
	var many []string
	for i := 0; i < MaxReadOnlyFolders; i++ {
		many = append(many, "f"+strings.Repeat("x", i%3)+string(rune('a'+i)))
	}
	if _, _, err := NormalizeReadOnly(many, ""); err != nil {
		t.Fatalf("%d entries: %v", len(many), err)
	}
	if MaxReadOnlyFolders != 20 {
		t.Errorf("MaxReadOnlyFolders = %d; it must equal index.MaxExcludeFolders (20)", MaxReadOnlyFolders)
	}
	_, _, err := NormalizeReadOnly(append(many, "one-more"), "")
	if err == nil || !strings.Contains(err.Error(), "maximum is 20") {
		t.Errorf("21 entries: %v, want an error saying the maximum is 20", err)
	}
	if _, err := New(t.TempDir(), WithReadOnlyFolders(many), WithReadOnlyFolders([]string{"one-more"})); err == nil {
		t.Error("21 entries across two options must fail New")
	}
	if _, _, err := NormalizeReadOnly([]string{strings.Repeat("a", 512)}, ""); err != nil {
		t.Errorf("a 512 byte entry: %v", err)
	}
	_, _, err = NormalizeReadOnly([]string{strings.Repeat("a", 513)}, "")
	if err == nil || !strings.Contains(err.Error(), "512") {
		t.Errorf("a 513 byte entry: %v, want an error naming 512", err)
	}
}

func TestReadOnlyWarningsDanglingAndFile(t *testing.T) {
	v := roVault(t, "dangling", "afile", "raw", "missing")
	mustSymlink(t, "nowhere", filepath.Join(v.Root(), "dangling"))
	if err := os.WriteFile(filepath.Join(v.Root(), "afile"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(v.ReadOnlyWarnings(), "\n")
	for _, want := range []string{`"dangling" is a symlink that leads nowhere`, `"afile" is a file`, `"missing" does not exist yet`} {
		if !strings.Contains(joined, want) {
			t.Errorf("warnings %q lack %q", joined, want)
		}
	}
	if strings.Contains(joined, `"raw"`) {
		t.Errorf("a real folder must not warn: %q", joined)
	}
	if strings.Contains(joined, v.root) {
		t.Errorf("warnings leak the root: %q", joined)
	}
}
