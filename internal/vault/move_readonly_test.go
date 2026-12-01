package vault

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// A vault with a read-only folder "raw", a writable note old/b.md and a
// writable linker w.md that names it by path (a link that must be rewritten
// when old/b.md moves).
func moveROVault(t *testing.T) *Vault {
	t.Helper()
	v := roVault(t, "raw")
	put(t, v, "old/b.md", "# moved\n")
	put(t, v, "w.md", "see [[old/b]]\n")
	return v
}

func TestMoveOutOfAndIntoReadOnlyRefused(t *testing.T) {
	cases := []struct{ name, src, dst string }{
		{"out of", "raw/a.md", "c.md"},
		{"into", "b.md", "raw/new.md"},
		{"into, other case", "b.md", "RAW/new.md"},
		{"into, new subfolder", "b.md", "raw/sub/deep/new.md"},
		{"into, dot spelling", "b.md", "./raw/new.md"},
		{"into, backslash", "b.md", `raw\new.md`},
	}
	for _, c := range cases {
		for _, dry := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s dry=%v", c.name, dry), func(t *testing.T) {
				v := moveROVault(t)
				before := snapshotTree(t, v.Root())
				_, err := v.MoveNote(context.Background(), c.src, c.dst, "", dry)
				wantReadOnly(t, v, c.name, err)
				if got := snapshotTree(t, v.Root()); !reflect.DeepEqual(got, before) {
					t.Errorf("the vault changed:\nbefore %v\nafter  %v", before, got)
				}
			})
		}
	}
}

func TestMoveCaseOnlyRenameInsideReadOnlyRefused(t *testing.T) {
	for _, dry := range []bool{true, false} {
		v := roVault(t, "raw")
		before := snapshotTree(t, v.Root())
		_, err := v.MoveNote(context.Background(), "raw/a.md", "raw/A.md", "", dry)
		wantReadOnly(t, v, "case-only rename", err)
		if got := snapshotTree(t, v.Root()); !reflect.DeepEqual(got, before) {
			t.Errorf("dry=%v: the vault changed", dry)
		}
	}
}

func TestMoveReportsReadOnlyLinkers(t *testing.T) {
	for _, dry := range []bool{true, false} {
		t.Run(fmt.Sprintf("dry=%v", dry), func(t *testing.T) {
			v := moveROVault(t)
			put(t, v, "raw/l.md", "from raw [[old/b]]\n")
			roBefore := get(t, v, "raw/l.md")
			res, err := v.MoveNote(context.Background(), "old/b", "new/b.md", "", dry)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(res.SkippedReadOnly, []string{"raw/l.md"}) || res.SkippedReadOnlyTotal != 1 {
				t.Errorf("skipped = %q total %d, want [raw/l.md] 1", res.SkippedReadOnly, res.SkippedReadOnlyTotal)
			}
			if len(res.Failed) != 0 {
				t.Errorf("a read-only linker is not a failure: %+v", res.Failed)
			}
			for _, u := range res.Updated {
				if strings.HasPrefix(u.Path, "raw/") {
					t.Errorf("a read-only note is listed as updated: %+v", u)
				}
			}
			if got := get(t, v, "raw/l.md"); got != roBefore {
				t.Errorf("raw/l.md changed: %q", got)
			}
			// w.md is writable and links the note too: it is rewritten (or
			// planned), so the note is not "linked only from read-only notes".
			for _, w := range res.Warnings {
				if strings.Contains(w, "read-only") {
					t.Errorf("unexpected read-only warning: %q", w)
				}
			}
			wantW := "see [[old/b]]\n"
			if !dry {
				wantW = "see [[new/b]]\n"
			}
			if got := get(t, v, "w.md"); got != wantW {
				t.Errorf("w.md = %q, want %q", got, wantW)
			}
		})
	}
}

func TestMoveLinkedOnlyFromReadOnlyWarns(t *testing.T) {
	v := roVault(t, "raw")
	put(t, v, "old/b.md", "# moved\n")
	put(t, v, "raw/l.md", "from raw [[old/b]]\n")
	res, err := v.MoveNote(context.Background(), "old/b", "new/b.md", "", false)
	if err != nil {
		t.Fatalf("the move must succeed: %v", err)
	}
	if !contains(res.SkippedReadOnly, "raw/l.md") {
		t.Errorf("skipped = %q", res.SkippedReadOnly)
	}
	found := false
	for _, w := range res.Warnings {
		if strings.Contains(w, "new/b.md") && strings.Contains(w, "read-only") {
			found = true
		}
		if strings.Contains(w, v.Root()) {
			t.Errorf("warning leaks the root: %q", w)
		}
	}
	if !found {
		t.Errorf("no warning that the note is linked only from read-only notes: %q", res.Warnings)
	}
	if got := get(t, v, "raw/l.md"); got != "from raw [[old/b]]\n" {
		t.Errorf("raw/l.md changed: %q", got)
	}
}

func TestMoveSkippedReadOnlyCapsAtOneHundred(t *testing.T) {
	v := roVault(t, "raw")
	put(t, v, "old/b.md", "# moved\n")
	for i := 0; i < 130; i++ {
		put(t, v, fmt.Sprintf("raw/l%03d.md", i), "[[old/b]]\n")
	}
	res, err := v.MoveNote(context.Background(), "old/b", "new/b.md", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.SkippedReadOnly) != MaxSkippedReadOnly || res.SkippedReadOnlyTotal != 130 {
		t.Fatalf("skipped %d total %d, want %d and 130", len(res.SkippedReadOnly), res.SkippedReadOnlyTotal, MaxSkippedReadOnly)
	}
	if res.SkippedReadOnly[0] != "raw/l000.md" || res.SkippedReadOnly[99] != "raw/l099.md" {
		t.Errorf("not the first 100 by path: %q ... %q", res.SkippedReadOnly[0], res.SkippedReadOnly[99])
	}
}

func TestMoveNoReadOnlyReportsNothing(t *testing.T) {
	v := newTestVault(t)
	put(t, v, "old/b.md", "# b\n")
	put(t, v, "w.md", "[[old/b]]\n")
	res, err := v.MoveNote(context.Background(), "old/b", "new/b.md", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if res.SkippedReadOnly != nil || res.SkippedReadOnlyTotal != 0 {
		t.Errorf("skipped = %q total %d with no read-only folder", res.SkippedReadOnly, res.SkippedReadOnlyTotal)
	}
}

func TestMoveNeverCreatesFoldersInReadOnly(t *testing.T) {
	v := roVault(t, "raw")
	if _, err := v.MoveNote(context.Background(), "b.md", "raw/x/y/z.md", "", false); err == nil {
		t.Fatal("must refuse")
	}
	if _, err := os.Stat(filepath.Join(v.Root(), "raw", "x")); !os.IsNotExist(err) {
		t.Errorf("a folder was created inside the read-only folder: %v", err)
	}
}

func TestRenameTagSkipsReadOnly(t *testing.T) {
	v := roVault(t, "raw")
	put(t, v, "free.md", "#topic here\n")
	put(t, v, "raw/other.md", "no tag\n")
	for i := 0; i < 130; i++ {
		put(t, v, fmt.Sprintf("raw/t%03d.md", i), "#topic in raw\n")
	}
	before := snapshotTree(t, filepath.Join(v.Root(), "raw"))
	res, err := v.RenameTag("topic", "subject")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.Renamed, []string{"free.md"}) {
		t.Errorf("renamed = %q", res.Renamed)
	}
	if res.SkippedReadOnlyTotal != 130 || len(res.SkippedReadOnly) != MaxSkippedReadOnly {
		t.Errorf("skipped %d total %d, want %d and 130", len(res.SkippedReadOnly), res.SkippedReadOnlyTotal, MaxSkippedReadOnly)
	}
	if len(res.Failed) != 0 {
		t.Errorf("failed = %+v", res.Failed)
	}
	if got := snapshotTree(t, filepath.Join(v.Root(), "raw")); !reflect.DeepEqual(got, before) {
		t.Error("the read-only folder changed")
	}
	if got := get(t, v, "free.md"); got != "#subject here\n" {
		t.Errorf("free.md = %q", got)
	}
}

func TestRenameTagNoReadOnlyReportsNothing(t *testing.T) {
	v := newTestVault(t)
	put(t, v, "a.md", "#x\n")
	res, err := v.RenameTag("x", "y")
	if err != nil {
		t.Fatal(err)
	}
	if res.SkippedReadOnly != nil || res.SkippedReadOnlyTotal != 0 {
		t.Errorf("skipped = %q total %d", res.SkippedReadOnly, res.SkippedReadOnlyTotal)
	}
}

func TestMemoryRootConflictsWithReadOnly(t *testing.T) {
	dir := t.TempDir()
	for _, c := range []struct {
		ro  []string
		mem string
		ok  bool
	}{
		{[]string{"raw"}, "memory", true},
		{[]string{"raw"}, "raw/memory", false},
		{[]string{"raw/sub"}, "raw", false},
		{[]string{"RAW"}, "raw/mem", false},
		{nil, "memory", true},
		{nil, "../x", false},
		{nil, "/abs", false},
		{[]string{"raw"}, "", true},
		// The default root "memory" is checked when none is configured.
		{[]string{"memory"}, "", false},
		{[]string{"Memory/x"}, "", false},
		{[]string{"memory/x/y"}, "", false},
		{[]string{"memory2"}, "", true},
		{[]string{"memory"}, "elsewhere", true},
	} {
		v, err := New(dir, WithReadOnlyFolders(c.ro), WithMemoryRoot(c.mem))
		if (err == nil) != c.ok {
			t.Errorf("ro %q mem %q: err = %v, want ok=%v", c.ro, c.mem, err, c.ok)
		}
		if err != nil && strings.Contains(err.Error(), dir) {
			t.Errorf("error leaks the root: %v", err)
		}
		want := c.mem
		if want == "" {
			want = "memory"
		}
		if err == nil && v.MemoryRoot() != want {
			t.Errorf("MemoryRoot = %q, want %q", v.MemoryRoot(), want)
		}
	}
}
