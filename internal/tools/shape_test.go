package tools_test

import (
	"encoding/json"
	"strings"
	"testing"
)

// Every list response has count (items in this response) and total (all
// matches); no response has returned or messages; a single-note read has path;
// and a read of a note that does not exist fails with the vault's own message,
// the same text for every tool, with no tool-specific prefix.
func TestEveryListResponseHasCountAndTotal(t *testing.T) {
	e := newEnv(t)
	e.write("a.md", "---\nproject: p\ntype: note\nupdated: 2020-01-01\n---\n#t [[b]] [[ghost]] hello world\n")
	e.write("b.md", "[[a]] hello #t\n")
	e.write("c.md", "hello alone\n")
	e.write("project notes.md", "x\n")
	e.write("d.md", "see project notes here\n")
	e.write("c.canvas", `{"nodes":[],"edges":[]}`)

	lists := map[string]map[string]any{
		"list_vault_files": {}, "get_orphaned_notes": {}, "get_linked_mentions": {"path": "project notes.md"},
		"list_unresolved_links": {}, "list_all_tags": {}, "list_canvases": {}, "get_canvas": {"path": "c.canvas"},
		"search_notes": {"query": "hello"}, "search_memory": {"query": "hello"}, "get_neighbors": {"path": "a.md"},
		"list_stale_notes": {}, "list_uningested_sources": {},
	}
	for tool, args := range lists {
		text, isErr := e.call(tool, args)
		if isErr {
			t.Errorf("%s: error: %.200s", tool, text)
			continue
		}
		var m map[string]json.RawMessage
		if err := json.Unmarshal([]byte(text), &m); err != nil {
			t.Errorf("%s: not an object: %v", tool, err)
			continue
		}
		for _, want := range []string{"count", "total", "notes"} {
			// A mentions scan stops at a budget, so it has no exact total.
			if _, ok := m[want]; !ok && !(tool == "get_linked_mentions" && want == "total") {
				t.Errorf("%s: no %q in %.200s", tool, want, text)
			}
		}
		for _, banned := range []string{"returned", "messages"} {
			if _, ok := m[banned]; ok {
				t.Errorf("%s: has %q", tool, banned)
			}
		}
	}

	// A single-note read carries path, and get_frontmatter carries its keys
	// under frontmatter, so notes has room beside them.
	text := e.mustCall("get_frontmatter", map[string]any{"path": "a.md"})
	var fm struct {
		Path        string         `json:"path"`
		Frontmatter map[string]any `json:"frontmatter"`
		Notes       []string       `json:"notes"`
	}
	if err := json.Unmarshal([]byte(text), &fm); err != nil {
		t.Fatal(err)
	}
	if fm.Path != "a.md" || fm.Frontmatter["project"] != "p" || fm.Notes == nil {
		t.Errorf("get_frontmatter: %s", text)
	}
	// A note without frontmatter has an empty object, not a missing one.
	text = e.mustCall("get_frontmatter", map[string]any{"path": "b.md"})
	if !strings.Contains(text, `"frontmatter":{}`) {
		t.Errorf("get_frontmatter without frontmatter: %s", text)
	}

	// The error for a missing note is the vault's message, whichever tool asks.
	want, isErr := e.call("get_neighbors", map[string]any{"path": "nothing-here"})
	if !isErr || want == "" {
		t.Fatalf("get_neighbors on a missing note: %v %q", isErr, want)
	}
	for _, tool := range []string{"get_note", "get_frontmatter", "get_note_metadata"} {
		got, isErr := e.call(tool, map[string]any{"path": "nothing-here"})
		if !isErr || got != want {
			t.Errorf("%s: error %v %q, want the text of get_neighbors %q", tool, isErr, got, want)
		}
	}
}

// No tool puts a "failed to ..." prefix of its own before the vault's message.
func TestNoToolPrefixesItsErrors(t *testing.T) {
	e := newEnv(t)
	e.write("a.md", "# A\n")
	e.write("c.canvas", `{"nodes":[],"edges":[]}`)

	want, isErr := e.call("get_neighbors", map[string]any{"path": "nothing-here"})
	if !isErr || want == "" {
		t.Fatalf("get_neighbors on a missing note: %v %q", isErr, want)
	}
	const v = "sha256:0123456789abcdef"
	for tool, args := range map[string]map[string]any{
		"get_note":            {"path": "nothing-here"},
		"get_frontmatter":     {"path": "nothing-here"},
		"get_note_metadata":   {"path": "nothing-here"},
		"get_linked_mentions": {"path": "nothing-here"},
		"append_to_note":      {"path": "nothing-here", "content": "x"},
		"replace_note":        {"path": "nothing-here", "content": "x", "expected_version": v},
		"edit_section":        {"path": "nothing-here", "heading": "H", "mode": "append", "content": "x"},
		"update_frontmatter":  {"path": "nothing-here", "updates": map[string]any{"a": "b"}},
		"delete_note":         {"path": "nothing-here", "expected_version": v},
		"move_note":           {"path": "nothing-here", "new_path": "z.md", "expected_version": v},
	} {
		got, isErr := e.call(tool, args)
		if !isErr || got != want {
			t.Errorf("%s: error %v %q, want the text of get_neighbors %q", tool, isErr, got, want)
		}
	}

	// Errors that do not come from addressing carry no prefix either.
	for tool, args := range map[string]map[string]any{
		"create_note": {"path": "a.md", "content": "x"},
		"rename_tag":  {"old_tag": "nope", "new_tag": "123"},
		"get_canvas":  {"path": "missing.canvas"},
	} {
		got, isErr := e.call(tool, args)
		if !isErr || got == "" || strings.HasPrefix(got, "failed to") {
			t.Errorf("%s: error %v %q, want a message without a failed-to prefix", tool, isErr, got)
		}
	}
}
