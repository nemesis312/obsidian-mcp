package tools_test

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"
)

func (e *env) sparse(rel, head string, size int64) {
	e.t.Helper()
	f, err := os.Create(filepath.Join(e.root, rel))
	if err != nil {
		e.t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(head); err != nil {
		e.t.Fatal(err)
	}
	if err := f.Truncate(size); err != nil {
		e.t.Fatal(err)
	}
}

func allocOf(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// Item 2: neither tool holds the note in memory.
func TestFrontmatterToolsAreBoundedOnHugeNotes(t *testing.T) {
	e := newEnv(t)
	e.sparse("huge.md", "---\ntitle: Big\n---\nbody\n", 1<<30)
	e.sparse("max.md", "---\ntitle: Max\n---\nbody\n", vault.MaxNoteBytes)
	var text string
	alloc := allocOf(func() { text, _ = e.call("get_frontmatter", map[string]any{"path": "huge"}) })
	if !strings.Contains(text, `"title":"Big"`) {
		t.Errorf("get_frontmatter: %s", text)
	}
	t.Logf("get_frontmatter on a 1 GiB note allocated %d bytes", alloc)
	if alloc > 4<<20 {
		t.Errorf("get_frontmatter allocated %d bytes on a 1 GiB note", alloc)
	}
	e.write("warm.md", "x")
	e.call("get_note_metadata", map[string]any{"path": "warm"}) // builds the index
	alloc = allocOf(func() { text, _ = e.call("get_note_metadata", map[string]any{"path": "max"}) })
	if !strings.Contains(text, `"title":"Max"`) || !strings.Contains(text, `"version":"sha256:`) {
		t.Errorf("get_note_metadata: %.300s", text)
	}
	t.Logf("get_note_metadata on a %d MiB note allocated %d bytes", vault.MaxNoteBytes>>20, alloc)
	if alloc > 4<<20 {
		t.Errorf("get_note_metadata allocated %d bytes on a %d MiB note", alloc, vault.MaxNoteBytes>>20)
	}
	// Over the limit: a clear refusal that names the size, the limit and what to use.
	e.sparse("over.md", "---\ntitle: Over\n---\n", vault.MaxNoteBytes+1)
	for _, tool := range []string{"get_note", "get_note_metadata"} {
		text, isErr := e.call(tool, map[string]any{"path": "over"})
		if !isErr || !strings.Contains(text, "67108865 bytes") || !strings.Contains(text, "67108864") || !strings.Contains(text, "get_frontmatter") {
			t.Errorf("%s on a note over the limit: %v %q", tool, isErr, text)
		}
	}
	if text, isErr := e.call("get_frontmatter", map[string]any{"path": "over"}); isErr || !strings.Contains(text, "Over") {
		t.Errorf("get_frontmatter still reads the head of a note over the limit: %v %q", isErr, text)
	}
	// A frontmatter that never closes in the head.
	e.sparse("open.md", "---\n"+strings.Repeat("k: v\n", 100000), 1<<20)
	for _, tool := range []string{"get_frontmatter", "get_note_metadata"} {
		text, isErr := e.call(tool, map[string]any{"path": "open"})
		if !isErr || !strings.Contains(text, "frontmatter too large or not closed") {
			t.Errorf("%s: %v %.200q", tool, isErr, text)
		}
	}
}

// Item 4: the last part of a note at the limit is reachable, no next_offset is
// ever one the tool refuses, and a chain never repeats a part.
func TestGetNoteAtTheSizeLimit(t *testing.T) {
	e := newEnv(t)
	e.sparse("max.md", "head", vault.MaxNoteBytes)
	last := vault.MaxNoteBytes - 20
	p := e.part(map[string]any{"path": "max", "offset": last, "max_bytes": 90000})
	if p.Truncated || p.NextOffset != 0 || p.ReturnedBytes != 20 || p.TotalBytes != vault.MaxNoteBytes {
		t.Errorf("last part: %+v", p)
	}
	p = e.part(map[string]any{"path": "max", "offset": last - 16, "max_bytes": 16})
	if !p.Truncated || p.NextOffset != last || p.NextOffset > vault.MaxNoteBytes-1 {
		t.Errorf("next_offset must be accepted by the tool: %+v", p)
	}
	// An offset past the limit is a schema error that says the largest offset.
	text, isErr := e.call("get_note", map[string]any{"path": "max", "offset": vault.MaxNoteBytes + 1})
	if !isErr || !strings.Contains(text, "67108864") {
		t.Errorf("offset past the limit: %v %q", isErr, text)
	}
	if o := e.obj("get_note", map[string]any{"path": "max", "offset": last}); jint(t, o, "size") != jint(t, o, "total_bytes") || jint(t, o, "size") != vault.MaxNoteBytes {
		t.Errorf("size must equal total_bytes: %s %s", o["size"], o["total_bytes"])
	}
}

// Item 3: the metadata tool tells the truth about the frontmatter it leaves out.
func TestMetadataFrontmatterBudgetIsTruthful(t *testing.T) {
	e := newEnv(t)
	d := e.s.GetTool("get_note_metadata").Tool.Description
	for _, want := range []string{"61,440", "after escaping", "get_frontmatter", "only if that also refuses"} {
		if !strings.Contains(d, want) {
			t.Errorf("description lacks %q:\n%s", want, d)
		}
	}
	if strings.Contains(d, "90,000 bytes, or too big") || strings.Contains(d, "read it with get_note.") {
		t.Errorf("description keeps the old rule:\n%s", d)
	}
	e.write("fm64.md", "---\npad: "+strings.Repeat("a", 64000)+"\n---\nbody\n")
	o := e.obj("get_note_metadata", map[string]any{"path": "fm64"})
	if !jbool(t, o, "frontmatter_too_large") || !notesHave(t, o, "get_frontmatter") || notesHave(t, o, "Read the start of the note with get_note: the frontmatter is the text") && !notesHave(t, o, "Only if that also refuses") {
		t.Errorf("64,000-byte frontmatter: %s", o["notes"])
	}
	text, isErr := e.call("get_frontmatter", map[string]any{"path": "fm64"})
	if isErr || !strings.Contains(text, strings.Repeat("a", 64000)) {
		t.Errorf("get_frontmatter must return what the metadata tool leaves out: %v %.100q", isErr, text)
	}
	e.write("fm50.md", "---\npad: "+strings.Repeat("a", 60000)+"\n---\nbody\n")
	if o := e.obj("get_note_metadata", map[string]any{"path": "fm50"}); jbool(t, o, "frontmatter_too_large") {
		t.Errorf("a 60,000-byte plain frontmatter fits: %s", o["notes"])
	}
}

// Item 11: the limit named is the one that failed.
func TestGetFrontmatterNamesTheLimitThatFailed(t *testing.T) {
	e := newEnv(t)
	e.write("lt.md", "---\nq: \""+strings.Repeat("<", 20000)+"\"\n---\n")
	text, isErr := e.call("get_frontmatter", map[string]any{"path": "lt"})
	if !isErr || !strings.Contains(text, "20,0") || !strings.Contains(text, "102,144") || strings.Contains(text, "90000") || strings.Contains(text, "102400") {
		t.Errorf("message: %v %q", isErr, text)
	}
	e.write("big.md", "---\npad: "+strings.Repeat("a", 95000)+"\n---\n")
	text, isErr = e.call("get_frontmatter", map[string]any{"path": "big"})
	if !isErr || !strings.Contains(text, "over the 90,000 bytes that are returned") {
		t.Errorf("95,000 plain bytes: %v %q", isErr, text)
	}
}

// Item 8: wording.
func TestReadToolTextsAreAccurate(t *testing.T) {
	e := newEnv(t)
	e.write("empty.md", "")
	text, isErr := e.call("get_note", map[string]any{"path": "empty", "offset": 1})
	if !isErr || !strings.Contains(text, "the note is empty") || strings.Contains(text, "between 0 and 0") {
		t.Errorf("empty note offset 1: %v %q", isErr, text)
	}
	e.write("bad.md", "ok \xff end")
	p := e.part(map[string]any{"path": "bad"})
	if p.Invalid != 1 || !containsNote(p.Notes, "1 byte of this part is not valid UTF-8") {
		t.Errorf("one invalid byte: %+v", p.Notes)
	}
	for _, c := range []struct{ q, want string }{
		{"C++", "single letter or digit"},
		{"a", "single letter or digit"},
		{"é", "single letter or digit"},
		{"?!.,", "only symbols or punctuation"},
		{"   ", "query is required"},
	} {
		text, isErr := e.call("search_vault", map[string]any{"query": c.q})
		if !isErr || !strings.Contains(text, c.want) || strings.Contains(text, "so C++ finds nothing") {
			t.Errorf("query %q: %v %q", c.q, isErr, text)
		}
	}
	// Single CJK characters are words, as the description says.
	e.write("cjk.md", "日 記")
	o := e.obj("search_vault", map[string]any{"query": "日"})
	if jint(t, o, "total") != 1 {
		t.Errorf("日: %s", o["notes"])
	}
	d := e.s.GetTool("search_vault").Tool.Description
	if !strings.Contains(d, "Chinese or Japanese character") {
		t.Errorf("search_vault description: %s", d)
	}
	// Item 9: the description does not promise what invalid UTF-8 breaks.
	g := e.s.GetTool("get_note").Tool.Description
	for _, want := range []string{"valid UTF-8", "U+FFFD", "size", "64 MiB", "computed over the whole note"} {
		if !strings.Contains(g, want) {
			t.Errorf("get_note description lacks %q", want)
		}
	}
}

// Item 12: "more pages" is signalled by next_cursor, and the descriptions say so.
func TestPagingRuleIsNextCursor(t *testing.T) {
	e := newEnv(t)
	for _, tool := range []string{"list_vault_files", "search_vault"} {
		d := e.s.GetTool(tool).Tool.Description
		if !strings.Contains(d, "when next_cursor is present") || strings.Contains(d, "when truncated is true, call again") {
			t.Errorf("%s description: %s", tool, d)
		}
	}
	for i := 0; i < 3; i++ {
		e.write(fmt.Sprintf("n%d.md", i), "widget words")
	}
	o := e.obj("list_vault_files", map[string]any{"limit": 1})
	if jstr(t, o, "next_cursor") == "" || !jbool(t, o, "truncated") || !notesHave(t, o, "cursor set to next_cursor") {
		t.Errorf("first page: %s", o["notes"])
	}
}
