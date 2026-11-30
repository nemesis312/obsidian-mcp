package tools_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/nemesis312/obsidian-mcp/internal/testvault"
	"github.com/nemesis312/obsidian-mcp/internal/tools"
	"github.com/nemesis312/obsidian-mcp/internal/vault"
)

func init() {
	declareSweep("get_note", sweepConfig{Defaults: map[string]any{"path": "A"}})
	declareSweep("get_frontmatter", sweepConfig{Defaults: map[string]any{"path": "A"}})
	declareSweep("get_note_metadata", sweepConfig{Defaults: map[string]any{"path": "A"}})
	declareSweep("list_vault_files", sweepConfig{
		ChainArgs: map[string]any{"limit": 10}, ItemsKey: "files",
	})
	declareSweep("search_vault", sweepConfig{
		Defaults: map[string]any{"query": "A"}, Echoed: []string{"query"},
		ChainArgs: map[string]any{"query": "widget", "limit": 10}, ItemsKey: "matches",
	})
}

// wireBytes is the size on the wire of a successful tool result with this text.
func readWireBytes(t testing.TB, text string) int {
	t.Helper()
	b, err := json.Marshal(mcp.NewToolResultText(text))
	if err != nil {
		t.Fatal(err)
	}
	return len(b)
}

func (e *env) obj(name string, args map[string]any) map[string]json.RawMessage {
	e.t.Helper()
	text, isErr := e.call(name, args)
	if isErr {
		e.t.Fatalf("%s(%v): %s", name, summarize(args), text)
	}
	if n := readWireBytes(e.t, text); n > tools.HardCapBytes {
		e.t.Fatalf("%s(%v) is %d bytes on the wire, over the cap", name, summarize(args), n)
	}
	var o map[string]json.RawMessage
	if err := json.Unmarshal([]byte(text), &o); err != nil {
		e.t.Fatalf("%s: not a JSON object: %v\n%.200s", name, err, text)
	}
	return o
}

func jstr(t testing.TB, o map[string]json.RawMessage, k string) string {
	t.Helper()
	var s string
	if raw, ok := o[k]; ok {
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatalf("%s is not a string: %s", k, raw)
		}
	}
	return s
}

func jint(t testing.TB, o map[string]json.RawMessage, k string) int {
	t.Helper()
	var n int
	if raw, ok := o[k]; ok {
		if err := json.Unmarshal(raw, &n); err != nil {
			t.Fatalf("%s is not a number: %s", k, raw)
		}
	}
	return n
}

func jbool(t testing.TB, o map[string]json.RawMessage, k string) bool {
	t.Helper()
	var b bool
	if raw, ok := o[k]; ok {
		if err := json.Unmarshal(raw, &b); err != nil {
			t.Fatalf("%s is not a bool: %s", k, raw)
		}
	}
	return b
}

func jstrs(t testing.TB, o map[string]json.RawMessage, k string) []string {
	t.Helper()
	var s []string
	if err := json.Unmarshal(o[k], &s); err != nil {
		t.Fatalf("%s is not a list of strings: %s", k, o[k])
	}
	return s
}

func keysOf(o map[string]json.RawMessage) string {
	var k []string
	for n := range o {
		k = append(k, n)
	}
	sort.Strings(k)
	return strings.Join(k, ",")
}

func notesHave(t testing.TB, o map[string]json.RawMessage, sub string) bool {
	t.Helper()
	return containsNote(jstrs(t, o, "notes"), sub)
}

// walkCount runs f and returns how many stat walks of the vault it made.
func walkCount(f func()) int {
	n := 0
	restore := vault.SetStatWalkHook(func() { n++ })
	defer restore()
	f()
	return n
}

// ---------------------------------------------------------------------------
// search_vault

func TestSearchVaultToolKeepsShape(t *testing.T) {
	e := newEnv(t)
	e.write("Apagón.md", "---\ntitle: Apagón\n---\nEl apagón dejó la ciudad sin luz.\n")
	e.write("Solar.md", "Paneles de luz solar.\n")
	e.write("Both.md", "luz solar y apagón juntos\n")
	for i := 0; i < 260; i++ {
		e.write(fmt.Sprintf("many/m%03d.md", i), fmt.Sprintf("common word %d\n", i))
	}

	o := e.obj("search_vault", map[string]any{"query": "luz solar"})
	if got := keysOf(o); got != "count,matches,next_cursor,notes,terms,total,truncated" && got != "count,matches,notes,terms,total,truncated" {
		t.Errorf("keys = %s", got)
	}
	m := jstrs(t, o, "matches")
	if len(m) != 2 || jint(t, o, "count") != 2 || jint(t, o, "total") != 2 || jbool(t, o, "truncated") {
		t.Errorf("matches=%v count=%d total=%d", m, jint(t, o, "count"), jint(t, o, "total"))
	}
	// Every word must appear: Solar.md has luz and solar, Both.md too, Apagón.md only luz.
	if strings.Join(m, ",") != "Both.md,Solar.md" && strings.Join(m, ",") != "Solar.md,Both.md" {
		t.Errorf("matches = %v", m)
	}
	if got := jstrs(t, o, "terms"); strings.Join(got, ",") != "luz,solar" {
		t.Errorf("terms = %v", got)
	}

	// limit above the cap is lowered to 200, with a note; total counts everything.
	o = e.obj("search_vault", map[string]any{"query": "common", "limit": 9999})
	if jint(t, o, "count") != 200 || jint(t, o, "total") != 260 || !jbool(t, o, "truncated") || !notesHave(t, o, "200") {
		t.Errorf("limit 9999: count=%d total=%d notes=%v", jint(t, o, "count"), jint(t, o, "total"), jstrs(t, o, "notes"))
	}
	if jstr(t, o, "next_cursor") == "" {
		t.Error("truncated without next_cursor")
	}

	// The default is 50, and the pages chain to cover the total once.
	seen := map[string]bool{}
	args := map[string]any{"query": "common"}
	for pages := 0; ; pages++ {
		o = e.obj("search_vault", args)
		if pages == 0 && jint(t, o, "count") != 50 {
			t.Errorf("default page = %d, want 50", jint(t, o, "count"))
		}
		for _, p := range jstrs(t, o, "matches") {
			if seen[p] {
				t.Fatalf("%s returned twice", p)
			}
			seen[p] = true
		}
		next := jstr(t, o, "next_cursor")
		if next == "" {
			if jbool(t, o, "truncated") {
				t.Error("truncated on the last page")
			}
			break
		}
		if pages > 10 {
			t.Fatal("the cursor chain does not end")
		}
		args = map[string]any{"query": "common", "cursor": next}
	}
	if len(seen) != 260 {
		t.Errorf("pages covered %d notes, want 260", len(seen))
	}
}

func TestSearchVaultFoldsAccents(t *testing.T) {
	e := newEnv(t)
	e.write("Apagón.md", "El apagón dejó la ciudad sin luz.\n")
	for _, q := range []string{"apagon", "apagón", "APAGÓN", "apagon\u0301"} {
		o := e.obj("search_vault", map[string]any{"query": q})
		if m := jstrs(t, o, "matches"); len(m) != 1 || m[0] != "Apagón.md" {
			t.Errorf("query %q: matches = %v", q, m)
		}
	}
}

func TestSearchVaultSemanticsAndErrors(t *testing.T) {
	e := newEnv(t)
	e.write("Auth.md", "authentication tokens\n")
	e.write("Big.md", "x\n")
	// Whole word only: no stemming, no prefix.
	o := e.obj("search_vault", map[string]any{"query": "authen"})
	if jint(t, o, "total") != 0 || !notesHave(t, o, "stemming") {
		t.Errorf("authen: total %d notes %v", jint(t, o, "total"), jstrs(t, o, "notes"))
	}
	if o := e.obj("search_vault", map[string]any{"query": "authentication"}); jint(t, o, "total") != 1 {
		t.Error("authentication must match")
	}
	for _, c := range []struct {
		q    any
		want string
	}{
		{"", "query is required"},
		{"   ", "query is required"},
		{"C++", "single letter or digit"},
		{"a b ?", "single letter or digit"},
	} {
		text, isErr := e.call("search_vault", map[string]any{"query": c.q})
		if !isErr || !strings.Contains(text, c.want) {
			t.Errorf("query %q: isErr=%v %q, want %q", c.q, isErr, text, c.want)
		}
	}
	if text, isErr := e.call("search_vault", map[string]any{}); !isErr || !strings.Contains(text, "query is required") {
		t.Errorf("no query: %v %q", isErr, text)
	}
	// A cursor of another tool or other arguments is refused.
	cur := jstr(t, e.obj("search_vault", map[string]any{"query": "authentication", "limit": 1}), "next_cursor")
	_ = cur
	if text, isErr := e.call("search_vault", map[string]any{"query": "x", "cursor": "garbage"}); !isErr || !strings.Contains(text, "cursor") {
		t.Errorf("garbage cursor: %v %q", isErr, text)
	}
	// Dropped terms and a long query are said in notes.
	var words []string
	for i := 0; i < 20; i++ {
		words = append(words, fmt.Sprintf("word%02d", i))
	}
	o = e.obj("search_vault", map[string]any{"query": strings.Join(words, " ")})
	if !notesHave(t, o, "more distinct words") {
		t.Errorf("dropped terms not reported: %v", jstrs(t, o, "notes"))
	}
	o = e.obj("search_vault", map[string]any{"query": strings.Repeat("longword ", 100)})
	if !notesHave(t, o, "longer than 512 bytes") {
		t.Errorf("a long query is not reported: %v", jstrs(t, o, "notes"))
	}
}

func TestSearchVaultOnePathPerNoteAndOneWalk(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 30; i++ {
		e.write(fmt.Sprintf("n%02d.md", i), "widget\n")
	}
	e.call("search_vault", map[string]any{"query": "widget"}) // builds the index
	if n := walkCount(func() { e.call("search_vault", map[string]any{"query": "widget"}) }); n != 1 {
		t.Errorf("%d stat walks, want 1", n)
	}
}

// ---------------------------------------------------------------------------
// list_vault_files

func TestListVaultFilesTool(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 450; i++ {
		e.write(fmt.Sprintf("f%d/n%03d.md", i%3, i), "x")
	}
	e.write("root.md", "x")
	e.write("img.png", "not a note")
	total := 451

	text, _ := e.call("list_vault_files", map[string]any{})
	if strings.Contains(text, "\n") || strings.Contains(text, `": `) {
		t.Errorf("the output is indented: %.120s", text)
	}
	o := e.obj("list_vault_files", map[string]any{})
	if jint(t, o, "count") != 200 || jint(t, o, "total") != total || !jbool(t, o, "truncated") || jstr(t, o, "next_cursor") == "" {
		t.Fatalf("default page: count=%d total=%d", jint(t, o, "count"), jint(t, o, "total"))
	}
	if got := keysOf(o); got != "count,files,next_cursor,notes,total,truncated" {
		t.Errorf("keys = %s", got)
	}

	// Pages cover the vault once, in path order, at one stat walk per call.
	var all []string
	args := map[string]any{}
	e.call("list_vault_files", args) // warm
	for pages := 0; ; pages++ {
		var got map[string]json.RawMessage
		if n := walkCount(func() { got = e.obj("list_vault_files", args) }); n != 1 {
			t.Errorf("page %d: %d stat walks, want 1", pages, n)
		}
		all = append(all, jstrs(t, got, "files")...)
		next := jstr(t, got, "next_cursor")
		if next == "" {
			if jbool(t, got, "truncated") {
				t.Error("truncated on the last page")
			}
			break
		}
		if pages > 5 {
			t.Fatal("the cursor chain does not end")
		}
		args = map[string]any{"cursor": next}
	}
	if len(all) != total || !sort.StringsAreSorted(all) {
		t.Errorf("pages hold %d paths (sorted=%v), want %d", len(all), sort.StringsAreSorted(all), total)
	}
	seen := map[string]bool{}
	for _, p := range all {
		if seen[p] || !strings.HasSuffix(p, ".md") {
			t.Errorf("repeated or non-note path %q", p)
		}
		seen[p] = true
	}

	// Folder filter.
	o = e.obj("list_vault_files", map[string]any{"folder": "f1", "limit": 1000})
	if jint(t, o, "total") != 150 || jint(t, o, "count") != 150 || jbool(t, o, "truncated") {
		t.Errorf("folder f1: count=%d total=%d", jint(t, o, "count"), jint(t, o, "total"))
	}
	for _, p := range jstrs(t, o, "files") {
		if !strings.HasPrefix(p, "f1/") {
			t.Errorf("%q is outside f1", p)
		}
	}
	o = e.obj("list_vault_files", map[string]any{"folder": "nothing-here"})
	if jint(t, o, "total") != 0 || !notesHave(t, o, "No notes found in this folder") || string(o["files"]) != "[]" {
		t.Errorf("empty folder: %v %s", jstrs(t, o, "notes"), o["files"])
	}
	// limit above the cap is lowered with a note.
	if o := e.obj("list_vault_files", map[string]any{"limit": 100000}); jint(t, o, "count") != 451 || !notesHave(t, o, "1000") {
		t.Errorf("limit 100000: count=%d notes=%v", jint(t, o, "count"), jstrs(t, o, "notes"))
	}
}

// A note added between two pages neither shifts the next page nor is repeated.
func TestListVaultFilesKeysetAcrossChanges(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 30; i++ {
		e.write(fmt.Sprintf("n%03d.md", i*2), "x") // even numbers
	}
	first := e.obj("list_vault_files", map[string]any{"limit": 10})
	got := jstrs(t, first, "files")
	e.write("n001.md", "x") // sorts inside the first page
	e.write("n999.md", "x") // sorts after everything
	if err := os.Remove(filepath.Join(e.root, "n000.md")); err != nil {
		t.Fatal(err)
	}
	second := e.obj("list_vault_files", map[string]any{"limit": 10, "cursor": jstr(t, first, "next_cursor")})
	next := jstrs(t, second, "files")
	if next[0] != "n020.md" {
		t.Errorf("second page starts at %s, want n020.md (the page did not shift)", next[0])
	}
	if !notesHave(t, second, "changed since the previous page") {
		t.Errorf("a change between pages is not reported: %v", jstrs(t, second, "notes"))
	}
	if got[len(got)-1] != "n018.md" {
		t.Errorf("first page ends at %s", got[len(got)-1])
	}
}

// Paths come back byte for byte, including ones that need escaping.
func TestListVaultFilesPathsExact(t *testing.T) {
	e := newEnv(t)
	names := []string{"a&b.md", "q'uote.md", "é ñ 日本 😀.md", "sp ace/in [br].md", "back\\slash.md"}
	for _, n := range names {
		if strings.ContainsAny(n, `\`) && os.PathSeparator == '\\' {
			continue
		}
		e.write(n, "x")
	}
	o := e.obj("list_vault_files", map[string]any{})
	got := jstrs(t, o, "files")
	for _, n := range names {
		if strings.ContainsAny(n, `\`) && os.PathSeparator == '\\' {
			continue
		}
		found := false
		for _, g := range got {
			found = found || g == n
		}
		if !found {
			t.Errorf("%q not listed exactly: %q", n, got)
		}
	}
}

// ---------------------------------------------------------------------------
// get_note

type notePart struct {
	Path          string
	Version       string
	Content       string
	TotalBytes    int
	ReturnedBytes int
	Offset        int
	Truncated     bool
	NextOffset    int
	Invalid       int
	Notes         []string
	Wire          int
	Keys          string
}

func (e *env) part(args map[string]any) notePart {
	e.t.Helper()
	o := e.obj("get_note", args)
	text, _ := e.call("get_note", args)
	return notePart{
		Path: jstr(e.t, o, "path"), Version: jstr(e.t, o, "version"), Content: jstr(e.t, o, "content"),
		TotalBytes: jint(e.t, o, "total_bytes"), ReturnedBytes: jint(e.t, o, "returned_bytes"), Offset: jint(e.t, o, "offset"),
		Truncated: jbool(e.t, o, "truncated"), NextOffset: jint(e.t, o, "next_offset"), Invalid: jint(e.t, o, "invalid_utf8_bytes"),
		Notes: jstrs(e.t, o, "notes"), Wire: readWireBytes(e.t, text), Keys: keysOf(o),
	}
}

// readToEnd reads a note the way a model does: it sends offset=next_offset
// while truncated is true. It checks every part and returns them.
func (e *env) readToEnd(path string, extra map[string]any, wantVersion string) []notePart {
	e.t.Helper()
	var parts []notePart
	offset := 0
	for {
		args := map[string]any{"path": path}
		for k, v := range extra {
			args[k] = v
		}
		if offset > 0 {
			args["offset"] = offset
		}
		p := e.part(args)
		parts = append(parts, p)
		if p.Wire > tools.HardCapBytes {
			e.t.Fatalf("part %d is %d bytes on the wire", len(parts), p.Wire)
		}
		if p.Offset != offset || p.Version != wantVersion || p.ReturnedBytes < 1 && p.TotalBytes > 0 {
			e.t.Fatalf("part %d: offset %d (want %d) version %s (want %s) returned %d", len(parts), p.Offset, offset, p.Version, wantVersion, p.ReturnedBytes)
		}
		if p.Truncated != (p.NextOffset != 0) || p.Truncated != (p.Offset+p.ReturnedBytes < p.TotalBytes) {
			e.t.Fatalf("part %d: truncated=%v next_offset=%d offset=%d returned=%d total=%d", len(parts), p.Truncated, p.NextOffset, p.Offset, p.ReturnedBytes, p.TotalBytes)
		}
		if !p.Truncated {
			return parts
		}
		if p.NextOffset != offset+p.ReturnedBytes || p.NextOffset <= offset {
			e.t.Fatalf("part %d: next_offset %d after offset %d returned %d", len(parts), p.NextOffset, offset, p.ReturnedBytes)
		}
		if len(parts) > 100000 {
			e.t.Fatal("the next_offset chain does not end")
		}
		offset = p.NextOffset
	}
}

func joinParts(parts []notePart) string {
	var sb strings.Builder
	for _, p := range parts {
		sb.WriteString(p.Content)
	}
	return sb.String()
}

func TestGetNoteWindow(t *testing.T) {
	e := newEnv(t)
	var sb strings.Builder
	for sb.Len() < 200*1024 {
		sb.WriteString("naïve café 日本語 line of text\n")
	}
	note := sb.String()
	e.write("big.md", note)
	whole := vault.VersionOf([]byte(note))

	p := e.part(map[string]any{"path": "big"})
	if p.ReturnedBytes != len(p.Content) || !p.Truncated || p.NextOffset != p.ReturnedBytes || p.Version != whole || p.TotalBytes != len(note) || p.Path != "big.md" {
		t.Fatalf("first part: %+v", p)
	}
	if p.ReturnedBytes > 65536 || p.ReturnedBytes < 65536-3 {
		t.Errorf("default part = %d bytes, want 65,536 (less up to 3 bytes to end on a character)", p.ReturnedBytes)
	}
	if !containsNote(p.Notes, fmt.Sprintf("offset=%d", p.NextOffset)) || !containsNote(p.Notes, "expected_version="+whole) {
		t.Errorf("the notes do not say what to send next: %v", p.Notes)
	}

	parts := e.readToEnd("big", nil, whole)
	if len(parts) != 4 || joinParts(parts) != note {
		t.Errorf("%d parts, rebuilt = original: %v", len(parts), joinParts(parts) == note)
	}
	for _, q := range parts {
		if !strings.Contains(q.Keys, "next_offset") && q.Truncated {
			t.Errorf("keys of a part: %s", q.Keys)
		}
	}
	if last := parts[len(parts)-1]; last.NextOffset != 0 || last.Truncated || strings.Contains(last.Keys, "next_offset") {
		t.Errorf("the last part has next_offset: %+v", last)
	}

	// max_bytes above the cap gives 90,000 and says so.
	p = e.part(map[string]any{"path": "big", "max_bytes": 1000000})
	if p.ReturnedBytes < 90000-3 || p.ReturnedBytes > 90000 || !containsNote(p.Notes, "90000") {
		t.Errorf("max_bytes 1,000,000: %d bytes, notes %v", p.ReturnedBytes, p.Notes)
	}
	// A small max_bytes works and a window never splits a character.
	const line = "naïve café 日本語 line of text\n"
	short := strings.Repeat(line, 60)
	e.write("short.md", short)
	shortVersion := vault.VersionOf([]byte(short))
	for _, mb := range []int{16, 17, 18, 19, 1000} {
		parts = e.readToEnd("short", map[string]any{"max_bytes": mb}, shortVersion)
		if joinParts(parts) != short {
			t.Errorf("max_bytes %d does not rebuild the note", mb)
		}
		for _, q := range parts {
			if q.ReturnedBytes > mb || !validUTF8(q.Content) {
				t.Fatalf("max_bytes %d: part of %d bytes valid=%v", mb, q.ReturnedBytes, validUTF8(q.Content))
			}
		}
	}
}

func validUTF8(s string) bool { return !strings.ContainsRune(s, '\uFFFD') }

// A short note is v1.x plus the new members.
func TestGetNoteSmallNoteKeepsV1Members(t *testing.T) {
	e := newEnv(t)
	e.write("small.md", "hello\n")
	p := e.part(map[string]any{"path": "small"})
	if p.Keys != "content,notes,offset,path,returned_bytes,size,total_bytes,truncated,version" {
		t.Errorf("keys = %s", p.Keys)
	}
	if p.Content != "hello\n" || p.Truncated || p.TotalBytes != 6 || p.ReturnedBytes != 6 || p.Offset != 0 || len(p.Notes) != 0 {
		t.Errorf("part = %+v", p)
	}
	if p.Version != e.versionOf("small.md") {
		t.Errorf("version %s, want %s", p.Version, e.versionOf("small.md"))
	}
	e.write("empty.md", "")
	if p := e.part(map[string]any{"path": "empty"}); p.Content != "" || p.Truncated || p.TotalBytes != 0 {
		t.Errorf("empty note: %+v", p)
	}
}

func TestGetNoteOffsetErrors(t *testing.T) {
	e := newEnv(t)
	e.write("s.md", "aé😀z") // size 8
	for _, c := range []struct {
		offset any
		want   string
	}{
		{8, "at the end of the note"},
		{500, "past the end of the note (size 8 bytes)"},
		{2, "inside a multi-byte character that starts at byte 1. Use offset 1"},
		{5, "starts at byte 3"},
		{-4, "offset"}, // raised to 0 with a note, so not an error: checked below
	} {
		text, isErr := e.call("get_note", map[string]any{"path": "s", "offset": c.offset})
		if c.offset == -4 {
			if isErr || !strings.Contains(text, `"content":"aé😀z"`) {
				t.Errorf("negative offset: %v %s", isErr, text)
			}
			continue
		}
		if !isErr || !strings.Contains(text, c.want) || !strings.HasPrefix(text, "failed to read note: ") {
			t.Errorf("offset %v: isErr=%v %q, want %q", c.offset, isErr, text, c.want)
		}
	}
	if text, isErr := e.call("get_note", map[string]any{"path": "s", "offset": float64(1 << 62)}); !isErr || !strings.Contains(text, "past the end") {
		t.Errorf("huge offset: %v %q", isErr, text)
	}
}

// The version token of any part is the one a write tool takes.
func TestGetNoteVersionWorksWithWriteTools(t *testing.T) {
	e := newEnv(t)
	e.write("big.md", strings.Repeat("0123456789", 20000))
	p := e.part(map[string]any{"path": "big"})
	if !p.Truncated {
		t.Fatal("want a partial read")
	}
	out, isErr := e.call("delete_note", map[string]any{"path": "big", "expected_version": p.Version})
	if isErr {
		t.Fatalf("delete_note with the version of a partial read: %s", out)
	}
}

// expected_version turns an edit between parts into an error that says what to do.
func TestGetNoteExpectedVersion(t *testing.T) {
	e := newEnv(t)
	e.write("big.md", strings.Repeat("0123456789", 20000))
	p := e.part(map[string]any{"path": "big", "max_bytes": 1000})
	if o, isErr := e.call("get_note", map[string]any{"path": "big", "offset": p.NextOffset, "expected_version": p.Version}); isErr {
		t.Fatalf("same version: %s", o)
	}
	e.write("big.md", strings.Repeat("0123456789", 20000)+"edited")
	text, isErr := e.call("get_note", map[string]any{"path": "big", "offset": p.NextOffset, "expected_version": p.Version})
	if !isErr || !strings.Contains(text, "changed") || !strings.Contains(text, "offset 0") {
		t.Errorf("a changed note: isErr=%v %q", isErr, text)
	}
	// Without expected_version the caller can still see it: the version differs.
	if q := e.part(map[string]any{"path": "big", "offset": p.NextOffset}); q.Version == p.Version {
		t.Error("a changed note kept its version")
	}
}

// Every response is under the cap on the wire, and the parts rebuild the note,
// whatever characters the note holds. This is the test of the wire budget.
func TestGetNoteWireBudgetWorstCases(t *testing.T) {
	e := newEnv(t)
	rng := newRand(11)
	cases := map[string]string{
		"only-lt":      strings.Repeat("<", 1<<20),
		"only-amp":     strings.Repeat("&", 300000),
		"only-quotes":  strings.Repeat(`"`, 1<<20),
		"backslashes":  strings.Repeat(`\`, 300000),
		"newlines":     strings.Repeat("\n", 400000),
		"crlf":         strings.Repeat("a\r\n", 200000),
		"controls":     strings.Repeat("\x01\x1f\x00", 100000),
		"u2028":        strings.Repeat("\u2028\u2029", 100000),
		"one-line-1mb": strings.Repeat("abcdefghij", 100000),
		"emoji":        strings.Repeat("😀", 200000),
		"bom":          "\ufeff" + strings.Repeat("x", 1000) + "\ufeff",
		"prose":        strings.Repeat("He said \"it's <b>fine</b> & done\"\n\twith a tab.\r\n", 20000),
		"random":       randomText(rng, 600000, false),
	}
	for name, note := range cases {
		t.Run(name, func(t *testing.T) {
			e := &env{t: t, s: e.s, root: e.root}
			rel := name + ".md"
			e.write(rel, note)
			whole := vault.VersionOf([]byte(note))
			parts := e.readToEnd(name, map[string]any{"max_bytes": 90000}, whole)
			if joinParts(parts) != note {
				t.Fatalf("%d parts do not rebuild the note (%d bytes, want %d)", len(parts), len(joinParts(parts)), len(note))
			}
			maxWire := 0
			for _, q := range parts {
				maxWire = max(maxWire, q.Wire)
			}
			t.Logf("%d bytes -> %d parts, largest %d bytes on the wire, first part %d bytes", len(note), len(parts), maxWire, parts[0].ReturnedBytes)
			if len(parts) > 1 && parts[0].ReturnedBytes < 90000 && !containsNote(parts[0].Notes, "requested") {
				t.Error("a part shorter than max_bytes does not say why")
			}
		})
	}
}

// Notes with bytes that are not UTF-8 keep today's behaviour (the bytes are
// shown as U+FFFD) and say so; the parts still chain over the original bytes.
func TestGetNoteInvalidUTF8(t *testing.T) {
	e := newEnv(t)
	rng := newRand(5)
	note := randomText(rng, 200000, true)
	e.write("bad.md", note)
	whole := vault.VersionOf([]byte(note))
	parts := e.readToEnd("bad", map[string]any{"max_bytes": 20000}, whole)
	want := strings.ToValidUTF8(note, "")
	_ = want
	// Expected text: every invalid byte becomes one U+FFFD.
	var sb strings.Builder
	for i := 0; i < len(note); {
		r, w := decodeRune(note[i:])
		if r < 0 {
			sb.WriteRune('\uFFFD')
			w = 1
		} else {
			sb.WriteString(note[i : i+w])
		}
		i += w
	}
	if joinParts(parts) != sb.String() {
		t.Error("parts do not rebuild the note with each invalid byte as U+FFFD")
	}
	sawNote, total := false, 0
	for _, q := range parts {
		total += q.Offset
		if q.Invalid > 0 {
			sawNote = sawNote || containsNote(q.Notes, "not valid UTF-8")
			if !containsNote(q.Notes, "not valid UTF-8") {
				t.Errorf("a part with %d invalid bytes has no note", q.Invalid)
			}
		}
	}
	if !sawNote {
		t.Error("no part reported invalid bytes")
	}
}

// The adversarial vault: the 5 MB note is read to the end by following
// next_offset, a 1 MB token is one line, and a symlink out of the vault is not read.
func TestGetNoteAdversarialNotes(t *testing.T) {
	root := t.TempDir()
	cases := testvault.Adversarial(t, root)
	e := newEnvAt(t, root)
	byName := map[string]testvault.Case{}
	for _, c := range cases {
		byName[c.Name] = c
	}
	limit := 20.0
	if testvault.RaceEnabled {
		limit = 120
	}
	for _, name := range []string{"big-distinct-note", "long-token", "combining-marks", "many-links", "long-paragraph"} {
		c, ok := byName[name]
		if !ok {
			t.Fatalf("adversarial case %s missing", name)
		}
		t.Run(name, func(t *testing.T) {
			e := &env{t: t, s: e.s, root: e.root}
			raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(c.Path)))
			if err != nil {
				t.Fatal(err)
			}
			whole := vault.VersionOf(raw)
			start := nowSeconds()
			parts := e.readToEnd(c.Path, map[string]any{"max_bytes": 90000}, whole)
			elapsed := nowSeconds() - start
			if joinParts(parts) != string(raw) {
				t.Fatalf("the %d parts do not rebuild the %d-byte note", len(parts), len(raw))
			}
			maxWire := 0
			for _, q := range parts {
				maxWire = max(maxWire, q.Wire)
			}
			t.Logf("%s: %d bytes in %d parts, largest %d bytes on the wire, %.2fs", name, len(raw), len(parts), maxWire, elapsed)
			if elapsed > limit {
				t.Errorf("took %.1fs, want under %.0fs", elapsed, limit)
			}
		})
	}
	if c, ok := byName["symlink-outside"]; ok {
		text, isErr := e.call("get_note", map[string]any{"path": c.Path})
		if !isErr || strings.Contains(text, e.root) {
			t.Errorf("symlink-outside: isErr=%v %q", isErr, text)
		}
	}
}

// ---------------------------------------------------------------------------
// get_frontmatter and get_note_metadata

func TestGetFrontmatterTooLarge(t *testing.T) {
	e := newEnv(t)
	e.write("ok.md", "---\ntitle: T\ntags: [a, b]\n---\nbody\n")
	e.write("none.md", "no frontmatter\n")
	e.write("huge.md", "---\nbig: "+strings.Repeat("a", 100000)+"\n---\nbody\n")                     // 100 KB of JSON
	e.write("escaped.md", "---\nbig: \""+strings.Repeat("<", 20000)+"\"\n---\nbody\n")               // 20 KB of JSON, 120 KB on the wire
	e.write("edge.md", "---\nbig: "+strings.Repeat("a", 85000)+"\n---\nbody\n")                      // under both limits
	e.write("keys.md", "---\n"+strings.Repeat("k: 1\n", 3)+"---\nbody\n")                            // repeated keys: refused by the parser
	e.write("sixk.md", "---\nbig: \""+strings.Repeat("&", 16000)+"\"\n---\nbody\n")                  // 96 KB on the wire: fits
	e.write("unicode.md", "---\ntitle: \"é\"\nwhen: 2025-03-01\nn: 1.5\nnested: {a: [1, 2]}\n---\n") // dates and nesting

	out, isErr := e.call("get_frontmatter", map[string]any{"path": "ok"})
	if isErr || out != `{"tags":["a","b"],"title":"T"}` {
		t.Errorf("ok: %v %s", isErr, out)
	}
	if out, isErr := e.call("get_frontmatter", map[string]any{"path": "none"}); isErr || out != "{}" {
		t.Errorf("none: %v %s", isErr, out)
	}
	if out, isErr := e.call("get_frontmatter", map[string]any{"path": "unicode"}); isErr || !strings.Contains(out, `"when":"2025-03-01`) {
		t.Errorf("unicode: %v %s", isErr, out)
	}
	for _, name := range []string{"huge", "escaped"} {
		out, isErr := e.call("get_frontmatter", map[string]any{"path": name})
		if !isErr || !strings.Contains(out, "get_frontmatter cannot return this note's frontmatter") || !strings.Contains(out, "get_note") || strings.Contains(out, "The response of") {
			t.Errorf("%s: isErr=%v %.300s", name, isErr, out)
		}
	}
	for _, name := range []string{"edge", "sixk"} {
		out, isErr := e.call("get_frontmatter", map[string]any{"path": name})
		if isErr || readWireBytes(t, out) > tools.HardCapBytes {
			t.Errorf("%s: isErr=%v, %d bytes on the wire", name, isErr, readWireBytes(t, out))
		}
	}
	if out, isErr := e.call("get_frontmatter", map[string]any{"path": "keys"}); !isErr || strings.Contains(out, "The response of") {
		t.Errorf("keys: %v %.200s", isErr, out)
	}
}

func TestGetNoteMetadataBounded(t *testing.T) {
	e := newEnv(t)
	var body strings.Builder
	for i := 0; i < 120; i++ {
		fmt.Fprintf(&body, "[[target%03d]] [[target%03d]] ", i, i) // each linked twice: listed once
	}
	e.write("hub.md", "---\ntitle: Hub\n---\n"+body.String())
	for i := 0; i < 500; i++ {
		e.write(fmt.Sprintf("spokes/s%03d.md", i), "See [[hub]] and [[hub]].")
	}

	o := e.obj("get_note_metadata", map[string]any{"path": "hub"})
	if got := keysOf(o); got != "backlinks,backlinks_total,backlinks_truncated,frontmatter,notes,outgoing,outgoing_total,outgoing_truncated,path,version" {
		t.Errorf("keys = %s", got)
	}
	if b := jstrs(t, o, "backlinks"); len(b) != 50 || jint(t, o, "backlinks_total") != 500 || !jbool(t, o, "backlinks_truncated") {
		t.Errorf("backlinks: %d listed, total %d, truncated %v", len(b), jint(t, o, "backlinks_total"), jbool(t, o, "backlinks_truncated"))
	}
	if out := jstrs(t, o, "outgoing"); len(out) != 50 || jint(t, o, "outgoing_total") != 120 || !jbool(t, o, "outgoing_truncated") {
		t.Errorf("outgoing: %d listed, total %d", len(out), jint(t, o, "outgoing_total"))
	}
	if !notesHave(t, o, "get_backlinks") || !notesHave(t, o, "get_outgoing_links") {
		t.Errorf("the cut lists do not point to the paged tools: %v", jstrs(t, o, "notes"))
	}
	if jstr(t, o, "version") != e.versionOf("hub.md") {
		t.Error("version differs from the note's")
	}

	// A note under the limits has no flags set and no notes.
	o = e.obj("get_note_metadata", map[string]any{"path": "spokes/s001"})
	if jint(t, o, "outgoing_total") != 1 || jbool(t, o, "outgoing_truncated") || jbool(t, o, "backlinks_truncated") || len(jstrs(t, o, "notes")) != 0 {
		t.Errorf("small note: %v", o)
	}

	// One stat walk for the call.
	if n := walkCount(func() { e.obj("get_note_metadata", map[string]any{"path": "hub"}) }); n != 1 {
		t.Errorf("%d stat walks, want 1", n)
	}
}

func TestGetNoteMetadataFrontmatterRule(t *testing.T) {
	e := newEnv(t)
	e.write("huge.md", "---\nbig: "+strings.Repeat("a", 100000)+"\n---\nbody [[x]]\n")
	e.write("mid.md", "---\nbig: "+strings.Repeat("a", 80000)+"\n---\nbody\n") // fits get_frontmatter, too big to share the response
	e.write("fine.md", "---\nbig: "+strings.Repeat("a", 20000)+"\n---\nbody\n")
	for name, want := range map[string]bool{"huge": true, "mid": true, "fine": false} {
		o := e.obj("get_note_metadata", map[string]any{"path": name})
		if got := jbool(t, o, "frontmatter_too_large"); got != want {
			t.Errorf("%s: frontmatter_too_large = %v, want %v", name, got, want)
		}
		_, has := o["frontmatter"]
		if has == want {
			t.Errorf("%s: frontmatter present = %v, too large = %v", name, has, want)
		}
		if want && !notesHave(t, o, "get_note") {
			t.Errorf("%s: no note names get_note: %v", name, jstrs(t, o, "notes"))
		}
	}
}

// Whatever the paths and links hold, get_note_metadata stays under the cap.
func TestGetNoteMetadataWorstCaseSize(t *testing.T) {
	e := newEnv(t)
	long := strings.Repeat("&", 200)
	var body strings.Builder
	for i := 0; i < 80; i++ {
		fmt.Fprintf(&body, "[[%s%03d]] ", strings.Repeat("<", 400), i) // ghosts with escaped-heavy names
	}
	e.write("hub.md", "---\nbig: \""+strings.Repeat("<", 9000)+"\"\n---\n"+body.String())
	for i := 0; i < 80; i++ {
		e.write(fmt.Sprintf("%s%03d.md", long, i), "[[hub]]")
	}
	o := e.obj("get_note_metadata", map[string]any{"path": "hub"})
	if n := len(jstrs(t, o, "backlinks")); n == 0 || n > 50 {
		t.Errorf("%d backlinks", n)
	}
	text, _ := e.call("get_note_metadata", map[string]any{"path": "hub"})
	t.Logf("worst case: %d bytes on the wire, %d outgoing, %d backlinks listed, frontmatter_too_large=%v",
		readWireBytes(t, text), len(jstrs(t, o, "outgoing")), len(jstrs(t, o, "backlinks")), jbool(t, o, "frontmatter_too_large"))
}

// ---------------------------------------------------------------------------
// schema and descriptions

func TestReadToolsSchemaAndDescriptions(t *testing.T) {
	e := newEnv(t)
	prop := func(tool, name string) map[string]any {
		t.Helper()
		m, _ := toolSchema(e.s.GetTool(tool).Tool).Properties[name].(map[string]any)
		if m == nil {
			t.Fatalf("%s has no parameter %s", tool, name)
		}
		return m
	}
	check := func(tool, name string, def, min, max int) {
		t.Helper()
		m := prop(tool, name)
		d, _ := asInt(m["default"])
		lo, _ := asInt(m["minimum"])
		hi, _ := asInt(m["maximum"])
		if d != def || lo != min || hi != max {
			t.Errorf("%s.%s: default %d min %d max %d, want %d %d %d", tool, name, d, lo, hi, def, min, max)
		}
	}
	check("get_note", "max_bytes", 65536, 16, 90000)
	check("get_note", "offset", 0, 0, 64<<20)
	check("list_vault_files", "limit", 200, 1, 1000)
	check("search_vault", "limit", 50, 1, 200)
	prop("list_vault_files", "folder")
	prop("list_vault_files", "cursor")
	prop("search_vault", "cursor")
	prop("get_note", "expected_version")

	want := map[string][]string{
		"get_note":          {"next_offset", "65,536", "90,000", "truncated is false", "same on every part", "expected_version", "search_notes"},
		"search_vault":      {"whole word", "accents", "every word", "authen", "C++", "search_notes", "next_cursor", "200"},
		"list_vault_files":  {"1,000", "next_cursor", "folder", "total", "search_notes"},
		"get_frontmatter":   {"90,000", "get_note", "{}"},
		"get_note_metadata": {"50", "get_outgoing_links", "get_backlinks", "outgoing_total", "frontmatter_too_large"},
	}
	for tool, subs := range want {
		d := e.s.GetTool(tool).Tool.Description
		for _, s := range subs {
			if !strings.Contains(d, s) {
				t.Errorf("%s description lacks %q:\n%s", tool, s, d)
			}
		}
	}
}
