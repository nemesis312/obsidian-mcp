package tools_test

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/testvault"
	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"
)

func init() {
	declareSweep("create_note", sweepConfig{Kind: kindWrite})
	declareSweep("append_to_note", sweepConfig{Kind: kindWrite})
	declareSweep("replace_note", sweepConfig{Kind: kindDestructive})
	declareSweep("delete_note", sweepConfig{Kind: kindDestructive})
	declareSweep("update_frontmatter", sweepConfig{Kind: kindDestructive})
	declareSweep("edit_section", sweepConfig{
		Defaults: map[string]any{"path": "A", "heading": "A", "mode": "append", "content": "x"},
		Echoed:   []string{"heading"}, Kind: kindDestructive,
	})
	declareSweep("move_note", sweepConfig{Defaults: map[string]any{"path": "A", "new_path": "moved", "dry_run": true}, Kind: kindDestructive})
}

// vaultSnapshot is every file and folder of the vault (the lock folder of the
// vault itself left out) with the bytes of each file.
func vaultSnapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		if rel == "." {
			return nil
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".obsidian-mcp") {
				return fs.SkipDir
			}
			out[filepath.ToSlash(rel)+"/"] = ""
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out[filepath.ToSlash(rel)] = string(b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func sameSnapshot(a, b map[string]string) bool { return reflect.DeepEqual(a, b) }

const staleVersion = "sha256:0000000000000000"

func versionOfText(s string) string { return vault.VersionOf([]byte(s)) }

// guardCase is one write tool under assertWriteGuards: a vault to start from,
// a call that acts, and the guards that must stop it, spelt any way.
type guardCase struct {
	tool   string
	seed   map[string]string
	base   map[string]any
	guards map[string]any
}

func writeGuardCases() []guardCase {
	const n = "---\na: 1\n---\nbody\n"
	return []guardCase{
		{"create_note", nil, map[string]any{"path": "new", "content": "x", "frontmatter": map[string]any{"t": "1"}},
			map[string]any{"dry_run": true, "expected_version": staleVersion}},
		{"append_to_note", map[string]string{"n.md": "a\n"}, map[string]any{"path": "n", "content": "b"},
			map[string]any{"expected_version": staleVersion, "dry_run": true}},
		{"replace_note", map[string]string{"n.md": "old"}, map[string]any{"path": "n.md", "content": "new", "expected_version": versionOfText("old")},
			map[string]any{"expected_version": staleVersion, "dry_run": true}},
		{"update_frontmatter", map[string]string{"n.md": n}, map[string]any{"path": "n.md", "updates": map[string]any{"a": 2}},
			map[string]any{"expected_version": staleVersion, "dry_run": true}},
		{"delete_note", map[string]string{"n.md": "x"}, map[string]any{"path": "n.md", "expected_version": versionOfText("x")},
			map[string]any{"expected_version": staleVersion, "dry_run": true}},
		{"edit_section", map[string]string{"n.md": "# A\nx\n"}, map[string]any{"path": "n.md", "heading": "A", "mode": "append", "content": "y"},
			map[string]any{"mode": "replace", "expected_version": staleVersion, "dry_run": true}},
		{"move_note", map[string]string{"src.md": "# s\n", "linker.md": "[[src]]\n"}, map[string]any{"path": "src.md", "new_path": "dst"},
			map[string]any{"dry_run": true, "expected_version": staleVersion}},
		{"rename_tag", map[string]string{"a.md": "#old\n"}, map[string]any{"old_tag": "old", "new_tag": "new"},
			map[string]any{"dry_run": true}},
	}
}

// Every write tool: no spelling of a guard lets the write go ahead unguarded.
func TestWriteToolGuards(t *testing.T) {
	for _, c := range writeGuardCases() {
		t.Run(c.tool, func(t *testing.T) {
			assertWriteGuards(t, func() (func(map[string]any) (string, bool), func() int64) {
				e := newEnv(t)
				for p, content := range c.seed {
					e.write(p, content)
				}
				before := vaultSnapshot(t, e.root)
				call := func(args map[string]any) (string, bool) { return e.call(c.tool, args) }
				acted := func() int64 {
					if sameSnapshot(before, vaultSnapshot(t, e.root)) {
						return 0
					}
					return 1
				}
				return call, acted
			}, c.base, c.guards)
		})
	}
}

// A call that fails on an argument changes nothing on disk, for every tool.
func TestWriteToolsChangeNothingOnArgumentError(t *testing.T) {
	long := strings.Repeat("x", 9<<20)
	for _, c := range writeGuardCases() {
		bads := map[string]any{
			"colour":           "red",
			"dry_runn":         true,
			"path":             []any{"n.md"},
			"content":          map[string]any{"a": 1},
			"dry_run":          "maybe",
			"mode":             "bogus",
			"expected_version": "",
			"updates":          "not json",
			"frontmatter":      "[1,2]",
			"old_tag":          "a b",
			"new_tag":          "x#y",
			"heading":          nil,
			"new_path":         []any{1},
		}
		bads["content"] = long
		var keys []string
		for k := range bads {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			_, declared := toolSchema(newEnv(t).s.GetTool(c.tool).Tool).Properties[k]
			if !declared && k != "colour" && k != "dry_runn" {
				continue // the case below sends it as a wrong value of a parameter the tool has
			}
			t.Run(c.tool+"/"+k, func(t *testing.T) {
				e := newEnv(t)
				for p, content := range c.seed {
					e.write(p, content)
				}
				before := vaultSnapshot(t, e.root)
				args := copyArgs(c.base)
				args[k] = bads[k]
				text, isErr := e.call(c.tool, args)
				if !isErr {
					t.Fatalf("%s with a bad %s must be refused: %s", c.tool, k, text)
				}
				if !sameSnapshot(before, vaultSnapshot(t, e.root)) {
					t.Errorf("%s with a bad %s changed the vault: %s", c.tool, k, text)
				}
				if strings.Contains(text, e.root) {
					t.Errorf("error leaks the root: %s", text)
				}
			})
		}
	}
}

// The refusals say plainly that nothing was changed and what to send instead.
func TestStrictRefusalsAreActionable(t *testing.T) {
	e := newEnv(t)
	e.write("src.md", "x\n")
	for _, tc := range []struct {
		name string
		tool string
		args map[string]any
		want []string
	}{
		{"misspelt dry_run", "move_note", map[string]any{"path": "src.md", "new_path": "d", "dry_runn": true}, []string{"Nothing was changed", `"dry_runn" is not a parameter of this tool`, "Did you mean dry_run?"}},
		{"misspelt version", "append_to_note", map[string]any{"path": "src.md", "content": "y", "expected_versoin": "v"}, []string{"Nothing was changed", "Did you mean expected_version?"}},
		{"empty guard", "move_note", map[string]any{"path": "src.md", "new_path": "d", "dry_run": ""}, []string{"dry_run was sent empty", "send a real value or leave it out"}},
		{"null version", "update_frontmatter", map[string]any{"path": "src.md", "updates": map[string]any{"a": 1}, "expected_version": nil}, []string{"expected_version was sent empty"}},
		{"two spellings", "move_note", map[string]any{"path": "src.md", "new_path": "d", "dry_run": false, "Dry_Run": true}, []string{"Nothing was changed", "is not a parameter of this tool"}},
		{"unknown on create", "create_note", map[string]any{"path": "n", "content": "x", "overwrite": true}, []string{"Nothing was changed", "This tool takes: content, frontmatter, path"}},
		{"no mode", "edit_section", map[string]any{"path": "src.md", "heading": "A", "content": "x"}, []string{"mode is required", "replace, append, prepend"}},
		{"updates not an object", "update_frontmatter", map[string]any{"path": "src.md", "updates": "nope"}, []string{"updates must be an object", "Nothing was changed"}},
	} {
		text, isErr := e.call(tc.tool, tc.args)
		if !isErr {
			t.Errorf("%s: want an error, got %s", tc.name, text)
			continue
		}
		for _, w := range tc.want {
			if !strings.Contains(text, w) {
				t.Errorf("%s: %q lacks %q", tc.name, text, w)
			}
		}
	}
	if e.read("src.md") != "x\n" || e.exists("d.md") {
		t.Error("a refused call changed the vault")
	}
}

// The reviewer's reproduction: every spelling of dry_run on move_note, with the
// file checked on disk after each call.
func TestMoveNoteDryRunSpellings(t *testing.T) {
	for _, tc := range []struct {
		name    string
		args    map[string]any
		wantErr bool
	}{
		{"exact true", map[string]any{"dry_run": true}, false},
		{"string true", map[string]any{"dry_run": "true"}, false},
		{"camelCase", map[string]any{"dryRun": true}, false},
		{"dash", map[string]any{"dry-run": "true"}, false},
		{"Pascal_Snake", map[string]any{"Dry_Run": true}, false},
		{"upper", map[string]any{"DRY_RUN": "TRUE"}, false},
		{"typo", map[string]any{"dry_runn": true}, true},
		{"typo missing", map[string]any{"dry_ru": true}, true},
		{"plural", map[string]any{"dry_runs": true}, true},
		{"empty", map[string]any{"dry_run": ""}, true},
		{"null", map[string]any{"dry_run": nil}, true},
		{"not a boolean", map[string]any{"dry_run": "maybe"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.write("src.md", "# s\n")
			e.write("linker.md", "see [[src]]\n")
			args := map[string]any{"path": "src.md", "new_path": "sub/dst"}
			for k, v := range tc.args {
				args[k] = v
			}
			text, isErr := e.call("move_note", args)
			if isErr != tc.wantErr {
				t.Fatalf("isErr = %v: %s", isErr, text)
			}
			if !e.exists("src.md") || e.exists("sub/dst.md") || e.read("linker.md") != "see [[src]]\n" {
				t.Fatalf("the vault changed: %s", text)
			}
			if !tc.wantErr && !strings.Contains(text, `"dry_run":true`) {
				t.Errorf("a dry run says so: %s", text)
			}
		})
	}
	// Without it the move is real.
	e := newEnv(t)
	e.write("src.md", "# s\n")
	e.write("linker.md", "see [[src]]\n")
	text, isErr := e.call("move_note", map[string]any{"path": "src.md", "new_path": "sub/dst", "dry_run": false})
	if isErr || e.exists("src.md") || !e.exists("sub/dst.md") || e.read("linker.md") != "see [[dst]]\n" || !strings.Contains(text, `"dry_run":false`) {
		t.Errorf("a real move: isErr=%v %s", isErr, text)
	}
}

// expected_version typos used to skip the check; now they are errors, and the
// exact name is checked.
func TestAppendAndFrontmatterVersionGuards(t *testing.T) {
	e := newEnv(t)
	e.write("n.md", "first\n")
	e.write("f.md", "---\na: 1\n---\nbody\n")
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"append_to_note", map[string]any{"path": "n.md", "content": "x", "expected_versoin": "sha256:0123456789abcdef"}},
		{"append_to_note", map[string]any{"path": "n.md", "content": "x", "expected_version": staleVersion}},
		{"append_to_note", map[string]any{"path": "n.md", "content": "x", "ExpectedVersion": staleVersion}},
		{"update_frontmatter", map[string]any{"path": "f.md", "updates": map[string]any{"a": 9}, "expected_versoin": "v"}},
		{"update_frontmatter", map[string]any{"path": "f.md", "updates": map[string]any{"a": 9}, "expected_version": staleVersion}},
	} {
		text, isErr := e.call(tc.tool, tc.args)
		if !isErr {
			t.Errorf("%s(%v) must be refused: %s", tc.tool, tc.args, text)
		}
	}
	if e.read("n.md") != "first\n" || e.read("f.md") != "---\na: 1\n---\nbody\n" {
		t.Error("a refused call changed a note")
	}
	if text, isErr := e.call("append_to_note", map[string]any{"path": "n.md", "content": "x", "expected_version": versionOfText("first\n")}); isErr || !strings.Contains(text, `"success":true`) {
		t.Errorf("the right version: %v %s", isErr, text)
	}
	if text, isErr := e.call("append_to_note", map[string]any{"path": "n.md", "content": "y", "expected_version": versionOfText("first\n")}); !isErr || !strings.Contains(text, "version conflict") {
		t.Errorf("a stale version: %v %s", isErr, text)
	}
	if e.read("n.md") != "first\nx" {
		t.Errorf("n.md = %q", e.read("n.md"))
	}
}

// Note text is byte-exact: "", "\n" and white space are values, and a note
// can be written up to the size limit.
func TestWriteContentIsByteExact(t *testing.T) {
	e := newEnv(t)
	for i, content := range []string{"", "\n", "\n\n", "  lead and trail  \n", "a\r\nb\r\n", "tab\t", "\x00nul"} {
		path := fmt.Sprintf("c%d.md", i)
		if text, isErr := e.call("create_note", map[string]any{"path": path, "content": content}); isErr {
			t.Errorf("create_note %q: %s", content, text)
			continue
		}
		if got := e.read(path); got != content {
			t.Errorf("create_note stored %q, want %q", got, content)
		}
	}
	e.write("n.md", "first")
	if text, isErr := e.call("append_to_note", map[string]any{"path": "n.md", "content": "\n"}); isErr || !strings.Contains(text, `"success":true`) {
		t.Fatalf("append \\n: %v %s", isErr, text)
	}
	if got := e.read("n.md"); got != "first\n\n" {
		t.Errorf("after append of a newline: %q", got)
	}
	if _, isErr := e.call("append_to_note", map[string]any{"path": "n.md", "content": ""}); isErr {
		t.Error("append of an empty string must work")
	}
	if got := e.read("n.md"); got != "first\n\n" {
		t.Errorf("after append of nothing: %q", got)
	}
	if text, isErr := e.call("replace_note", map[string]any{"path": "n.md", "content": "", "expected_version": e.versionOf("n.md")}); isErr {
		t.Errorf("replace_note with an empty content: %s", text)
	}
	if got := e.read("n.md"); got != "" {
		t.Errorf("replace_note with an empty content left %q", got)
	}
	// null is not a value.
	if text, isErr := e.call("create_note", map[string]any{"path": "nullc", "content": nil}); !isErr || !strings.Contains(text, "content is required") || e.exists("nullc.md") {
		t.Errorf("null content: %v %s", isErr, text)
	}
	// The limit: a note of 5 MiB (far over the 1 MiB default) is written; one over 8 MiB is refused.
	five := strings.Repeat("0123456789abcdef", 5<<16)
	if text, isErr := e.call("create_note", map[string]any{"path": "five", "content": five}); isErr || e.read("five.md") != five {
		t.Errorf("5 MiB note: %v %.100s", isErr, text)
	}
	huge := strings.Repeat("x", 8<<20+1)
	if text, isErr := e.call("create_note", map[string]any{"path": "huge", "content": huge}); !isErr || !strings.Contains(text, "content is too long: send at most 8388608 bytes") || e.exists("huge.md") {
		t.Errorf("over the limit: %v %.150s", isErr, text)
	}
}

// create_note.frontmatter and update_frontmatter.updates are objects, and are
// also accepted as a JSON string of an object.
func TestObjectInputsAcceptObjectsAndJSONStrings(t *testing.T) {
	e := newEnv(t)
	fmObj := map[string]any{"title": "T", "tags": []any{"a", "b"}, "n": 3}
	for i, fm := range []any{fmObj, `{"title":"T","tags":["a","b"],"n":3}`, " {\"title\":\"T\",\"tags\":[\"a\",\"b\"],\"n\":3} "} {
		path := fmt.Sprintf("o%d", i)
		if text, isErr := e.call("create_note", map[string]any{"path": path, "content": "body\n", "frontmatter": fm}); isErr {
			t.Fatalf("frontmatter %v: %s", fm, text)
		}
		if got := e.read(path + ".md"); got != "---\nn: 3\ntags:\n    - a\n    - b\ntitle: T\n---\nbody\n" && !strings.Contains(got, "title: T") {
			t.Errorf("%s = %q", path, got)
		}
	}
	// A variant of the name is honoured, with a note.
	text, isErr := e.call("create_note", map[string]any{"path": "variant", "content": "x", "Frontmatter": map[string]any{"t": 1}})
	if isErr || !strings.Contains(e.read("variant.md"), "t: 1") || !strings.Contains(text, "was read as frontmatter") {
		t.Errorf("variant: %v %s", isErr, text)
	}
	// null and empty mean no frontmatter.
	for i, fm := range []any{nil, "", "  "} {
		if text, isErr := e.call("create_note", map[string]any{"path": fmt.Sprintf("none%d", i), "content": "x", "frontmatter": fm}); isErr || e.read(fmt.Sprintf("none%d.md", i)) != "x" {
			t.Errorf("frontmatter %#v: %v %s", fm, isErr, text)
		}
	}
	// Not objects: refused, nothing created.
	for i, bad := range []any{"[1,2]", "null", "{", `"x"`, "42", `{"a":1} trailing`, 5, true, []any{"a"}} {
		path := fmt.Sprintf("bad%d", i)
		text, isErr := e.call("create_note", map[string]any{"path": path, "content": "x", "frontmatter": bad})
		if !isErr || e.exists(path+".md") {
			t.Errorf("frontmatter %#v must be refused: %v %s", bad, isErr, text)
		}
	}

	e.write("u.md", "---\nstatus: draft\ngone: 1\n---\nBody\n")
	for _, up := range []any{map[string]any{"status": "done", "gone": nil, "list": []any{1, "x"}}, `{"status":"done","gone":null,"list":[1,"x"]}`} {
		e.write("u.md", "---\nstatus: draft\ngone: 1\n---\nBody\n")
		if text, isErr := e.call("update_frontmatter", map[string]any{"path": "u.md", "updates": up}); isErr {
			t.Fatalf("updates %v: %s", up, text)
		}
		got := e.read("u.md")
		if !strings.Contains(got, "status: done") || strings.Contains(got, "gone") || !strings.Contains(got, "- x") || !strings.HasSuffix(got, "---\nBody\n") {
			t.Errorf("updates %v gave %q", up, got)
		}
	}
	before := e.read("u.md")
	for _, bad := range []any{"nope", "[1]", "null", 5, nil, "", []any{"a"}} {
		text, isErr := e.call("update_frontmatter", map[string]any{"path": "u.md", "updates": bad})
		if !isErr || e.read("u.md") != before {
			t.Errorf("updates %#v must be refused: %v %s", bad, isErr, text)
		}
	}
	// The schema says object, and the two are the only ones.
	for _, name := range []string{"create_note", "update_frontmatter"} {
		props := toolSchema(e.s.GetTool(name).Tool).Properties
		key := map[string]string{"create_note": "frontmatter", "update_frontmatter": "updates"}[name]
		p, _ := props[key].(map[string]any)
		if p["type"] != "object" || !strings.Contains(p["description"].(string), "JSON string") {
			t.Errorf("%s.%s schema: %v", name, key, p)
		}
	}
}

// Schemas: guards are optional where the action is optional, required where the
// vault demands them, and the mode has no default.
func TestWriteToolSchemas(t *testing.T) {
	e := newEnv(t)
	type want struct {
		required []string
		props    []string
	}
	for tool, w := range map[string]want{
		"create_note":        {[]string{"path", "content"}, []string{"path", "content", "frontmatter"}},
		"append_to_note":     {[]string{"path", "content"}, []string{"path", "content", "expected_version"}},
		"replace_note":       {[]string{"path", "content", "expected_version"}, []string{"path", "content", "expected_version"}},
		"update_frontmatter": {[]string{"path", "updates"}, []string{"path", "updates", "expected_version"}},
		"delete_note":        {[]string{"path", "expected_version"}, []string{"path", "expected_version"}},
		"edit_section":       {[]string{"path", "heading", "mode", "content"}, []string{"path", "heading", "mode", "content", "expected_version"}},
		"move_note":          {[]string{"path", "new_path"}, []string{"path", "new_path", "expected_version", "dry_run"}},
		"rename_tag":         {[]string{"old_tag", "new_tag"}, []string{"old_tag", "new_tag"}},
	} {
		schema := toolSchema(e.s.GetTool(tool).Tool)
		var props []string
		for p := range schema.Properties {
			props = append(props, p)
		}
		sort.Strings(props)
		sort.Strings(w.props)
		got := append([]string(nil), schema.Required...)
		sort.Strings(got)
		sort.Strings(w.required)
		if fmt.Sprint(props) != fmt.Sprint(w.props) || fmt.Sprint(got) != fmt.Sprint(w.required) {
			t.Errorf("%s: properties %v required %v, want %v and %v", tool, props, got, w.props, w.required)
		}
		desc := e.s.GetTool(tool).Tool.Description
		if !strings.Contains(desc, "refused") && !strings.Contains(desc, "refuse") {
			t.Errorf("%s: the description must say that unknown parameters are refused: %q", tool, desc)
		}
	}
	mode := toolSchema(e.s.GetTool("edit_section").Tool).Properties["mode"].(map[string]any)
	if _, has := mode["default"]; has || fmt.Sprint(mode["enum"]) != "[replace append prepend]" {
		t.Errorf("mode schema: %v", mode)
	}
	dry := toolSchema(e.s.GetTool("move_note").Tool).Properties["dry_run"].(map[string]any)
	if dry["type"] != "boolean" || dry["default"] != false {
		t.Errorf("dry_run schema: %v", dry)
	}
}

// ---- bounded reports, end to end ----

type moveOut struct {
	Success     bool                           `json:"success"`
	From, To    string                         `json:"-"`
	DryRun      bool                           `json:"dry_run"`
	Failed      []struct{ Path, Error string } `json:"failed"`
	FailedTotal int                            `json:"failed_total"`
	Updated     []struct {
		Path       string `json:"path"`
		LinksTotal int    `json:"links_total"`
	} `json:"updated"`
	UpdatedTotal  int      `json:"updated_total"`
	Warnings      []string `json:"warnings"`
	WarningsTotal int      `json:"warnings_total"`
	Truncated     bool     `json:"truncated"`
	Notes         []string `json:"notes"`
}

func decodeMove(t *testing.T, text string) moveOut {
	t.Helper()
	var out moveOut
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("%v: %.200s", err, text)
	}
	return out
}

// A hub with 150 linkers: the lists are capped, the counts exact, every
// linker is rewritten on disk, and failures are listed.
func TestMoveNoteReportBounded(t *testing.T) {
	e := newEnv(t)
	e.write("Hub.md", "# hub\n")
	for i := 0; i < 150; i++ {
		e.write(fmt.Sprintf("l/ok%03d.md", i), "see [[Hub]]\n")
		e.write(fmt.Sprintf("l/bad%03d.md", i), "a ` b [[Hub]]\n")
	}
	// A dry run to a name whose backtick breaks the linkers that have one before the link.
	text := e.mustCall("move_note", map[string]any{"path": "Hub.md", "new_path": "x`y", "dry_run": true})
	out := decodeMove(t, text)
	if !out.Success || !out.DryRun || out.FailedTotal != 150 || len(out.Failed) != 100 || out.UpdatedTotal != 150 || len(out.Updated) != 100 || !out.Truncated {
		t.Fatalf("dry run: failed %d/%d updated %d/%d truncated %v", len(out.Failed), out.FailedTotal, len(out.Updated), out.UpdatedTotal, out.Truncated)
	}
	if out.Failed[0].Path != "l/bad000.md" || out.Failed[99].Path != "l/bad099.md" || out.Updated[0].Path != "l/ok000.md" || out.Updated[0].LinksTotal != 1 {
		t.Errorf("the lists are the first 100 of the sorted ones: %v %v", out.Failed[0], out.Updated[0])
	}
	joined := strings.Join(out.Notes, " ")
	if !strings.Contains(joined, "50 of the 150 notes that could not be updated are not listed") || !strings.Contains(joined, "50 of the 150 updated notes are not listed") {
		t.Errorf("notes: %v", out.Notes)
	}
	before := vaultSnapshot(t, e.root)

	// The real move to that name is refused (the linkers cannot be rewritten) and nothing changes.
	if text, isErr := e.call("move_note", map[string]any{"path": "Hub.md", "new_path": "x`y"}); !isErr {
		t.Fatalf("the move must be refused: %s", text)
	}
	if !sameSnapshot(before, vaultSnapshot(t, e.root)) {
		t.Fatal("a refused move changed the vault")
	}

	// A real move of a hub whose 300 linkers can all be rewritten.
	for i := 0; i < 150; i++ {
		e.write(fmt.Sprintf("l/bad%03d.md", i), "[[Hub]]\n")
	}
	text = e.mustCall("move_note", map[string]any{"path": "Hub.md", "new_path": "Archive/Hub2"})
	out = decodeMove(t, text)
	if out.DryRun || out.UpdatedTotal != 300 || len(out.Updated) != 100 || out.FailedTotal != 0 || len(out.Failed) != 0 || !out.Truncated {
		t.Fatalf("real move: updated %d/%d failed %d/%d", len(out.Updated), out.UpdatedTotal, len(out.Failed), out.FailedTotal)
	}
	for i := 0; i < 150; i++ {
		if got := e.read(fmt.Sprintf("l/ok%03d.md", i)); got != "see [[Hub2]]\n" {
			t.Fatalf("linker %d: %q", i, got)
		}
		if got := e.read(fmt.Sprintf("l/bad%03d.md", i)); got != "[[Hub2]]\n" {
			t.Fatalf("linker %d: %q", i, got)
		}
	}
	if e.exists("Hub.md") || !e.exists("Archive/Hub2.md") {
		t.Error("the note did not move")
	}
	// A small move is not truncated and has the same keys as before.
	e.write("one.md", "x")
	e.write("two.md", "[[one]]")
	small := e.mustCall("move_note", map[string]any{"path": "one.md", "new_path": "uno"})
	for _, key := range []string{`"success":true`, `"from":"one.md"`, `"to":"uno.md"`, `"version":"sha256:`, `"dry_run":false`, `"updated":[{"path":"two.md"`, `"failed":[]`, `"warnings":[]`, `"truncated":false`, `"notes":[]`} {
		if !strings.Contains(small, key) {
			t.Errorf("small move result lacks %s: %s", key, small)
		}
	}
}

type renameOut struct {
	OldTag                  string                         `json:"old_tag"`
	NewTag                  string                         `json:"new_tag"`
	NotesUpdated            int                            `json:"notes_updated"`
	FailedTotal             int                            `json:"failed_total"`
	FrontmatterSkippedTotal int                            `json:"frontmatter_skipped_total"`
	FailedFiles             []struct{ Path, Error string } `json:"failed_files"`
	FailedTruncated         bool                           `json:"failed_truncated"`
	RenamedFiles            []string                       `json:"renamed_files"`
	RenamedTruncated        bool                           `json:"renamed_truncated"`
	Notes                   []string                       `json:"notes"`
}

func decodeRename(t *testing.T, text string) renameOut {
	t.Helper()
	var out renameOut
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("%v: %.200s", err, text)
	}
	return out
}

func TestRenameTagReportBounded(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 150; i++ {
		e.write(fmt.Sprintf("n%03d.md", i), "text #old here\n")
	}
	// 120 notes whose frontmatter is refused: their text is renamed, and they are reported.
	for i := 0; i < 120; i++ {
		e.write(fmt.Sprintf("z%03d.md", i), "---\ntags: [old\n---\n#old\n")
	}
	out := decodeRename(t, e.mustCall("rename_tag", map[string]any{"old_tag": "old", "new_tag": "new"}))
	if out.NotesUpdated != 270 || len(out.RenamedFiles) != 100 || !out.RenamedTruncated || out.FailedTotal != 120 || out.FrontmatterSkippedTotal != 120 || len(out.FailedFiles) != 100 || !out.FailedTruncated {
		t.Fatalf("report: updated %d listed %d, failed %d listed %d skipped %d", out.NotesUpdated, len(out.RenamedFiles), out.FailedTotal, len(out.FailedFiles), out.FrontmatterSkippedTotal)
	}
	if !sort.StringsAreSorted(out.RenamedFiles) || out.RenamedFiles[0] != "n000.md" || out.FailedFiles[0].Path != "z000.md" || !strings.HasPrefix(out.FailedFiles[0].Error, "frontmatter skipped: ") {
		t.Errorf("lists: %v %v", out.RenamedFiles[:2], out.FailedFiles[0])
	}
	joined := strings.Join(out.Notes, " ")
	if !strings.Contains(joined, "170 of the 270 renamed notes are not listed") || !strings.Contains(joined, "20 of the 120 failed notes are not listed") {
		t.Errorf("notes: %v", out.Notes)
	}
	for i := 0; i < 150; i++ {
		if got := e.read(fmt.Sprintf("n%03d.md", i)); got != "text #new here\n" {
			t.Fatalf("n%03d: %q", i, got)
		}
	}
	for i := 0; i < 120; i++ {
		if got := e.read(fmt.Sprintf("z%03d.md", i)); got != "---\ntags: [old\n---\n#new\n" {
			t.Fatalf("z%03d: %q", i, got)
		}
	}
	// Small and exact: no truncation, same keys as before, plus the new ones.
	e2 := newEnv(t)
	e2.write("a.md", "#old\n")
	small := e2.mustCall("rename_tag", map[string]any{"old_tag": "old", "new_tag": "#fresh"})
	for _, key := range []string{`"old_tag":"old"`, `"new_tag":"#fresh"`, `"notes_updated":1`, `"renamed_files":["a.md"]`, `"failed_files":[]`, `"failed_total":0`, `"renamed_truncated":false`, `"notes":[]`} {
		if !strings.Contains(small, key) {
			t.Errorf("small rename lacks %s: %s", key, small)
		}
	}
}

// A tag held by thousands of notes: a bounded report, and every note renamed.
func TestRenameTagOnThousandsOfNotes(t *testing.T) {
	testvault.SkipIfShort(t, "rename_tag over thousands of notes")
	const n = 2000
	e := newEnv(t)
	for i := 0; i < n; i++ {
		e.write(fmt.Sprintf("d%02d/n%04d.md", i%40, i), fmt.Sprintf("note %d #bulk and #keep\n", i))
	}
	start := time.Now()
	text := e.mustCall("rename_tag", map[string]any{"old_tag": "bulk", "new_tag": "moved/bulk"})
	out := decodeRename(t, text)
	if out.NotesUpdated != n || len(out.RenamedFiles) != 100 || !out.RenamedTruncated || out.FailedTotal != 0 || len(text) > 40*1024 {
		t.Fatalf("updated %d listed %d failed %d, %d bytes", out.NotesUpdated, len(out.RenamedFiles), out.FailedTotal, len(text))
	}
	if limit := scaled(60 * time.Second); time.Since(start) > limit {
		t.Errorf("renaming %d notes took %v", n, time.Since(start))
	}
	for i := 0; i < n; i += 97 {
		if got := e.read(fmt.Sprintf("d%02d/n%04d.md", i%40, i)); got != fmt.Sprintf("note %d #moved/bulk and #keep\n", i) {
			t.Fatalf("note %d: %q", i, got)
		}
	}
	if old := e.byTag(map[string]any{"tag": "bulk"}); old.Total != 0 {
		t.Errorf("the old tag still lists %d notes", old.Total)
	}
	if moved := e.byTag(map[string]any{"tag": "moved/bulk", "limit": 500}); moved.Total != n || len(moved.Notes) != 500 || !moved.Truncated {
		t.Errorf("the new tag: total %d listed %d", moved.Total, len(moved.Notes))
	}
}

// With many notes whose frontmatter is skipped and a few that cannot be
// written, the failures are the first entries of failed_files.
func TestRenameTagListsWriteFailuresFirst(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directory modes")
	}
	e := newEnv(t)
	for i := 0; i < 130; i++ { // sort before "ro/"
		e.write(fmt.Sprintf("a%03d.md", i), "---\ntags: [old\n---\n#old\n")
	}
	for i := 0; i < 3; i++ {
		e.write(fmt.Sprintf("ro/n%d.md", i), "x #old\n")
	}
	ro := filepath.Join(e.root, "ro")
	if err := os.Chmod(ro, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(ro, 0o755) })
	if f, err := os.Create(filepath.Join(ro, "probe")); err == nil {
		f.Close()
		t.Skip("directory permissions are not enforced here (running as root?)")
	}
	out := decodeRename(t, e.mustCall("rename_tag", map[string]any{"old_tag": "old", "new_tag": "new"}))
	if out.FailedTotal != 133 || out.FrontmatterSkippedTotal != 130 || len(out.FailedFiles) != 100 || !out.FailedTruncated {
		t.Fatalf("report: failed %d skipped %d listed %d", out.FailedTotal, out.FrontmatterSkippedTotal, len(out.FailedFiles))
	}
	for i := 0; i < 3; i++ {
		f := out.FailedFiles[i]
		if f.Path != fmt.Sprintf("ro/n%d.md", i) || strings.HasPrefix(f.Error, "frontmatter skipped") {
			t.Errorf("failed_files[%d] = %+v, want the write failure of ro/n%d.md", i, f, i)
		}
	}
}

// update_frontmatter with updates sent as a JSON string refuses a stale
// expected_version, the same as with an object, and changes nothing.
func TestUpdateFrontmatterStringUpdatesStaleVersion(t *testing.T) {
	e := newEnv(t)
	const note = "---\na: 1\n---\nbody\n"
	e.write("f.md", note)
	text, isErr := e.call("update_frontmatter", map[string]any{"path": "f.md", "updates": `{"a":9}`, "expected_version": staleVersion})
	if !isErr || !strings.Contains(text, "version conflict") || e.read("f.md") != note {
		t.Fatalf("stale version with string updates: isErr=%v %s; note %q", isErr, text, e.read("f.md"))
	}
	text, isErr = e.call("update_frontmatter", map[string]any{"path": "f.md", "updates": `{"a":9}`, "expected_version": versionOfText(note)})
	if isErr || !strings.Contains(e.read("f.md"), "a: 9") {
		t.Fatalf("current version with string updates: isErr=%v %s", isErr, text)
	}
}

// An array where an object is expected says so: "must be an object", not
// "must be text".
func TestObjectParamsRefuseArraysAsObjects(t *testing.T) {
	e := newEnv(t)
	e.write("u.md", "---\na: 1\n---\nb\n")
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"update_frontmatter", map[string]any{"path": "u.md", "updates": []any{"a"}}},
		{"create_note", map[string]any{"path": "new", "content": "x", "frontmatter": []any{"a"}}},
	} {
		text, isErr := e.call(tc.tool, tc.args)
		if !isErr || !strings.Contains(text, "must be an object") || strings.Contains(text, "must be text") {
			t.Errorf("%s with an array: isErr=%v %s", tc.tool, isErr, text)
		}
	}
}

// An empty content appends nothing, not even the newline a note without one
// would get.
func TestAppendEmptyContentIsNoOp(t *testing.T) {
	e := newEnv(t)
	e.write("n.md", "no newline")
	if text, isErr := e.call("append_to_note", map[string]any{"path": "n.md", "content": ""}); isErr {
		t.Fatal(text)
	}
	if got := e.read("n.md"); got != "no newline" {
		t.Errorf("n.md = %q", got)
	}
	e.call("append_to_note", map[string]any{"path": "n.md", "content": "x"})
	if got := e.read("n.md"); got != "no newline\nx" {
		t.Errorf("a real append: %q", got)
	}
}

// Write results with a path that holds a direction-changing character carry the
// same note the read tools add.
func TestWriteResultsNotePathsWithOddCharacters(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file names")
	}
	e := newEnv(t)
	name := "a\u202Eb"
	text, isErr := e.call("create_note", map[string]any{"path": name, "content": "x"})
	if isErr || !strings.Contains(text, "control or direction-changing characters") {
		t.Fatalf("create_note: isErr=%v %s", isErr, text)
	}
	text, isErr = e.call("move_note", map[string]any{"path": name + ".md", "new_path": "c\u202Ed"})
	if isErr || !strings.Contains(text, "control or direction-changing characters") {
		t.Fatalf("move_note: isErr=%v %s", isErr, text)
	}
	if text, _ := e.call("create_note", map[string]any{"path": "plain", "content": "x"}); strings.Contains(text, "direction-changing") {
		t.Errorf("a plain path must not carry the note: %s", text)
	}
}
