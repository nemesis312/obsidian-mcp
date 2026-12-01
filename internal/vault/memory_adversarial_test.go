package vault

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"github.com/nemesis312/obsidian-mcp/internal/testvault"
)

// The adversarial cases of the phase 5 memory tools (plan, Task 13). The cases
// that an earlier task already pins are named in the report, not repeated:
// 50,000 files in a read-only folder is TestUningested50kFiles and the
// 50,000-memory session context is TestSessionContextLargeProject.
func TestMemoryAdversarial(t *testing.T) {
	if testing.Short() {
		t.Skip("writes tens of thousands of files")
	}
	ctx := context.Background()

	t.Run("project of 50,000 memories", func(t *testing.T) {
		v, err := New(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		st := testvault.AddMemories(t, v.Root(), testvault.MemoryOptions{Project: "big", N: 50000, LessonEvery: 5})
		if _, err := v.SessionContext(ctx, ContextRequest{Project: "big"}); err != nil { // builds the index
			t.Fatal(err)
		}
		start := time.Now()
		r, err := v.SessionContext(ctx, ContextRequest{Project: "big", MaxTokens: 4000})
		testvault.CheckDuration(t, "session context over 50,000 memories", time.Since(start), testvault.Scale(2*time.Second))
		if err != nil {
			t.Fatal(err)
		}
		if r.EstimatedTokens > 4000 {
			t.Errorf("estimate %d over the budget", r.EstimatedTokens)
		}
		start = time.Now()
		p, err := v.SearchMemory(ctx, SearchRequest{Query: "token memory decision", Limit: 10})
		testvault.CheckDuration(t, "search_memory over 50,000 memories", time.Since(start), testvault.Scale(2*time.Second))
		if err != nil || len(p.Hits) != 10 || p.Total < 40000 {
			t.Fatalf("search: %d hits of %d, %v", len(p.Hits), p.Total, err)
		}
		start = time.Now()
		m, err := v.MaterializeLessons(ctx, "big", 50, false)
		testvault.CheckDuration(t, "materialize_lessons over 50,000 memories", time.Since(start), testvault.Scale(2*time.Second))
		if err != nil {
			t.Fatal(err)
		}
		if m.Lessons != 50 || m.Total != st.Lessons || m.Action != "created" || len(m.Block) > 64<<10 {
			t.Errorf("lessons %d of %d (want %d), %s, block %d bytes", m.Lessons, m.Total, st.Lessons, m.Action, len(m.Block))
		}
		again, err := v.MaterializeLessons(ctx, "big", 50, false)
		if err != nil || again.Action != "unchanged" {
			t.Errorf("second run: %+v, %v", again, err)
		}
	})

	t.Run("note with 100,000 headings", func(t *testing.T) {
		v := newMemVault(t)
		var b strings.Builder
		b.WriteString("---\nid: h\ntitle: H\ntype: note\nproject: obs\n---\n")
		for i := 0; i < 100000; i++ {
			b.WriteString("# h\n")
		}
		v.putRaw(t, "memory/obs/note/h.md", b.String())
		start := time.Now()
		_, err := v.SaveMemory(ctx, SaveRequest{Project: "obs", Title: "H", Type: "note", ID: "h", Content: "more"}, "")
		took := time.Since(start)
		if err == nil || !strings.Contains(err.Error(), "edit_section") {
			t.Fatalf("err = %v", err)
		}
		if limit := testvault.Scale(time.Second); took > limit {
			t.Errorf("the refusal took %v, limit %v", took, limit)
		}
		if v.raw(t, "memory/obs/note/h.md") != b.String() {
			t.Error("the note changed")
		}
	})

	t.Run("memory of 10 MB", func(t *testing.T) {
		v := newMemVault(t)
		big := "---\nid: big\ntitle: Big\ntype: note\nproject: obs\n---\n" + strings.Repeat("word ", 2<<20)
		v.putRaw(t, "memory/obs/note/big.md", big)
		if len(big) < 10<<20 {
			t.Fatalf("fixture is %d bytes", len(big))
		}
		start := time.Now()
		res, err := v.SaveMemory(ctx, SaveRequest{Project: "obs", Title: "Big", Type: "note", ID: "big", Content: "tail"}, "")
		took := time.Since(start)
		if limit := testvault.Scale(2 * time.Second); took > limit {
			t.Errorf("save into a 10 MB memory took %v, limit %v", took, limit)
		}
		t.Logf("save into a 10 MB memory: %v in %v, err %v", res.Action, took, err)
		got := v.raw(t, "memory/obs/note/big.md")
		switch {
		case err != nil: // refusing is fine, with the note untouched
			if got != big {
				t.Error("refused, but the note changed")
			}
		case res.Action == "updated":
			if !strings.Contains(got, strings.Repeat("word ", 2<<20)) || !strings.Contains(got, "tail") {
				t.Error("the update lost the existing text")
			}
		default:
			t.Errorf("action %q", res.Action)
		}
		// A new 10 MB memory is refused by the 64 KiB content cap.
		if _, err := v.SaveMemory(ctx, SaveRequest{Project: "obs", Title: "New big", Type: "note", Content: strings.Repeat("x", 10<<20)}, ""); err == nil {
			t.Error("10 MB of content was accepted")
		}
		if countMd(t, v.Vault) != 1 {
			t.Errorf("%d notes", countMd(t, v.Vault))
		}
	})

	t.Run("10,000 notes with the same id", func(t *testing.T) {
		v := newMemVault(t)
		for i := 0; i < 10000; i++ {
			v.putRaw(t, fmt.Sprintf("memory/dup/note/d%05d.md", i),
				fmt.Sprintf("---\nid: same\ntitle: Dup %d\ntype: note\nproject: dup\n---\nbody\n", i))
		}
		before := countMd(t, v.Vault)
		start := time.Now()
		_, err := v.SaveMemory(ctx, SaveRequest{Project: "dup", Title: "Dup 1", Type: "note", ID: "same", Content: "x"}, "")
		testvault.CheckDuration(t, "save against 10,000 duplicate ids", time.Since(start), testvault.Scale(2*time.Second))
		if err == nil {
			t.Fatal("a save by an id held by 10,000 notes was accepted")
		}
		if n := strings.Count(err.Error(), ".md"); n > 20 {
			t.Errorf("the refusal lists %d paths, at most 20 expected: %.400s", n, err)
		}
		if len(err.Error()) > 4<<10 {
			t.Errorf("the refusal is %d bytes", len(err.Error()))
		}
		if countMd(t, v.Vault) != before {
			t.Error("a note was written")
		}
	})

	t.Run("supersedes list of 10,000 names", func(t *testing.T) {
		v := newMemVault(t)
		names := make([]string, 10000)
		for i := range names {
			names[i] = fmt.Sprintf("a%04d", i)
		}
		start := time.Now()
		res, err := v.SaveMemory(ctx, SaveRequest{Project: "p", Title: "Big supersede", Type: "decision", Content: "n", Supersedes: names}, "")
		took := time.Since(start)
		if limit := testvault.Scale(2 * time.Second); took > limit {
			t.Errorf("took %v, limit %v", took, limit)
		}
		t.Logf("10,000 supersedes names: %v in %v, err %v", res.Action, took, err)
		if err == nil {
			b, _ := json.Marshal(res)
			if len(b) > 32<<10 {
				t.Errorf("the result is %d bytes", len(b))
			}
			if n := countMd(t, v.Vault); n != 1 {
				t.Errorf("%d notes", n)
			}
			note := v.raw(t, res.Path)
			if len(note) > 256<<10 {
				t.Errorf("the note grew to %d bytes", len(note))
			}
		} else if countMd(t, v.Vault) != 0 {
			t.Error("refused, but a note was written")
		}
	})

	t.Run("title of 1 MB", func(t *testing.T) {
		v := newMemVault(t)
		start := time.Now()
		res, err := v.SaveMemory(ctx, SaveRequest{Project: "p", Title: strings.Repeat("T", 1<<20), Type: "note", Content: "x"}, "")
		if limit := testvault.Scale(time.Second); time.Since(start) > limit {
			t.Errorf("took %v, limit %v", time.Since(start), limit)
		}
		if err != nil { // refusing is fine, with nothing written
			if countMd(t, v.Vault) != 0 {
				t.Error("refused, but a note was written")
			}
			return
		}
		// The title is cut: the note, its path and its id stay small.
		if note := v.raw(t, res.Path); len(note) > 8<<10 {
			t.Errorf("the note is %d bytes", len(note))
		}
		for _, seg := range strings.Split(res.Path, "/") {
			if len(seg) > 255 {
				t.Errorf("a path segment of %d bytes", len(seg))
			}
		}
		if len(res.ID) > 128 || countMd(t, v.Vault) != 1 {
			t.Errorf("id of %d bytes, %d notes", len(res.ID), countMd(t, v.Vault))
		}
	})

	// A bidi override, a zero-width space, a NUL, a newline and a tab in each
	// text argument in turn. A save either refuses or writes one note whose
	// path holds none of them and whose frontmatter reads back.
	t.Run("bidi and control characters in every text argument", func(t *testing.T) {
		const hostile = "ab‮cd​ef\x00gh\nij\tkl mn"
		fields := map[string]func(r *SaveRequest){
			"project":      func(r *SaveRequest) { r.Project = hostile },
			"type":         func(r *SaveRequest) { r.Type = hostile },
			"title":        func(r *SaveRequest) { r.Title = hostile },
			"id":           func(r *SaveRequest) { r.ID = hostile },
			"status":       func(r *SaveRequest) { r.Status = hostile },
			"outcome":      func(r *SaveRequest) { r.Outcome = hostile },
			"correction":   func(r *SaveRequest) { r.Correction = hostile },
			"content":      func(r *SaveRequest) { r.Content = hostile },
			"tags":         func(r *SaveRequest) { r.Tags = []string{hostile} },
			"related":      func(r *SaveRequest) { r.Related = []string{hostile} },
			"supersedes":   func(r *SaveRequest) { r.Supersedes = []string{hostile} },
			"derived_from": func(r *SaveRequest) { r.DerivedFrom = []string{hostile} },
		}
		for name, set := range fields {
			t.Run(name, func(t *testing.T) {
				v := newMemVault(t)
				r := SaveRequest{Project: "obs", Title: "Hostile", Type: "note", Content: "body"}
				set(&r)
				res, err := v.SaveMemory(ctx, r, "")
				if err != nil {
					if n := countMd(t, v.Vault); n != 0 {
						t.Errorf("refused, but %d notes exist", n)
					}
					return
				}
				for _, c := range res.Path + res.ID + res.Link {
					if unicode.IsControl(c) || unicode.Is(unicode.Cf, c) || c == ' ' || c == ' ' {
						t.Errorf("result holds %U: path %q id %q link %q", c, res.Path, res.ID, res.Link)
						break
					}
				}
				if n := countMd(t, v.Vault); n < 1 || n > 2 {
					t.Errorf("%d notes", n)
				}
				if fm := fmOf(t, v.raw(t, res.Path)); fm == nil {
					t.Error("the frontmatter does not read back")
				}
				if _, err := v.SearchMemory(ctx, SearchRequest{Query: "body", Limit: 5}); err != nil {
					t.Errorf("search after the save: %v", err)
				}
			})
		}
	})

	// The same title and project in NFC and in NFD name one memory.
	t.Run("NFD and NFC spellings are one memory", func(t *testing.T) {
		v := newMemVault(t)
		nfc := "Café résumé"
		nfd := norm.NFD.String(nfc)
		if nfc == nfd {
			t.Fatal("fixture is not decomposed")
		}
		first := v.save(t, SaveRequest{Project: norm.NFC.String("proyecto-año"), Title: nfd, Type: "note", Content: "one"})
		second := v.save(t, SaveRequest{Project: norm.NFD.String("proyecto-año"), Title: nfc, Type: "note", Content: "one"})
		// The second save may rewrite the stored spelling of the title, so
		// it is "updated" or "unchanged"; what matters is that it is the
		// same note, and that a repeat is then unchanged.
		if second.Path != first.Path || second.ID != first.ID || second.Action == "created" {
			t.Errorf("first %+v, second %+v", first, second)
		}
		if third := v.save(t, SaveRequest{Project: norm.NFC.String("proyecto-a\u00f1o"), Title: nfc, Type: "note", Content: "one"}); third.Action != "unchanged" || third.Path != first.Path {
			t.Errorf("third %+v", third)
		}
		if n := countMd(t, v.Vault); n != 1 {
			t.Errorf("%d notes", n)
		}
		// A memory root and a folder written in NFD resolve to the same
		// folder as its NFC spelling.
		root := norm.NFD.String("mémoire")
		w := newMemVault(t, WithMemoryRoot(root))
		a := w.save(t, SaveRequest{Project: "p", Title: nfd, Type: "note", Content: "x"})
		b := w.save(t, SaveRequest{Project: "p", Title: nfc, Type: "note", Content: "x"})
		if a.Path != b.Path {
			t.Errorf("paths %q and %q", a.Path, b.Path)
		}
	})

	// A symlink that points from the memory tree into a read-only folder: a
	// save that would land through it is refused and the folder is untouched.
	t.Run("symlink into a read-only folder", func(t *testing.T) {
		v := newMemVault(t, WithReadOnlyFolders([]string{"raw"}))
		v.putRaw(t, "raw/keep.md", "---\nid: raw1\ntitle: Raw\ntype: note\nproject: p\n---\nraw text\n")
		if err := os.MkdirAll(filepath.Join(v.Root(), "memory", "p"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(v.Root(), "raw"), filepath.Join(v.Root(), "memory", "p", "note")); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		before := v.raw(t, "raw/keep.md")
		for _, r := range []SaveRequest{
			{Project: "p", Title: "Through the link", Type: "note", Content: "x"},
			{Project: "p", Title: "Raw", Type: "note", ID: "raw1", Content: "appended"},
		} {
			if res, err := v.SaveMemory(ctx, r, ""); err == nil {
				t.Errorf("%q was saved through the link: %+v", r.Title, res)
			}
		}
		entries, err := os.ReadDir(filepath.Join(v.Root(), "raw"))
		if err != nil || len(entries) != 1 {
			t.Errorf("raw holds %d entries (%v)", len(entries), err)
		}
		if v.raw(t, "raw/keep.md") != before {
			t.Error("a file of the read-only folder changed")
		}
	})
}
