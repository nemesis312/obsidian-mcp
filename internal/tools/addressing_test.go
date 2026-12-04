package tools_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/server"

	"github.com/nemesis312/obsidian-mcp/v2/internal/tools"
	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"
)

var versionRE = regexp.MustCompile(`^sha256:[0-9a-f]{16}$`)

type noteResp struct {
	Success bool   `json:"success"`
	Path    string `json:"path"`
	Version string `json:"version"`
	Content string `json:"content"`
}

func decodeNote(t *testing.T, out string) noteResp {
	t.Helper()
	var r noteResp
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("unmarshal %q: %v", out, err)
	}
	return r
}

func TestGetNoteVersioned(t *testing.T) {
	e := newEnv(t)
	e.write("n.md", "---\na: 1\n---\nbody é\n")

	out, isErr := e.call("get_note", map[string]any{"path": "n"})
	if isErr {
		t.Fatal(out)
	}
	if strings.Contains(out, "\n") && strings.Contains(strings.SplitN(out, `"content"`, 2)[0], "\n") {
		t.Errorf("not compact: %q", out)
	}
	r := decodeNote(t, out)
	if r.Path != "n.md" || r.Content != e.read("n.md") || !versionRE.MatchString(r.Version) {
		t.Errorf("get_note = %+v", r)
	}
}

func TestReplaceNoteWithoutVersionRefused(t *testing.T) {
	e := newEnv(t)
	e.write("n.md", "old")

	out, isErr := e.call("replace_note", map[string]any{"path": "n.md", "content": "new"})
	if !isErr || !strings.Contains(out, "expected_version is required") {
		t.Fatalf("no version: isErr=%v out=%q", isErr, out)
	}
	if e.read("n.md") != "old" {
		t.Error("file changed")
	}

	out, isErr = e.call("replace_note", map[string]any{"path": "n.md", "content": "new", "expected_version": "sha256:0123456789abcdef"})
	if !isErr || !strings.Contains(out, "version conflict:") || !strings.Contains(out, "current version: sha256:") {
		t.Fatalf("stale: isErr=%v out=%q", isErr, out)
	}
	if e.read("n.md") != "old" {
		t.Error("file changed")
	}

	out, isErr = e.call("replace_note", map[string]any{"path": "n.md", "content": "new", "expected_version": e.versionOf("n.md")})
	if isErr {
		t.Fatal(out)
	}
	r := decodeNote(t, out)
	if !r.Success || r.Path != "n.md" || r.Version != e.versionOf("n.md") || e.read("n.md") != "new" {
		t.Errorf("patch = %+v", r)
	}
}

func TestDeleteNoteWithoutVersionRefused(t *testing.T) {
	e := newEnv(t)
	e.write("n.md", "x")

	out, isErr := e.call("delete_note", map[string]any{"path": "n.md"})
	if !isErr || !strings.Contains(out, "expected_version is required") || !e.exists("n.md") {
		t.Fatalf("no version: isErr=%v out=%q", isErr, out)
	}
	out, isErr = e.call("delete_note", map[string]any{"path": "n.md", "expected_version": "sha256:0123456789abcdef"})
	if !isErr || !strings.Contains(out, "version conflict:") || !strings.Contains(out, "current version: sha256:") || !e.exists("n.md") {
		t.Fatalf("stale: isErr=%v out=%q", isErr, out)
	}
	out, isErr = e.call("delete_note", map[string]any{"path": "n.md", "expected_version": e.versionOf("n.md")})
	if isErr {
		t.Fatal(out)
	}
	if out != `{"success":true,"path":"n.md","notes":[]}` || e.exists("n.md") {
		t.Errorf("delete = %q", out)
	}
	// A number is read as its text, which is not a version token: refused.
	if out, isErr := e.call("delete_note", map[string]any{"path": "n.md", "expected_version": 5}); !isErr {
		t.Errorf("number as version: %q", out)
	}
}

func TestAppendVersionOptionalTool(t *testing.T) {
	e := newEnv(t)
	e.write("n.md", "a")

	out, isErr := e.call("append_to_note", map[string]any{"path": "n", "content": "b"})
	if isErr {
		t.Fatal(out)
	}
	r := decodeNote(t, out)
	if !r.Success || r.Path != "n.md" || r.Version != e.versionOf("n.md") {
		t.Errorf("append = %+v", r)
	}
	out, isErr = e.call("append_to_note", map[string]any{"path": "n", "content": "c", "expected_version": "sha256:0123456789abcdef"})
	if !isErr || !strings.Contains(out, "version conflict:") || e.read("n.md") != "a\nb" {
		t.Errorf("stale append: isErr=%v out=%q", isErr, out)
	}
	out, isErr = e.call("append_to_note", map[string]any{"path": "n", "content": "c", "expected_version": e.versionOf("n.md")})
	if isErr || e.read("n.md") != "a\nb\nc" {
		t.Errorf("current append: isErr=%v out=%q", isErr, out)
	}
	out, isErr = e.call("update_frontmatter", map[string]any{"path": "n", "updates": map[string]any{"k": "v"}})
	if isErr || !versionRE.MatchString(decodeNote(t, out).Version) {
		t.Errorf("update_frontmatter: isErr=%v out=%q", isErr, out)
	}
	out, isErr = e.call("create_note", map[string]any{"path": "/new/x", "content": "c"})
	r = decodeNote(t, out)
	if isErr || r.Path != "new/x.md" || r.Version != e.versionOf("new/x.md") {
		t.Errorf("create_note: isErr=%v out=%q", isErr, out)
	}
}

func TestNoteToolsByName(t *testing.T) {
	e := newEnv(t)
	e.write("sub/Deep Note.md", "---\ntitle: D\n---\nhello")
	e.write("Other.md", "see [[Deep Note]] and Deep Note")

	for _, tool := range []string{"get_note", "get_note_metadata", "get_frontmatter", "append_to_note", "get_neighbors", "get_linked_mentions"} {
		args := map[string]any{"path": "Deep Note"}
		if tool == "append_to_note" {
			args["content"] = "more"
		}
		out, isErr := e.call(tool, args)
		if isErr {
			t.Errorf("%s: %s", tool, out)
			continue
		}
		if tool != "get_frontmatter" && !strings.Contains(out, `"path":"sub/Deep Note.md"`) && !strings.Contains(out, `"path": "sub/Deep Note.md"`) {
			t.Errorf("%s did not report sub/Deep Note.md: %s", tool, out)
		}
	}
	out, _ := e.call("get_note_metadata", map[string]any{"path": "Deep Note"})
	var md struct {
		Version   string   `json:"version"`
		Backlinks []string `json:"backlinks"`
	}
	if err := json.Unmarshal([]byte(out), &md); err != nil || !versionRE.MatchString(md.Version) || len(md.Backlinks) != 1 || md.Backlinks[0] != "Other.md" {
		t.Errorf("get_note_metadata = %s (%v)", out, err)
	}
}

func TestNoteToolsAmbiguousAndDidYouMean(t *testing.T) {
	e := newEnv(t)
	e.write("a/Dup.md", "x")
	e.write("b/Dup.md", "x")
	e.write("sub/Deep Note.md", "x")

	prefix := map[string]string{
		"get_note": "", "get_note_metadata": "", "get_frontmatter": "", "append_to_note": "",
		"get_neighbors": "", "get_linked_mentions": "",
	}
	for tool, pre := range prefix {
		for arg, want := range map[string]string{
			"Dup":      `ambiguous note name "Dup": matches a/Dup.md, b/Dup.md; pass one of these paths`,
			"Deep Not": "note not found: Deep Not; did you mean: sub/Deep Note.md?",
		} {
			args := map[string]any{"path": arg}
			if tool == "append_to_note" {
				args["content"] = "x"
			}
			out, isErr := e.call(tool, args)
			if !isErr || out != pre+want {
				t.Errorf("%s(%q) = %q (isErr=%v), want %q", tool, arg, out, isErr, pre+want)
			}
		}
	}
}

func TestAbsoluteArgsRefused(t *testing.T) {
	e := newEnv(t)
	e.write("A.md", "x")
	abs := filepath.Join(e.root, "A.md")
	for _, tool := range []string{"get_note", "create_note"} {
		out, isErr := e.call(tool, map[string]any{"path": abs, "content": "x"})
		if !isErr || !strings.Contains(out, "absolute paths are not accepted") || strings.Contains(out, e.root) {
			t.Errorf("%s: isErr=%v out=%q", tool, isErr, out)
		}
	}
}

func TestDescriptionsMentionVersion(t *testing.T) {
	e := newEnv(t)
	for _, name := range []string{"replace_note", "delete_note"} {
		tool := e.s.GetTool(name).Tool
		if !strings.Contains(tool.Description, "expected_version") {
			t.Errorf("%s description lacks expected_version: %q", name, tool.Description)
		}
		found := false
		for _, r := range toolSchema(tool).Required {
			found = found || r == "expected_version"
		}
		if !found {
			t.Errorf("%s: expected_version not required", name)
		}
	}
	for _, name := range []string{"append_to_note", "update_frontmatter"} {
		tool := e.s.GetTool(name).Tool
		if !strings.Contains(tool.Description, "expected_version is optional") {
			t.Errorf("%s description: %q", name, tool.Description)
		}
		for _, r := range toolSchema(tool).Required {
			if r == "expected_version" {
				t.Errorf("%s: expected_version must be optional", name)
			}
		}
	}
}

// Case-only duplicates: the graph tools label the result with the note the
// argument addressed, which is the note the data came from. The names have two
// or more letters: get_linked_mentions refuses a one-letter name (no word to
// search), and this test only runs on a case-sensitive file system.
func TestGraphToolsLabelAddressedNote(t *testing.T) {
	e := newEnv(t)
	e.write("Notes/Alpha.md", "[[Target]]")
	e.write("notes/alpha.md", "")
	// A case-insensitive file system folds the two into one file.
	ents, _ := os.ReadDir(e.root)
	n := 0
	for _, d := range ents {
		if strings.EqualFold(d.Name(), "notes") {
			n++
		}
	}
	if n != 2 {
		t.Skip("case-insensitive file system")
	}

	for _, arg := range []string{"Notes/Alpha.md", "notes/alpha.md"} {
		for _, tool := range []string{"get_neighbors", "get_linked_mentions"} {
			out, isErr := e.call(tool, map[string]any{"path": arg})
			if isErr {
				t.Fatalf("%s(%s): %s", tool, arg, out)
			}
			if !strings.Contains(out, `"path":"`+arg+`"`) && !strings.Contains(out, `"path": "`+arg+`"`) {
				t.Errorf("%s(%s) labelled another note: %s", tool, arg, out)
			}
		}
	}
	out, _ := e.call("get_neighbors", map[string]any{"path": "notes/alpha.md", "direction": "out"})
	if !strings.Contains(out, `"total":0`) {
		t.Errorf("notes/alpha.md has no links, got %s", out)
	}
	out, _ = e.call("get_neighbors", map[string]any{"path": "Notes/Alpha.md", "direction": "out"})
	if !strings.Contains(out, `"total":1`) {
		t.Errorf("Notes/Alpha.md has one link, got %s", out)
	}
}

// resultNotes returns the "notes" array of a JSON result.
func resultNotes(t *testing.T, out string) []string {
	t.Helper()
	var r struct {
		Notes []string `json:"notes"`
	}
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("unmarshal %q: %v", out, err)
	}
	return r.Notes
}

func hasFragmentNote(notes []string) bool {
	for _, n := range notes {
		if strings.Contains(n, "from # on was ignored") {
			return true
		}
	}
	return false
}

// A link-style "Note#Heading" or "Note#^block" as path addresses the note
// by the name before the "#", and the notes say the fragment was ignored.
func TestAddressFragmentStripped(t *testing.T) {
	e := newEnv(t)
	e.write("proj/Plan.md", "# Plan\n\n## Risks\n\nold [[Other]]\n")
	e.write("Other.md", "see [[Plan]]\n")

	for _, arg := range []string{"Plan#Risks", "proj/Plan#^abc", "Plan#", "proj/Plan.md#Risks"} {
		out, isErr := e.call("get_note", map[string]any{"path": arg})
		if isErr {
			t.Fatalf("get_note(%q): %s", arg, out)
		}
		if r := decodeNote(t, out); r.Path != "proj/Plan.md" {
			t.Errorf("get_note(%q) path = %q", arg, r.Path)
		}
		if !hasFragmentNote(resultNotes(t, out)) {
			t.Errorf("get_note(%q): no fragment note in %s", arg, out)
		}
	}

	out, isErr := e.call("get_neighbors", map[string]any{"path": "Plan#Risks", "direction": "out"})
	if isErr || !strings.Contains(out, "Other.md") || !hasFragmentNote(resultNotes(t, out)) {
		t.Errorf("get_neighbors with a fragment: isErr=%v %s", isErr, out)
	}

	// A write is versioned to take the fragment.
	ver := func() string {
		o, _ := e.call("get_note", map[string]any{"path": "proj/Plan"})
		return decodeNote(t, o).Version
	}
	out, isErr = e.call("append_to_note", map[string]any{"path": "Plan#Risks", "content": "\nadded\n", "expected_version": ver()})
	if isErr || !strings.Contains(e.read("proj/Plan.md"), "added") || !hasFragmentNote(resultNotes(t, out)) {
		t.Errorf("append_to_note with a fragment: isErr=%v %s", isErr, out)
	}

	out, isErr = e.call("edit_section", map[string]any{"path": "Plan#Risks", "heading": "Risks", "mode": "append", "content": "more\n", "expected_version": ver()})
	if isErr || !strings.Contains(e.read("proj/Plan.md"), "more") || !hasFragmentNote(resultNotes(t, out)) {
		t.Errorf("edit_section with a fragment: isErr=%v %s", isErr, out)
	}

	out, isErr = e.call("edit_section", map[string]any{"path": "Plan#Risks", "heading": "Risks", "mode": "replace", "content": "swapped\n", "expected_version": ver()})
	if isErr || !strings.Contains(e.read("proj/Plan.md"), "swapped") || !hasFragmentNote(resultNotes(t, out)) {
		t.Errorf("edit_section replace with a fragment: isErr=%v %s", isErr, out)
	}

	// Without a fragment there is no such note.
	out, _ = e.call("get_note", map[string]any{"path": "Plan"})
	if hasFragmentNote(resultNotes(t, out)) {
		t.Errorf("a path without # got a fragment note: %s", out)
	}
	// A fragment on a name that matches nothing stays "not found", fragment included.
	out, isErr = e.call("get_note", map[string]any{"path": "Missing#Risks"})
	if !isErr || !strings.Contains(out, "note not found: Missing#Risks") {
		t.Errorf("get_note(Missing#Risks) = %v %q", isErr, out)
	}
}

// A note whose real name has a "#" is found as written, without a note.
func TestAddressFragmentExactWins(t *testing.T) {
	e := newEnv(t)
	e.write("C#.md", "csharp")
	e.write("C.md", "plain c")
	out, isErr := e.call("get_note", map[string]any{"path": "C#"})
	if isErr {
		t.Fatal(out)
	}
	if r := decodeNote(t, out); r.Path != "C#.md" || r.Content != "csharp" {
		t.Errorf("get_note(C#) = %+v", r)
	}
	if hasFragmentNote(resultNotes(t, out)) {
		t.Errorf("an exact match got a fragment note: %s", out)
	}
}

// The fragment never reaches what the name before it could not.
func TestAddressFragmentNoBypass(t *testing.T) {
	dir := t.TempDir()
	v, err := vault.New(dir, vault.WithReadOnlyFolders([]string{"raw"}))
	if err != nil {
		t.Fatal(err)
	}
	s := server.NewMCPServer("test", "0", tools.ServerOptions()...)
	tools.RegisterAll(s, v)
	e := &env{t: t, s: s, root: v.Root()}
	e.write("raw/a.md", "# A\n")
	e.write("x.md", "x")
	e.write(".obsidian/x.md", "secret")

	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"get_note", map[string]any{"path": ".obsidian/x#y"}},
		{"get_note", map[string]any{"path": "../x#y"}},
		{"get_note", map[string]any{"path": filepath.Join(v.Root(), "x.md") + "#y"}},
		{"append_to_note", map[string]any{"path": ".obsidian/x#y", "content": "z"}},
		{"append_to_note", map[string]any{"path": "raw/a#b", "content": "z"}},
		{"edit_section", map[string]any{"path": "raw/a#b", "heading": "A", "mode": "append", "content": "z"}},
	} {
		out, isErr := e.call(c.tool, c.args)
		if !isErr {
			t.Errorf("%s(%v) succeeded: %s", c.tool, c.args["path"], out)
		}
		if strings.Contains(out, v.Root()) || strings.Contains(out, dir) {
			t.Errorf("%s(%v) leaks a path: %s", c.tool, c.args["path"], out)
		}
	}
	if got := e.read("raw/a.md"); got != "# A\n" {
		t.Errorf("a read-only note changed: %q", got)
	}
	if got := e.read(".obsidian/x.md"); got != "secret" {
		t.Errorf("a protected note changed: %q", got)
	}
}

// An unversioned write never takes the fragment: "proj#2024/plan" must not
// append to proj.md. The refusal names proj.md; the same call with that path
// works, and carries no fragment note.
func TestAddressFragmentUnversionedWriteRefused(t *testing.T) {
	e := newEnv(t)
	e.write("proj.md", "# Proj\n\n## Risks\n")
	const before = "# Proj\n\n## Risks\n"
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"append_to_note", map[string]any{"path": "proj#2024/plan", "content": "x"}},
		{"append_to_note", map[string]any{"path": "proj#Risks", "content": "x"}},
		{"update_frontmatter", map[string]any{"path": "proj#Risks", "updates": map[string]any{"a": "b"}}},
		{"edit_section", map[string]any{"path": "proj#Risks", "heading": "Risks", "mode": "append", "content": "x"}},
		{"move_note", map[string]any{"path": "proj#Risks", "new_path": "moved"}},
	} {
		out, isErr := e.call(c.tool, c.args)
		if !isErr || !strings.Contains(out, `"proj.md"`) || !strings.Contains(out, "expected_version") {
			t.Errorf("%s(%v): isErr=%v %s; want a refusal naming proj.md", c.tool, c.args["path"], isErr, out)
		}
		if strings.Contains(out, "was ignored") {
			t.Errorf("%s(%v) claims the fragment was ignored: %s", c.tool, c.args["path"], out)
		}
	}
	if got := e.read("proj.md"); got != before {
		t.Errorf("proj.md changed: %q", got)
	}
	out, isErr := e.call("append_to_note", map[string]any{"path": "proj", "content": "x"})
	if isErr || hasFragmentNote(resultNotes(t, out)) {
		t.Errorf("append_to_note(proj): isErr=%v %s", isErr, out)
	}
}
