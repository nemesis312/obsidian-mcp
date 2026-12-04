package vault

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
)

const roNote = "---\ntitle: A\n---\n# A\n\n## Sec\n\nbody [[b]]\n"

// roVault returns a vault with the given read-only folders, a note
// raw/a.md inside the folder "raw" and a note b.md outside it.
func roVault(t *testing.T, folders ...string) *Vault {
	t.Helper()
	v, err := New(t.TempDir(), WithReadOnlyFolders(folders))
	if err != nil {
		t.Fatal(err)
	}
	put(t, v, "raw/a.md", roNote)
	put(t, v, "b.md", "# B\n")
	return v
}

// wantReadOnly fails unless err is a PathViolation with CodePathReadOnly
// whose text names the setting and leaks no vault root.
func wantReadOnly(t *testing.T, v *Vault, what string, err error) {
	t.Helper()
	var pv *PathViolation
	if !errors.As(err, &pv) || pv.Code != CodePathReadOnly {
		t.Fatalf("%s: err = %v, want a path_read_only violation", what, err)
	}
	if !strings.Contains(err.Error(), "--readonly-folders") {
		t.Errorf("%s: %q does not name the setting", what, err)
	}
	for _, root := range []string{v.root, v.rawRoot, filepath.ToSlash(v.root)} {
		if strings.Contains(err.Error(), root) {
			t.Errorf("%s: %q contains the vault root", what, err)
		}
	}
}

func TestNormalizeReadOnly(t *testing.T) {
	ok := []struct {
		name string
		in   []string
		want []string
	}{
		{"plain", []string{"raw"}, []string{"raw"}},
		{"trailing slash", []string{"raw/"}, []string{"raw"}},
		{"dot prefix", []string{"./raw"}, []string{"raw"}},
		{"backslash", []string{`raw\papers`}, []string{"raw/papers"}},
		{"empty segments", []string{"raw//papers/./x/"}, []string{"raw/papers/x"}},
		{"spaces inside", []string{"my raw/sub dir"}, []string{"my raw/sub dir"}},
		{"surrounding spaces", []string{" raw "}, []string{"raw"}},
		{"duplicates collapse", []string{"raw", "RAW", "./raw/", "Raw"}, []string{"raw"}},
		{"nfd and nfc collapse", []string{"Caf\u00e9", "Cafe\u0301"}, []string{"Caf\u00e9"}},
		{"two folders", []string{"raw", "inbox/clips"}, []string{"raw", "inbox/clips"}},
		{"none", nil, []string{}},
	}
	for _, c := range ok {
		t.Run(c.name, func(t *testing.T) {
			got, _, err := NormalizeReadOnly(c.in, "memory")
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}

	bad := []struct{ name, entry, mem string }{
		{"absolute unix", "/abs/raw", "memory"},
		{"absolute windows", "C:/x", "memory"},
		{"drive relative", "C:x", "memory"},
		{"unc", `\\srv\share\x`, "memory"},
		{"dotdot", "..", "memory"},
		{"dotdot deep", "a/../..", "memory"},
		{"dotdot inside", "raw/../x", "memory"},
		{"empty", "", "memory"},
		{"blank", "  ", "memory"},
		{"vault root dot", ".", "memory"},
		{"vault root slash", "/", "memory"},
		{"vault root dot slash", "./", "memory"},
		{"protected git child", ".git/x", "memory"},
		{"protected obsidian", ".obsidian", "memory"},
		{"protected obsidian-mcp", "a/.obsidian-mcp", "memory"},
		{"protected other case", ".GIT", "memory"},
		{"nul", "ra\x00w", "memory"},
		{"trailing dot", "raw.", "memory"},
		{"trailing dot inner", "raw./x", "memory"},
		{"space before slash", "raw /x", "memory"},
		{"trailing space segment", "raw/ /x", "memory"},
		{"alternate data stream", "raw:stream", "memory"},
		{"index allocation", "raw::$INDEX_ALLOCATION", "memory"},
		{"is the memory root", "memory", "memory"},
		{"contains the memory root", "memory", "memory/proj"},
		{"inside the memory root", "memory/proj/raw", "memory"},
		{"memory root other case", "MEMORY", "memory"},
		{"memory root spelled with slashes", "memory/sub", "./memory/"},
	}
	for _, c := range bad {
		t.Run("error "+c.name, func(t *testing.T) {
			_, _, err := NormalizeReadOnly([]string{c.entry}, c.mem)
			if err == nil {
				t.Fatalf("%q: want an error", c.entry)
			}
			if strings.Contains(err.Error(), "/abs") {
				t.Errorf("error echoes an absolute entry: %v", err)
			}
		})
	}

	// An entry that merely shares a prefix with the memory root is fine.
	if _, _, err := NormalizeReadOnly([]string{"memory2"}, "memory"); err != nil {
		t.Errorf("memory2 beside memory: %v", err)
	}
	// An empty memory root means "none configured": no clash check.
	if _, _, err := NormalizeReadOnly([]string{"memory"}, ""); err != nil {
		t.Errorf("empty memory root: %v", err)
	}
}

func TestMissingFolderIsAWarning(t *testing.T) {
	v := roVault(t, "raw", "not-there/yet")
	got := v.ReadOnlyWarnings()
	if len(got) != 1 || !strings.Contains(got[0], "not-there/yet") {
		t.Fatalf("warnings = %q, want one naming not-there/yet", got)
	}
	if strings.Contains(got[0], v.root) {
		t.Errorf("warning leaks the root: %q", got[0])
	}
	// NormalizeReadOnly has no vault to look at, so it cannot warn.
	if _, w, err := NormalizeReadOnly([]string{"raw"}, "memory"); err != nil || len(w) != 0 {
		t.Errorf("NormalizeReadOnly alone: warnings %q err %v", w, err)
	}
}

func TestNewRejectsBadReadOnlyFolders(t *testing.T) {
	if _, err := New(t.TempDir(), WithReadOnlyFolders([]string{"../x"})); err == nil {
		t.Fatal("New must fail on an invalid read-only folder, not ignore it")
	}
	v, err := New(t.TempDir())
	if err != nil || len(v.ReadOnlyFolders()) != 0 {
		t.Fatalf("no option: err %v folders %q", err, v.ReadOnlyFolders())
	}
}

func TestIsReadOnlyWholeSegments(t *testing.T) {
	v := roVault(t, "raw")
	for _, p := range []string{"raw/a.md", "Raw/a.md", "RAW/a.md", "raw/sub/deep/a.md", "./raw/a.md", `raw\a.md`, "raw//a.md", "raw", "raw/"} {
		if !v.IsReadOnly(p) {
			t.Errorf("IsReadOnly(%q) = false, want true", p)
		}
	}
	for _, p := range []string{"raw2/a.md", "rawx/a.md", "a/raw/a.md", "raw.md", "b.md", "", "."} {
		if v.IsReadOnly(p) {
			t.Errorf("IsReadOnly(%q) = true, want false", p)
		}
	}
	nested := roVault(t, "inbox/clips")
	if !nested.IsReadOnly("inbox/clips/x.md") || nested.IsReadOnly("inbox/x.md") || nested.IsReadOnly("inbox/clips2/x.md") {
		t.Error("a nested folder must protect only itself")
	}
	if got := v.ReadOnlyFolders(); !reflect.DeepEqual(got, []string{"raw"}) {
		t.Errorf("ReadOnlyFolders = %q", got)
	}
}

func TestEveryWriteRefusedInReadOnly(t *testing.T) {
	ver := VersionOf([]byte(roNote))
	cases := []struct {
		name string
		call func(v *Vault) error
	}{
		{"CreateNote new", func(v *Vault) error { _, err := v.CreateNote("raw/new/deep.md", "x", nil); return err }},
		{"CreateNote with frontmatter", func(v *Vault) error {
			_, err := v.CreateNote("raw/fresh.md", "x", map[string]any{"a": "b"})
			return err
		}},
		{"CreateNote without extension", func(v *Vault) error { _, err := v.CreateNote("raw/fresh", "x", nil); return err }},
		{"CreateNote other case", func(v *Vault) error { _, err := v.CreateNote("RAW/fresh.md", "x", nil); return err }},
		{"CreateNote dot segments", func(v *Vault) error { _, err := v.CreateNote("./raw/../raw/fresh.md", "x", nil); return err }},
		{"CreateNote backslash", func(v *Vault) error { _, err := v.CreateNote(`raw\fresh.md`, "x", nil); return err }},
		{"AppendToNote", func(v *Vault) error { _, err := v.AppendToNote("raw/a.md", "more", ""); return err }},
		{"AppendToNote by name", func(v *Vault) error { _, err := v.AppendToNote("a", "more", ""); return err }},
		{"ReplaceNote", func(v *Vault) error { _, err := v.ReplaceNote("raw/a.md", "new", ver); return err }},
		{"UpdateFrontmatter", func(v *Vault) error {
			_, err := v.UpdateFrontmatter("raw/a.md", map[string]any{"title": "Z"}, "")
			return err
		}},
		{"EditSection replace", func(v *Vault) error {
			_, err := v.EditSection("raw/a.md", "Sec", SectionReplace, "x", ver)
			return err
		}},
		{"EditSection append", func(v *Vault) error {
			_, err := v.EditSection("raw/a.md", "Sec", SectionAppend, "x", "")
			return err
		}},
		{"EditSection prepend", func(v *Vault) error {
			_, err := v.EditSection("raw/a.md", "Sec", SectionPrepend, "x", "")
			return err
		}},
		{"DeleteNote", func(v *Vault) error { _, err := v.DeleteNote("raw/a.md", ver); return err }},
		{"MoveNote source", func(v *Vault) error {
			_, err := v.MoveNote(context.Background(), "raw/a.md", "moved.md", "", false)
			return err
		}},
		{"writeNoteLocked", func(v *Vault) error {
			// The test holds the guard itself, so the lock file exists
			// whatever the refusal does; take it once before the snapshot.
			unlock, err := v.guard.lock()
			if err != nil {
				return err
			}
			defer unlock()
			return v.writeNoteLocked("raw/a.md", "x")
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v := roVault(t, "raw")
			if c.name == "writeNoteLocked" {
				unlock, err := v.guard.lock()
				if err != nil {
					t.Fatal(err)
				}
				unlock()
			}
			before := snapshotTree(t, v.Root())
			err := c.call(v)
			wantReadOnly(t, v, c.name, err)
			if after := snapshotTree(t, v.Root()); !reflect.DeepEqual(before, after) {
				t.Errorf("a refused write changed the tree:\nbefore %v\nafter  %v", before, after)
			}
		})
	}
}

func TestReadOnlyErrorNamesRelativePathAndFolder(t *testing.T) {
	v := roVault(t, "raw")
	_, err := v.AppendToNote("raw/a.md", "x", "")
	want := `"raw/a.md" is inside read-only folder "raw". Write outside it, or change --readonly-folders.`
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v\nwant %s", err, want)
	}
	// A caller's absolute spelling is refused earlier; the text has no
	// absolute path either.
	_, err = v.AppendToNote(filepath.Join(v.Root(), "raw", "a.md"), "x", "")
	if err == nil || strings.Contains(err.Error(), v.root) {
		t.Fatalf("absolute argument: %v", err)
	}
}

func TestReadOnlyThroughSymlink(t *testing.T) {
	v := roVault(t, "raw")
	mustSymlink(t, filepath.Join(v.Root(), "raw"), filepath.Join(v.Root(), "link"))
	before := get(t, v, "raw/a.md")

	_, err := v.AppendToNote("link/a.md", "x", "")
	wantReadOnly(t, v, "append via link", err)
	_, err = v.CreateNote("link/new.md", "x", nil)
	wantReadOnly(t, v, "create via link", err)
	_, err = v.DeleteNote("link/a.md", VersionOf([]byte(before)))
	wantReadOnly(t, v, "delete via link", err)
	if get(t, v, "raw/a.md") != before {
		t.Error("the note changed")
	}
	if _, err := os.Stat(filepath.Join(v.Root(), "raw", "new.md")); err == nil {
		t.Error("a note was created inside the read-only folder")
	}

	// A symlink inside raw that leaves the vault is refused by the older
	// rule first.
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "x.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustSymlink(t, filepath.Join(outside, "x.md"), filepath.Join(v.Root(), "raw", "esc.md"))
	_, err = v.CreateNote("raw/esc.md", "x", nil)
	var pv *PathViolation
	if !errors.As(err, &pv) || pv.Code != CodePathOutside {
		t.Errorf("symlink out of the vault: %v, want path_outside_vault", err)
	}
}

func TestReadOnlyEntryThatIsASymlink(t *testing.T) {
	// "raw" is a link to "store": both spellings are one folder.
	v, err := New(t.TempDir(), WithReadOnlyFolders([]string{"raw"}))
	if err != nil {
		t.Fatal(err)
	}
	put(t, v, "store/a.md", "# A\n")
	mustSymlink(t, filepath.Join(v.Root(), "store"), filepath.Join(v.Root(), "raw"))
	_, err = v.AppendToNote("store/a.md", "x", "")
	wantReadOnly(t, v, "append through the target of a read-only link", err)
	if get(t, v, "store/a.md") != "# A\n" {
		t.Error("the note changed")
	}
}

func TestReadOnlyRetargetUnderGuard(t *testing.T) {
	v := roVault(t, "raw")
	put(t, v, "open/a.md", "# open\n")
	link := filepath.Join(v.Root(), "link")
	mustSymlink(t, filepath.Join(v.Root(), "open"), link)
	before := get(t, v, "raw/a.md")

	point := func(target string) {
		if err := os.Remove(link); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(v.Root(), target), link); err != nil {
			t.Fatal(err)
		}
	}
	// The hook runs after the call validated link/..., before it takes
	// the guard: the folder now points into raw.
	arm := func() { writeLockHook = func() { point("raw") } }
	t.Cleanup(func() { writeLockHook = nil })

	arm()
	_, err := v.AppendToNote("link/a.md", "x", "")
	wantReadOnly(t, v, "append after retarget", err)
	if get(t, v, "raw/a.md") != before {
		t.Error("the read-only note changed")
	}

	point("open")
	arm()
	_, err = v.CreateNote("link/new2.md", "x", nil)
	wantReadOnly(t, v, "create after retarget", err)
	if _, err := os.Stat(filepath.Join(v.Root(), "raw", "new2.md")); err == nil {
		t.Error("a note was created inside the read-only folder")
	}

	point("open")
	put(t, v, "open/del.md", "# d\n")
	put(t, v, "raw/del.md", "# d\n")
	arm()
	_, err = v.DeleteNote("link/del.md", VersionOf([]byte("# d\n")))
	wantReadOnly(t, v, "delete after retarget", err)
	if get(t, v, "raw/del.md") != "# d\n" {
		t.Error("the read-only note was deleted")
	}
}

func TestReadOnlyCaseAndNormalization(t *testing.T) {
	v := roVault(t, "RAW")
	_, err := v.AppendToNote("raw/a.md", "x", "")
	wantReadOnly(t, v, "RAW setting, raw folder", err)

	// NFD setting, NFC folder: one folder on disk, so macOS and Windows
	// can hold it.
	v2, err := New(t.TempDir(), WithReadOnlyFolders([]string{"Cafe\u0301"}))
	if err != nil {
		t.Fatal(err)
	}
	put(t, v2, "Caf\u00e9/a.md", "# A\n")
	_, err = v2.AppendToNote("Caf\u00e9/a.md", "x", "")
	wantReadOnly(t, v2, "NFD setting, NFC folder", err)
	_, err = v2.CreateNote("Caf\u00e9/b.md", "x", nil)
	wantReadOnly(t, v2, "NFD setting, NFC create", err)
}

func TestReadsUnaffected(t *testing.T) {
	v := roVault(t, "raw")
	put(t, v, "c.md", "see [[a]]\n")
	got, err := v.ReadNote("raw/a.md")
	if err != nil || got != roNote {
		t.Fatalf("ReadNote: %q, %v", got, err)
	}
	if _, err := v.ReadNoteVersioned("raw/a.md"); err != nil {
		t.Errorf("ReadNoteVersioned: %v", err)
	}
	res, err := v.SearchVault("body")
	if err != nil || len(res) != 1 || res[0] != "raw/a.md" {
		t.Errorf("SearchVault = %v, %v", res, err)
	}
	back, err := v.GetBacklinks("raw/a.md")
	if err != nil || len(back) != 1 || back[0].From != "c.md" {
		t.Errorf("GetBacklinks = %v, %v", back, err)
	}
	paths, _, _, err := v.ListNotesPage(index.Filter{}, "", 100)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, p := range paths {
		found = found || p == "raw/a.md"
	}
	if !found {
		t.Errorf("raw/a.md is not in the index: %v", paths)
	}
	// Notes outside the folder stay writable, including a sibling whose
	// name shares the prefix.
	if _, err := v.AppendToNote("b.md", "x", ""); err != nil {
		t.Errorf("write outside the folder: %v", err)
	}
	if _, err := v.CreateNote("raw2/x.md", "x", nil); err != nil {
		t.Errorf("sibling folder with a shared prefix: %v", err)
	}
}

// A read-only folder that does not exist yet is matched by name; HFS+
// ignores some code points in names, so "ra<ZWJ>w" is "raw" there.
func TestReadOnlyIgnorableNotYetExisting(t *testing.T) {
	v, err := New(t.TempDir(), WithReadOnlyFolders([]string{"raw"}))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"ra\u200Dw/new.md", "RA\u200Cw/x/y.md", "\uFEFFraw/a.md", "raw\u202E/a.md"} {
		if !v.IsReadOnly(p) {
			t.Errorf("IsReadOnly(%q) = false, want true", p)
		}
		_, err := v.CreateNote(p, "x", nil)
		wantReadOnly(t, v, "CreateNote "+p, err)
	}
	for _, p := range []string{"raw2/a.md", "ra\u200Dw2/a.md", "rxaw/a.md", "b.md"} {
		if v.IsReadOnly(p) {
			t.Errorf("IsReadOnly(%q) = true, want false", p)
		}
	}
}

// A configured name with an ignorable code point folds the same way.
func TestReadOnlyEntryWithIgnorable(t *testing.T) {
	v, err := New(t.TempDir(), WithReadOnlyFolders([]string{"ra\u200Dw"}))
	if err != nil {
		t.Fatal(err)
	}
	if !v.IsReadOnly("raw/a.md") || !v.IsReadOnly("ra\u200Dw/a.md") {
		t.Error("both spellings must be read-only")
	}
}
