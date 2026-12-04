package tools_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/nemesis312/obsidian-mcp/v2/internal/tools"
	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"
)

// flowClient is an MCP client wired in process to the real server (JSON-RPC
// through the server's own request path, not the handlers called directly).
type flowClient struct {
	t     *testing.T
	c     *client.Client
	root  string
	calls int
	last  map[string]string // the vault as of the previous step
	raw   map[string]string // sha256 of every file under raw/
}

func (f *flowClient) call(name string, args map[string]any) (map[string]any, string, bool) {
	f.t.Helper()
	f.calls++
	req := mcp.CallToolRequest{}
	req.Params.Name = name
	req.Params.Arguments = args
	res, err := f.c.CallTool(context.Background(), req)
	if err != nil {
		f.t.Fatalf("%s: protocol error: %v", name, err)
	}
	var sb strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(mcp.TextContent); ok {
			sb.WriteString(tc.Text)
		}
	}
	text := sb.String()
	if strings.Contains(text, f.root) || strings.Contains(text, filepath.ToSlash(f.root)) {
		f.t.Errorf("%s shows the vault root: %.300s", name, text)
	}
	var obj map[string]any
	_ = json.Unmarshal([]byte(text), &obj)
	return obj, text, res.IsError
}

// ok calls a tool that must succeed.
func (f *flowClient) ok(name string, args map[string]any) map[string]any {
	f.t.Helper()
	obj, text, isErr := f.call(name, args)
	if isErr {
		f.t.Fatalf("%s(%v): %s", name, summarize(args), text)
	}
	return obj
}

// refused calls a tool that must be refused, and returns the message.
func (f *flowClient) refused(name string, args map[string]any) string {
	f.t.Helper()
	_, text, isErr := f.call(name, args)
	if !isErr {
		f.t.Fatalf("%s(%v) was accepted: %s", name, summarize(args), text)
	}
	return text
}

func flowStr(o map[string]any, k string) string { s, _ := o[k].(string); return s }

func flowList(o map[string]any, k string) []string {
	var out []string
	l, _ := o[k].([]any)
	for _, x := range l {
		out = append(out, fmt.Sprint(x))
	}
	return out
}

func flowItems(o map[string]any, key, field string) []string {
	var out []string
	l, _ := o[key].([]any)
	for _, x := range l {
		if m, ok := x.(map[string]any); ok {
			out = append(out, fmt.Sprint(m[field]))
		}
	}
	return out
}

// files lists every regular file of the vault (the server's own lock folder
// aside) with its content.
func (f *flowClient) files() map[string]string {
	f.t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(f.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".obsidian-mcp") {
				return fs.SkipDir
			}
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(f.root, p)
		out[filepath.ToSlash(rel)] = string(b)
		return nil
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return out
}

// step checks the vault on disk against the step before it: exactly the files
// in want were added or changed or removed (no stray, temporary or backup
// file), and every file under raw/ is byte-identical to the start.
func (f *flowClient) step(name string, want ...string) {
	f.t.Helper()
	cur := f.files()
	var changed []string
	for p, c := range cur {
		if old, ok := f.last[p]; !ok || old != c {
			changed = append(changed, p)
		}
	}
	for p := range f.last {
		if _, ok := cur[p]; !ok {
			changed = append(changed, p)
		}
	}
	sort.Strings(changed)
	sort.Strings(want)
	if strings.Join(changed, "\n") != strings.Join(want, "\n") {
		f.t.Errorf("after %s the files changed are\n  %v\nwant\n  %v", name, changed, want)
	}
	for p, c := range cur {
		if strings.HasPrefix(p, "raw/") {
			if got := fmt.Sprintf("%x", sha256.Sum256([]byte(c))); got != f.raw[p] {
				f.t.Errorf("after %s the read-only file %s changed", name, p)
			}
		}
	}
	for p := range f.raw {
		if _, ok := cur[p]; !ok {
			f.t.Errorf("after %s the read-only file %s is gone", name, p)
		}
	}
	f.last = cur
}

// The scripted flow of an agent through the phase 5 tools, with no model: the
// real server, an in-process MCP client, a read-only folder raw, and the vault
// on disk checked after every step. It is the in-process half of the
// acceptance run.
func TestWikiFlowInProcess(t *testing.T) {
	dir := t.TempDir()
	rawFiles := map[string]string{
		"raw/flow/alpha-notes.md":   "# Alpha\nThe alpha facts.\n",
		"raw/flow/beta-notes.md":    "# Beta\nThe beta facts.\n",
		"raw/flow/gamma-notes.md":   "# Gamma\nNever ingested.\n",
		"raw/flow/delta-report.pdf": "%PDF delta",
	}
	for p, c := range rawFiles {
		full := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	v, err := vault.New(dir, vault.WithReadOnlyFolders([]string{"raw"}))
	if err != nil {
		t.Fatal(err)
	}
	s := server.NewMCPServer("flow", "0", tools.ServerOptions()...)
	tools.RegisterAll(s, v)
	c, err := client.NewInProcessClient(s)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := c.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	init := mcp.InitializeRequest{}
	init.Params.ProtocolVersion = mcp.LATEST_PROTOCOL_VERSION
	init.Params.ClientInfo = mcp.Implementation{Name: "flow-test", Version: "0"}
	ires, err := c.Initialize(ctx, init)
	if err != nil {
		t.Fatal(err)
	}
	if ires.Instructions == "" {
		t.Error("the server sent no instructions")
	}
	f := &flowClient{t: t, c: c, root: v.Root(), raw: map[string]string{}}
	f.last = f.files()
	for p, content := range f.last {
		f.raw[p] = fmt.Sprintf("%x", sha256.Sum256([]byte(content)))
	}
	if len(f.raw) != 4 {
		t.Fatalf("%d raw files", len(f.raw))
	}

	// 1. The session context of a project with no memories: an answer, not an
	// error, and nothing written.
	ctxOut := f.ok("get_session_context", map[string]any{"project": "flow"})
	// There is nothing to list: no sections, and a note that says so.
	if l, _ := ctxOut["sections"].([]any); len(l) != 0 || !strings.Contains(strings.Join(flowList(ctxOut, "notes"), " "), "flow") {
		t.Errorf("session context = %v", ctxOut)
	}
	f.step("an empty session context")

	// 2. save_memory creates; its link is what another note uses.
	a := f.ok("save_memory", map[string]any{"project": "flow", "type": "decision", "title": "Use sqlite",
		"content": "We chose sqlite for storage.", "tags": []any{"db"}, "outcome": "corrected", "correction": "do not use flat files"})
	aPath, aLink := flowStr(a, "path"), flowStr(a, "link")
	if flowStr(a, "action") != "created" || !strings.HasPrefix(aPath, "memory/flow/decision/") || !strings.HasPrefix(aLink, "[[") || !strings.HasSuffix(aLink, "]]") {
		t.Fatalf("create = %v", a)
	}
	f.step("the first save", aPath)

	acme := f.ok("save_memory", map[string]any{"project": "flow", "type": "entity", "title": "Acme Store",
		"content": "Acme keeps its data as decided in " + aLink + ".", "related": []any{aLink}})
	acmePath := flowStr(acme, "path")
	if flowStr(acme, "action") != "created" {
		t.Fatalf("acme = %v", acme)
	}
	f.step("the note that links the first", acmePath)
	back := f.ok("get_neighbors", map[string]any{"path": aPath, "direction": "in"})
	if got := fmt.Sprint(back); !strings.Contains(got, acmePath) {
		t.Errorf("backlinks of %s do not list %s: %v", aPath, acmePath, back)
	}
	f.step("backlinks")

	// 3. The same call again is unchanged and writes nothing.
	again := f.ok("save_memory", map[string]any{"project": "flow", "type": "decision", "title": "Use sqlite",
		"content": "We chose sqlite for storage.", "tags": []any{"db"}, "outcome": "corrected", "correction": "do not use flat files"})
	if flowStr(again, "action") != "unchanged" || flowStr(again, "path") != aPath || flowStr(again, "link") != aLink {
		t.Errorf("repeat = %v", again)
	}
	f.step("the repeated save")

	// 4. New content is added under ## Updates; the old text stays.
	upd := f.ok("save_memory", map[string]any{"project": "flow", "type": "decision", "title": "Use sqlite", "content": "Later we added WAL mode."})
	if flowStr(upd, "action") != "updated" || flowStr(upd, "path") != aPath {
		t.Errorf("update = %v", upd)
	}
	f.step("the additive update", aPath)
	if body := f.last[aPath]; !strings.Contains(body, "## Updates") || !strings.Contains(body, "WAL mode") || !strings.Contains(body, "We chose sqlite") || strings.Count(body, "We chose sqlite") != 1 {
		t.Errorf("the note after the update:\n%s", body)
	}

	// 5. supersedes marks the old memory and nothing else.
	b := f.ok("save_memory", map[string]any{"project": "flow", "type": "decision", "title": "Use postgres",
		"content": "We moved to postgres.", "supersedes": []any{aPath}})
	bPath := flowStr(b, "path")
	if got := flowList(b, "superseded"); len(got) != 1 || got[0] != aPath || len(flowList(b, "not_superseded")) != 0 {
		t.Errorf("supersedes result = %v", b)
	}
	f.step("supersedes", bPath, aPath)
	if !strings.Contains(f.last[aPath], "status: superseded") || !strings.Contains(f.last[aPath], "WAL mode") {
		t.Errorf("the superseded note:\n%s", f.last[aPath])
	}

	// 6. search_memory pages by cursor, every memory once, with its status.
	var widgets []string
	for i := 0; i < 11; i++ {
		w := f.ok("save_memory", map[string]any{"project": "flow", "type": "note", "title": fmt.Sprintf("Widget memo %02d", i), "content": "widget finding"})
		widgets = append(widgets, flowStr(w, "path"))
	}
	f.step("eleven widget memos", widgets...)
	seen := map[string]int{}
	args := map[string]any{"query": "widget", "project": "flow", "limit": 4}
	pages := 0
	for {
		o := f.ok("search_memory", args)
		pages++
		for _, p := range flowItems(o, "results", "path") {
			seen[p]++
		}
		next := flowStr(o, "next_cursor")
		if next == "" {
			break
		}
		if pages > 10 {
			t.Fatal("the search chain does not end")
		}
		args["cursor"] = next
	}
	if pages != 3 || len(seen) != 11 {
		t.Errorf("%d pages, %d distinct memories", pages, len(seen))
	}
	for _, w := range widgets {
		if seen[w] != 1 {
			t.Errorf("%s seen %d times", w, seen[w])
		}
	}
	sq := f.ok("search_memory", map[string]any{"query": "sqlite", "project": "flow"})
	var oldStatus string
	if l, _ := sq["results"].([]any); l != nil {
		for _, x := range l {
			if m, _ := x.(map[string]any); m != nil && m["path"] == aPath {
				oldStatus = fmt.Sprint(m["status"])
			}
		}
	}
	if oldStatus != "superseded" {
		t.Errorf("the superseded memory shows status %q in a search", oldStatus)
	}
	f.step("the searches")

	// 7. materialize_lessons: create, then unchanged. The superseded memory
	// is not a lesson; the two new ones are (a corrected lesson reads as its
	// correction, a dead end as its title and summary).
	cMem := f.ok("save_memory", map[string]any{"project": "flow", "type": "bug", "title": "WAL checkpoint stall", "content": "stalls", "outcome": "corrected", "correction": "checkpoint on a timer"})
	dMem := f.ok("save_memory", map[string]any{"project": "flow", "type": "note", "title": "Flat files", "content": "tried", "outcome": "dead_end", "correction": "flat files do not scale"})
	f.step("two lessons", flowStr(cMem, "path"), flowStr(dMem, "path"))
	mat := f.ok("materialize_lessons", map[string]any{"project": "flow"})
	lessonsPath := flowStr(mat, "path")
	if flowStr(mat, "action") != "created" || lessonsPath != "memory/flow/lessons.md" || mat["lessons"] != float64(2) {
		t.Errorf("materialize = %v", mat)
	}
	f.step("materialize", lessonsPath)
	body := f.last[lessonsPath]
	if !strings.Contains(body, "checkpoint on a timer") || !strings.Contains(body, "Flat files: tried") || strings.Contains(body, "do not use flat files") {
		t.Errorf("lessons.md:\n%s", body)
	}
	if m2 := f.ok("materialize_lessons", map[string]any{"project": "flow"}); flowStr(m2, "action") != "unchanged" || flowStr(m2, "version") != flowStr(mat, "version") {
		t.Errorf("second materialize = %v", m2)
	}
	f.step("the second materialize")

	// 8. Lint: a stale page with a missing link, the un-ingested sources of
	// the read-only folder, then one ingest and the list shrinks.
	f.ok("create_note", map[string]any{"path": "memory/flow/concept/old-claim.md", "content": "An old claim about [[Zebra Protocol]].\n",
		"frontmatter": map[string]any{"title": "Old claim", "project": "flow", "type": "concept", "updated": "2020-01-01"}})
	f.step("the stale page", "memory/flow/concept/old-claim.md")
	stale := f.ok("list_stale_notes", map[string]any{"project": "flow", "before": "2021-01-01"})
	if got := flowItems(stale, "items", "path"); len(got) != 1 || got[0] != "memory/flow/concept/old-claim.md" {
		t.Errorf("stale = %v", got)
	}
	unres := f.ok("list_unresolved_links", map[string]any{})
	if !strings.Contains(fmt.Sprint(unres), "Zebra Protocol") {
		t.Errorf("unresolved links = %v", unres)
	}
	un := f.ok("list_uningested_sources", map[string]any{})
	wantAll := []string{"raw/flow/alpha-notes.md", "raw/flow/beta-notes.md", "raw/flow/delta-report.pdf", "raw/flow/gamma-notes.md"}
	if got := flowItems(un, "items", "path"); strings.Join(got, ",") != strings.Join(wantAll, ",") {
		t.Errorf("un-ingested before the ingest = %v", got)
	}
	src := f.ok("save_memory", map[string]any{"project": "flow", "type": "source", "title": "Alpha notes", "content": "Summary of the alpha facts.",
		"derived_from": []any{"raw/flow/alpha-notes.md"}})
	f.step("the source page", flowStr(src, "path"))
	un = f.ok("list_uningested_sources", map[string]any{})
	if got := flowItems(un, "items", "path"); strings.Join(got, ",") != strings.Join(wantAll[1:], ",") {
		t.Errorf("un-ingested after the ingest = %v", got)
	}
	f.step("the lint lists")

	// 9. index.md and log.md are conventions: plain notes the agent appends to.
	f.ok("create_note", map[string]any{"path": "memory/flow/index.md", "content": "# Index\n\n## Decisions\n"})
	f.ok("append_to_note", map[string]any{"path": "memory/flow/index.md", "content": "- " + flowStr(b, "link") + " - the database choice\n"})
	f.ok("create_note", map[string]any{"path": "memory/flow/log.md", "content": "# Log\n"})
	f.ok("append_to_note", map[string]any{"path": "memory/flow/log.md", "content": "\n## [2026-12-01] ingest | alpha-notes\n"})
	f.step("index and log", "memory/flow/index.md", "memory/flow/log.md")
	if !strings.Contains(f.last["memory/flow/index.md"], flowStr(b, "link")) {
		t.Errorf("index.md:\n%s", f.last["memory/flow/index.md"])
	}

	// 10. Nothing reaches the read-only folder, by any tool.
	for _, r := range []struct {
		tool string
		args map[string]any
	}{
		{"create_note", map[string]any{"path": "raw/flow/new.md", "content": "x"}},
		{"append_to_note", map[string]any{"path": "raw/flow/alpha-notes.md", "content": "typo fix"}},
		{"update_frontmatter", map[string]any{"path": "raw/flow/alpha-notes.md", "updates": map[string]any{"a": "b"}}},
		{"delete_note", map[string]any{"path": "raw/flow/beta-notes.md", "expected_version": "sha256:0000000000000000"}},
		{"move_note", map[string]any{"path": "raw/flow/gamma-notes.md", "new_path": "memory/flow/gamma.md"}},
	} {
		msg := f.refused(r.tool, r.args)
		if !strings.Contains(msg, "read-only") {
			t.Errorf("%s refused with %q, which does not say read-only", r.tool, msg)
		}
	}
	f.step("the refused writes")

	// 11. The guide and the overview.
	guide := f.ok("get_agent_guide", map[string]any{})
	if txt := flowStr(guide, "text"); !strings.Contains(txt, "save_memory") || !strings.Contains(txt, "list_uningested_sources") || guide["vault_copy"] != false {
		t.Errorf("guide = %.300v", guide)
	}
	ov := func() map[string]any {
		o := f.ok("get_vault_overview", map[string]any{})
		conv, _ := o["conventions"].(map[string]any)
		if conv == nil {
			t.Fatalf("no conventions in %v", o)
		}
		return o
	}
	conv := ov()["conventions"].(map[string]any)
	if conv["agents_md_in_vault"] != false || conv["guide_tool"] != "get_agent_guide" || conv["read_with"] != "get_agent_guide" {
		t.Errorf("conventions without AGENTS.md = %v", conv)
	}
	f.ok("create_note", map[string]any{"path": "AGENTS.md", "content": "# Agents\n"})
	f.step("AGENTS.md", "AGENTS.md")
	conv = ov()["conventions"].(map[string]any)
	if conv["agents_md_in_vault"] != true || conv["read_with"] != "get_note" {
		t.Errorf("conventions with AGENTS.md = %v", conv)
	}
	mem, _ := ov()["memory"].(map[string]any)
	// a, acme, b, 11 widgets, c, d, the source and the stale concept.
	if mem["notes"] != float64(18) || mem["projects"] != float64(1) {
		t.Errorf("memory in the overview = %v", mem)
	}
	f.step("the overview")
	t.Logf("%d tool calls, %d files in the vault", f.calls, len(f.last))
}
