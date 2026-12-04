package index_test

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"
)

// touchAtt sets an attachment's size and moves its modification time on,
// adding the attachment when it is missing.
func (f *fakeSource) touchAtt(p string, size int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clock = f.clock.Add(time.Second)
	f.atts[p] = index.FileStat{Path: p, Size: size, ModTime: f.clock}
}

func (f *fakeSource) delAtt(p string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.atts, p)
}

func entryPaths(es []index.FileEntry) []string {
	out := make([]string, 0, len(es))
	for _, e := range es {
		out = append(out, e.Path)
	}
	return out
}

func TestFilesInFolders(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"raw/a.md":            "alpha",
		"raw/sub/b.md":        "bravo bravo",
		"raw/papers/p.pdf":    "%PDF-1.4 not really",
		"raw/sub/deep/i.png":  "png",
		"raw/.cache/h.md":     "hidden note",
		"raw/.cache/h.pdf":    "hidden file",
		"raw2/x.md":           "other folder",
		"notes/n.md":          "note",
		"notes/pic.png":       "pic",
		"top.md":              "top",
		"raw/sub/deep/c.md":   "charlie",
		"raw/sub/deep/z.docx": "docx",
	}
	for p, c := range files {
		full := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	v, err := vault.New(root)
	if err != nil {
		t.Fatal(err)
	}
	ix, err := index.Build(v)
	if err != nil {
		t.Fatal(err)
	}

	got := ix.FilesIn([]string{"RAW"}, nil) // the setting's case differs from the folder's
	want := []string{"raw/a.md", "raw/papers/p.pdf", "raw/sub/b.md", "raw/sub/deep/c.md", "raw/sub/deep/i.png", "raw/sub/deep/z.docx"}
	if !reflect.DeepEqual(entryPaths(got), want) {
		t.Fatalf("FilesIn = %v, want %v (hidden folders are left out, results are sorted)", entryPaths(got), want)
	}
	for _, e := range got {
		fi, err := os.Stat(filepath.Join(root, filepath.FromSlash(e.Path)))
		if err != nil {
			t.Fatal(err)
		}
		if e.Size != fi.Size() || !e.ModTime.Equal(fi.ModTime()) || e.Note != (filepath.Ext(e.Path) == ".md") {
			t.Errorf("%s: %+v, file has size %d, time %v", e.Path, e, fi.Size(), fi.ModTime())
		}
	}

	if got := ix.FilesIn([]string{"raw"}, []string{"raw/sub"}); !reflect.DeepEqual(entryPaths(got), []string{"raw/a.md", "raw/papers/p.pdf"}) {
		t.Errorf("notIn: %v", entryPaths(got))
	}
	if got := ix.FilesIn([]string{"raw/sub/deep", "notes"}, []string{"RAW/sub/deep/c.md"}); !reflect.DeepEqual(entryPaths(got), []string{"notes/n.md", "notes/pic.png", "raw/sub/deep/i.png", "raw/sub/deep/z.docx"}) {
		t.Errorf("several folders: %v", entryPaths(got))
	}
	// Overlapping folders list a file once.
	if got := ix.FilesIn([]string{"raw", "raw/sub"}, nil); len(got) != len(want) {
		t.Errorf("overlap: %v", entryPaths(got))
	}
	if got := ix.FilesIn([]string{"raw"}, []string{"raw"}); len(got) != 0 {
		t.Errorf("a folder that is also excluded: %v", entryPaths(got))
	}
	// A folder is whole segments: "ra" and "raw2" do not match "raw".
	if got := ix.FilesIn([]string{"ra"}, nil); len(got) != 0 {
		t.Errorf("a prefix of a segment matched: %v", entryPaths(got))
	}
	// No folder, the vault root and invalid entries select nothing.
	for _, bad := range [][]string{nil, {}, {""}, {"."}, {"/"}, {".."}, {"../raw"}, {"/raw"}, {"C:/raw"}} {
		if got := ix.FilesIn(bad, nil); len(got) != 0 {
			t.Errorf("FilesIn(%q) = %v, want nothing", bad, entryPaths(got))
		}
	}
	// A backslash is read as a separator.
	if got := ix.FilesIn([]string{`raw\papers`}, nil); !reflect.DeepEqual(entryPaths(got), []string{"raw/papers/p.pdf"}) {
		t.Errorf("backslash: %v", entryPaths(got))
	}
}

func TestLinkedFromOutside(t *testing.T) {
	src := newFake(map[string]string{
		"raw/b.md":     "inside link to [[d]]\n",
		"raw/c.md":     "plain\n",
		"raw/d.md":     "plain\n",
		"raw/e.md":     "plain\n",
		"raw/self.md":  "me: [[self]]\n",
		"raw/g.md":     "plain\n",
		"raw/h.md":     "plain\n",
		"notes/n1.md":  "see [[b]]\n",
		"notes/n2.md":  "embed ![[a.pdf]]\n",
		"notes/n3.md":  "---\nrelations:\n  derived_from: \"[[c]]\"\n---\nbody\n",
		"notes/n4.md":  "ghost [[nonexistent]]\n",
		"notes/n5.md":  "md link [g](../raw/g.md)\n",
		"Raw/ign.md":   "capital R folder: [[h]]\n", // inside "raw" for a case-insensitive setting
		"rawer/out.md": "outside: [[e]]\n",
	}, "raw/a.pdf", "raw/unlinked.pdf", "raw/inner.pdf")
	src.set("raw/inner-link.md", "![[inner.pdf]]\n")
	ix := build(t, src)
	folders := []string{"raw"}

	tests := []struct {
		path string
		want bool
		why  string
	}{
		{"raw/b.md", true, "a link from a note outside"},
		{"raw/a.pdf", true, "an embed of an attachment from a note outside"},
		{"raw/c.md", true, "a typed derived_from edge from a note outside"},
		{"raw/g.md", true, "a markdown link from a note outside"},
		{"raw/d.md", false, "linked only from another note inside the folder"},
		{"raw/e.md", true, "linked from rawer/, which is not inside raw (whole segments)"},
		{"raw/self.md", false, "a self link is not an outside link"},
		{"raw/unlinked.pdf", false, "an attachment nobody links"},
		{"raw/inner.pdf", false, "an attachment embedded only from inside"},
		{"raw/h.md", false, "linked only from Raw/, which is inside raw for a case-insensitive setting"},
		{"raw/nonexistent.md", false, "a path the index does not hold"},
		{"nonexistent", false, "a ghost"},
		{"notes/n1.md", false, "a note nobody links"},
	}
	for _, tc := range tests {
		if got := ix.LinkedFromOutside(tc.path, folders); got != tc.want {
			t.Errorf("LinkedFromOutside(%q) = %v, want %v: %s", tc.path, got, tc.want, tc.why)
		}
	}
	// The setting's case does not matter.
	if !ix.LinkedFromOutside("raw/b.md", []string{"RAW"}) || ix.LinkedFromOutside("raw/d.md", []string{"RAW"}) {
		t.Error("a differently cased folder changes the answer")
	}
	// With no folder, any link counts.
	if !ix.LinkedFromOutside("raw/d.md", nil) {
		t.Error("with no folder a link from raw/b.md counts")
	}
	// Linking is read live: a new link from outside changes the answer.
	src.set("notes/n6.md", "now [[d]]\n")
	if err := ix.Refresh(); err != nil {
		t.Fatal(err)
	}
	if !ix.LinkedFromOutside("raw/d.md", folders) {
		t.Error("a new link from outside was not seen")
	}
	src.del("notes/n6.md")
	if err := ix.Refresh(); err != nil {
		t.Fatal(err)
	}
	if ix.LinkedFromOutside("raw/d.md", folders) {
		t.Error("a removed link is still counted")
	}
}

func TestAttachmentTimesTrackWalk(t *testing.T) {
	src := newFake(map[string]string{"raw/a.md": "x"}, "raw/p.pdf")
	ix := build(t, src)
	find := func(p string) (index.FileEntry, bool) {
		for _, e := range ix.FilesIn([]string{"raw"}, nil) {
			if e.Path == p {
				return e, true
			}
		}
		return index.FileEntry{}, false
	}
	first, ok := find("raw/p.pdf")
	if !ok || first.Note || first.Size != 1 || !first.ModTime.Equal(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("first = %+v, %v", first, ok)
	}

	// A walk that finds nothing new changes nothing.
	gen := ix.Generation()
	if err := ix.Refresh(); err != nil {
		t.Fatal(err)
	}
	if ix.Generation() != gen {
		t.Error("an unchanged walk changed the generation")
	}

	// The same attachment with a new size and time is seen by the next walk,
	// and the index generation moves, though the set of paths is the same.
	src.touchAtt("raw/p.pdf", 99)
	if err := ix.Refresh(); err != nil {
		t.Fatal(err)
	}
	second, _ := find("raw/p.pdf")
	if second.Size != 99 || !second.ModTime.After(first.ModTime) {
		t.Errorf("after touch: %+v", second)
	}
	if ix.Generation() == gen {
		t.Error("a changed attachment did not change the generation")
	}

	// A time change alone is seen too.
	src.mu.Lock()
	st := src.atts["raw/p.pdf"]
	st.ModTime = st.ModTime.Add(time.Hour)
	src.atts["raw/p.pdf"] = st
	src.mu.Unlock()
	if err := ix.Refresh(); err != nil {
		t.Fatal(err)
	}
	if third, _ := find("raw/p.pdf"); !third.ModTime.Equal(st.ModTime) {
		t.Errorf("a time-only change was missed: %+v", third)
	}

	src.touchAtt("raw/q.pdf", 5)
	src.delAtt("raw/p.pdf")
	if err := ix.Refresh(); err != nil {
		t.Fatal(err)
	}
	if _, ok := find("raw/p.pdf"); ok {
		t.Error("a deleted attachment is still listed")
	}
	if q, ok := find("raw/q.pdf"); !ok || q.Size != 5 {
		t.Errorf("an added attachment: %+v, %v", q, ok)
	}
	// Overview still counts attachments.
	if n := ix.Overview(index.OverviewOptions{}).Attachments; n != 1 {
		t.Errorf("Overview.Attachments = %d", n)
	}
}
