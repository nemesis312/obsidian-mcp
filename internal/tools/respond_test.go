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

	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"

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

// textOfWireSize returns text made of fill whose result weighs exactly size
// bytes on the wire, or fails when no such text exists.
func textOfWireSize(t *testing.T, fill string, size int) string {
	t.Helper()
	overhead := wireSize(mcp.NewToolResultText(""))
	per := wireLen(fill)
	if (size-overhead)%per != 0 {
		t.Fatalf("cannot reach %d with %q", size, fill)
	}
	text := strings.Repeat(fill, (size-overhead)/per)
	if got := wireSize(mcp.NewToolResultText(text)); got != size {
		t.Fatalf("built %d bytes, want %d", got, size)
	}
	return text
}

func TestAddToolGuard(t *testing.T) {
	s := server.NewMCPServer("t", "0")
	tool := readOnly(mcp.Tool{Name: "any", Description: "d", InputSchema: mcp.ToolInputSchema{Type: "object", Properties: map[string]any{
		"limit":  map[string]any{"type": "integer", "default": 10},
		"offset": map[string]any{"type": "integer", "default": 0},
	}}})
	var out string
	addTool(s, tool, func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return mcp.NewToolResultText(out), nil
	})
	try := func(text string) *mcp.CallToolResult { out = text; return callRaw(t, s, "any", nil) }

	// The cap is on the wire: exactly HardCapBytes passes, one more does not,
	// whichever characters the text holds.
	for name, fill := range map[string]string{"plain": "a", "angle": "<", "ampersand": "&", "quote": `"`, "backslash": `\`, "newline": "\n", "control": "\x01", "non-BMP": "😀", "two-byte": "é", "line sep": "\u2028"} {
		per := wireLen(fill)
		// a text of exactly the cap (when reachable) passes; the cap plus up to per bytes does not
		under := strings.Repeat(fill, (HardCapBytes-wireSize(mcp.NewToolResultText("")))/per)
		if w := wireSize(mcp.NewToolResultText(under)); w > HardCapBytes {
			t.Fatalf("%s: test text is %d bytes", name, w)
		}
		if res := try(under); res.IsError {
			t.Errorf("%s: %d wire bytes (%d text bytes) must pass: %s", name, wireSize(mcp.NewToolResultText(under)), len(under), text(res))
		}
		if res := try(under + fill); !res.IsError {
			t.Errorf("%s: %d wire bytes must be refused", name, wireSize(mcp.NewToolResultText(under+fill)))
		}
	}
	// 100 KB of "<" is 6 times that on the wire: refused though it is only 102,400 text bytes.
	if res := try(strings.Repeat("<", HardCapBytes)); !res.IsError || !strings.Contains(text(res), "614") {
		t.Errorf("100 KB of < must be refused, naming its wire size: %s", text(res))
	}
	// A text of runes under the cap in runes but over in bytes is refused (a rune-counting guard would pass it).
	if res := try(strings.Repeat("😀", HardCapBytes/3)); !res.IsError {
		t.Error("the cap counts bytes, not runes")
	}
	if res := try(strings.Repeat("a", 90*1024)); res.IsError {
		t.Errorf("a 90 KB result must pass untouched: %s", text(res))
	}
	res := try(strings.Repeat("a", 200*1024))
	msg := text(res)
	if !res.IsError || len(msg) > 1024 {
		t.Fatalf("a result over the cap must become a short error: %d bytes", len(msg))
	}
	for _, want := range []string{"The response of any would be", "bytes, over the limit of 102400", "not returned", "limit (default 10)", "smaller"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error %q does not say %q", msg, want)
		}
	}
	if strings.Contains(msg, "offset") {
		t.Errorf("the advice must not suggest lowering offset: %q", msg)
	}
	// _meta counts too.
	meta := mcp.NewToolResultText("x")
	meta.Meta = &mcp.Meta{AdditionalFields: map[string]any{"pad": strings.Repeat("m", 2*HardCapBytes)}}
	addTool(s, readOnly(mcp.Tool{Name: "meta", InputSchema: mcp.ToolInputSchema{Type: "object"}}), func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) { return meta, nil })
	if res := callRaw(t, s, "meta", nil); !res.IsError {
		t.Error("_meta must count toward the cap")
	}
}

func TestWireLenMatchesEncoding(t *testing.T) {
	samples := []string{"", "plain", `<>&"\`, "line\nbreak\ttab\r", "\x00\x01\x1f\x7f", "é€😀", "\u2028\u2029", "bad\xffutf8\xc0", strings.Repeat("<", 100)}
	alphabet := []rune("a<>&\"\\\n\x01é€😀\u2028")
	for i := 0; i < 2000; i++ {
		var sb strings.Builder
		for j := 0; j < 20; j++ {
			sb.WriteRune(alphabet[(i*7+j*13)%len(alphabet)])
		}
		samples = append(samples, sb.String())
	}
	for _, s := range samples {
		b, _ := json.Marshal(s)
		if got := wireLen(s); got != len(b)-2 {
			t.Fatalf("wireLen(%q) = %d, json.Marshal says %d", s, got, len(b)-2)
		}
	}
}

func TestEveryErrorResultIsCleaned(t *testing.T) {
	s := server.NewMCPServer("t", "0")
	addTool(s, readOnly(mcp.Tool{Name: "e", InputSchema: mcp.ToolInputSchema{Type: "object"}}), func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return mcp.NewToolResultError("note not found: x\x1b[31m\u202eevil; did you mean: ansi\x1b[31mred.md?"), nil
	})
	res := callRaw(t, s, "e", nil)
	msg := text(res)
	if !res.IsError || strings.ContainsAny(msg, "\x1b\u202e") || !strings.Contains(msg, "did you mean: ansi [31mred.md") {
		t.Errorf("a short error must be cleaned too: isError=%v %q", res.IsError, msg)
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
	if kept, dropped := fitItems(append([]string(nil), items...), 1000, nil); len(kept) != 3 || dropped != 0 {
		t.Errorf("all fit: kept %d dropped %d", len(kept), dropped)
	}
	kept, dropped := fitItems(append([]string(nil), items...), 250, nil)
	if len(kept) != 2 || dropped != 1 {
		t.Errorf("kept %d dropped %d, want 2 and 1", len(kept), dropped)
	}
	// The contract: a non-empty list always keeps its first item, so a cursor
	// built from len(kept) always advances.
	for _, budget := range []int{-1, 0, 1, 10, 50} {
		kept, dropped := fitItems(append([]string(nil), items...), budget, nil)
		if len(kept) != 1 || dropped != 2 {
			t.Errorf("budget %d: kept %d dropped %d, want 1 and 2", budget, len(kept), dropped)
		}
	}
	if kept, dropped := fitItems([]string(nil), 10, nil); len(kept) != 0 || dropped != 0 {
		t.Errorf("empty list: %d %d", len(kept), dropped)
	}
	// An oversized first item is shrunk when it can be.
	type item struct{ Key, Big string }
	big := []item{{"k", strings.Repeat("x", 5000)}, {"k2", "y"}}
	kept2, _ := fitItems(big, 1000, func(i item) item { i.Big = ""; return i })
	if len(kept2) < 1 || kept2[0].Big != "" {
		t.Errorf("shrink: %+v", kept2)
	}
	// Items are measured as escaped text: 100 quotes cost 200 bytes in the text and 400 on the wire.
	quotes := []string{strings.Repeat(`"`, 100), strings.Repeat(`"`, 100)}
	if kept, _ := fitItems(quotes, 500, nil); len(kept) != 1 {
		t.Errorf("wire units: kept %d of two 400-byte items under a budget of 500", len(kept))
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
