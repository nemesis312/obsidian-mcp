package vault

import (
	"context"
	"strings"
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/memory"
)

// Titles that slug alike get the derived id plus a suffix that matches their
// clash path, so each can be updated by the id the result returned.
func TestSaveClashNotesGetOwnIDs(t *testing.T) {
	v := newMemVault(t)
	titles := []string{"Foo Bar", "Foo-Bar", "Foo_Bar", "Foo.Bar"}
	ids := map[string]bool{}
	paths := map[string]bool{}
	for i, title := range titles {
		r := SaveRequest{Project: "p", Title: title, Type: "note", Content: "text " + title}
		res := v.save(t, r)
		if res.Action != "created" || ids[res.ID] || paths[res.Path] {
			t.Fatalf("%q: %+v (ids %v, paths %v)", title, res, ids, paths)
		}
		ids[res.ID], paths[res.Path] = true, true
		if i > 0 {
			suffix := strings.TrimPrefix(res.ID, "p-foo-bar-")
			if res.ID == "p-foo-bar" || !strings.HasSuffix(res.Path, "-"+suffix+".md") {
				t.Errorf("%q: id %q does not match path %q", title, res.ID, res.Path)
			}
			if got := fmStr(fmOf(t, v.raw(t, res.Path))["id"]); got != res.ID {
				t.Errorf("%q: frontmatter id %q, result id %q", title, got, res.ID)
			}
		}
		// The returned id updates this very note.
		up := v.save(t, SaveRequest{Project: "p", Type: "note", ID: res.ID, Content: "more " + title})
		if up.Action != "updated" || up.Path != res.Path {
			t.Errorf("%q: update by id: %+v", title, up)
		}
		// And so does the title alone.
		if again := v.save(t, SaveRequest{Project: "p", Title: title, Type: "note", Content: "more " + title}); again.Action != "unchanged" || again.Path != res.Path {
			t.Errorf("%q: update by title: %+v", title, again)
		}
	}
	if countMd(t, v.Vault) != len(titles) {
		t.Errorf("%d notes, want %d", countMd(t, v.Vault), len(titles))
	}
}

func TestSaveSupersedesDeduplicated(t *testing.T) {
	v := newMemVault(t)
	old := v.save(t, SaveRequest{Project: "p", Title: "Old", Type: "decision", Content: "o"})
	res := v.save(t, SaveRequest{Project: "p", Title: "New", Type: "decision", Content: "n",
		Supersedes: []string{old.Path, strings.TrimSuffix(old.Path, ".md"), "2026-12-01-OLD", "[[2026-12-01-old]]", "ghost", "ghost"}})
	if len(res.Superseded) != 1 || res.Superseded[0] != old.Path {
		t.Errorf("superseded = %v", res.Superseded)
	}
	if len(res.NotSuperseded) != 1 {
		t.Errorf("not superseded = %+v", res.NotSuperseded)
	}
}

func TestSaveBoundsEchoedSupersedes(t *testing.T) {
	v := newMemVault(t)
	long := strings.Repeat("x", 400)
	res := v.save(t, SaveRequest{Project: "p", Title: "N", Type: "decision", Supersedes: []string{long}})
	if len(res.NotSuperseded) != 1 || len(res.NotSuperseded[0].Path) > 256+len("...") || len(res.NotSuperseded[0].Reason) > 512 {
		t.Errorf("not superseded echoes the whole name: %d bytes", len(res.NotSuperseded[0].Path))
	}
	for _, n := range res.Notes {
		if len(n) > 512 {
			t.Errorf("a note echoes the whole name: %d bytes", len(n))
		}
	}
	// A request whose lists add up to over 64 KiB is refused early.
	many := make([]string, 40)
	for i := range many {
		many[i] = strings.Repeat("y", 2000)
	}
	before := countMd(t, v.Vault)
	if _, err := v.SaveMemory(context.Background(), SaveRequest{Project: "p", Title: "M", Type: "decision", Supersedes: many}, ""); err == nil || !strings.Contains(err.Error(), "64 KiB") {
		t.Errorf("err = %v", err)
	}
	if countMd(t, v.Vault) != before {
		t.Error("a note was written")
	}
}

func TestSaveReplaceBodyNeedsContent(t *testing.T) {
	v := newMemVault(t)
	res := v.save(t, SaveRequest{Project: "p", Title: "T", Type: "note", Content: "keep me"})
	before := v.raw(t, res.Path)
	for _, c := range []string{"", "  \n\t "} {
		_, err := v.SaveMemory(context.Background(), SaveRequest{Project: "p", Title: "T", Type: "note", Content: c, ReplaceBody: true}, res.Version)
		if err == nil || !strings.Contains(err.Error(), "delete_note") {
			t.Errorf("content %q: err = %v", c, err)
		}
	}
	if v.raw(t, res.Path) != before {
		t.Error("the note changed")
	}
}

func TestSaveMemoryRootRejectsHiddenFolder(t *testing.T) {
	for _, root := range []string{".memory", "notes/.mem"} {
		if _, err := New(t.TempDir(), WithMemoryRoot(root)); err == nil {
			t.Errorf("memory root %q was accepted", root)
		}
	}
	_ = memory.DefaultRoot
}
