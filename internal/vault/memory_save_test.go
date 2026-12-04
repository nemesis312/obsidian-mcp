package vault

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
	"github.com/nemesis312/obsidian-mcp/v2/internal/testvault"
)

var t0 = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

// clockVault is a vault whose clock the test moves.
type clockVault struct {
	*Vault
	now time.Time
}

func newMemVault(t *testing.T, opts ...Option) *clockVault {
	t.Helper()
	cv := &clockVault{now: t0}
	opts = append([]Option{WithClock(func() time.Time { return cv.now })}, opts...)
	v, err := New(t.TempDir(), opts...)
	if err != nil {
		t.Fatal(err)
	}
	cv.Vault = v
	return cv
}

func (v *Vault) save(t *testing.T, r SaveRequest) SaveResult {
	t.Helper()
	res, err := v.SaveMemory(context.Background(), r, "")
	if err != nil {
		t.Fatalf("SaveMemory(%q): %v", r.Title, err)
	}
	return res
}

func (v *Vault) raw(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(v.Root(), filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func (v *Vault) putRaw(t *testing.T, rel, content string) {
	t.Helper()
	writeRaw(t, v, rel, content)
}

func countMd(t *testing.T, v *Vault) int {
	t.Helper()
	files, err := v.ListFiles()
	if err != nil {
		t.Fatal(err)
	}
	return len(files)
}

func fmOf(t *testing.T, content string) map[string]any {
	t.Helper()
	fm, _, err := markdown.ParseFrontmatter(content)
	if err != nil || fm == nil {
		t.Fatalf("frontmatter: %v\n%s", err, content)
	}
	return fm.Data
}

// fmStr is a frontmatter scalar as text (a timestamp in the server's layout).
func fmStr(x any) string {
	switch s := x.(type) {
	case nil:
		return ""
	case time.Time:
		return s.UTC().Format("2006-01-02T15:04:05Z")
	}
	return fmt.Sprint(x)
}

func statusOf(t *testing.T, v *Vault, rel string) string {
	return fmStr(fmOf(t, v.raw(t, rel))["status"])
}

func containsStr(list []string, sub string) bool {
	for _, s := range list {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func TestSaveCreatesThenUpdates(t *testing.T) {
	v := newMemVault(t)
	r := SaveRequest{Project: "obs", Title: "Pick SQLite", Type: "decision", Content: "We chose SQLite.", Tags: []string{"db"}}
	res := v.save(t, r)
	if res.Action != "created" || res.Path != "memory/obs/decision/2026-12-01-pick-sqlite.md" || res.ID != "obs-pick-sqlite" {
		t.Fatalf("create: %+v", res)
	}
	if res.Version != VersionOf([]byte(v.raw(t, res.Path))) {
		t.Errorf("version %s does not match the file", res.Version)
	}
	fm := fmOf(t, v.raw(t, res.Path))
	for k, want := range map[string]string{"id": "obs-pick-sqlite", "title": "Pick SQLite", "type": "decision", "project": "obs", "status": "active", "created": "2026-12-01T10:00:00Z", "updated": "2026-12-01T10:00:00Z"} {
		if got := fmStr(fm[k]); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}

	// A human adds a key with a comment and a line of their own.
	orig := v.raw(t, res.Path)
	edited := strings.Replace(orig, "\n---\n", "\nowner: lester # keep this\n---\n", 1) + "\nHuman line.\n"
	v.putRaw(t, res.Path, edited)

	v.now = t0.Add(time.Hour)
	r.Content = "Revisited: still SQLite."
	res2 := v.save(t, r)
	if res2.Action != "updated" || res2.Path != res.Path {
		t.Fatalf("update: %+v", res2)
	}
	if countMd(t, v.Vault) != 1 {
		t.Errorf("want one note, got %d", countMd(t, v.Vault))
	}
	got := v.raw(t, res.Path)
	if strings.Count(got, "## Updates") != 1 || !strings.Contains(got, "### 2026-12-01T11:00:00Z") || !strings.Contains(got, "Revisited: still SQLite.") {
		t.Errorf("updates entry missing:\n%s", got)
	}
	if !strings.Contains(got, "owner: lester # keep this\n") || !strings.Contains(got, "Human line.") {
		t.Errorf("human keys lost:\n%s", got)
	}
	nfm := fmOf(t, got)
	if fmStr(nfm["updated"]) != "2026-12-01T11:00:00Z" || fmStr(nfm["created"]) != "2026-12-01T10:00:00Z" {
		t.Errorf("updated/created: %v / %v", nfm["updated"], nfm["created"])
	}

	// The same call again changes nothing and does not touch the file.
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	abs := filepath.Join(v.Root(), filepath.FromSlash(res.Path))
	if err := os.Chtimes(abs, old, old); err != nil {
		t.Fatal(err)
	}
	v.now = t0.Add(2 * time.Hour)
	res3 := v.save(t, r)
	if res3.Action != "unchanged" || res3.Version != res2.Version {
		t.Fatalf("repeat: %+v (want unchanged, version %s)", res3, res2.Version)
	}
	if fi, _ := os.Stat(abs); !fi.ModTime().Equal(old) {
		t.Errorf("modification time moved: %v", fi.ModTime())
	}
	if v.raw(t, res.Path) != got {
		t.Error("an unchanged save rewrote the file")
	}
}

func TestSaveRetryOfCreateIsUnchanged(t *testing.T) {
	v := newMemVault(t)
	content := "## Heading\ntext\n```go\nopen"
	r := SaveRequest{Project: "obs", Title: "Retry", Type: "source", Content: content, DerivedFrom: []string{"Src"}, Related: []string{"Rel"}}
	a := v.save(t, r)
	before := v.raw(t, a.Path)
	v.now = t0.Add(time.Hour)
	if b := v.save(t, r); b.Action != "unchanged" || b.Version != a.Version || v.raw(t, a.Path) != before {
		t.Fatalf("retry: %+v", b)
	}
	// Different content is an entry; once ## Updates exists only its last entry counts.
	r.Content = "second"
	if b := v.save(t, r); b.Action != "updated" {
		t.Fatalf("new content: %+v", b)
	}
	r.Content = content
	if b := v.save(t, r); b.Action != "updated" {
		t.Errorf("the create's text after another entry is a new entry: %+v", b)
	}
}

func TestSaveIdentity(t *testing.T) {
	base := SaveRequest{Project: "obs", Title: "Cafe", Type: "decision", Content: "one"}

	t.Run("by id, a changed title keeps the note", func(t *testing.T) {
		v := newMemVault(t)
		a := v.save(t, SaveRequest{Project: "obs", Title: "First", Type: "decision", ID: "my-id", Content: "x"})
		b := v.save(t, SaveRequest{Project: "obs", Title: "Renamed", Type: "decision", ID: "my-id", Content: "y"})
		if b.Action != "updated" || b.Path != a.Path || countMd(t, v.Vault) != 1 {
			t.Fatalf("%+v", b)
		}
		if fmStr(fmOf(t, v.raw(t, a.Path))["title"]) != "Renamed" {
			t.Error("title not updated")
		}
	})

	t.Run("derived id with another title is a clash", func(t *testing.T) {
		v := newMemVault(t)
		a := v.save(t, base)
		other := base
		other.Title = "Café"
		other.Content = "two"
		b := v.save(t, other)
		if b.Action != "created" || b.Path == a.Path || countMd(t, v.Vault) != 2 {
			t.Fatalf("clash: %+v vs %+v", b, a)
		}
		// Both notes stay addressable by their own title afterwards: the
		// first repeat adds an entry to its own note, the next changes nothing.
		for _, c := range []struct {
			r    SaveRequest
			path string
		}{{other, b.Path}, {base, a.Path}} {
			if got := v.save(t, c.r); got.Action != "unchanged" || got.Path != c.path {
				t.Errorf("repeat of %q: %+v", c.r.Title, got)
			}
		}
	})

	t.Run("a derived id that matches another title is a clash path", func(t *testing.T) {
		v := newMemVault(t)
		human := "---\nid: obs-cafe\ntitle: Something else\ntype: decision\nproject: obs\n---\nmine\n"
		v.putRaw(t, "notes/else.md", human)
		b := v.save(t, base) // derives obs-cafe, which belongs to another title
		if b.Action != "created" || b.Path == "memory/obs/decision/2026-12-01-cafe.md" || !strings.HasSuffix(b.Path, ".md") ||
			!strings.HasPrefix(b.Path, "memory/obs/decision/2026-12-01-cafe-") {
			t.Fatalf("want a clash path, got %+v", b)
		}
		if v.raw(t, "notes/else.md") != human {
			t.Error("the other note changed")
		}
		if c := v.save(t, base); c.Action != "unchanged" || c.Path != b.Path || countMd(t, v.Vault) != 2 {
			t.Errorf("second save: %+v", c)
		}
	})

	t.Run("by triple for a note with no id, and no id is written", func(t *testing.T) {
		v := newMemVault(t)
		v.putRaw(t, "elsewhere/mine.md", "---\ntitle: Pick DB\ntype: decision\nproject: obs\n---\nBody.\n")
		res := v.save(t, SaveRequest{Project: "obs", Title: "pick db", Type: "decision", Content: "More."})
		if res.Action != "updated" || res.Path != "elsewhere/mine.md" {
			t.Fatalf("%+v", res)
		}
		got := v.raw(t, "elsewhere/mine.md")
		if _, has := fmOf(t, got)["id"]; has {
			t.Errorf("an id was written into a note that had none:\n%s", got)
		}
		if countMd(t, v.Vault) != 1 {
			t.Error("a second note was created")
		}
	})

	t.Run("a moved note is still found", func(t *testing.T) {
		v := newMemVault(t)
		a := v.save(t, base)
		if _, err := v.MoveNote(context.Background(), a.Path, "archive/moved.md", "", false); err != nil {
			t.Fatal(err)
		}
		res := v.save(t, SaveRequest{Project: "obs", Title: "Cafe", Type: "decision", Content: "after the move"})
		if res.Action != "updated" || res.Path != "archive/moved.md" || countMd(t, v.Vault) != 1 {
			t.Fatalf("%+v", res)
		}
	})

	t.Run("two notes with one id refuse and list both", func(t *testing.T) {
		v := newMemVault(t)
		fm := "---\nid: dup\ntitle: T\ntype: note\nproject: obs\n---\n"
		v.putRaw(t, "a/one.md", fm)
		v.putRaw(t, "b/two.md", fm)
		_, err := v.SaveMemory(context.Background(), SaveRequest{Project: "obs", Title: "T", Type: "note", ID: "dup", Content: "x"}, "")
		if err == nil || !strings.Contains(err.Error(), "a/one.md") || !strings.Contains(err.Error(), "b/two.md") {
			t.Fatalf("err = %v", err)
		}
		if v.raw(t, "a/one.md") != fm {
			t.Error("a note changed")
		}
	})

	t.Run("project mismatch refuses", func(t *testing.T) {
		v := newMemVault(t)
		v.save(t, SaveRequest{Project: "obs", Title: "T", Type: "note", ID: "shared", Content: "x"})
		_, err := v.SaveMemory(context.Background(), SaveRequest{Project: "other", Title: "T", Type: "note", ID: "shared", Content: "y"}, "")
		if err == nil || !strings.Contains(err.Error(), "update_frontmatter") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("type mismatch refuses and names update_frontmatter", func(t *testing.T) {
		v := newMemVault(t)
		v.save(t, SaveRequest{Project: "obs", Title: "T", Type: "note", ID: "tid", Content: "x"})
		_, err := v.SaveMemory(context.Background(), SaveRequest{Project: "obs", Title: "T", Type: "bug", ID: "tid", Content: "y"}, "")
		if err == nil || !strings.Contains(err.Error(), "update_frontmatter") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("an id of a note that is not a memory is never adopted", func(t *testing.T) {
		v := newMemVault(t)
		human := "---\nid: z-202612011200\n---\nA zettel.\n"
		v.putRaw(t, "zk/z.md", human)
		_, err := v.SaveMemory(context.Background(), SaveRequest{Project: "obs", Title: "T", Type: "note", ID: "z-202612011200", Content: "x"}, "")
		if err == nil || !strings.Contains(err.Error(), "not a memory") || !strings.Contains(err.Error(), "zk/z.md") {
			t.Fatalf("err = %v", err)
		}
		if v.raw(t, "zk/z.md") != human || countMd(t, v.Vault) != 1 {
			t.Error("the vault changed")
		}
	})
}

func TestSaveReplaceBodyNeedsVersion(t *testing.T) {
	v := newMemVault(t)
	r := SaveRequest{Project: "obs", Title: "T", Type: "note", Content: "old body"}
	res := v.save(t, r)
	before := v.raw(t, res.Path)

	r.Content, r.ReplaceBody = "new body", true
	if _, err := v.SaveMemory(context.Background(), r, ""); err == nil || !strings.Contains(err.Error(), "expected_version") {
		t.Fatalf("no version: %v", err)
	}
	var ce *ConflictError
	if _, err := v.SaveMemory(context.Background(), r, "sha256:0000000000000000"); !errors.As(err, &ce) {
		t.Fatalf("stale version: %v", err)
	}
	if v.raw(t, res.Path) != before {
		t.Fatal("a refused call changed the note")
	}
	v.now = t0.Add(time.Hour)
	got, err := v.SaveMemory(context.Background(), r, res.Version)
	if err != nil || got.Action != "updated" {
		t.Fatalf("%+v %v", got, err)
	}
	body := v.raw(t, res.Path)
	if !strings.Contains(body, "new body") || strings.Contains(body, "old body") {
		t.Errorf("body not replaced:\n%s", body)
	}
	// replace_body with nothing to replace is not a create.
	r.Title = "Other"
	if _, err := v.SaveMemory(context.Background(), r, res.Version); err == nil {
		t.Error("replace_body created a note")
	}
}

func TestSaveAdditiveKeepsConcurrentHumanEdit(t *testing.T) {
	v := newMemVault(t)
	r := SaveRequest{Project: "obs", Title: "T", Type: "note", Content: "first"}
	res := v.save(t, r)
	writeLockHook = func() {
		writeLockHook = nil
		cur := v.raw(t, res.Path)
		v.putRaw(t, res.Path, cur+"\nHUMAN WAS HERE\n")
	}
	t.Cleanup(func() { writeLockHook = nil })
	v.now = t0.Add(time.Hour)
	r.Content = "second"
	if got := v.save(t, r); got.Action != "updated" {
		t.Fatalf("%+v", got)
	}
	body := v.raw(t, res.Path)
	if !strings.Contains(body, "HUMAN WAS HERE") || !strings.Contains(body, "second") {
		t.Errorf("a text was lost:\n%s", body)
	}
}

func TestSaveSupersedes(t *testing.T) {
	t.Run("marks only the status line", func(t *testing.T) {
		v := newMemVault(t)
		old := "---\nid: old-1\ntitle: Old\ntype: decision\nproject: obs\nstatus: active # was fine\nowner: x\n---\nBody [[Other]].\n"
		v.putRaw(t, "memory/obs/decision/old.md", old)
		res := v.save(t, SaveRequest{Project: "obs", Title: "New", Type: "decision", Content: "n", Supersedes: []string{"old"}})
		if len(res.Superseded) != 1 || res.Superseded[0] != "memory/obs/decision/old.md" || len(res.NotSuperseded) != 0 {
			t.Fatalf("%+v", res)
		}
		want := strings.Replace(old, "status: active # was fine", "status: superseded", 1)
		if got := v.raw(t, "memory/obs/decision/old.md"); got != want {
			t.Errorf("diff is not only the status line:\n%s\nwant\n%s", got, want)
		}
		if !strings.Contains(v.raw(t, res.Path), "supersedes") || !strings.Contains(v.raw(t, res.Path), "[[old]]") {
			t.Errorf("relation missing:\n%s", v.raw(t, res.Path))
		}
	})

	t.Run("read-only, not a memory and missing targets are reported", func(t *testing.T) {
		v := newMemVault(t, WithReadOnlyFolders([]string{"raw"}))
		roNoteText := "---\nid: ro-1\ntitle: Frozen\ntype: source\nproject: obs\nstatus: active\n---\nx\n"
		v.putRaw(t, "raw/frozen.md", roNoteText)
		v.putRaw(t, "plain.md", "# Plain\n")
		res := v.save(t, SaveRequest{Project: "obs", Title: "N", Type: "decision", Content: "n", Supersedes: []string{"Frozen", "Plain", "Nothing Here"}})
		if res.Action != "created" || len(res.Superseded) != 0 || len(res.NotSuperseded) != 3 {
			t.Fatalf("%+v", res)
		}
		if v.raw(t, "raw/frozen.md") != roNoteText {
			t.Error("the read-only note changed")
		}
		var ro bool
		for _, n := range res.NotSuperseded {
			ro = ro || strings.Contains(n.Reason, "read-only")
		}
		if !ro {
			t.Errorf("no read-only reason: %+v", res.NotSuperseded)
		}
	})

	t.Run("a cycle is accepted", func(t *testing.T) {
		v := newMemVault(t)
		a := v.save(t, SaveRequest{Project: "obs", Title: "A", Type: "decision", Content: "a"})
		b := v.save(t, SaveRequest{Project: "obs", Title: "B", Type: "decision", Content: "b", Supersedes: []string{a.Path}})
		v.now = t0.Add(time.Hour)
		v.save(t, SaveRequest{Project: "obs", Title: "A", Type: "decision", Content: "a again", Supersedes: []string{b.Path}})
		if statusOf(t, v.Vault, a.Path) != "superseded" || statusOf(t, v.Vault, b.Path) != "superseded" {
			t.Errorf("A=%s B=%s", statusOf(t, v.Vault, a.Path), statusOf(t, v.Vault, b.Path))
		}
	})

	t.Run("the retry after a failure between the writes completes the marking", func(t *testing.T) {
		v := newMemVault(t)
		old := v.save(t, SaveRequest{Project: "obs", Title: "Old", Type: "decision", Content: "o"})
		r := SaveRequest{Project: "obs", Title: "New", Type: "decision", Content: "n", Supersedes: []string{old.Path}}
		saveBetweenWritesHook = func() error { return errors.New("injected") }
		_, err := v.SaveMemory(context.Background(), r, "")
		saveBetweenWritesHook = nil
		if err == nil || !strings.Contains(err.Error(), "injected") {
			t.Fatalf("err = %v", err)
		}
		if statusOf(t, v.Vault, old.Path) != "active" {
			t.Fatal("the target was marked despite the failure")
		}
		if countMd(t, v.Vault) != 2 {
			t.Fatalf("the new note should exist: %d notes", countMd(t, v.Vault))
		}
		res := v.save(t, r)
		if len(res.Superseded) != 1 || statusOf(t, v.Vault, old.Path) != "superseded" || countMd(t, v.Vault) != 2 {
			t.Fatalf("retry: %+v", res)
		}
		// The body written at create counts as the entry: the retry added no
		// text, and the note was not rewritten.
		if res.Action != "unchanged" || strings.Contains(v.raw(t, res.Path), "## Updates") {
			t.Errorf("retry: %+v\n%s", res, v.raw(t, res.Path))
		}
	})

	t.Run("a 10000-name list is refused fast", func(t *testing.T) {
		v := newMemVault(t)
		names := make([]string, 10000)
		for i := range names {
			names[i] = "n" + strconv.Itoa(i)
		}
		start := time.Now()
		_, err := v.SaveMemory(context.Background(), SaveRequest{Project: "obs", Title: "N", Type: "decision", Supersedes: names}, "")
		testvault.CheckDuration(t, "10,000-name supersedes", time.Since(start), testvault.Scale(100*time.Millisecond))
		if err == nil || countMd(t, v.Vault) != 0 {
			t.Fatalf("err = %v, notes = %d", err, countMd(t, v.Vault))
		}
	})
}

func TestSaveRelatedAndDerivedFrom(t *testing.T) {
	v := newMemVault(t)
	v.putRaw(t, "Unique Note.md", "# U\n")
	v.putRaw(t, "Other One.md", "# O\n")
	v.putRaw(t, "a/Twin.md", "# T1\n")
	v.putRaw(t, "b/Twin.md", "# T2\n")
	res := v.save(t, SaveRequest{
		Project: "obs", Title: "Src", Type: "source", Content: "text `[[InCode]]`",
		Related: []string{"Unique Note", "b/Twin", "Missing Page"}, DerivedFrom: []string{"Other One"},
	})
	got := v.raw(t, res.Path)
	for _, want := range []string{"- [[Unique Note]]", "- [[b/Twin]]", "- [[Missing Page]]", "derived_from:", "Derived from: [[Other One]]"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "[[Twin]]") {
		t.Errorf("an ambiguous name was written name-only:\n%s", got)
	}
	if !containsStr(res.Notes, "Missing Page") {
		t.Errorf("ghost not named in notes: %v", res.Notes)
	}
	if containsStr(res.Notes, "Unique Note") {
		t.Errorf("a resolved target was reported as a ghost: %v", res.Notes)
	}
	// Again: no duplicates.
	v.now = t0.Add(time.Hour)
	v.save(t, SaveRequest{Project: "obs", Title: "Src", Type: "source", Content: "more", Related: []string{"Unique Note", "b/Twin"}, DerivedFrom: []string{"Other One"}})
	got = v.raw(t, res.Path)
	if strings.Count(got, "- [[Unique Note]]") != 1 || strings.Count(got, "- [[b/Twin]]") != 1 {
		t.Errorf("duplicate related link:\n%s", got)
	}
	if strings.Count(got, "derived_from:") != 1 {
		t.Errorf("derived_from repeated:\n%s", got)
	}
}

func TestSaveReadOnlyRefused(t *testing.T) {
	v := newMemVault(t, WithReadOnlyFolders([]string{"raw"}))
	v.memRoot = "raw/memory" // simulates a root that a symlink leads into a read-only folder
	before := countMd(t, v.Vault)
	_, err := v.SaveMemory(context.Background(), SaveRequest{Project: "obs", Title: "T", Type: "note", Content: "x"}, "")
	wantReadOnly(t, v.Vault, "SaveMemory", err)
	if _, serr := os.Stat(filepath.Join(v.Root(), "raw")); serr == nil {
		t.Error("a folder was created inside the read-only folder")
	}
	if countMd(t, v.Vault) != before {
		t.Error("a note was written")
	}
}

func TestSaveMemoryRootValidated(t *testing.T) {
	for _, bad := range []string{"../out", "/abs", "a/../../b"} {
		if _, err := New(t.TempDir(), WithMemoryRoot(bad)); err == nil {
			t.Errorf("memory root %q was accepted", bad)
		}
	}
	if _, err := New(t.TempDir(), WithMemoryRoot("mem"), WithReadOnlyFolders([]string{"mem/raw"})); err == nil {
		t.Error("a read-only folder inside the memory root was accepted")
	}
	v, err := New(t.TempDir(), WithMemoryRoot(`notes\mem`))
	if err != nil || v.MemoryRoot() != "notes/mem" {
		t.Errorf("root = %q, err = %v", v.MemoryRoot(), err)
	}
	if v2, _ := New(t.TempDir()); v2.MemoryRoot() != "memory" {
		t.Errorf("default root = %q", v2.MemoryRoot())
	}
}

func TestSaveOneWalk(t *testing.T) {
	v := newMemVault(t)
	var walks, unguarded int
	restore := SetStatWalkHook(func() {
		walks++
		if len(v.guard.mu) != 1 {
			unguarded++
		}
	})
	defer restore()
	r := SaveRequest{Project: "obs", Title: "T", Type: "note", Content: "x"}
	v.save(t, r)
	if walks != 1 {
		t.Errorf("first save: %d walks, want 1", walks)
	}
	walks = 0
	v.now = t0.Add(time.Hour)
	r.Content = "y"
	r.Supersedes = []string{"nothing"}
	v.save(t, r)
	if walks != 1 {
		t.Errorf("second save: %d walks, want 1", walks)
	}
	if unguarded != 0 {
		t.Errorf("%d walks were taken outside the guard", unguarded)
	}
}

func TestSaveHostileInputs(t *testing.T) {
	long := strings.Repeat("A", 10<<10)
	cases := []SaveRequest{
		{Project: "obs", Title: "../../etc/passwd", Type: "note"},
		{Project: "..", Title: "x", Type: "note"},
		{Project: "obs", Title: "a/b\\c", Type: "../note"},
		{Project: "obs", Title: "CON", Type: "note"},
		{Project: "NUL", Title: "x", Type: "AUX"},
		{Project: "obs", Title: "ab\u202ecd\u200b", Type: "note"},
		{Project: "obs", Title: long, Type: "note"},
		{Project: long, Title: "x", Type: "note"},
		{Project: "obs", Title: "x", Type: "note", ID: "../../x"},
		{Project: "obs", Title: "x", Type: "note", ID: strings.Repeat("i", 5000)},
		{Project: "obs", Title: ".", Type: "."},
	}
	for i, c := range cases {
		v := newMemVault(t)
		c.Content = "body"
		res, err := v.SaveMemory(context.Background(), c, "")
		if err != nil {
			continue // refusing is fine
		}
		if !strings.HasPrefix(res.Path, "memory/") || strings.Contains(res.Path, "..") || strings.Contains(res.Path, "\\") {
			t.Errorf("case %d: path %q", i, res.Path)
		}
		rel, rerr := filepath.Rel(v.Root(), filepath.Join(v.Root(), filepath.FromSlash(res.Path)))
		if rerr != nil || strings.HasPrefix(rel, "..") {
			t.Errorf("case %d: outside the vault: %q", i, res.Path)
		}
		if n := countMd(t, v.Vault); n != 1 {
			t.Errorf("case %d: %d notes", i, n)
		}
	}
}

func TestSaveSizeLimits(t *testing.T) {
	v := newMemVault(t)
	big := strings.Repeat("x", 64<<10+1)
	if _, err := v.SaveMemory(context.Background(), SaveRequest{Project: "obs", Title: "T", Type: "note", Content: big}, ""); err == nil {
		t.Error("64 KiB + 1 of content was accepted")
	}
	if _, err := v.SaveMemory(context.Background(), SaveRequest{Project: "obs", Title: "T", Type: "note", Content: strings.Repeat("x", 64<<10)}, ""); err != nil {
		t.Errorf("64 KiB refused: %v", err)
	}
	tags := make([]string, 21)
	for i := range tags {
		tags[i] = "t" + strconv.Itoa(i)
	}
	if _, err := v.SaveMemory(context.Background(), SaveRequest{Project: "obs", Title: "U", Type: "note", Tags: tags}, ""); err == nil {
		t.Error("21 tags were accepted")
	}
}

func TestSaveUnionGrowthCapped(t *testing.T) {
	v := newMemVault(t)
	var tags strings.Builder
	for i := 0; i < maxMemoryTags; i++ {
		tags.WriteString("\n  - t" + strconv.Itoa(i))
	}
	fm := "---\nid: big\ntitle: Big\ntype: note\nproject: obs\ntags:" + tags.String() + "\n---\nbody\n"
	v.putRaw(t, "memory/obs/note/big.md", fm)
	_, err := v.SaveMemory(context.Background(), SaveRequest{Project: "obs", Title: "Big", Type: "note", ID: "big", Tags: []string{"one-more"}}, "")
	if err == nil || !strings.Contains(err.Error(), "tags") {
		t.Fatalf("err = %v", err)
	}
	if v.raw(t, "memory/obs/note/big.md") != fm {
		t.Error("the note changed")
	}
	// A tag it already has is not growth.
	if _, err := v.SaveMemory(context.Background(), SaveRequest{Project: "obs", Title: "Big", Type: "note", ID: "big", Tags: []string{"t3"}, Content: "ok"}, ""); err != nil {
		t.Errorf("a known tag was refused: %v", err)
	}
}

func TestSaveRelationsNotAMap(t *testing.T) {
	v := newMemVault(t)
	fm := "---\nid: r1\ntitle: R\ntype: note\nproject: obs\nrelations: nope\n---\nbody\n"
	v.putRaw(t, "memory/obs/note/r.md", fm)
	_, err := v.SaveMemory(context.Background(), SaveRequest{Project: "obs", Title: "R", Type: "note", ID: "r1", Supersedes: []string{"X"}}, "")
	if err == nil || !strings.Contains(err.Error(), "update_frontmatter") {
		t.Fatalf("err = %v", err)
	}
	if v.raw(t, "memory/obs/note/r.md") != fm {
		t.Error("the note changed")
	}
}

func TestSaveCancelledWritesNothing(t *testing.T) {
	v := newMemVault(t)
	ctx, cancel := context.WithCancel(context.Background())
	writeLockHook = cancel
	t.Cleanup(func() { writeLockHook = nil })
	_, err := v.SaveMemory(ctx, SaveRequest{Project: "obs", Title: "T", Type: "note", Content: "x"}, "")
	if !errors.Is(err, context.Canceled) || countMd(t, v.Vault) != 0 {
		t.Fatalf("err = %v, notes = %d", err, countMd(t, v.Vault))
	}
}

func TestSaveManyHeadingsRefusedForAdditiveUpdate(t *testing.T) {
	v := newMemVault(t)
	var b strings.Builder
	b.WriteString("---\nid: h\ntitle: H\ntype: note\nproject: obs\n---\n")
	for i := 0; i < 10001; i++ {
		b.WriteString("# h\n")
	}
	v.putRaw(t, "memory/obs/note/h.md", b.String())
	_, err := v.SaveMemory(context.Background(), SaveRequest{Project: "obs", Title: "H", Type: "note", ID: "h", Content: "more"}, "")
	if err == nil || !strings.Contains(err.Error(), "edit_section") {
		t.Fatalf("err = %v", err)
	}
}
