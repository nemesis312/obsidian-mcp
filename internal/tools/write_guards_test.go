package tools_test

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/nemesis312/obsidian-mcp/v2/internal/tools"
)

// nameVariants returns every spelling of a parameter name a client or a model
// might send: case and separator variants (which a tool may honour) and
// misspellings (which a tool must refuse), the exact name first. The list is
// deterministic.
func nameVariants(name string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(s string) {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	add(name)
	parts := strings.FieldsFunc(name, func(r rune) bool { return r == '_' || r == '-' })
	title := make([]string, len(parts))
	for i, p := range parts {
		title[i] = strings.ToUpper(p[:1]) + p[1:]
	}
	add(strings.ToUpper(name))
	add(strings.Join(title, "_"))
	add(strings.Join(title, ""))
	add(strings.ToLower(title[0]) + strings.Join(title[1:], ""))
	add(strings.Join(parts, "-"))
	add(strings.Join(parts, ""))
	add(strings.Join(parts, " "))
	add(" " + name + " ")
	for i := range name {
		add(name[:i] + name[i+1:])                 // one letter missing
		add(name[:i] + "x" + name[i:])             // one letter added
		add(name[:i] + "x" + name[i+1:])           // one letter wrong
		add(name[:i] + string(name[i]) + name[i:]) // one letter doubled
		if i+1 < len(name) {
			add(name[:i] + string(name[i+1]) + string(name[i]) + name[i+2:]) // two letters swapped
		}
	}
	add(name + "s")
	add(name + "_")
	return out
}

// assertWriteGuards checks the rule that every write tool must keep: a guard
// parameter, spelled any way a client might spell it, either takes effect or
// makes the call fail, and never lets the action run unguarded.
//
// setup returns a fresh call function and a counter of how many times the
// action ran. base is a valid call that does act (the test first checks that it
// does, so the check cannot pass vacuously). guards maps each guard parameter
// to a value that must stop the action (dry_run: true, expected_version: a stale
// version, ...). For every spelling of every guard, the call must leave the
// action count at zero; null and empty values of the exact name must too.
func assertWriteGuards(t *testing.T, setup func() (call func(map[string]any) (string, bool), acted func() int64), base map[string]any, guards map[string]any) {
	t.Helper()
	call, acted := setup()
	if text, isErr := call(copyArgs(base)); isErr || acted() != 1 {
		t.Fatalf("the base call must act once: isErr=%v acted=%d %s", isErr, acted(), text)
	}
	for guard, protective := range guards {
		for _, spelling := range nameVariants(guard) {
			call, acted := setup()
			args := copyArgs(base)
			args[spelling] = protective
			text, isErr := call(args)
			if acted() != 0 {
				t.Errorf("guard %s sent as %q let the action run unguarded (isErr=%v): %s", guard, spelling, isErr, text)
			}
		}
		for _, empty := range []any{nil, "", "  "} {
			call, acted := setup()
			args := copyArgs(base)
			args[guard] = empty
			text, isErr := call(args)
			if acted() != 0 || !isErr {
				t.Errorf("guard %s sent as %#v must be refused, got acted=%d isErr=%v: %s", guard, empty, acted(), isErr, text)
			}
		}
	}
}

func copyArgs(a map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range a {
		out[k] = v
	}
	return out
}

func probeServer(t *testing.T) (*server.MCPServer, *atomic.Int64, func(map[string]any) (string, bool)) {
	t.Helper()
	s := server.NewMCPServer("t", "0", tools.ServerOptions()...)
	var acted atomic.Int64
	tools.AddProbeWriteTool(s, &acted)
	call := func(args map[string]any) (string, bool) {
		req := mcp.CallToolRequest{}
		req.Params.Name = "probe_write"
		req.Params.Arguments = args
		res, err := s.GetTool("probe_write").Handler(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		var sb strings.Builder
		for _, c := range res.Content {
			if tc, ok := c.(mcp.TextContent); ok {
				sb.WriteString(tc.Text)
			}
		}
		return sb.String(), res.IsError
	}
	return s, &acted, call
}

// Write tools are strict and their guards cannot be spelled away.
func TestProbeWriteToolGuards(t *testing.T) {
	assertWriteGuards(t, func() (func(map[string]any) (string, bool), func() int64) {
		_, acted, call := probeServer(t)
		return call, acted.Load
	}, map[string]any{"path": "A.md", "content": "x"}, map[string]any{
		"dry_run":          true,
		"expected_version": "v0-stale",
	})
}

func TestWriteToolIsStrict(t *testing.T) {
	_, acted, call := probeServer(t)
	for _, tc := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"misspelt guard", map[string]any{"path": "A", "dry_runn": true}, `"dry_runn" is not a parameter of this tool. Did you mean dry_run?`},
		{"unknown", map[string]any{"path": "A", "colour": "red"}, "Nothing was changed"},
		{"bad spelling of version", map[string]any{"path": "A", "expected_versoin": "v9"}, "Did you mean expected_version?"},
		{"empty guard", map[string]any{"path": "A", "expected_version": ""}, "expected_version was sent empty"},
		{"null guard", map[string]any{"path": "A", "dry_run": nil}, "dry_run was sent empty"},
		{"empty enum guard", map[string]any{"path": "A", "mode": " "}, "mode was sent empty"},
		{"bad bool", map[string]any{"path": "A", "dry_run": "maybe"}, "dry_run must be true or false"},
		{"both spellings", map[string]any{"path": "A", "dry_run": false, "Dry_Run": true}, "is not a parameter of this tool"},
	} {
		text, isErr := call(tc.args)
		if !isErr || !strings.Contains(text, tc.want) || acted.Load() != 0 {
			t.Errorf("%s: isErr=%v acted=%d %q, want %q", tc.name, isErr, acted.Load(), text, tc.want)
		}
	}
	// A variant of the exact name is honoured, with a note that says so.
	text, isErr := call(map[string]any{"path": "A", "dryRun": true})
	if isErr || !strings.Contains(text, `"dry_run":true`) || !strings.Contains(text, `The parameter \"dryRun\" was read as dry_run`) || acted.Load() != 0 {
		t.Errorf("dryRun: isErr=%v %s", isErr, text)
	}
	text, _ = call(map[string]any{"path": "A", "dry-run": "TRUE"})
	if !strings.Contains(text, `"dry_run":true`) {
		t.Errorf("dry-run: %s", text)
	}
}

// Every successful write result carries "notes", even when the tool's own
// result has none: the argument notes (a renamed parameter, a clamped number)
// must have somewhere to go.
func TestWriteResultsAlwaysCarryNotes(t *testing.T) {
	_, acted, call := probeServer(t)
	text, isErr := call(map[string]any{"path": "A", "content": "x"})
	var obj map[string]json.RawMessage
	if isErr || json.Unmarshal([]byte(text), &obj) != nil || string(obj["notes"]) != "[]" || acted.Load() != 1 {
		t.Fatalf("a write result must have notes: isErr=%v %s", isErr, text)
	}
	text, _ = call(map[string]any{"Path": "A", "content": "x"})
	if !strings.Contains(text, "was read as path") || !strings.Contains(text, `"notes":[`) {
		t.Errorf("the alias note must reach the result: %s", text)
	}
}

// Raw text is byte-exact: an empty or white-space value is a value.
func TestRawTextIsByteExact(t *testing.T) {
	_, acted, call := probeServer(t)
	for _, content := range []string{"", "\n", "  ", "\n\n", "\r\n", "a\r\nb\n", "\x00nul\x00", "  lead and trail  \n", "tab\t"} {
		before := acted.Load()
		text, isErr := call(map[string]any{"path": "A", "content": content})
		if isErr || acted.Load() != before+1 || !strings.Contains(text, `"content_bytes":`+strconv.Itoa(len(content))) {
			t.Errorf("content %q must pass through byte for byte: isErr=%v %s", content, isErr, text)
		}
	}
	// null still means not given.
	text, isErr := call(map[string]any{"path": "A", "content": nil})
	if isErr || !strings.Contains(text, `"content_bytes":0`) {
		t.Errorf("null content: %v %s", isErr, text)
	}
	if text, isErr := call(map[string]any{"content": "x"}); !isErr || !strings.Contains(text, "path is required") {
		t.Errorf("missing path: %v %s", isErr, text)
	}
	if text, isErr := call(map[string]any{"path": "A", "content": strings.Repeat("x", 2<<20)}); !isErr || !strings.Contains(text, "content is too long") {
		t.Errorf("content over the limit: %v %.100s", isErr, text)
	}
}

// The transcript of the probe tool's variants, for the review record (go test -v).
func TestProbeWriteTranscript(t *testing.T) {
	_, acted, call := probeServer(t)
	for _, args := range []map[string]any{
		{"path": "A", "dryRun": true},
		{"path": "A", "dry-run": "true"},
		{"path": "A", "dry_runn": true},
		{"path": "A", "Dry_Run": true},
		{"path": "A", "dry_run": ""},
		{"path": "A", "expected_versoin": "v9"},
		{"path": "A", "expected_version": "v9"},
		{"path": "A", "content": "\n"},
	} {
		before := acted.Load()
		text, isErr := call(args)
		t.Logf("%v\n   -> isError=%v acted=%v %s", args, isErr, acted.Load() > before, text)
	}
}
