package tools_test

import (
	"context"
	"encoding/json"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
)

// The §7.9 description audit: gates over every registered tool. A weak model
// reads only the description and the schema, so each gate states one thing a
// call cannot be made without.

// auditPhase5ListBytes is the size of the whole tools/list result at the end
// of phase 5 (35 tools). The consolidation of phase 6 must not make a session
// pay more than this before its first call.
const auditPhase5ListBytes = 81013

// maxDescriptionChars bounds one tool description.
const maxDescriptionChars = 2500

// auditVault writes the notes the response-key gate calls the tools on.
func auditVault(e *env) {
	e.write("proj/Plan.md", "---\nproject: demo\ntype: decision\nstatus: active\ntags: [alpha, beta/one]\n---\n# Plan\n\nintro #alpha [[Other]] [[Ghost]] [[proj/Plan#Risks]]\n\n## Risks\n\nneedle in a haystack\n\n## Next\n\nmore\n")
	e.write("Other.md", "---\nproject: demo\n---\nsee [[Plan]] and [[Third]] needle\n")
	e.write("Third.md", "no links, needle\n")
	e.write("Lonely.md", "an orphan\n")
	e.write("board.canvas", `{"nodes":[{"id":"a","type":"text","text":"hello","x":0,"y":0,"width":100,"height":50},{"id":"b","type":"file","file":"Other.md","x":200,"y":0,"width":100,"height":50}],"edges":[{"id":"e","fromNode":"a","toNode":"b"}]}`)
	e.write("raw/source.md", "a source\n")
}

// auditVersion returns the current version of the note arg addresses.
func (e *env) auditVersion(arg string) string {
	e.t.Helper()
	out, isErr := e.call("get_note", map[string]any{"path": arg})
	if isErr {
		e.t.Fatalf("get_note(%s): %s", arg, out)
	}
	return decodeNote(e.t, out).Version
}

type auditCall struct {
	args func(e *env) map[string]any
}

func plain(args map[string]any) auditCall {
	return auditCall{func(*env) map[string]any { return args }}
}

// auditCalls lists, per tool, calls that together return every top-level key
// the tool can return on a success. A tool missing here fails
// TestDescriptionsNameEveryResponseKey, so a new tool is audited too.
func auditCalls() map[string][]auditCall {
	ver := func(arg string) func(e *env) string {
		return func(e *env) string { return e.auditVersion(arg) }
	}
	return map[string][]auditCall{
		"append_to_note": {plain(map[string]any{"path": "Third", "content": "x"})},
		"create_note": {
			plain(map[string]any{"path": "New.md", "content": "hi"}),
			plain(map[string]any{"path": "New2.md", "content": "hi", "frontmatter": map[string]any{"a": "b"}}),
		},
		"delete_note": {{func(e *env) map[string]any {
			return map[string]any{"path": "Lonely", "expected_version": ver("Lonely")(e)}
		}}},
		"edit_section": {
			plain(map[string]any{"path": "Plan", "heading": "Next", "mode": "append", "content": "x"}),
			{func(e *env) map[string]any {
				return map[string]any{"path": "Plan", "heading": "Next", "mode": "replace", "content": "y", "expected_version": ver("Plan")(e)}
			}},
		},
		"find_path": {
			plain(map[string]any{"from": "Plan", "to": "Third"}),
			plain(map[string]any{"from": "Plan", "to": "Lonely"}),
		},
		"get_agent_guide": {plain(map[string]any{})},
		"get_canvas":      {plain(map[string]any{"path": "board.canvas"})},
		"get_frontmatter": {plain(map[string]any{"path": "Plan"})},
		"get_link_graph":  {plain(map[string]any{})},
		"get_linked_mentions": {
			plain(map[string]any{"path": "Plan"}),
			plain(map[string]any{"path": "Third"}),
		},
		"get_neighbors": {
			plain(map[string]any{"path": "Plan"}),
			plain(map[string]any{"path": "Plan", "depth": 2}),
		},
		"get_note": {
			plain(map[string]any{"path": "Plan"}),
			plain(map[string]any{"path": "Plan", "max_bytes": 32}),
		},
		"get_note_metadata":       {plain(map[string]any{"path": "Plan"})},
		"get_orphaned_notes":      {plain(map[string]any{})},
		"get_server_version":      {plain(map[string]any{})},
		"get_session_context":     {plain(map[string]any{"project": "demo"})},
		"get_vault_overview":      {plain(map[string]any{})},
		"list_all_tags":           {plain(map[string]any{})},
		"list_canvases":           {plain(map[string]any{})},
		"list_stale_notes":        {plain(map[string]any{})},
		"list_uningested_sources": {plain(map[string]any{})},
		"list_unresolved_links":   {plain(map[string]any{})},
		"list_vault_files":        {plain(map[string]any{}), plain(map[string]any{"limit": 1})},
		"materialize_lessons":     {plain(map[string]any{"dry_run": true, "project": "demo"})},
		"move_note": {
			plain(map[string]any{"path": "Third", "new_path": "Moved/Third", "dry_run": true}),
			plain(map[string]any{"path": "Third", "new_path": "Moved/Third"}),
		},
		"query_graph": {
			plain(map[string]any{"query": "plan risks"}),
			plain(map[string]any{"seeds": "Plan"}),
		},
		"rename_tag": {plain(map[string]any{"old_tag": "alpha", "new_tag": "gamma"})},
		"replace_note": {{func(e *env) map[string]any {
			return map[string]any{"path": "Other", "content": "swapped", "expected_version": ver("Other")(e)}
		}}},
		"save_memory": {
			plain(map[string]any{"title": "First lesson", "content": "A fact about [[Plan]].", "type": "decision", "project": "demo"}),
		},
		"search_memory": {plain(map[string]any{"query": "lesson"})},
		"search_notes": {
			plain(map[string]any{"query": "needle"}),
			plain(map[string]any{"query": "needle", "limit": 1}),
		},
		"update_frontmatter": {plain(map[string]any{"path": "Plan", "updates": map[string]any{"owner": "x"}})},
	}
}

// Every top-level key of a real response is named in the description,
// except notes, which the shared sentence covers.
func TestDescriptionsNameEveryResponseKey(t *testing.T) {
	calls := auditCalls()
	probe := newEnv(t)
	for _, name := range registeredToolNames(probe) {
		if _, ok := calls[name]; !ok {
			t.Errorf("%s has no call in auditCalls: add one so its description is audited", name)
		}
	}
	for name := range calls {
		if probe.s.GetTool(name) == nil {
			t.Errorf("auditCalls names %s, which is not registered", name)
		}
	}
	// A fresh vault per tool: the writes of one tool must not change what
	// another one returns.
	for name, cs := range calls {
		e := newEnv(t)
		auditVault(e)
		desc := e.s.GetTool(name).Tool.Description
		seen := map[string]bool{}
		for i, c := range cs {
			args := c.args(e)
			out, isErr := e.call(name, args)
			if isErr {
				t.Errorf("%s call %d (%v) failed: %.300s", name, i, args, out)
				continue
			}
			var top map[string]json.RawMessage
			if err := json.Unmarshal([]byte(out), &top); err != nil {
				t.Errorf("%s call %d did not return a JSON object: %.200s", name, i, out)
				continue
			}
			for k := range top {
				seen[k] = true
			}
		}
		for k := range seen {
			if k == "notes" {
				continue
			}
			if !regexp.MustCompile(`\b` + regexp.QuoteMeta(k) + `\b`).MatchString(desc) {
				t.Errorf("%s: the description does not name the response key %q", name, k)
			}
		}
	}
}

// Every integer parameter with a maximum has its default and its maximum in
// the description (the plain number or the one with a thousands comma).
func TestDescriptionsStateEveryLimit(t *testing.T) {
	withComma := func(n int) string {
		s := strconv.Itoa(n)
		for i := len(s) - 3; i > 0; i -= 3 {
			s = s[:i] + "," + s[i:]
		}
		return s
	}
	has := func(desc string, n int) bool {
		return regexp.MustCompile(`(^|[^0-9,.])(` + strconv.Itoa(n) + `|` + regexp.QuoteMeta(withComma(n)) + `)([^0-9]|$)`).MatchString(desc)
	}
	for _, tool := range listedTools(t) {
		for name, def := range toolSchema(tool).Properties {
			p, _ := def.(map[string]any)
			max, ok := asInt(p["maximum"])
			if !ok {
				continue
			}
			if !has(tool.Description, max) {
				t.Errorf("%s: the description does not state the maximum of %s (%d)", tool.Name, name, max)
			}
			if d, ok := asInt(p["default"]); ok && !has(tool.Description, d) {
				t.Errorf("%s: the description does not state the default of %s (%d)", tool.Name, name, d)
			}
		}
	}
}

// Every parameter that takes a note says it takes a path or a note name.
func TestAddressingParamsSayPathOrName(t *testing.T) {
	// create_note's path names a note that does not exist yet: a path only.
	// get_canvas's path names a .canvas file, which is not a note.
	creates := map[string]bool{"create_note.path": true, "get_canvas.path": true}
	seen := 0
	for _, tool := range listedTools(t) {
		for _, name := range []string{"path", "from", "to", "seeds"} {
			def, ok := toolSchema(tool).Properties[name]
			if !ok || creates[tool.Name+"."+name] {
				continue
			}
			seen++
			p, _ := def.(map[string]any)
			text, _ := p["description"].(string)
			if !regexp.MustCompile(`(?i)paths?\b.*\bnote names?|note names?\b.*\bpaths?`).MatchString(text) {
				t.Errorf("%s.%s: the parameter must say it takes a vault path or note name: %q", tool.Name, name, text)
			}
		}
	}
	if seen < 14 {
		t.Errorf("only %d addressing parameters found", seen)
	}
}

// A tool whose content can carry links says the never-in-code rule.
func TestLinkWritingToolsStateTheLinkRule(t *testing.T) {
	for _, name := range []string{"create_note", "append_to_note", "replace_note", "edit_section", "save_memory"} {
		e := newEnv(t)
		d := e.s.GetTool(name).Tool.Description
		if !strings.Contains(d, "[[") || !strings.Contains(d, "backticks") || !strings.Contains(d, "code fence") {
			t.Errorf("%s: the description must say that a [[link]] is never put in backticks or a code fence", name)
		}
	}
}

// A snake_case word that starts like a tool name names a registered tool.
func TestDescriptionCrossReferencesAreRegistered(t *testing.T) {
	e := newEnv(t)
	registered := map[string]bool{}
	for _, n := range registeredToolNames(e) {
		registered[n] = true
	}
	params := map[string]bool{}
	for _, tool := range listedTools(t) {
		for name := range toolSchema(tool).Properties {
			params[name] = true
		}
	}
	verbs := map[string]bool{"get": true, "list": true, "search": true, "create": true, "update": true, "delete": true,
		"replace": true, "append": true, "edit": true, "move": true, "rename": true, "save": true, "find": true,
		"query": true, "materialize": true}
	// Response keys that start with a verb.
	keys := map[string]bool{"update_available": true, "search_limit_reached": true, "query_total": true}
	word := regexp.MustCompile(`\b[a-z]+(?:_[a-z]+)+\b`)
	for _, tool := range listedTools(t) {
		texts := []string{tool.Description}
		for _, def := range toolSchema(tool).Properties {
			if m, ok := def.(map[string]any); ok {
				if d, ok := m["description"].(string); ok {
					texts = append(texts, d)
				}
			}
		}
		for _, text := range texts {
			for _, w := range word.FindAllString(text, -1) {
				verb, _, _ := strings.Cut(w, "_")
				if verbs[verb] && !registered[w] && !params[w] && !keys[w] {
					t.Errorf("%s: %q looks like a tool name but no such tool is registered", tool.Name, w)
				}
			}
		}
	}
}

// Each description is at most maxDescriptionChars characters, and the whole
// tools/list result is no larger than it was at the end of phase 5.
func TestDescriptionSizes(t *testing.T) {
	e := newEnv(t)
	var sizes []string
	for _, tool := range listedTools(t) {
		n := len([]rune(tool.Description))
		if n > maxDescriptionChars {
			t.Errorf("%s: the description has %d characters, at most %d", tool.Name, n, maxDescriptionChars)
		}
		sizes = append(sizes, strconv.Itoa(n))
	}
	sort.Strings(sizes)
	msg, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list", "params": map[string]any{}})
	resp, ok := e.s.HandleMessage(context.Background(), msg).(mcp.JSONRPCResponse)
	if !ok {
		t.Fatal("tools/list did not return a response")
	}
	b, err := json.Marshal(resp.Result)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("tools/list result: %d bytes for %d tools (phase 5: %d bytes for 35)", len(b), len(listedTools(t)), auditPhase5ListBytes)
	if len(b) > auditPhase5ListBytes {
		t.Errorf("tools/list is %d bytes, more than the %d it was at the end of phase 5", len(b), auditPhase5ListBytes)
	}
}
