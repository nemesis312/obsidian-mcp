package tools_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/nemesis312/obsidian-mcp/v2/internal/tools"
)

// stdioSession serves e's server over pipes, the way main does (the answers go
// through HintRemovedTools), and returns a function that sends one request and
// returns its response.
func stdioSession(t *testing.T, e *env) func(method string, params any) rpcResponse {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = server.NewStdioServer(e.s).Listen(ctx, inR, tools.HintRemovedTools(outW))
		outW.Close()
	}()
	t.Cleanup(func() {
		cancel()
		inW.Close()
		outR.Close()
		<-done
	})
	out := bufio.NewReader(outR)
	id := 0
	call := func(method string, params any) rpcResponse {
		t.Helper()
		id++
		b, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := inW.Write(append(b, '\n')); err != nil {
			t.Fatal(err)
		}
		for {
			line, err := out.ReadBytes('\n')
			if err != nil {
				t.Fatalf("%s: reading the response: %v", method, err)
			}
			var r rpcResponse
			if err := json.Unmarshal(line, &r); err != nil {
				t.Fatalf("%s: a line of output is not JSON-RPC: %q", method, line)
			}
			if r.ID == id {
				return r
			}
		}
	}
	call("initialize", map[string]any{
		"protocolVersion": mcp.LATEST_PROTOCOL_VERSION,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "test", "version": "0"},
	})
	return call
}

type rpcResponse struct {
	ID     int             `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func callTool(call func(string, any) rpcResponse, name string) rpcResponse {
	return call("tools/call", map[string]any{
		"name":      name,
		"arguments": map[string]any{"path": "n.md", "content": "CHANGED", "query": "x", "tag": "x"},
	})
}

// A call to a removed v1 name is answered with its replacement, over the real
// stdio path, and the call is not run.
func TestRemovedToolCallNamesReplacement(t *testing.T) {
	e := newEnv(t)
	const original = "original\n"
	e.write("n.md", original)
	call := stdioSession(t, e)

	for _, m := range tools.Migrations {
		r := callTool(call, m.Old)
		if r.Error == nil {
			t.Errorf("%s: want a JSON-RPC error, got result %s", m.Old, r.Result)
			continue
		}
		if r.Error.Code != mcp.INVALID_PARAMS {
			t.Errorf("%s: code %d, want %d (what mcp-go sends for an unknown tool)", m.Old, r.Error.Code, mcp.INVALID_PARAMS)
		}
		msg := r.Error.Message
		for _, want := range []string{m.Old, m.New, m.Params} {
			if !strings.Contains(msg, want) {
				t.Errorf("%s: message lacks %q: %s", m.Old, want, msg)
			}
		}
		if len(msg) > 600 {
			t.Errorf("%s: message is %d bytes, want at most 600", m.Old, len(msg))
		}
		if strings.HasPrefix(msg, "failed to") {
			t.Errorf("%s: message starts with %q", m.Old, "failed to")
		}
	}

	b, err := os.ReadFile(filepath.Join(e.root, "n.md"))
	if err != nil || string(b) != original {
		t.Errorf("a removed tool ran: n.md is %q (err %v)", b, err)
	}
	entries, _ := os.ReadDir(e.root)
	if len(entries) != 1 {
		t.Errorf("the vault has %d entries after the removed calls, want 1", len(entries))
	}
}

// A name that is not in the table keeps mcp-go's generic answer, and the
// removed names stay out of tools/list, whose size does not change.
func TestUnknownToolKeepsGenericErrorAndListUnchanged(t *testing.T) {
	e := newEnv(t)
	call := stdioSession(t, e)

	unknown := []string{"no_such_tool", tools.Migrations[0].Old + "_x", "x" + tools.Migrations[1].Old, ""}
	for _, name := range unknown {
		r := callTool(call, name)
		want := fmt.Sprintf("tool '%s' not found: tool not found", name)
		if r.Error == nil || r.Error.Code != mcp.INVALID_PARAMS || r.Error.Message != want {
			t.Errorf("%q: got %+v, want code %d and message %q", name, r.Error, mcp.INVALID_PARAMS, want)
		}
	}

	r := call("tools/list", map[string]any{})
	var list struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(r.Result, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Tools) != wantTools {
		t.Errorf("tools/list has %d tools, want %d", len(list.Tools), wantTools)
	}
	removed := map[string]bool{}
	for _, n := range tools.RemovedNames() {
		removed[n] = true
	}
	for _, tl := range list.Tools {
		if removed[tl.Name] {
			t.Errorf("tools/list names the removed tool %s", tl.Name)
		}
	}
}

// RemovedToolMessage knows exactly the names in the table.
func TestRemovedToolMessageOnlyForTable(t *testing.T) {
	for _, m := range tools.Migrations {
		if msg, ok := tools.RemovedToolMessage(m.Old); !ok || msg == "" {
			t.Errorf("%s: no message", m.Old)
		}
		if _, ok := tools.RemovedToolMessage(m.New); ok {
			t.Errorf("%s is a live tool but has a removal message", m.New)
		}
	}
	if _, ok := tools.RemovedToolMessage("no_such_tool"); ok {
		t.Error("an unknown name has a removal message")
	}
}

// The wrapper passes every other line through byte for byte, copes with writes
// that split a line, and leaves an error for another code alone.
func TestHintWriterPassThrough(t *testing.T) {
	old := tools.Migrations[0].Old
	notFound := fmt.Sprintf(`{"jsonrpc":"2.0","id":7,"error":{"code":-32602,"message":"tool '%s' not found: tool not found"}}`, old)
	other := `{"jsonrpc":"2.0","id":8,"error":{"code":-32601,"message":"tool '` + old + `' not found: tool not found"}}`
	plain := `{"jsonrpc":"2.0","id":9,"result":{"content":[{"type":"text","text":"error"}]}}`
	note := `{"jsonrpc":"2.0","method":"notifications/message","params":{}}`

	var buf bytes.Buffer
	w := tools.HintRemovedTools(&buf)
	in := strings.Join([]string{plain, other, note, notFound}, "\n") + "\n"
	for i := 0; i < len(in); i += 5 { // split lines across writes
		end := min(i+5, len(in))
		if n, err := w.Write([]byte(in[i:end])); err != nil || n != end-i {
			t.Fatalf("write: n=%d err=%v", n, err)
		}
	}
	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if len(lines) != 4 {
		t.Fatalf("got %d lines, want 4: %q", len(lines), buf.String())
	}
	for i, want := range []string{plain, other, note} {
		if lines[i] != want {
			t.Errorf("line %d changed:\n got %s\nwant %s", i, lines[i], want)
		}
	}
	var r rpcResponse
	if err := json.Unmarshal([]byte(lines[3]), &r); err != nil || r.ID != 7 || r.Error == nil {
		t.Fatalf("the rewritten line is not the same error: %s (%v)", lines[3], err)
	}
	want, _ := tools.RemovedToolMessage(old)
	if r.Error.Code != mcp.INVALID_PARAMS || r.Error.Message != want {
		t.Errorf("rewritten error = %+v, want code %d and message %q", r.Error, mcp.INVALID_PARAMS, want)
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("boom") }

// When the underlying write fails, the wrapper has still consumed all of p
// (it is buffered), so it reports len(p) with the error.
func TestHintWriterFailingWriterReportsConsumed(t *testing.T) {
	w := tools.HintRemovedTools(failWriter{})
	p := []byte(`{"jsonrpc":"2.0","id":1,"result":{}}` + "\n")
	n, err := w.Write(p)
	if err == nil {
		t.Fatal("want an error from the failing writer")
	}
	if n != len(p) {
		t.Errorf("n = %d, want %d", n, len(p))
	}
}

// The rewritten message keeps "->" literally (no >) and the line is still
// exactly one line ending in a single newline.
func TestHintWriterDoesNotEscapeArrow(t *testing.T) {
	old := tools.Migrations[0].Old
	in := fmt.Sprintf(`{"jsonrpc":"2.0","id":7,"error":{"code":-32602,"message":"tool '%s' not found: tool not found"}}`, old) + "\n"
	var buf bytes.Buffer
	if _, err := tools.HintRemovedTools(&buf).Write([]byte(in)); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if !strings.Contains(out, "->") || strings.Contains(out, "\\u003e") {
		t.Errorf("output escapes the arrow: %s", out)
	}
	if !strings.HasSuffix(out, "}\n") || strings.Count(out, "\n") != 1 {
		t.Errorf("output is not one newline-terminated line: %q", out)
	}
}
