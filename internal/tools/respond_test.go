package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/nemesis312/obsidian-mcp/internal/vault"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// text joins the text content of a result.
func text(res *mcp.CallToolResult) string {
	var sb strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(mcp.TextContent); ok {
			sb.WriteString(tc.Text)
		}
	}
	return sb.String()
}

// callRaw runs the handler of tool name registered on s.
func callRaw(t *testing.T, s *server.MCPServer, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	st := s.GetTool(name)
	if st == nil {
		t.Fatalf("tool %s not registered", name)
	}
	req := mcp.CallToolRequest{}
	req.Params.Name = name
	req.Params.Arguments = args
	res, err := st.Handler(context.Background(), req)
	if err != nil {
		t.Fatalf("%s: handler returned a protocol error: %v", name, err)
	}
	return res
}

// quietLog silences the log (stderr) while a test makes handlers panic on purpose.
func quietLog(t *testing.T) {
	t.Helper()
	log.SetOutput(io.Discard)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
}

func sizedTool(name string, n int) (mcp.Tool, server.ToolHandlerFunc) {
	t := readOnly(mcp.Tool{Name: name, Description: "d", InputSchema: mcp.ToolInputSchema{Type: "object", Properties: map[string]any{
		"limit":  map[string]any{"type": "integer", "default": 10},
		"offset": map[string]any{"type": "integer", "default": 0},
		"query":  map[string]any{"type": "string"},
	}}})
	return t, func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return mcp.NewToolResultText(strings.Repeat("a", n)), nil
	}
}

func TestAddToolGuard(t *testing.T) {
	s := server.NewMCPServer("t", "0")
	for name, n := range map[string]int{"big": 200 * 1024, "fits": 90 * 1024, "exact": HardCapBytes, "over_by_one": HardCapBytes + 1} {
		tool, h := sizedTool(name, n)
		addTool(s, tool, h)
	}
	if res := callRaw(t, s, "fits", nil); res.IsError || len(text(res)) != 90*1024 {
		t.Errorf("a 90 KB result must pass untouched: isError=%v len=%d", res.IsError, len(text(res)))
	}
	if res := callRaw(t, s, "exact", nil); res.IsError {
		t.Errorf("a result of exactly HardCapBytes must pass: %s", text(res))
	}
	for _, name := range []string{"big", "over_by_one"} {
		res := callRaw(t, s, name, nil)
		msg := text(res)
		if !res.IsError {
			t.Fatalf("%s: a result over the cap must become an error", name)
		}
		if len(msg) > 1024 {
			t.Errorf("%s: the error is %d bytes, want a short message", name, len(msg))
		}
		for _, want := range []string{"102400", "limit (default 10)", "smaller"} {
			if !strings.Contains(msg, want) {
				t.Errorf("%s: error %q does not say %q", name, msg, want)
			}
		}
		if strings.Contains(msg, "offset") {
			t.Errorf("%s: the advice must not suggest lowering offset: %q", name, msg)
		}
	}
	if res := callRaw(t, s, "big", nil); !strings.Contains(text(res), fmt.Sprint(200*1024)) {
		t.Errorf("the error must name the size: %s", text(res))
	}
}

func TestAddToolGuardStructuredContent(t *testing.T) {
	s := server.NewMCPServer("t", "0")
	addTool(s, readOnly(mcp.Tool{Name: "sc", InputSchema: mcp.ToolInputSchema{Type: "object"}}), func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		res := mcp.NewToolResultText("small")
		res.StructuredContent = map[string]string{"x": strings.Repeat("b", 2*HardCapBytes)}
		return res, nil
	})
	if res := callRaw(t, s, "sc", nil); !res.IsError {
		t.Error("structured content must count toward the cap")
	}
}

func TestAddToolContainsPanicsAndErrors(t *testing.T) {
	quietLog(t)
	s := server.NewMCPServer("t", "0")
	schema := mcp.ToolInputSchema{Type: "object"}
	addTool(s, readOnly(mcp.Tool{Name: "boom", InputSchema: schema}), func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		panic("secret-token /Users/someone/vault/private.md")
	})
	addTool(s, writes(mcp.Tool{Name: "wboom", InputSchema: schema}, true), func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var m map[string]int
		m["x"] = 1 // nil map write
		return nil, nil
	})
	addTool(s, readOnly(mcp.Tool{Name: "gofail", InputSchema: schema}), func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return nil, errors.New("open /Users/someone/vault/x: permission denied (secret-token)")
	})
	addTool(s, readOnly(mcp.Tool{Name: "nilres", InputSchema: schema}), func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return nil, nil
	})
	for _, name := range []string{"boom", "wboom", "gofail", "nilres"} {
		res := callRaw(t, s, name, nil)
		msg := text(res)
		if !res.IsError || !strings.Contains(msg, name) {
			t.Errorf("%s: want an error result naming the tool, got isError=%v %q", name, res.IsError, msg)
		}
		for _, leak := range []string{"secret-token", "/Users", "nil map", "goroutine", ".go:"} {
			if strings.Contains(msg, leak) {
				t.Errorf("%s: the result leaks %q: %q", name, leak, msg)
			}
		}
	}
	if msg := text(callRaw(t, s, "wboom", nil)); !strings.Contains(msg, "read the note again") {
		t.Errorf("a writing tool's failure must say to check the note first: %q", msg)
	}
	if msg := text(callRaw(t, s, "boom", nil)); strings.Contains(msg, "read the note again") {
		t.Errorf("a read-only tool's failure must not say that: %q", msg)
	}
}

func TestAddToolBoundsErrorResults(t *testing.T) {
	s := server.NewMCPServer("t", "0")
	addTool(s, readOnly(mcp.Tool{Name: "e", InputSchema: mcp.ToolInputSchema{Type: "object"}}), func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return mcp.NewToolResultError("bad \x1b[31m" + strings.Repeat("é‮", 50000)), nil
	})
	res := callRaw(t, s, "e", nil)
	msg := text(res)
	if !res.IsError || len(msg) > maxErrorBytes+4 || !utf8.ValidString(msg) {
		t.Errorf("error result must stay bounded and valid: isError=%v len=%d", res.IsError, len(msg))
	}
	for _, r := range msg {
		if r == 0x1b || r == 0x202e {
			t.Fatalf("control or bidi character survived: %q", r)
		}
	}
}

// A panic outside addTool's own guard (a tool registered by hand) is still
// answered over the wire and the server keeps working.
func TestServerRecoversFromPanicOverWire(t *testing.T) {
	s := server.NewMCPServer("t", "0", ServerOptions()...)
	s.AddTool(mcp.Tool{Name: "raw", InputSchema: mcp.ToolInputSchema{Type: "object"}}, func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		panic("raw boom")
	})
	addTool(s, mcp.Tool{Name: "ok", InputSchema: mcp.ToolInputSchema{Type: "object"}}, func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return mcp.NewToolResultText("fine"), nil
	})
	call := func(name string) string {
		msg := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":%q,"arguments":{}}}`, name)
		out, _ := json.Marshal(s.HandleMessage(context.Background(), json.RawMessage(msg)))
		return string(out)
	}
	if got := call("raw"); !strings.Contains(got, `"error"`) {
		t.Errorf("a panic outside the guard must be a JSON-RPC error, got %s", got)
	}
	if got := call("ok"); !strings.Contains(got, "fine") {
		t.Errorf("the server must keep serving after a panic: %s", got)
	}
}

func TestToolErrorMapping(t *testing.T) {
	v, err := vault.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := v.Root()
	cases := []struct {
		name string
		err  error
		want []string
	}{
		{"arg", &vault.ArgError{Msg: "invalid filter: folder must be relative to the vault"}, []string{"folder must be relative"}},
		{"relation", &vault.UnknownRelationError{Name: "suprsedes", Known: []string{"links_to", "supersedes"}}, []string{"suprsedes", "supersedes"}},
		{"seeds", &vault.NoSeedsError{Problems: []vault.SeedProblem{{Seed: "Nope", Reason: "not_found"}}}, []string{"none of the seeds", "Nope"}},
		{"ambiguous", &vault.AmbiguousNoteError{Arg: "Dup", Candidates: []string{"a/Dup.md", "b/Dup.md"}}, []string{"a/Dup.md", "b/Dup.md", "pass one of these paths"}},
		{"wrapped", fmt.Errorf("from: %w", &vault.AmbiguousNoteError{Arg: "Dup", Candidates: []string{"a/Dup.md", "b/Dup.md"}}), []string{"a/Dup.md", "b/Dup.md"}},
		{"cancel", context.Canceled, []string{"cancelled"}},
		{"deadline", fmt.Errorf("search: %w", context.DeadlineExceeded), []string{"timed out"}},
		{"root", fmt.Errorf("open %s/x.md: boom", root), []string{"<vault>/x.md"}},
		{"control", errors.New("bad\x1b[2J\nname‮"), []string{"bad [2J name"}},
	}
	for _, c := range cases {
		res := toolError(v, c.err)
		msg := text(res)
		if !res.IsError {
			t.Errorf("%s: want an error result", c.name)
		}
		for _, w := range c.want {
			if !strings.Contains(msg, w) {
				t.Errorf("%s: %q does not contain %q", c.name, msg, w)
			}
		}
		if strings.Contains(msg, root) || strings.ContainsAny(msg, "\x1b\n‮") {
			t.Errorf("%s: unsafe text %q", c.name, msg)
		}
	}
	if msg := text(toolError(v, &vault.ArgError{Msg: strings.Repeat("x", 100000)})); len(msg) > maxErrorBytes+4 {
		t.Errorf("a long message must be cut, got %d bytes", len(msg))
	}
}

func TestCleanTextAndQuote(t *testing.T) {
	if got := cleanText("a\x00b\r\nc\td \x1b[0m‮é​", 100); got != "a b c d [0mé" {
		t.Errorf("cleanText = %q", got)
	}
	long := strings.Repeat("é", 100)
	got := cleanText(long, 11)
	if !utf8.ValidString(got) || !strings.HasSuffix(got, "…") || len(got) > 11+len("…") {
		t.Errorf("cleanText must cut at a rune boundary: %q", got)
	}
	if got := cleanText("a\xffb", 10); got != "ab" {
		t.Errorf("invalid UTF-8 must be dropped: %q", got)
	}
	if q := quote("say \"hi\"\n" + strings.Repeat("x", 500)); len(q) > maxQuotedBytes+8 || strings.ContainsAny(q, "\n") || !strings.HasPrefix(q, `"say \"hi\"`) {
		t.Errorf("quote = %q", q)
	}
}

func TestFitItems(t *testing.T) {
	items := []string{strings.Repeat("a", 100), strings.Repeat("b", 100), strings.Repeat("c", 100)}
	if kept, dropped := fitItems(items, 1000); len(kept) != 3 || dropped != 0 {
		t.Errorf("all fit: kept %d dropped %d", len(kept), dropped)
	}
	kept, dropped := fitItems(items, 250)
	if len(kept) != 2 || dropped != 1 {
		t.Errorf("kept %d dropped %d, want 2 and 1", len(kept), dropped)
	}
	if b, _ := json.Marshal(kept); len(b) > 250 {
		t.Errorf("kept items are %d bytes, over the budget", len(b))
	}
	if kept, dropped := fitItems(items, 10); len(kept) != 0 || dropped != 3 {
		t.Errorf("nothing fits: kept %d dropped %d", len(kept), dropped)
	}
}

func TestNotes(t *testing.T) {
	var n Notes
	if b, _ := json.Marshal(n); string(b) != "[]" {
		t.Errorf("empty notes must marshal as [], got %s", b)
	}
	n.Add("same")
	n.Add("same")
	n.Add("  ")
	if n.Len() != 1 {
		t.Errorf("duplicates and blanks must be dropped, have %d", n.Len())
	}
	for i := 0; i < 30; i++ {
		n.Addf("note %d", i)
	}
	var out []string
	b, _ := json.Marshal(n)
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	if len(out) != maxNotes+1 || !strings.Contains(out[len(out)-1], "more notes were left out") {
		t.Errorf("notes must be capped with a count of the rest: %d entries, last %q", len(out), out[len(out)-1])
	}
	c := n.Copy()
	c.Add("only in the copy")
	if b2, _ := json.Marshal(n); string(b2) != string(b) {
		t.Error("Copy must be independent")
	}
}

func TestJSONResult(t *testing.T) {
	res := jsonResult(map[string]any{"b": "<a&b>", "a": 1, "c": []int{}})
	if got := text(res); got != `{"a":1,"b":"<a&b>","c":[]}` {
		t.Errorf("jsonResult = %s", got)
	}
	if res := jsonResult(make(chan int)); !res.IsError {
		t.Error("an unencodable value must be an error result")
	}
}
