package tools_test

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/tools"
)

// defaultBudgetBytes is, for each tool, the most its response may weigh on the
// wire when called with its default arguments (a limit left at its default
// returns at most this much on the 10,000-note vault and on the adversarial
// vault). It is what the tool's default limit is meant to cost: under the hard
// cap, which a call at the maximum limit may approach. The write tools are not
// here: their report is bounded at 24 KB by the write subtest.
//
// The numbers are what the default limit of each tool costs on these vaults
// (measured on 2026-11-30), rounded up with about 40% of room; the three that
// are large by design are a page of a graph (100 notes with up to 100 edges),
// a note (65,536 bytes of text) and a canvas (100 nodes of 500 characters).
var defaultBudgetBytes = map[string]int{
	"search_notes": 8 << 10, "query_graph": 12 << 10, "get_neighbors": 12 << 10, "find_path": 2 << 10,
	"get_vault_overview": 6 << 10, "list_unresolved_links": 16 << 10, "get_orphaned_notes": 6 << 10,
	"get_link_graph":      56 << 10,
	"get_linked_mentions": 4 << 10, "list_vault_files": 10 << 10,
	"list_all_tags": 10 << 10, "get_notes_by_tag": 6 << 10, "get_note": 70 << 10,
	"get_frontmatter": 2 << 10, "get_note_metadata": 4 << 10, "list_canvases": 2 << 10, "get_canvas": 70 << 10,
	"list_stale_notes": 24 << 10, "list_uningested_sources": 12 << 10,
	"search_memory": 8 << 10, "get_session_context": 18 << 10,
	// The guide is a fixed text of about 12 KB of text; on the wire it is
	// escaped twice, and it must stay well under half the hard cap.
	"get_agent_guide":    40 << 10,
	"get_server_version": 2 << 10,
}

// leaks returns what no response may contain: the vault root in any spelling,
// and the marker line of the file outside the adversarial vault that a symlink
// points to (the generated vocabulary itself holds the word "secret").
func leaks(root string) []string {
	out := []string{root, filepath.ToSlash(root), filepath.Dir(root), "outside secret marker"}
	if raw := rawSpelling(root); raw != root {
		out = append(out, raw, filepath.ToSlash(raw), filepath.Dir(raw))
	}
	return out
}

// capCall is one call of the cap sweep.
type capCall struct {
	tool string
	args map[string]any
	// errOK says the tool may answer this call with an error (it refuses a note
	// it cannot return whole): the cap and the leak checks still apply.
	errOK bool
}

// The cap sweep: every tool, called with its default arguments and again with
// every integer argument at its maximum, on the 10,000-note vault and on the
// adversarial vault, never answers with more than HardCapBytes on the wire,
// answers in valid JSON where it answers in JSON, and shows neither the vault
// root nor the content of a file outside the vault.
func TestEveryToolUnderCap10k(t *testing.T) {
	if testing.Short() {
		t.Skip("uses the 10,000-note and the adversarial vaults")
	}
	root10k, st := sharedVault10k(t)
	rootAdv, _ := sharedAdversarialVault(t)

	e10 := newEnvAt(t, root10k)
	eAdv := newEnvAt(t, rootAdv)
	tag := ""
	if l := e10.listTags(map[string]any{"limit": 1}); len(l.Tags) > 0 {
		tag = l.Tags[0].Tag
	}
	if tag == "" {
		t.Fatal("the generated vault has no tag")
	}
	hub := st.Hubs[0]
	other := hub
	if len(st.Hubs) > 1 {
		other = st.Hubs[1]
	}
	q := "token memory decision"

	calls10k := []capCall{
		{tool: "search_notes", args: map[string]any{"query": q}},
		{tool: "search_notes", args: map[string]any{"query": "the"}},
		{tool: "search_notes", args: map[string]any{"query": q, "match": "all", "tags": []any{tag}}},
		{tool: "search_notes", args: map[string]any{"folder": "folder07"}},
		{tool: "query_graph", args: map[string]any{"query": q}},
		{tool: "query_graph", args: map[string]any{"seeds": []any{hub, other}, "include_tags": true}},
		{tool: "get_neighbors", args: map[string]any{"path": hub}},
		{tool: "find_path", args: map[string]any{"from": hub, "to": other}},
		{tool: "get_vault_overview", args: map[string]any{}},
		{tool: "list_unresolved_links", args: map[string]any{}},
		{tool: "get_orphaned_notes", args: map[string]any{}},
		{tool: "get_link_graph", args: map[string]any{}},
		{tool: "get_neighbors", args: map[string]any{"path": hub, "direction": "in"}},
		{tool: "get_neighbors", args: map[string]any{"path": hub, "direction": "out"}},
		{tool: "get_linked_mentions", args: map[string]any{"path": hub}},
		{tool: "search_notes", args: map[string]any{"query": "the", "match": "all"}},
		{tool: "list_vault_files", args: map[string]any{}},
		{tool: "list_all_tags", args: map[string]any{}},
		{tool: "get_notes_by_tag", args: map[string]any{"tag": tag}},
		{tool: "get_note", args: map[string]any{"path": hub}},
		{tool: "get_frontmatter", args: map[string]any{"path": hub}},
		{tool: "get_note_metadata", args: map[string]any{"path": hub}},
		{tool: "list_canvases", args: map[string]any{}},
		{tool: "get_canvas", args: map[string]any{"path": "zz-cap/big.canvas"}},
		{tool: "list_stale_notes", args: map[string]any{"before": "2999-01-01"}},
		{tool: "list_uningested_sources", args: map[string]any{}},
		{tool: "get_agent_guide", args: map[string]any{}},
		{tool: "get_server_version", args: map[string]any{"check_latest": true}},
	}
	calls10k = append(calls10k, capMemoryCalls...)
	callsAdv := []capCall{
		{tool: "search_notes", args: map[string]any{"query": "spoke see hubnote"}},
		{tool: "search_notes", args: map[string]any{"query": "distinct tokens tk1"}},
		{tool: "query_graph", args: map[string]any{"seeds": []any{"hubnote"}}},
		{tool: "query_graph", args: map[string]any{"seeds": []any{"clique000", "selfie", "cyclea"}, "include_tags": true}},
		{tool: "get_neighbors", args: map[string]any{"path": "adv-hub/hubnote.md"}},
		{tool: "get_neighbors", args: map[string]any{"path": "adv-links/links.md"}},
		{tool: "find_path", args: map[string]any{"from": "adv-chain/chain0000.md", "to": "adv-chain/chain1999.md"}},
		{tool: "find_path", args: map[string]any{"from": "adv-clique/clique000.md", "to": "adv-clique/clique299.md"}},
		{tool: "get_vault_overview", args: map[string]any{}},
		{tool: "list_unresolved_links", args: map[string]any{}},
		{tool: "get_orphaned_notes", args: map[string]any{}},
		{tool: "get_link_graph", args: map[string]any{}},
		{tool: "get_neighbors", args: map[string]any{"path": "adv-hub/hubnote.md", "direction": "in"}},
		{tool: "get_neighbors", args: map[string]any{"path": "adv-links/links.md", "direction": "out"}},
		{tool: "get_linked_mentions", args: map[string]any{"path": "adv-hub/hubnote.md"}},
		{tool: "search_notes", args: map[string]any{"query": "spoke", "match": "all"}},
		{tool: "list_vault_files", args: map[string]any{}},
		{tool: "list_all_tags", args: map[string]any{}},
		{tool: "get_notes_by_tag", args: map[string]any{"tag": "tg1"}},
		{tool: "get_note", args: map[string]any{"path": "adv-bigdistinct/bigdistinct.md"}},
		{tool: "get_frontmatter", args: map[string]any{"path": "adv-fmtags/fmtags.md"}, errOK: true},
		{tool: "get_note_metadata", args: map[string]any{"path": "adv-links/links.md"}},
		{tool: "list_canvases", args: map[string]any{}},
		{tool: "get_canvas", args: map[string]any{"path": "zz-cap/big.canvas"}},
		{tool: "list_stale_notes", args: map[string]any{"before": "2999-01-01"}},
		{tool: "list_uningested_sources", args: map[string]any{}},
		{tool: "get_agent_guide", args: map[string]any{}},
		{tool: "get_server_version", args: map[string]any{}},
	}
	callsAdv = append(callsAdv, capMemoryAdvCalls...)

	covered := map[string]bool{}
	run := func(t *testing.T, e *env, vaultName string, calls []capCall) {
		for i, c := range calls {
			schema := toolSchema(e.s.GetTool(c.tool).Tool)
			for _, variant := range []string{"default", "maximum"} {
				args := map[string]any{}
				for k, v := range c.args {
					args[k] = v
				}
				if variant == "maximum" {
					args = atMaximum(args, schema)
					delete(args, "offset") // a position, not a size: its maximum is past the end of any note
				}
				text, wire, isErr := e.callWire(c.tool, args)
				name := fmt.Sprintf("%s/%s/%d/%s %s", vaultName, c.tool, i, variant, summarize(args))
				if wire > tools.HardCapBytes {
					t.Errorf("%s: %d bytes on the wire, cap %d", name, wire, tools.HardCapBytes)
				}
				if isErr && !c.errOK {
					t.Errorf("%s: error: %.300s", name, text)
				}
				if !isErr && strings.HasPrefix(text, "{") && !json.Valid([]byte(text)) {
					t.Errorf("%s: invalid JSON", name)
				}
				for _, bad := range leaks(e.root) {
					if strings.Contains(text, bad) {
						t.Errorf("%s: shows %q", name, bad)
						break
					}
				}
				if variant == "default" {
					covered[c.tool] = true
					if b, ok := defaultBudgetBytes[c.tool]; ok && wire > b {
						t.Errorf("%s: %d bytes with default arguments, the tool's default budget is %d", name, wire, b)
					}
					t.Logf("%-70s %7d bytes", name, wire)
				}
			}
		}
	}
	t.Run("10k", func(t *testing.T) { run(t, e10, "10k", calls10k) })
	t.Run("adversarial", func(t *testing.T) { run(t, eAdv, "adv", callsAdv) })

	// The write tools answer with a small report, whatever they touched. They
	// run on a copy of the 1,500-note vault (a write costs a pass over the
	// vault), on notes of their own; moving the hub of the 10,000-note vault is
	// a dry run on the shared vault, so its more than 500 inbound links are
	// only counted and nothing is written.
	t.Run("write tools", func(t *testing.T) {
		ew := newEnvAt(t, copyOfVault(t, shared1500Env(t).root))
		check := func(e *env, tool string, args map[string]any) {
			t.Helper()
			start := time.Now()
			text, wire, isErr := e.callWire(tool, args)
			t.Logf("%s took %v, %d bytes", tool, time.Since(start).Round(time.Millisecond), wire)
			if isErr {
				t.Errorf("%s(%s): %.300s", tool, summarize(args), text)
			}
			if wire > tools.HardCapBytes {
				t.Errorf("%s: %d bytes on the wire", tool, wire)
			}
			if wire > 24<<10 { // 100 updated notes with their links, at most
				t.Errorf("%s: a write report of %d bytes is not small", tool, wire)
			}
			for _, bad := range leaks(e.root) {
				if strings.Contains(text, bad) {
					t.Errorf("%s shows %q", tool, bad)
				}
			}
			covered[tool] = true
		}
		const scratch = "zz-cap/scratch.md"
		check(ew, "create_note", map[string]any{"path": scratch, "content": "# S\n\n## Sec\ntext\n", "frontmatter": map[string]any{"status": "x"}})
		check(ew, "append_to_note", map[string]any{"path": scratch, "content": "more\n"})
		check(ew, "edit_section", map[string]any{"path": scratch, "heading": "Sec", "mode": "append", "content": "added\n"})
		check(ew, "update_frontmatter", map[string]any{"path": scratch, "updates": map[string]any{"status": "y"}})
		check(ew, "patch_note", map[string]any{"path": scratch, "content": "# S\n\nbody\n", "expected_version": ew.versionOf(scratch)})
		check(e10, "move_note", map[string]any{"path": hub, "new_path": "zz-cap/hub-moved.md", "dry_run": true})
		// The tag held by the fewest notes above the 100 that each list of the
		// report holds: the report is cut, and the rewrite does not dominate the
		// test (each note costs about 0.1 s under the race detector).
		renamed, least := "", 1<<30
		for _, tg := range ew.allTags(1000) {
			if tg.Count > 100 && tg.Count < least && !strings.Contains(tg.Tag, "/") {
				renamed, least = tg.Tag, tg.Count
			}
		}
		if renamed == "" {
			t.Fatal("no tag held by more than 100 notes")
		}
		check(ew, "rename_tag", map[string]any{"old_tag": renamed, "new_tag": renamed + "-renamed"})
		check(ew, "delete_note", map[string]any{"path": scratch, "expected_version": ew.versionOf(scratch)})
		capMemoryWrites(ew, check)
	})

	if f := toolsRegistered(e10); len(f) != wantTools {
		t.Errorf("%d tools registered, want %d: %v", len(f), wantTools, f)
	}
	for _, n := range toolsRegistered(e10) {
		if !covered[n] {
			t.Errorf("%s is not in the cap sweep", n)
		}
	}
}

func toolsRegistered(e *env) []string {
	names := registeredToolNames(e)
	sort.Strings(names)
	return names
}

// The cursor of 1 MB, a seeds list of 10,000 names and a query of 400 words are
// refused or cut, quickly and with a small answer, by every tool that takes
// them.
func TestHostileArgumentsStayBounded(t *testing.T) {
	if testing.Short() {
		t.Skip("uses the adversarial vault")
	}
	root, _ := sharedAdversarialVault(t)
	e := newEnvAt(t, root)
	big := strings.Repeat("A", 1<<20)
	for _, name := range registeredToolNames(e) {
		schema := toolSchema(e.s.GetTool(name).Tool)
		if _, ok := schema.Properties["cursor"]; !ok {
			continue
		}
		args := sweepArgs(name, schema)
		args["cursor"] = big
		text, wire, isErr := e.callWire(name, args)
		if !isErr || wire > tools.HardCapBytes || !strings.Contains(text, "cursor") {
			t.Errorf("%s with a cursor of 1 MB: error %v, %d bytes: %.200s", name, isErr, wire, text)
		}
	}
	seeds := make([]any, 10000)
	for i := range seeds {
		seeds[i] = fmt.Sprintf("no such note %d", i)
	}
	for _, c := range []capCall{
		{tool: "query_graph", args: map[string]any{"seeds": seeds}, errOK: true},
		{tool: "query_graph", args: map[string]any{"query": strings.Repeat("spoke hubnote ", 200)}},
		{tool: "search_notes", args: map[string]any{"query": strings.Repeat("spoke hubnote ", 200)}},
		{tool: "search_notes", args: map[string]any{"query": strings.Repeat("spoke hubnote ", 200), "match": "all"}},
	} {
		text, wire, isErr := e.callWire(c.tool, c.args)
		if wire > tools.HardCapBytes || isErr && !c.errOK {
			t.Errorf("%s: error %v, %d bytes: %.200s", c.tool, isErr, wire, text)
		}
	}
}

// Paging with the default limit, from the first page to the last, lists every
// item of an unchanging vault exactly once.
func TestRepeatedPagingIsStable(t *testing.T) {
	if testing.Short() {
		t.Skip("uses a 1,500-note vault")
	}
	e := shared1500Env(t)
	hub := hubOf(t, e)
	cases := []struct {
		tool, key string
		args      map[string]any
		maxPages  int
		big       bool // run on the 10,000-note vault: the 1,500-note one has too few items for a second page
		// each returns the identity of one item of the page.
		id func(raw json.RawMessage) string
		// mk, when set, builds the vault of this case (a tool that needs a
		// setting the shared vaults do not have).
		mk func(t *testing.T) *env
	}{
		{"search_notes", "results", map[string]any{"query": "the"}, 120, false, itemPath, nil},
		{"get_neighbors", "neighbors", map[string]any{"path": hub, "depth": 2}, 400, false, itemPath, nil},
		{"get_orphaned_notes", "orphans", map[string]any{}, 100, true, strID, nil},
		{"list_unresolved_links", "unresolved", map[string]any{}, 600, true, nil, nil},
		{"get_link_graph", "nodes", map[string]any{}, 150, false, noteNodeID, nil},
		{"list_vault_files", "files", map[string]any{}, 100, false, strID, nil},
		{"search_memory", "results", map[string]any{"query": "token memory decision"}, 400, false, itemPath, nil},
		{"list_stale_notes", "items", map[string]any{"before": "2999-01-01"}, 100, false, itemPath, nil},
		{"list_uningested_sources", "items", map[string]any{}, 20, false, itemPath, uningestedVault},
	}
	for _, c := range cases {
		t.Run(c.tool, func(t *testing.T) {
			e := e
			if c.big {
				e = shared10kEnv(t)
			}
			if c.mk != nil {
				e = c.mk(t)
			}
			seen := map[string]int{}
			args := map[string]any{}
			for k, v := range c.args {
				args[k] = v
			}
			pages, total, items := 0, -1, 0
			for {
				text, isErr := e.call(c.tool, args)
				if isErr {
					t.Fatalf("page %d: %.300s", pages, text)
				}
				var o map[string]json.RawMessage
				if err := json.Unmarshal([]byte(text), &o); err != nil {
					t.Fatal(err)
				}
				var list []json.RawMessage
				_ = json.Unmarshal(o[c.key], &list)
				for _, raw := range list {
					id := string(raw)
					if c.id != nil {
						id = c.id(raw)
					}
					if id == "" {
						continue
					}
					seen[id]++
					items++
				}
				if raw, ok := o["total"]; ok && total < 0 {
					_ = json.Unmarshal(raw, &total)
				}
				pages++
				var next string
				_ = json.Unmarshal(o["next_cursor"], &next)
				if next == "" {
					break
				}
				if pages > c.maxPages || len(list) == 0 {
					t.Fatalf("the chain does not end or does not advance: %d pages", pages)
				}
				args["cursor"] = next
			}
			for id, n := range seen {
				if n != 1 {
					t.Errorf("%.80s seen %d times", id, n)
					break
				}
			}
			if pages < 2 {
				t.Errorf("only %d page: the sweep proves nothing", pages)
			}
			t.Logf("%s: %d pages, %d items, total reported %d", c.tool, pages, items, total)
			if total >= 0 && c.tool != "get_link_graph" && c.tool != "get_neighbors" && items != total && c.tool != "search_notes" {
				t.Errorf("%d items listed, total %d", items, total)
			}
		})
	}
}

// uningestedVault is a vault with a read-only folder holding 230 files that no
// note links, so list_uningested_sources pages three times at its default
// limit.
func uningestedVault(t *testing.T) *env {
	t.Helper()
	e := newROEnv(t, []string{"raw"})
	for i := 0; i < 230; i++ {
		e.write(fmt.Sprintf("raw/bulk/f%03d.pdf", i), "x")
	}
	return e
}

// noteNodeID is the id of a get_link_graph node that is a note. Ghosts and
// attachments are listed on every page whose edges reach them, so they are not
// counted.
func noteNodeID(raw json.RawMessage) string {
	var o struct{ ID, Kind string }
	if json.Unmarshal(raw, &o) == nil && o.Kind == "note" {
		return o.ID
	}
	return ""
}

func strID(raw json.RawMessage) string { return string(raw) }

func itemPath(raw json.RawMessage) string {
	var o struct {
		Path string `json:"path"`
	}
	if json.Unmarshal(raw, &o) == nil && o.Path != "" {
		return o.Path
	}
	return string(raw)
}
