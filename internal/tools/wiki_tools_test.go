package tools_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/tools"
)

func init() {
	// The chains run on the seeded hostile vault: its notes have no updated
	// value, so they are stale for a cutoff far in the future, and rawsrc (the
	// read-only folder of that vault, see sharedHostileSeeded) holds 70 files
	// no note links to.
	declareSweep("list_stale_notes", sweepConfig{
		Echoed:    []string{"folder", "project", "type"},
		ChainArgs: map[string]any{"before": "2999-01-01", "limit": 10}, ItemsKey: "items",
	})
	declareSweep("list_uningested_sources", sweepConfig{
		Echoed:    []string{"folder"},
		ChainArgs: map[string]any{"limit": 10}, ItemsKey: "items",
		Seed: seedRawSources,
	})
}

// hostileReadOnlyFolder is the read-only folder of the shared seeded hostile
// vault.
const hostileReadOnlyFolder = "rawsrc"

func seedRawSources(t *testing.T, e *env) {
	t.Helper()
	for i := 0; i < 70; i++ {
		e.write(fmt.Sprintf("%s/f%03d.txt", hostileReadOnlyFolder, i), "raw")
	}
}

func staleNote(title, project, typ, updated string) string {
	fm := "---\ntitle: " + fmt.Sprintf("%q", title) + "\n"
	if project != "" {
		fm += "project: " + project + "\n"
	}
	if typ != "" {
		fm += "type: " + typ + "\n"
	}
	if updated != "" {
		fm += "updated: " + updated + "\n"
	}
	return fm + "---\nbody\n"
}

// seedStale writes five stale notes (updated 2020-01-01 to 2020-01-05, in the
// folder old), a fresh one, and an old note inside the read-only folder raw.
func seedStale(e *env) {
	for i := 1; i <= 5; i++ {
		proj, typ := "alpha", "bug"
		if i > 3 {
			proj, typ = "beta", "decision"
		}
		e.write(fmt.Sprintf("old/s%d.md", i), staleNote(fmt.Sprintf("Stale %d", i), proj, typ, fmt.Sprintf("2020-01-0%d", i)))
	}
	e.write("fresh.md", staleNote("Fresh", "", "", time.Now().UTC().Format("2006-01-02")))
	e.write("raw/old.md", staleNote("Raw old", "", "", "2019-01-01"))
}

func itemPaths(t *testing.T, pages []gpage, key string) []string {
	t.Helper()
	return collect(t, pages, key, "path")
}

func TestListStaleNotesTool(t *testing.T) {
	e := newROEnv(t, []string{"raw"})
	seedStale(e)
	want := []string{"old/s1.md", "old/s2.md", "old/s3.md", "old/s4.md", "old/s5.md"}

	// Default: 90 days, age only; the read-only folder and fresh notes are out.
	// b.md, w.md and the raw files have a file time of now, so they are fresh.
	p := e.page("list_stale_notes", map[string]any{})
	sameList(t, "default", itemPaths(t, []gpage{p}, "items"), want)
	if p.num("count") != 5 || p.num("total") != 5 || p.flag("truncated") || p.str("next_cursor") != "" {
		t.Errorf("default page = %v", p.obj)
	}
	before, err := time.Parse(time.RFC3339, p.str("before"))
	if err != nil {
		t.Fatalf("before %q is not RFC 3339: %v", p.str("before"), err)
	}
	if age := time.Since(before); age < 89*24*time.Hour || age > 91*24*time.Hour {
		t.Errorf("default cutoff is %v old, want about 90 days", age)
	}
	it := p.items(t, "items")[0]
	for _, k := range []string{"path", "title", "project", "type", "date", "date_from"} {
		if _, ok := it[k]; !ok {
			t.Errorf("item lacks %s: %v", k, it)
		}
	}
	if it["date_from"] != "updated" || it["date"] != "2020-01-01T00:00:00Z" || it["title"] != "Stale 1" || it["project"] != "alpha" || it["type"] != "bug" {
		t.Errorf("first item = %v", it)
	}

	// An explicit cutoff, and the filters.
	p = e.page("list_stale_notes", map[string]any{"before": "2020-01-04"})
	sameList(t, "before", itemPaths(t, []gpage{p}, "items"), want[:3])
	if p.str("before") != "2020-01-04T00:00:00Z" {
		t.Errorf("before = %q", p.str("before"))
	}
	p = e.page("list_stale_notes", map[string]any{"project": "beta"})
	sameList(t, "project", itemPaths(t, []gpage{p}, "items"), want[3:])
	p = e.page("list_stale_notes", map[string]any{"type": "bug", "folder": "old"})
	sameList(t, "type+folder", itemPaths(t, []gpage{p}, "items"), want[:3])

	// A note with no updated value is dated by its file; the read-only folder
	// stays out whatever the cutoff.
	p = e.page("list_stale_notes", map[string]any{"before": "2999-01-01", "limit": 100})
	var sawModified bool
	for _, it := range p.items(t, "items") {
		if it["date_from"] == "modified" {
			sawModified = true
		}
		if strings.HasPrefix(it["path"].(string), "raw/") {
			t.Errorf("a read-only note is listed: %v", it)
		}
	}
	if !sawModified {
		t.Error("no item dated from the file time")
	}
}

func TestListStaleNotesBadDate(t *testing.T) {
	e := newEnv(t)
	for _, bad := range []any{"yesterday", "2020-13-45", "01/02/2020", true, []any{"2020-01-01"}} {
		text, isErr := e.call("list_stale_notes", map[string]any{"before": bad})
		if !isErr || !strings.Contains(text, "YYYY-MM-DD") || !strings.Contains(text, "RFC 3339") {
			t.Errorf("before=%v: isErr=%v %q, want an error naming the formats", bad, isErr, text)
		}
	}
}

func TestListStaleNotesCursorChain(t *testing.T) {
	e := newROEnv(t, []string{"raw"})
	seedStale(e)
	pages := e.chain("list_stale_notes", map[string]any{"limit": 2}, 10)
	if len(pages) != 3 {
		t.Fatalf("%d pages, want 3", len(pages))
	}
	sameList(t, "chain", itemPaths(t, pages, "items"), []string{"old/s1.md", "old/s2.md", "old/s3.md", "old/s4.md", "old/s5.md"})
	for i, p := range pages {
		last := i == len(pages)-1
		if p.flag("truncated") == last || (p.str("next_cursor") == "") != last || p.num("total") != 5 {
			t.Errorf("page %d: truncated=%v next=%q total=%d", i, p.flag("truncated"), p.str("next_cursor"), p.num("total"))
		}
	}
	cur := pages[0].str("next_cursor")
	if len(cur) > 4096 || strings.ContainsAny(cur, "|+/= ") {
		t.Errorf("cursor %q is not an opaque base64url value of at most 4096 bytes", cur)
	}

	// A cursor is bound to the request and to the tool.
	for _, changed := range []map[string]any{
		{"project": "alpha"}, {"type": "bug"}, {"folder": "old"}, {"before": "2020-01-04"},
	} {
		a := map[string]any{"cursor": cur, "limit": 2}
		for k, v := range changed {
			a[k] = v
		}
		text, isErr := e.call("list_stale_notes", a)
		if !isErr || !strings.Contains(text, "does not match this request") {
			t.Errorf("cursor with %v: isErr=%v %.200s", changed, isErr, text)
		}
	}
	text, isErr := e.call("list_uningested_sources", map[string]any{"cursor": cur})
	if !isErr || !strings.Contains(text, "another tool") {
		t.Errorf("a stale cursor on the sources tool: isErr=%v %.200s", isErr, text)
	}
	for _, bad := range []string{"nope", "!!!", strings.Repeat("A", 5000)} {
		text, isErr := e.call("list_stale_notes", map[string]any{"cursor": bad})
		if !isErr || !strings.Contains(text, "not valid") {
			t.Errorf("cursor %.10q: isErr=%v %.200s", bad, isErr, text)
		}
	}
	// The keyset holds the date and path: a note inserted before the position
	// does not repeat or skip anything.
	e.write("old/s9.md", staleNote("Stale 9", "", "", "2020-01-01T12:00:00Z"))
	p := e.page("list_stale_notes", map[string]any{"limit": 2, "cursor": cur})
	if got := itemPaths(t, []gpage{p}, "items"); len(got) != 2 || got[0] != "old/s3.md" {
		t.Errorf("after an insert, page 2 = %v, want it to start at old/s3.md", got)
	}
}

// 100 stale notes with 250-byte titles of characters that cost 6 bytes each on
// the wire cannot fit in one response: the page is cut by wire bytes, says so,
// and next_cursor continues after the last item that was returned.
func TestListStaleNotesTrimsByWireBytes(t *testing.T) {
	e := newEnv(t)
	const n = 100
	var want []string
	for i := 0; i < n; i++ {
		p := fmt.Sprintf("t/n%03d.md", i)
		want = append(want, p)
		e.write(p, staleNote(strings.Repeat("<", 250), "", "", fmt.Sprintf("2020-01-01T00:%02d:%02dZ", i/60, i%60)))
	}
	pages := e.chain("list_stale_notes", map[string]any{"limit": 100}, 20)
	if len(pages) < 2 {
		t.Fatalf("%d pages: the page was not cut", len(pages))
	}
	for i, p := range pages {
		if p.wire > tools.HardCapBytes {
			t.Errorf("page %d is %d bytes", i, p.wire)
		}
		if i < len(pages)-1 {
			if !p.hasNote("left out") {
				t.Errorf("page %d was cut without a note: %v", i, p.notes())
			}
			if p.num("count") >= n || p.num("count") == 0 {
				t.Errorf("page %d has %d items", i, p.num("count"))
			}
		}
	}
	sameList(t, "trimmed chain", itemPaths(t, pages, "items"), want)
}

func TestListUningestedSourcesNotConfigured(t *testing.T) {
	e := newEnv(t)
	e.write("a.md", "# A\n")
	p := e.page("list_uningested_sources", map[string]any{})
	if p.num("count") != 0 || p.num("total") != 0 || p.flag("truncated") || p.str("next_cursor") != "" {
		t.Errorf("page = %v", p.obj)
	}
	if len(p.items(t, "items")) != 0 {
		t.Error("items is not an empty list")
	}
	if !p.hasNote("no read-only folders") {
		t.Errorf("notes = %v, want the vault's explanation", p.notes())
	}
	var folders []string
	if err := json.Unmarshal(p.obj["folders"], &folders); err != nil || folders == nil || len(folders) != 0 {
		t.Errorf("folders = %s, want []", p.obj["folders"])
	}
}

func TestListUningestedSourcesTool(t *testing.T) {
	e := newROEnv(t, []string{"raw"})
	e.write("raw/x.pdf", "pdfbytes")
	e.write("raw/deep/d.md", "# D\n")
	e.write("w2.md", "[[raw/deep/d]]\n")
	p := e.page("list_uningested_sources", map[string]any{})
	// raw/a.md is linked from w.md and raw/deep/d.md from w2.md.
	it := p.items(t, "items")
	if len(it) != 2 || it[0]["path"] != "raw/deep/c.md" || it[1]["path"] != "raw/x.pdf" {
		t.Fatalf("items = %v", it)
	}
	if it[0]["kind"] != "note" || it[1]["kind"] != "file" || it[1]["size"] != float64(8) || it[0]["size"] != float64(4) {
		t.Errorf("kinds and sizes = %v", it)
	}
	if p.num("total") != 2 || p.num("count") != 2 {
		t.Errorf("counts = %v", p.obj)
	}
	var folders []string
	_ = json.Unmarshal(p.obj["folders"], &folders)
	if len(folders) != 1 || folders[0] != "raw" {
		t.Errorf("folders = %v", folders)
	}

	// folder narrows the list; a folder outside the setting is refused with the
	// configured list.
	p = e.page("list_uningested_sources", map[string]any{"folder": "raw/deep"})
	if it := p.items(t, "items"); len(it) != 1 || it[0]["path"] != "raw/deep/c.md" {
		t.Errorf("folder raw/deep: %v", it)
	}
	text, isErr := e.call("list_uningested_sources", map[string]any{"folder": "projects"})
	if !isErr || !strings.Contains(text, "raw") || !strings.Contains(text, "read-only") {
		t.Errorf("folder outside the setting: isErr=%v %q", isErr, text)
	}
}

// Hostile values never bring the absolute vault root into an answer, on a vault
// that has read-only folders (the sweep runs on one that has none).
func TestWikiToolsDoNotLeakTheRoot(t *testing.T) {
	e := newROEnv(t, []string{"raw"})
	seedStale(e)
	hostile := []string{e.root, e.root + "/raw", "../raw", "raw/../..", "\x00", "20x0-01-01", strings.Repeat("a/", 5000)}
	for _, h := range hostile {
		for _, tool := range []string{"list_stale_notes", "list_uningested_sources"} {
			for _, k := range []string{"before", "folder", "project", "type", "cursor"} {
				text, _ := e.call(tool, map[string]any{k: h})
				if strings.Contains(text, e.root) {
					t.Errorf("%s %s=%.30q holds the vault root: %.200s", tool, k, h, text)
				}
			}
		}
	}
}

func TestListUningestedSourcesCursorChain(t *testing.T) {
	e := newROEnv(t, []string{"raw"})
	for i := 0; i < 7; i++ {
		e.write(fmt.Sprintf("raw/f%02d.txt", i), "x")
	}
	// raw/a.md is linked; raw/deep/c.md and f00 to f06 are not: 8 files.
	pages := e.chain("list_uningested_sources", map[string]any{"limit": 3}, 10)
	got := itemPaths(t, pages, "items")
	if len(pages) != 3 || len(got) != 8 {
		t.Fatalf("%d pages, %d items: %v", len(pages), len(got), got)
	}
	noRepeats(t, "sources chain", got)
	cur := pages[0].str("next_cursor")
	text, isErr := e.call("list_uningested_sources", map[string]any{"cursor": cur, "folder": "raw/deep", "limit": 3})
	if !isErr || !strings.Contains(text, "does not match this request") {
		t.Errorf("a cursor with another folder: isErr=%v %.200s", isErr, text)
	}
	text, isErr = e.call("list_stale_notes", map[string]any{"cursor": cur})
	if !isErr || !strings.Contains(text, "another tool") {
		t.Errorf("a sources cursor on the stale tool: isErr=%v %.200s", isErr, text)
	}
}

func TestListUningestedSourcesTrimsByWireBytes(t *testing.T) {
	e := newROEnv(t, []string{"raw"})
	const n = 100
	var want []string
	name := strings.Repeat("&", 200) // 6 bytes each on the wire
	for i := 0; i < n; i++ {
		p := fmt.Sprintf("raw/z/%s%03d.txt", name, i)
		want = append(want, p)
		e.write(p, "x")
	}
	pages := e.chain("list_uningested_sources", map[string]any{"limit": 100, "folder": "raw/z"}, 20)
	if len(pages) < 2 {
		t.Fatalf("%d pages: the page was not cut", len(pages))
	}
	for i, p := range pages {
		if p.wire > tools.HardCapBytes {
			t.Errorf("page %d is %d bytes", i, p.wire)
		}
		if i < len(pages)-1 && !p.hasNote("left out") {
			t.Errorf("page %d was cut without a note: %v", i, p.notes())
		}
	}
	sameList(t, "trimmed chain", itemPaths(t, pages, "items"), want)
}

func TestWikiToolSchemasAndLimits(t *testing.T) {
	e := newEnv(t)
	for _, name := range []string{"list_stale_notes", "list_uningested_sources"} {
		st := e.s.GetTool(name)
		if st == nil {
			t.Fatalf("%s is not registered", name)
		}
		a := st.Tool.Annotations
		if a.ReadOnlyHint == nil || !*a.ReadOnlyHint || a.DestructiveHint == nil || *a.DestructiveHint {
			t.Errorf("%s is not annotated as a read tool", name)
		}
		props := toolSchema(st.Tool).Properties
		limit, _ := props["limit"].(map[string]any)
		def, _ := asInt(limit["default"])
		max, _ := asInt(limit["maximum"])
		if def != 50 || max != 100 {
			t.Errorf("%s limit default %d max %d, want 50 and 100", name, def, max)
		}
		if _, ok := props["cursor"]; !ok {
			t.Errorf("%s has no cursor", name)
		}
		// Read tools are lenient: an extra parameter is a note, not an error.
		if text, isErr := e.call(name, map[string]any{"zz": 1}); isErr {
			t.Errorf("%s with an unknown parameter: %s", name, text)
		}
		// A limit over the maximum is moved to it and says so.
		p := e.page(name, map[string]any{"limit": 100000})
		if !p.hasNote("limit") {
			t.Errorf("%s: no note for a clamped limit: %v", name, p.notes())
		}
	}
	stale := e.s.GetTool("list_stale_notes").Tool
	for _, want := range []string{"90 days", "read-only", "get_orphaned_notes", "list_unresolved_links", "next_cursor"} {
		if !strings.Contains(stale.Description, want) {
			t.Errorf("list_stale_notes description lacks %q", want)
		}
	}
	if _, ok := toolSchema(stale).Properties["before"]; !ok {
		t.Error("list_stale_notes has no before")
	}
	src := e.s.GetTool("list_uningested_sources").Tool
	for _, want := range []string{"read-only", "link", "frontmatter", "get_orphaned_notes", "list_unresolved_links", "next_cursor"} {
		if !strings.Contains(src.Description, want) {
			t.Errorf("list_uningested_sources description lacks %q", want)
		}
	}
}

func TestOverviewMemoryAndConventions(t *testing.T) {
	e := newEnv(t)
	type ov struct {
		Memory struct {
			Notes    *int `json:"notes"`
			Projects *int `json:"projects"`
		} `json:"memory"`
		Conventions struct {
			AgentsMD  *bool  `json:"agents_md_in_vault"`
			GuideTool string `json:"guide_tool"`
			ReadWith  string `json:"read_with"`
		} `json:"conventions"`
	}
	get := func(args map[string]any) ov {
		t.Helper()
		var o ov
		if err := json.Unmarshal([]byte(e.mustCall("get_vault_overview", args)), &o); err != nil {
			t.Fatal(err)
		}
		return o
	}
	o := get(nil)
	if o.Memory.Notes == nil || *o.Memory.Notes != 0 || o.Memory.Projects == nil || *o.Memory.Projects != 0 {
		t.Errorf("empty vault memory = %+v", o.Memory)
	}
	if o.Conventions.AgentsMD == nil || *o.Conventions.AgentsMD || o.Conventions.GuideTool != "get_agent_guide" || o.Conventions.ReadWith != "get_agent_guide" {
		t.Errorf("conventions without AGENTS.md = %+v", o.Conventions)
	}

	e.write("m/a.md", "---\nproject: alpha\ntype: bug\n---\nx\n")
	e.write("m/b.md", "---\nproject: alpha\ntype: decision\n---\nx\n")
	e.write("m/c.md", "---\nproject: Beta\ntype: bug\n---\nx\n")
	e.write("m/d.md", "---\nproject: alpha\n---\nno type: not a memory\n")
	e.write("AGENTS.md", "# Agents\n")
	for _, args := range []map[string]any{nil, {"folder": "m"}, {"project": "beta"}} {
		o = get(args)
		if *o.Memory.Notes != 3 || *o.Memory.Projects != 2 {
			t.Errorf("args %v: memory = %d notes, %d projects, want 3 and 2 (whole vault)", args, *o.Memory.Notes, *o.Memory.Projects)
		}
		if !*o.Conventions.AgentsMD || o.Conventions.ReadWith != "get_note" || o.Conventions.GuideTool != "get_agent_guide" {
			t.Errorf("conventions with AGENTS.md = %+v", o.Conventions)
		}
	}
}
