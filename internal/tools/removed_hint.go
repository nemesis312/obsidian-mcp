package tools

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"sync"

	"github.com/mark3labs/mcp-go/mcp"
)

// A client that still calls a v1 tool name gets mcp-go's "tool not found"
// answer, which says nothing about what to call instead. mcp-go v1.6.0 offers
// no hook that can change that answer: a tool-handler middleware never runs for
// an unknown name, and the request hooks only observe the error. So the stdio
// server writes through HintRemovedTools, which swaps the text of that one
// error for the replacement named in the Migrations table. Nothing is
// registered under the old name (tools/list is unchanged) and the old call is
// never run or forwarded.
//
// The answer stays what mcp-go sends today for an unknown tool: a JSON-RPC
// error with code INVALID_PARAMS. Only its message changes, so a client that
// handles "unknown tool" keeps working.

// notFoundPrefix and notFoundSuffix frame the message mcp-go v1.6.0 writes for
// an unknown tool: "tool 'NAME' not found: tool not found". A test pins them,
// so an mcp-go upgrade that changes the text fails loudly instead of silently
// turning the hint off.
const (
	notFoundPrefix = "tool '"
	notFoundSuffix = "' not found: tool not found"
)

// RemovedToolMessage returns the answer for a call to a removed v1 tool name,
// built from the Migrations table: what replaced it and how the call changes.
// The second result is false for any name that is not in the table.
func RemovedToolMessage(name string) (string, bool) {
	for _, m := range Migrations {
		if m.Old == name {
			return m.Old + " was removed in v2; use " + m.New + ": " + m.Params +
				". The call was not run. See \"Migrating from v1\" in the README for the result changes.", true
		}
	}
	return "", false
}

// hintRemovedLine returns line with the message of a removed-tool error
// replaced, or line itself when it is anything else.
func hintRemovedLine(line []byte) []byte {
	// Cheap check first: almost every line is a result or a notification.
	if !bytes.Contains(line, []byte(`"error"`)) {
		return line
	}
	var msg struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Error   *struct {
			Code    int             `json:"code"`
			Message string          `json:"message"`
			Data    json.RawMessage `json:"data,omitempty"`
		} `json:"error"`
	}
	if json.Unmarshal(line, &msg) != nil || msg.Error == nil || msg.Error.Code != mcp.INVALID_PARAMS {
		return line
	}
	text := msg.Error.Message
	if !strings.HasPrefix(text, notFoundPrefix) || !strings.HasSuffix(text, notFoundSuffix) {
		return line
	}
	name := text[len(notFoundPrefix) : len(text)-len(notFoundSuffix)]
	hint, ok := RemovedToolMessage(name)
	if !ok {
		return line
	}
	msg.Error.Message = hint
	// The hint contains "->"; json.Marshal would write it as "\u003e". Encode
	// without HTML escaping and drop the newline Encode adds: the caller frames
	// the line.
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(msg); err != nil {
		return line
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
}

// HintRemovedTools wraps the writer an MCP stdio server answers on. It passes
// every byte through, except that the "tool not found" error for a removed v1
// tool name carries the replacement (see RemovedToolMessage). mcp-go writes one
// message per line; a partial line is held until its newline arrives.
func HintRemovedTools(w io.Writer) io.Writer {
	return &hintWriter{w: w}
}

type hintWriter struct {
	mu  sync.Mutex
	w   io.Writer
	buf []byte
}

func (h *hintWriter) Write(p []byte) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.buf = append(h.buf, p...)
	for {
		i := bytes.IndexByte(h.buf, '\n')
		if i < 0 {
			return len(p), nil
		}
		line := h.buf[:i]
		out := append(hintRemovedLine(line), '\n')
		h.buf = h.buf[i+1:]
		if _, err := h.w.Write(out); err != nil {
			// p is fully buffered, so all of it is consumed even though
			// the write failed.
			return len(p), err
		}
	}
}
