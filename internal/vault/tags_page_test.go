package vault

import (
	"fmt"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
)

// The tag queries read the index: once it is built, no note is read.
func TestTagQueriesReadNoFiles(t *testing.T) {
	v := newTestVault(t)
	put(t, v, "a.md", "---\ntags: [x, Y]\n---\n#acción #a/b\n```\n#code\n```\n")
	put(t, v, "b.md", "#acción\n")
	if _, err := v.ListAllTags(); err != nil { // builds the index
		t.Fatal(err)
	}
	var reads atomic.Int64
	readNoteHook.set(func() { reads.Add(1) })
	t.Cleanup(func() { readNoteHook.set(nil) })

	tags, err := v.ListAllTags()
	if err != nil || strings.Join(tags, ",") != "Y,a/b,acción,x" {
		t.Errorf("ListAllTags = %v %v", tags, err)
	}
	notes, err := v.GetNotesByTag("acción")
	if err != nil || strings.Join(notes, ",") != "a.md,b.md" {
		t.Errorf("GetNotesByTag = %v %v", notes, err)
	}
	if notes, _ := v.GetNotesByTag("a"); strings.Join(notes, ",") != "a.md" {
		t.Errorf("a covers a/b: %v", notes)
	}
	if notes, _ := v.GetNotesByTag("code"); len(notes) != 0 {
		t.Errorf("a tag in code: %v", notes)
	}
	idx, err := v.BuildTagIndex()
	if err != nil || strings.Join(idx["acción"], ",") != "a.md,b.md" || len(idx["a"]) != 0 || len(idx["a/b"]) != 1 {
		t.Errorf("BuildTagIndex = %v %v", idx, err)
	}
	if _, err := v.TagsPage("", 0, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := v.NotesByTagPage("acción", "", 0, 10); err != nil {
		t.Fatal(err)
	}
	if n := reads.Load(); n != 0 {
		t.Errorf("the tag queries read %d notes, want 0", n)
	}
}

// One stat walk per call, the first one included.
func TestTagQueriesOneStatWalk(t *testing.T) {
	v := newTestVault(t)
	put(t, v, "a.md", "#x\n")
	var walks atomic.Int64
	restore := SetStatWalkHook(func() { walks.Add(1) })
	defer restore()
	calls := []func(){
		func() { _, _ = v.ListAllTags() },
		func() { _, _ = v.GetNotesByTag("x") },
		func() { _, _ = v.BuildTagIndex() },
		func() { _, _ = v.TagsPage("x", 1, 5) },
		func() { _, _ = v.NotesByTagPage("x", "a.md", 0, 5) },
	}
	for i, c := range calls {
		walks.Store(0)
		c()
		if n := walks.Load(); n != 1 {
			t.Errorf("call %d made %d stat walks, want 1", i, n)
		}
	}
}

// TagsPage starts after the given tag whatever the hint offset is, and
// finds the position of a tag that is not in the list.
func TestTagsPageKeyset(t *testing.T) {
	v := newTestVault(t)
	var want []string
	for i := 0; i < 300; i++ {
		tag := fmt.Sprintf("t%04d", i*3)
		put(t, v, fmt.Sprintf("n%03d.md", i), "#"+tag+"\n")
		want = append(want, tag)
	}
	sort.Strings(want)
	for _, after := range []string{"", "t0000", "t0001", "t0003", "t0450", "t0897", "t0898", "t9999", "a", "~"} {
		pos := sort.Search(len(want), func(i int) bool { return want[i] > after })
		for _, hint := range []int{0, 1, pos, pos + 1, 150, 299, 300, 5000} {
			page, err := v.TagsPage(after, hint, 7)
			if err != nil {
				t.Fatal(err)
			}
			wantStart := pos
			if after == "" {
				wantStart = hint
			}
			if page.Total != 300 || page.Start != min(wantStart, 300) && after != "" {
				t.Errorf("after %q hint %d: start %d total %d, want start %d", after, hint, page.Start, page.Total, wantStart)
				continue
			}
			var got []string
			for _, c := range page.Tags {
				got = append(got, c.Tag)
			}
			end := min(len(want), page.Start+7)
			if page.Start <= len(want) && strings.Join(got, ",") != strings.Join(want[page.Start:end], ",") {
				t.Errorf("after %q hint %d: page %v, want %v", after, hint, got, want[page.Start:end])
			}
		}
	}
}

func TestNotesByTagPageKeysetAndErrors(t *testing.T) {
	v := newTestVault(t)
	for i := 0; i < 40; i++ {
		put(t, v, fmt.Sprintf("d/n%02d.md", i), "#k\n")
	}
	first, err := v.NotesByTagPage("#k", "", 0, 15)
	if err != nil || len(first.Paths) != 15 || first.Total != 40 || first.Tag != "k" {
		t.Fatalf("first page: %+v %v", first, err)
	}
	second, _ := v.NotesByTagPage("k", first.Paths[14], 0, 15)
	if second.Start != 15 || second.Paths[0] != "d/n15.md" {
		t.Errorf("second page starts at %d with %v", second.Start, second.Paths[0])
	}
	// A path that does not exist any more still continues after it.
	third, _ := v.NotesByTagPage("k", "d/n20a.md", 0, 3)
	if third.Paths[0] != "d/n21.md" {
		t.Errorf("after a missing path: %v", third.Paths)
	}
	past, _ := v.NotesByTagPage("k", "zzz", 0, 3)
	if len(past.Paths) != 0 || past.Start != 40 {
		t.Errorf("past the end: %+v", past)
	}
	for _, bad := range []string{"", "#", "a b", "a#b", "x/", "a//b", strings.Repeat("x", 300), v.Root()} {
		_, err := v.NotesByTagPage(bad, "", 0, 5)
		if err == nil {
			t.Errorf("tag %q must be refused", bad)
		} else if strings.Contains(err.Error(), v.Root()) {
			t.Errorf("the error leaks the root: %v", err)
		}
	}
}

// Tags set in the frontmatter that are not valid tag names are not listed:
// rename_tag could never name them.
func TestTagQueriesAgreeWithTheRenamerOnOddFrontmatter(t *testing.T) {
	v := newTestVault(t)
	put(t, v, "a.md", "---\ntags: ['a b', 'x,y', '#z', 'q!', 7, ok]\n---\nbody\n")
	tags, err := v.ListAllTags()
	if err != nil || strings.Join(tags, ",") != "a,b,ok,x,y,z" {
		t.Errorf("tags = %v %v", tags, err)
	}
}
