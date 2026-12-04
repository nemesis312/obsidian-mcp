package tools_test

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/tools"
)

func init() {
	declareSweep("save_memory", sweepConfig{
		Defaults: map[string]any{"project": "p", "title": "t", "type": "note", "content": "c"},
		Echoed:   []string{"title", "id", "project"}, Kind: kindDestructive,
	})
	declareSweep("materialize_lessons", sweepConfig{
		Defaults: map[string]any{"project": "p"}, Echoed: []string{"project"}, Kind: kindWrite,
	})
	declareSweep("search_memory", sweepConfig{
		Defaults: map[string]any{"query": "A"}, Echoed: []string{"query"},
		ChainArgs: map[string]any{"query": "widget", "limit": 10}, ItemsKey: "results",
		Seed: seedMemoryWidgets,
	})
	declareSweep("get_session_context", sweepConfig{Defaults: map[string]any{"project": "p"}, Echoed: []string{"project"}})
}

// seedMemoryWidgets adds 70 memory notes that say "widget", so search_memory
// has several pages on the hostile vault.
func seedMemoryWidgets(t *testing.T, e *env) {
	t.Helper()
	for i := 0; i < 70; i++ {
		e.write(fmt.Sprintf("memory/mw/note/2026-01-01-w%03d.md", i),
			fmt.Sprintf("---\nproject: mw\ntype: note\nstatus: active\n---\nwidget memo %d\n", i))
	}
}

// capMemoryCalls are the cap sweep's calls of the memory tools that only read.
var capMemoryCalls = []capCall{
	{tool: "search_memory", args: map[string]any{"query": "token memory decision"}},
	{tool: "get_session_context", args: map[string]any{}},
	// "atlas" is a project of the generated vault: about 200 typed notes.
	{tool: "get_session_context", args: map[string]any{"project": "atlas"}},
	{tool: "search_memory", args: map[string]any{"query": "the", "project": "atlas", "status": "active"}},
}

// capMemoryAdvCalls are the same on the adversarial vault: its notes carry
// huge tags, a note of 5 MB and ghosts, and hardly any project.
var capMemoryAdvCalls = []capCall{
	{tool: "search_memory", args: map[string]any{"query": "spoke see hubnote"}},
	{tool: "search_memory", args: map[string]any{"query": "distinct tokens tk1"}},
	{tool: "get_session_context", args: map[string]any{}},
}

// capMemoryWrites runs the memory write tools in the cap sweep's write step.
func capMemoryWrites(e *env, check func(e *env, tool string, args map[string]any)) {
	check(e, "save_memory", map[string]any{"project": "cap", "type": "bug", "title": "cap check", "content": "x", "outcome": "corrected", "correction": "use y"})
	check(e, "materialize_lessons", map[string]any{"project": "cap"})
}

type saveOut struct {
	Success       bool     `json:"success"`
	Action        string   `json:"action"`
	ID            string   `json:"id"`
	Path          string   `json:"path"`
	Version       string   `json:"version"`
	Superseded    []string `json:"superseded"`
	NotSuperseded []struct {
		Path   string `json:"path"`
		Reason string `json:"reason"`
	} `json:"not_superseded"`
	Notes []string `json:"notes"`
}

func (e *env) save(args map[string]any) saveOut {
	e.t.Helper()
	text, isErr := e.call("save_memory", args)
	if isErr {
		e.t.Fatalf("save_memory(%v): %s", summarize(args), text)
	}
	var o saveOut
	if err := json.Unmarshal([]byte(text), &o); err != nil {
		e.t.Fatalf("not JSON: %v: %s", err, text)
	}
	return o
}

func jsonKeys(t *testing.T, text string) []string {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(text), &m); err != nil {
		t.Fatal(err)
	}
	var keys []string
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func TestSaveMemoryTool(t *testing.T) {
	e := newEnv(t)
	base := map[string]any{"project": "obs", "type": "decision", "title": "Use sqlite", "content": "We chose sqlite for storage.", "tags": []any{"db", "storage"}, "outcome": "useful"}

	text, isErr := e.call("save_memory", base)
	if isErr {
		t.Fatalf("create: %s", text)
	}
	if got, want := strings.Join(jsonKeys(t, text), ","), "action,id,link,not_superseded,notes,path,success,superseded,version"; got != want {
		t.Errorf("result keys = %s, want %s", got, want)
	}
	var created saveOut
	_ = json.Unmarshal([]byte(text), &created)
	if !created.Success || created.Action != "created" || created.ID == "" || !strings.HasPrefix(created.Path, "memory/obs/decision/") || !strings.HasPrefix(created.Version, "sha256:") {
		t.Fatalf("created = %+v", created)
	}
	if !strings.Contains(text, `"superseded":[]`) || !strings.Contains(text, `"not_superseded":[]`) {
		t.Errorf("empty lists must be arrays: %s", text)
	}
	if len(created.Notes) != 0 {
		t.Errorf("a plain create has notes: %q", created.Notes)
	}
	if got := e.read(created.Path); !strings.Contains(got, "We chose sqlite") || !strings.Contains(got, "project: obs") {
		t.Errorf("note on disk:\n%s", got)
	}

	// The same call again is "unchanged" and writes nothing.
	before := vaultSnapshot(t, e.root)
	if again := e.save(base); again.Action != "unchanged" || again.Path != created.Path || again.ID != created.ID {
		t.Errorf("repeat = %+v", again)
	}
	if !sameSnapshot(before, vaultSnapshot(t, e.root)) {
		t.Error("an unchanged save wrote")
	}

	// New content under the same project and title updates the note: a dated
	// entry under ## Updates, the old text kept.
	upd := copyArgs(base)
	upd["content"] = "Later we added WAL mode."
	if u := e.save(upd); u.Action != "updated" || u.Path != created.Path || u.Version == created.Version {
		t.Errorf("update = %+v", u)
	}
	got := e.read(created.Path)
	if !strings.Contains(got, "## Updates") || !strings.Contains(got, "WAL mode") || !strings.Contains(got, "We chose sqlite") {
		t.Errorf("additive update lost text:\n%s", got)
	}

	// The same memory by its id.
	byID := e.save(map[string]any{"project": "obs", "type": "decision", "title": "Use sqlite", "id": created.ID, "status": "resolved"})
	if byID.Action != "updated" || byID.Path != created.Path {
		t.Errorf("by id = %+v", byID)
	}
}

func TestSaveMemoryToolRefusals(t *testing.T) {
	good := map[string]any{"project": "obs", "type": "note", "title": "T", "content": "x"}
	for name, mod := range map[string]func(a map[string]any){
		"misspelt parameter":                    func(a map[string]any) { a["contnet"] = "y" },
		"unknown parameter":                     func(a map[string]any) { a["colour"] = "red" },
		"replace_body without expected_version": func(a map[string]any) { a["replace_body"] = true },
		"empty expected_version":                func(a map[string]any) { a["expected_version"] = "" },
		"content over the cap":                  func(a map[string]any) { a["content"] = strings.Repeat("x", 64<<10+1) },
		"missing project":                       func(a map[string]any) { delete(a, "project") },
		"missing title":                         func(a map[string]any) { delete(a, "title") },
		"bad bool":                              func(a map[string]any) { a["replace_body"] = "maybe" },
		"id with a slash":                       func(a map[string]any) { a["id"] = "a/b" },
		"too many tags": func(a map[string]any) {
			var tags []any
			for i := 0; i < 21; i++ {
				tags = append(tags, fmt.Sprint("tag", i))
			}
			a["tags"] = tags
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			before := vaultSnapshot(t, e.root)
			args := copyArgs(good)
			mod(args)
			text, isErr := e.call("save_memory", args)
			if !isErr {
				t.Fatalf("not refused: %s", text)
			}
			if !sameSnapshot(before, vaultSnapshot(t, e.root)) {
				t.Errorf("the vault changed: %s", text)
			}
			if strings.Contains(text, e.root) {
				t.Errorf("the root leaks: %s", text)
			}
		})
	}
}

func TestSaveMemoryToolTagForms(t *testing.T) {
	e := newEnv(t)
	for i, tags := range []any{[]any{"alpha", "beta"}, "alpha,beta", `["alpha","beta"]`} {
		o := e.save(map[string]any{"project": "obs", "type": "note", "title": fmt.Sprintf("tags %d", i), "tags": tags})
		got := e.read(o.Path)
		if !strings.Contains(got, "alpha") || !strings.Contains(got, "beta") || strings.Contains(got, `["alpha"`) {
			t.Errorf("tags %#v gave:\n%s", tags, got)
		}
	}
}

func TestSaveMemoryToolNotes(t *testing.T) {
	e := newEnv(t)
	o := e.save(map[string]any{"project": "obs", "type": "weirdtype", "title": "odd", "content": "x"})
	if o.Action != "created" || !strings.Contains(strings.Join(o.Notes, " "), "weirdtype") {
		t.Errorf("an unknown type is accepted with a note: %+v", o)
	}
	for _, known := range []string{"useful", "Dead_End", "corrected"} {
		if o := e.save(map[string]any{"project": "obs", "type": "note", "title": "k " + known, "outcome": known}); strings.Contains(strings.Join(o.Notes, " "), "outcome") {
			t.Errorf("outcome %q is known and gets no note: %q", known, o.Notes)
		}
	}
	o = e.save(map[string]any{"project": "obs", "type": "note", "title": "meh", "outcome": "meh"})
	joined := strings.Join(o.Notes, " ")
	if !strings.Contains(joined, "outcome") || !strings.Contains(joined, "meh") || !strings.Contains(joined, "lesson") {
		t.Errorf("an unknown outcome needs a note: %q", o.Notes)
	}
	if !strings.Contains(e.read(o.Path), "outcome: meh") {
		t.Error("the outcome was not kept as sent")
	}
	// On an unchanged repeat the note is still given.
	if o2 := e.save(map[string]any{"project": "obs", "type": "note", "title": "meh", "outcome": "meh"}); o2.Action != "unchanged" || !strings.Contains(strings.Join(o2.Notes, " "), "outcome") {
		t.Errorf("repeat = %+v", o2)
	}
}

func TestSaveMemoryToolHostile(t *testing.T) {
	e := newEnv(t)
	hostile := []string{"../../etc/passwd", `..\..\x`, "CON", "a\x00b", strings.Repeat("é", 4000), "x‮y", e.root + "/A", "<script>&"}
	for _, h := range hostile {
		text, _ := e.call("save_memory", map[string]any{"project": "obs", "type": "note", "title": h, "content": "x"})
		text2, _ := e.call("save_memory", map[string]any{"project": "obs", "type": "note", "title": "t", "id": h, "content": "x"})
		text3, _ := e.call("save_memory", map[string]any{"project": h, "type": h, "title": "t", "related": []any{h}, "supersedes": h, "derived_from": []any{h}})
		for _, out := range []string{text, text2, text3} {
			out = strings.ReplaceAll(out, h, "") // the caller's own text may come back
			if strings.Contains(out, e.root) {
				t.Errorf("%q leaks the root: %s", h, out)
			}
		}
	}
	for p := range vaultSnapshot(t, e.root) {
		if !strings.HasPrefix(p, "memory") {
			t.Errorf("a file or folder outside the memory root: %q", p)
		}
		if strings.Contains(p, "..") {
			t.Errorf("a path with ..: %q", p)
		}
	}
}

func TestSaveMemoryToolSupersedes(t *testing.T) {
	e := newEnv(t)
	old := e.save(map[string]any{"project": "obs", "type": "decision", "title": "Old way", "content": "old"})
	next := e.save(map[string]any{
		"project": "obs", "type": "decision", "title": "New way", "content": "new",
		"supersedes": []any{old.Path, "no-such-note"},
	})
	if len(next.Superseded) != 1 || next.Superseded[0] != old.Path {
		t.Errorf("superseded = %q", next.Superseded)
	}
	if len(next.NotSuperseded) != 1 || next.NotSuperseded[0].Path != "no-such-note" || next.NotSuperseded[0].Reason == "" {
		t.Errorf("not_superseded = %+v", next.NotSuperseded)
	}
	if got := e.read(old.Path); !strings.Contains(got, "status: superseded") {
		t.Errorf("the old note is not marked:\n%s", got)
	}
	if got := e.read(next.Path); !strings.Contains(got, "supersedes") {
		t.Errorf("the new note has no supersedes:\n%s", got)
	}
}

func TestSaveMemoryToolSupersedesReportBounded(t *testing.T) {
	e := newEnv(t)
	var names []any
	for i := 0; i < 50; i++ {
		names = append(names, fmt.Sprintf("<%03d>", i)+strings.Repeat("<", 240))
	}
	text, wire, isErr := e.callWire("save_memory", map[string]any{"project": "obs", "type": "note", "title": "many", "supersedes": names})
	if isErr {
		t.Fatalf("%s", text)
	}
	if wire > tools.HardCapBytes {
		t.Errorf("%d bytes on the wire, cap %d", wire, tools.HardCapBytes)
	}
}

func memoryNote(project, typ, status, title, body string, extra ...string) string {
	q := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	s := fmt.Sprintf("---\nproject: %s\ntype: %s\nstatus: %s\ntitle: %s\n", project, typ, status, q(title))
	for i := 0; i+1 < len(extra); i += 2 {
		s += extra[i] + ": " + q(extra[i+1]) + "\n"
	}
	return s + "---\n" + body + "\n"
}

type searchMemOut struct {
	Total      int    `json:"total"`
	NextCursor string `json:"next_cursor"`
	Notes      []string
	Results    []struct {
		Path   string `json:"path"`
		Status string `json:"status"`
	} `json:"results"`
}

func (e *env) searchMem(tool string, args map[string]any) searchMemOut {
	e.t.Helper()
	text, isErr := e.call(tool, args)
	if isErr {
		e.t.Fatalf("%s(%v): %s", tool, summarize(args), text)
	}
	var o searchMemOut
	if err := json.Unmarshal([]byte(text), &o); err != nil {
		e.t.Fatal(err)
	}
	return o
}

func TestSearchMemoryTool(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 25; i++ {
		status := "active"
		if i%5 == 0 {
			status = "superseded"
		}
		e.write(fmt.Sprintf("memory/obs/note/2026-01-%02d-m%02d.md", i+1, i), memoryNote("obs", "note", status, fmt.Sprintf("memo %d", i), "gizmo finding "+fmt.Sprint(i)))
	}
	e.write("memory/obs/index.md", "---\nproject: obs\n---\ngizmo index\n")        // no type: not a memory
	e.write("plain/gizmo.md", "---\nproject: obs\n---\ngizmo note without type\n") // not a memory
	e.write("other/gizmo.md", "gizmo elsewhere\n")

	// The cursor chain visits every memory once.
	seen := map[string]int{}
	args := map[string]any{"query": "gizmo", "limit": 10}
	pages := 0
	for {
		o := e.searchMem("search_memory", args)
		pages++
		if o.Total != 25 {
			t.Errorf("total = %d, want 25", o.Total)
		}
		for _, r := range o.Results {
			seen[r.Path]++
			if r.Status == "" {
				t.Errorf("%s has no status", r.Path)
			}
		}
		if o.NextCursor == "" {
			break
		}
		args["cursor"] = o.NextCursor
		if pages > 10 {
			t.Fatal("the chain does not end")
		}
	}
	if len(seen) != 25 || pages != 3 {
		t.Errorf("visited %d notes in %d pages", len(seen), pages)
	}
	for p, n := range seen {
		if n != 1 || !strings.HasPrefix(p, "memory/obs/note/") {
			t.Errorf("%s seen %d times", p, n)
		}
	}

	// The same hits as search_notes with the same filters, minus what is not a memory.
	mem := e.searchMem("search_memory", map[string]any{"query": "gizmo", "project": "obs", "limit": 50})
	all := e.searchMem("search_notes", map[string]any{"query": "gizmo", "project": "obs", "limit": 50})
	var memPaths, allPaths []string
	for _, r := range mem.Results {
		memPaths = append(memPaths, r.Path)
	}
	for _, r := range all.Results {
		if strings.HasPrefix(r.Path, "memory/obs/note/") {
			allPaths = append(allPaths, r.Path)
		}
	}
	if strings.Join(memPaths, ",") != strings.Join(allPaths, ",") || len(memPaths) != 25 {
		t.Errorf("search_memory and search_notes differ:\n%v\n%v", memPaths, allPaths)
	}
	if st := e.searchMem("search_memory", map[string]any{"query": "gizmo", "status": "superseded", "limit": 50}); st.Total != 5 {
		t.Errorf("status filter: total %d, want 5", st.Total)
	}

	// The limit clamp is said.
	big := e.searchMem("search_memory", map[string]any{"query": "gizmo", "limit": 500})
	if !strings.Contains(strings.Join(big.Notes, " "), "50") {
		t.Errorf("no clamp note: %q", big.Notes)
	}
	// No query and no filter lists the newest memories.
	if l := e.searchMem("search_memory", map[string]any{"limit": 5}); l.Total != 25 || len(l.Results) != 5 {
		t.Errorf("list: total %d, %d results", l.Total, len(l.Results))
	}
}

// search_memory and search_notes share Search: a cursor of one is refused by
// the other, and the memory flag is part of what a cursor is bound to.
func TestSearchMemoryCursorIsNotInterchangeable(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 12; i++ {
		e.write(fmt.Sprintf("memory/obs/note/m%02d.md", i), memoryNote("obs", "note", "active", fmt.Sprint("m", i), "gizmo"))
	}
	a := map[string]any{"query": "gizmo", "limit": 5}
	mc := e.searchMem("search_memory", a).NextCursor
	nc := e.searchMem("search_notes", a).NextCursor
	if mc == "" || nc == "" {
		t.Fatal("no cursors")
	}
	for tool, cur := range map[string]string{"search_notes": mc, "search_memory": nc} {
		args := copyArgs(a)
		args["cursor"] = cur
		if text, isErr := e.call(tool, args); !isErr || !strings.Contains(text, "cursor") {
			t.Errorf("%s accepted the cursor of the other tool: isErr=%v %.200s", tool, isErr, text)
		}
	}
}

type ctxOut struct {
	Project  string `json:"project"`
	Sections []struct {
		Name    string `json:"name"`
		Total   int    `json:"total"`
		Omitted int    `json:"omitted"`
		Items   []struct {
			Path   string `json:"path"`
			Status string `json:"status"`
		} `json:"items"`
	} `json:"sections"`
	Projects  []string `json:"projects"`
	Truncated bool     `json:"truncated"`
	Next      []string `json:"next"`
	Notes     []string `json:"notes"`
	MaxTokens int      `json:"max_tokens"`
}

func (e *env) sessionCtx(args map[string]any) ctxOut {
	e.t.Helper()
	text, isErr := e.call("get_session_context", args)
	if isErr {
		e.t.Fatalf("get_session_context(%v): %s", summarize(args), text)
	}
	var o ctxOut
	if err := json.Unmarshal([]byte(text), &o); err != nil {
		e.t.Fatal(err)
	}
	return o
}

func (o ctxOut) section(name string) (paths []string) {
	for _, s := range o.Sections {
		if s.Name == name {
			for _, it := range s.Items {
				paths = append(paths, it.Path)
			}
		}
	}
	return paths
}

func TestGetSessionContextTool(t *testing.T) {
	e := newEnv(t)
	e.write("memory/obs/bug/open.md", memoryNote("obs", "bug", "open", "Open bug", "it breaks"))
	e.write("memory/obs/bug/done.md", memoryNote("obs", "bug", "resolved", "Done bug", "fixed"))
	e.write("memory/obs/decision/act.md", memoryNote("obs", "decision", "active", "Active decision", "we do x"))
	e.write("memory/obs/decision/old.md", memoryNote("obs", "decision", "superseded", "Old decision", "we did y"))
	e.write("memory/obs/note/les.md", memoryNote("obs", "note", "active", "A lesson", "body", "outcome", "corrected", "correction", "do not do z"))
	e.write("memory/other/note/o.md", memoryNote("other", "note", "active", "Other", "elsewhere"))

	o := e.sessionCtx(map[string]any{"project": "obs"})
	var names []string
	for _, s := range o.Sections {
		names = append(names, s.Name)
	}
	if strings.Join(names, ",") != "open_bugs,active_decisions,lessons,hubs" {
		t.Errorf("sections = %v", names)
	}
	if got := o.section("open_bugs"); len(got) != 1 || got[0] != "memory/obs/bug/open.md" {
		t.Errorf("open_bugs = %v", got)
	}
	if got := o.section("active_decisions"); len(got) != 1 || got[0] != "memory/obs/decision/act.md" {
		t.Errorf("active_decisions = %v", got)
	}
	if got := o.section("lessons"); len(got) != 1 || got[0] != "memory/obs/note/les.md" {
		t.Errorf("lessons = %v", got)
	}
	if o.MaxTokens != 4000 || o.Project != "obs" {
		t.Errorf("max_tokens %d project %q", o.MaxTokens, o.Project)
	}

	closed := e.sessionCtx(map[string]any{"project": "obs", "include_closed": true})
	if len(closed.section("open_bugs")) != 2 || len(closed.section("active_decisions")) != 2 {
		t.Errorf("include_closed: bugs %v decisions %v", closed.section("open_bugs"), closed.section("active_decisions"))
	}

	// An unknown project lists the projects; so does no project.
	for _, args := range []map[string]any{{"project": "nope"}, {}} {
		u := e.sessionCtx(args)
		if len(u.Projects) < 2 || len(u.Notes) == 0 || len(u.Sections) != 0 {
			t.Errorf("%v: projects %v notes %v sections %d", args, u.Projects, u.Notes, len(u.Sections))
		}
	}

	// A small budget keeps one item per section and says how to get more.
	for i := 0; i < 20; i++ {
		e.write(fmt.Sprintf("memory/obs/bug/more%02d.md", i), memoryNote("obs", "bug", "open", fmt.Sprint("More ", i), "text "+strings.Repeat("w ", 80)))
	}
	small := e.sessionCtx(map[string]any{"project": "obs", "max_tokens": 1})
	if !small.Truncated || len(small.Next) == 0 || len(small.section("open_bugs")) != 1 {
		t.Errorf("small budget: truncated=%v next=%v bugs=%d", small.Truncated, small.Next, len(small.section("open_bugs")))
	}
	if huge := e.sessionCtx(map[string]any{"project": "obs", "max_tokens": 99999}); huge.MaxTokens != 16000 || !strings.Contains(strings.Join(huge.Notes, " "), "16,000") && !strings.Contains(strings.Join(huge.Notes, " "), "16000") {
		t.Errorf("max_tokens clamp: %d %q", huge.MaxTokens, huge.Notes)
	}
}

// A project full of quote-heavy and angle-bracket-heavy notes stays under the
// cap at the largest budget.
func TestGetSessionContextToolQuoteHeavyUnderCap(t *testing.T) {
	e := newEnv(t)
	hostile := strings.Repeat(`"<&>`, 60)
	for i := 0; i < 300; i++ {
		typ, status := "bug", "open"
		if i%2 == 1 {
			typ, status = "decision", "active"
		}
		e.write(fmt.Sprintf("memory/q/%s/n%03d.md", typ, i),
			memoryNote("q", typ, status, fmt.Sprintf("T%d %s", i, hostile), hostile+hostile, "outcome", "corrected", "correction", hostile+hostile))
	}
	text, wire, isErr := e.callWire("get_session_context", map[string]any{"project": "q", "max_tokens": 16000})
	if isErr {
		t.Fatalf("%.300s", text)
	}
	if wire > tools.HardCapBytes {
		t.Errorf("%d bytes on the wire, cap %d", wire, tools.HardCapBytes)
	}
	var o ctxOut
	if err := json.Unmarshal([]byte(text), &o); err != nil {
		t.Fatal(err)
	}
	if !o.Truncated || len(o.Next) == 0 {
		t.Errorf("a trimmed context must say so: truncated=%v next=%v", o.Truncated, o.Next)
	}
}

type matOut struct {
	Success        bool     `json:"success"`
	Path           string   `json:"path"`
	Version        string   `json:"version"`
	Action         string   `json:"action"`
	Lessons        int      `json:"lessons"`
	Total          int      `json:"total"`
	DryRun         bool     `json:"dry_run"`
	Block          string   `json:"block"`
	BlockTruncated bool     `json:"block_truncated"`
	Notes          []string `json:"notes"`
}

func (e *env) materialize(args map[string]any) matOut {
	e.t.Helper()
	text, isErr := e.call("materialize_lessons", args)
	if isErr {
		e.t.Fatalf("materialize_lessons(%v): %s", summarize(args), text)
	}
	var o matOut
	if err := json.Unmarshal([]byte(text), &o); err != nil {
		e.t.Fatal(err)
	}
	return o
}

func TestMaterializeLessonsTool(t *testing.T) {
	e := newEnv(t)
	e.write("memory/obs/note/a.md", memoryNote("obs", "note", "active", "Lesson A", "b", "outcome", "corrected", "correction", "use x not y"))
	e.write("memory/obs/note/b.md", memoryNote("obs", "note", "active", "Lesson B", "b", "outcome", "dead_end", "correction", "tried z"))
	e.write("memory/obs/note/c.md", memoryNote("obs", "note", "active", "Useful C", "b", "outcome", "useful"))

	dry := e.materialize(map[string]any{"project": "obs", "dry_run": true})
	if dry.Action != "would_create" || !dry.DryRun || dry.Lessons != 2 || dry.Total != 2 || !strings.Contains(dry.Block, "use x not y") || dry.Path != "memory/obs/lessons.md" {
		t.Errorf("dry run = %+v", dry)
	}
	if e.exists(dry.Path) {
		t.Error("a dry run wrote the file")
	}
	made := e.materialize(map[string]any{"project": "obs"})
	if made.Action != "created" || made.DryRun || !e.exists(made.Path) || !strings.HasPrefix(made.Version, "sha256:") || !made.Success {
		t.Errorf("created = %+v", made)
	}
	if got := e.read(made.Path); !strings.Contains(got, "use x not y") || strings.Contains(got, "Useful C") {
		t.Errorf("lessons.md:\n%s", got)
	}
	if again := e.materialize(map[string]any{"project": "obs"}); again.Action != "unchanged" || again.Version != made.Version {
		t.Errorf("again = %+v", again)
	}
	if capped := e.materialize(map[string]any{"project": "obs", "max_lessons": 1}); capped.Lessons != 1 || capped.Total != 2 || capped.Action != "updated" {
		t.Errorf("max_lessons 1 = %+v", capped)
	}

	// dry_run is a guard: sent empty it is refused, and nothing is written.
	before := vaultSnapshot(t, e.root)
	for _, empty := range []any{nil, "", "  "} {
		if text, isErr := e.call("materialize_lessons", map[string]any{"project": "obs", "dry_run": empty}); !isErr {
			t.Errorf("dry_run=%#v accepted: %s", empty, text)
		}
	}
	if text, isErr := e.call("materialize_lessons", map[string]any{"project": "obs", "dry_runn": true}); !isErr || !sameSnapshot(before, vaultSnapshot(t, e.root)) {
		t.Errorf("a misspelt guard: isErr=%v %s", isErr, text)
	}
	if _, isErr := e.call("materialize_lessons", map[string]any{}); !isErr {
		t.Error("project is required")
	}
}

// The block of a project with 50 corrections of angle brackets is 25 KB of
// text and 150 KB on the wire: the tool bounds it, and the file stays whole.
func TestMaterializeLessonsToolBlockBoundedByWireSize(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 60; i++ {
		e.write(fmt.Sprintf("memory/obs/note/l%02d.md", i),
			memoryNote("obs", "note", "active", fmt.Sprint("L", i), "b", "outcome", "corrected", "correction", strings.Repeat("<", 600)))
	}
	if def := e.materialize(map[string]any{"project": "obs", "dry_run": true}); def.Lessons != 20 || def.Total != 60 {
		t.Errorf("default max_lessons: %d lessons of %d, want 20 of 60", def.Lessons, def.Total)
	}
	for _, dry := range []bool{true, false} {
		text, wire, isErr := e.callWire("materialize_lessons", map[string]any{"project": "obs", "dry_run": dry, "max_lessons": 50})
		if isErr {
			t.Fatalf("dry=%v: %.300s", dry, text)
		}
		if wire > tools.HardCapBytes {
			t.Errorf("dry=%v: %d bytes on the wire, cap %d", dry, wire, tools.HardCapBytes)
		}
		var o matOut
		_ = json.Unmarshal([]byte(text), &o)
		if !o.BlockTruncated || o.Lessons != 50 || !strings.Contains(strings.Join(o.Notes, " "), "lessons.md") {
			t.Errorf("dry=%v: truncated=%v lessons=%d notes=%q", dry, o.BlockTruncated, o.Lessons, o.Notes)
		}
		if strings.Contains(text, e.root) {
			t.Error("the root leaks")
		}
	}
	if got := e.read("memory/obs/lessons.md"); strings.Count(got, "\n- ") != 50 {
		t.Errorf("the file on disk must list all 50 lessons, it lists %d", strings.Count(got, "\n- "))
	}
}

func TestMemoryToolsAnnotations(t *testing.T) {
	e := newEnv(t)
	hint := func(p *bool) string {
		if p == nil {
			return "nil"
		}
		return fmt.Sprint(*p)
	}
	for name, want := range map[string][2]string{ // readOnly, destructive
		"save_memory": {"false", "true"}, "materialize_lessons": {"false", "false"},
		"search_memory": {"true", "false"}, "get_session_context": {"true", "false"},
	} {
		st := e.s.GetTool(name)
		if st == nil {
			t.Errorf("%s is not registered", name)
			continue
		}
		a := st.Tool.Annotations
		if got := [2]string{hint(a.ReadOnlyHint), hint(a.DestructiveHint)}; got != want {
			t.Errorf("%s annotations readOnly/destructive = %v, want %v", name, got, want)
		}
	}
}

func TestMemoryToolDescriptions(t *testing.T) {
	e := newEnv(t)
	desc := func(n string) string { return e.s.GetTool(n).Tool.Description }
	for _, need := range []string{"supersedes", "related", "derived_from", "file name", "vault path", "not a title", "replace_body", "expected_version", "## Updates", "unchanged", "65,536", "backticks"} {
		if !strings.Contains(desc("save_memory"), need) {
			t.Errorf("save_memory description lacks %q: %s", need, desc("save_memory"))
		}
	}
	for _, need := range []string{"dry_run", "lessons.md", "corrected", "dead_end", "50"} {
		if !strings.Contains(desc("materialize_lessons"), need) {
			t.Errorf("materialize_lessons description lacks %q", need)
		}
	}
	for _, need := range []string{"get_note", "search_notes", "next_cursor"} {
		if !strings.Contains(desc("search_memory"), need) {
			t.Errorf("search_memory description lacks %q", need)
		}
	}
	for _, need := range []string{"open_bugs", "active_decisions", "lessons", "hubs", "16,000", "4,000", "search_memory"} {
		if !strings.Contains(desc("get_session_context"), need) {
			t.Errorf("get_session_context description lacks %q", need)
		}
	}
}
