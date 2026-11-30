package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nemesis312/obsidian-mcp/internal/vault"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// HardCapBytes is the most a tool result may weigh ON THE WIRE: the size of the
// JSON-RPC "result" member as the server writes it (see wireSize in display.go,
// which also records what mcp-go v1.5.0 does when it encodes a response). addTool
// enforces it for every tool: a handler cannot return more, whatever the
// characters in the text. Handlers budget in the same units (wireLen, fitItems).
const HardCapBytes = 100 * 1024

// maxErrorBytes bounds the text of an error result.
const maxErrorBytes = 4 * 1024

// ServerOptions are the options every obsidian-mcp server is built with
// (main.go and the tests): the tool list never changes at run time, and a
// panic in anything outside addTool's own guard still does not end the server.
func ServerOptions() []server.ServerOption {
	return []server.ServerOption{server.WithToolCapabilities(false), server.WithRecovery()}
}

// capHint is what to tell a caller whose response was too big when the tool has
// no parameter that limits its size. Needs lists the tools the text names: it
// is shown only when every one of them is registered on the server.
type capHint struct {
	Text  string
	Needs []string
}

// capHints are the hints of the tools registered with addTool (the v1 tools).
// A tool declared with newReadTool or newWriteTool sets its own with .hint().
// Entries go away as Tasks 9 and 10 give those tools limits.
var capHints = map[string]capHint{
	"list_vault_files":    {"Use search_notes with a folder filter to look at part of the vault, or get_vault_overview for counts.", []string{"search_notes", "get_vault_overview"}},
	"get_link_graph":      {"Use get_vault_overview for the shape of the vault, or get_outgoing_links and get_backlinks on one note.", []string{"get_vault_overview", "get_outgoing_links", "get_backlinks"}},
	"get_note":            {"This note is too large to return whole. Use search_notes to find the passage you need.", []string{"search_notes"}},
	"get_notes_by_tag":    {"Use search_notes with the tags filter, which pages.", []string{"search_notes"}},
	"list_all_tags":       {"Use get_vault_overview for the most used tags.", []string{"get_vault_overview"}},
	"get_orphaned_notes":  {"Use get_vault_overview for the number of orphans, or search_notes with a folder filter.", []string{"get_vault_overview", "search_notes"}},
	"search_vault":        {"Use search_notes, which pages and takes filters.", []string{"search_notes"}},
	"get_backlinks":       {"Use search_notes to narrow down which notes matter.", []string{"search_notes"}},
	"get_outgoing_links":  {"Use search_notes to narrow down which notes matter.", []string{"search_notes"}},
	"get_linked_mentions": {"Use search_notes with the note's name as the query.", []string{"search_notes"}},
	"get_canvas":          {"The canvas is too large to return whole. Use list_canvases to check its size.", []string{"list_canvases"}},
	"list_canvases":       {"Use search_notes or get_vault_overview to look at less at a time.", []string{"search_notes", "get_vault_overview"}},
}

// addTool registers h as tool t behind the response guard. EVERY tool must be
// registered through it (or through toolDef.add, which calls it): a test
// checks the code pointer of every registered handler and scans the module for
// any other registration call.
//
//   - a panic in h becomes an error result that names the tool and nothing
//     else (the panic value and the stack go to stderr, never to the client);
//   - a Go error from h becomes the same generic error result;
//   - a result over HardCapBytes on the wire is replaced by an error result that
//     says how big it was, names the tool and says which parameters to lower
//     or what to call instead. The guard never cuts JSON in the middle: it fails
//     closed. A handler that wants a partial answer trims itself (fitItems) and
//     says so in its notes;
//   - every error result is cleaned (no control or bidi characters) and bounded.
//
// It also rewrites the input schema so that an empty "required" array is not
// sent (draft-04 validators refuse it; mcp-go always writes one).
func addTool(s *server.MCPServer, t mcp.Tool, h server.ToolHandlerFunc) {
	hint := capHints[t.Name]
	s.AddTool(normalizeSchema(t), guard(s, t, hint, h))
}

// addToolWithHint is addTool with the hint of a toolDef.
func addToolWithHint(s *server.MCPServer, t mcp.Tool, hint capHint, h server.ToolHandlerFunc) {
	s.AddTool(normalizeSchema(t), guard(s, t, hint, h))
}

// normalizeSchema moves t's input schema to RawInputSchema without an empty
// "required" key. Tests read it back with toolSchema.
func normalizeSchema(t mcp.Tool) mcp.Tool {
	if t.RawInputSchema != nil {
		return t
	}
	b, err := json.Marshal(t.InputSchema)
	if err != nil {
		return t
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(b, &m) != nil {
		return t
	}
	if string(m["required"]) == "[]" {
		delete(m, "required")
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return t
	}
	t.RawInputSchema = raw
	t.InputSchema = mcp.ToolInputSchema{}
	return t
}

func guard(s *server.MCPServer, t mcp.Tool, hint capHint, h server.ToolHandlerFunc) server.ToolHandlerFunc {
	advice := narrowAdvice(s, t, hint)
	return func(ctx context.Context, req mcp.CallToolRequest) (res *mcp.CallToolResult, err error) {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("obsidian-mcp: tool %s panicked: %v\n%s", t.Name, r, debug.Stack())
				res, err = internalFailure(t), nil
			}
		}()
		res, err = h(ctx, req)
		if err != nil {
			log.Printf("obsidian-mcp: tool %s returned a protocol error: %v", t.Name, err)
			return internalFailure(t), nil
		}
		if res == nil {
			log.Printf("obsidian-mcp: tool %s returned no result", t.Name)
			return internalFailure(t), nil
		}
		return capResult(t, res, advice()), nil
	}
}

// internalFailure is what a client sees when a handler panicked or failed in
// a way that is not the caller's mistake. It carries no detail.
func internalFailure(t mcp.Tool) *mcp.CallToolResult {
	msg := "The tool " + t.Name + " failed with an internal error and returned nothing. Try again once; if it fails again, report it as a bug."
	if t.Annotations.ReadOnlyHint == nil || !*t.Annotations.ReadOnlyHint {
		msg += " This tool can change notes, so read the note again before repeating the call."
	}
	return mcp.NewToolResultError(msg)
}

// capResult enforces the rules of addTool on res.
func capResult(t mcp.Tool, res *mcp.CallToolResult, advice string) *mcp.CallToolResult {
	if res.IsError {
		var sb strings.Builder
		for _, c := range res.Content {
			if tc, ok := c.(mcp.TextContent); ok {
				sb.WriteString(tc.Text)
				sb.WriteByte(' ')
			}
		}
		return errorResult(sb.String())
	}
	if size := wireSize(res); size > HardCapBytes {
		return errorResult(fmt.Sprintf(
			"The response of %s would be %d bytes, over the limit of %d bytes, so it was not returned. %s",
			t.Name, size, HardCapBytes, advice))
	}
	return res
}

// narrowAdvice builds the advice of the over-cap message of t, lazily because
// it looks at the tools registered on s at the time of the call.
func narrowAdvice(s *server.MCPServer, t mcp.Tool, hint capHint) func() string {
	var params []string
	for name, def := range t.InputSchema.Properties {
		m, ok := def.(map[string]any)
		if !ok || m["type"] != "integer" || name == "offset" {
			continue
		}
		if d, ok := m["default"].(int); ok {
			params = append(params, fmt.Sprintf("%s (default %d)", name, d))
		} else {
			params = append(params, name)
		}
	}
	sort.Strings(params)
	return func() string {
		var parts []string
		if len(params) > 0 {
			parts = append(parts, "Call again with a smaller "+strings.Join(params, ", ")+", or add filters.")
		} else {
			parts = append(parts, t.Name+" has no parameter that limits the size of its response.")
		}
		have := func(names []string) bool {
			for _, n := range names {
				if s.GetTool(n) == nil {
					return false
				}
			}
			return true
		}
		if hint.Text != "" && have(hint.Needs) {
			parts = append(parts, hint.Text)
		} else if len(params) == 0 {
			var alt []string
			for _, n := range []string{"search_notes", "get_vault_overview"} {
				if s.GetTool(n) != nil {
					alt = append(alt, n)
				}
			}
			if len(alt) > 0 {
				parts = append(parts, "Use "+strings.Join(alt, " or ")+" to look at less at a time.")
			}
		}
		return strings.Join(parts, " ")
	}
}

// errorResult is an error result whose text is safe to show and bounded.
func errorResult(msg string) *mcp.CallToolResult {
	return mcp.NewToolResultError(cleanText(msg, maxErrorBytes))
}

// toolError maps an error from the vault to a result the calling model can act
// on. Typed errors keep their candidates and suggestions; anything else is
// shown as text after the vault root is removed from it. It never returns an
// empty success. v may be nil in tests.
func toolError(v *vault.Vault, err error) *mcp.CallToolResult {
	var (
		arg  *vault.ArgError
		rel  *vault.UnknownRelationError
		seed *vault.NoSeedsError
		amb  *vault.AmbiguousNoteError
	)
	msg := ""
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		msg = "The request was cancelled or timed out before it finished. Try again."
	case errors.As(err, &arg):
		msg = arg.Msg
	case errors.As(err, &rel), errors.As(err, &seed):
		msg = err.Error()
	case errors.As(err, &amb):
		msg = err.Error() // lists the candidate paths
	default:
		msg = err.Error()
	}
	if v != nil {
		msg = scrubRoot(msg, v.Root())
	}
	return errorResult(msg)
}

// scrubRoot replaces every spelling of the vault root in msg with "<vault>".
// It is a last line of defense: no error path is meant to carry the root.
func scrubRoot(msg, root string) string {
	if root == "" {
		return msg
	}
	for _, r := range []string{root, strings.ReplaceAll(root, `\`, "/"), strings.TrimPrefix(root, "/private")} {
		if len(r) > 1 {
			msg = strings.ReplaceAll(msg, r, "<vault>")
		}
	}
	return msg
}

// argProblem is an error result for a bad argument: the sentence says what
// was wrong and what to send.
func argProblem(format string, a ...any) *mcp.CallToolResult {
	return errorResult(fmt.Sprintf(format, a...))
}

// jsonResult marshals v compactly as the tool's text result. It does not
// escape <, > and &, which only costs bytes. Map keys are sorted by
// encoding/json, so the same value always gives the same text.
func jsonResult(v any) *mcp.CallToolResult {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return mcp.NewToolResultError("failed to encode result")
	}
	return mcp.NewToolResultText(strings.TrimRight(buf.String(), "\n"))
}

// readOnly marks t as a tool that only reads: it changes nothing, repeating a
// call has no further effect and it touches nothing outside the vault.
func readOnly(t mcp.Tool) mcp.Tool {
	t.Annotations = mcp.ToolAnnotation{
		ReadOnlyHint:    boolPtr(true),
		DestructiveHint: boolPtr(false),
		IdempotentHint:  boolPtr(true),
		OpenWorldHint:   boolPtr(false),
	}
	return t
}

// writes marks t as a tool that changes notes. destructive says it may
// overwrite or delete what exists.
func writes(t mcp.Tool, destructive bool) mcp.Tool {
	t.Annotations = mcp.ToolAnnotation{
		ReadOnlyHint:    boolPtr(false),
		DestructiveHint: boolPtr(destructive),
		IdempotentHint:  boolPtr(false),
		OpenWorldHint:   boolPtr(false),
	}
	return t
}

func boolPtr(b bool) *bool { return &b }

// Notes is the plain-language "notes" array of a response: what was clamped,
// ignored, cut or may be stale, and what to do about it. It marshals as an
// array, never null. It holds at most maxNotes distinct entries of at most
// maxNoteBytes each; the rest are counted in a last entry.
type Notes struct {
	items []string
	extra int
}

const (
	maxNotes     = 12
	maxNoteBytes = 500
)

// Add appends one note. Text that came from a caller must go through quote
// before it is part of the sentence.
func (n *Notes) Add(s string) {
	s = cleanText(s, maxNoteBytes)
	if s == "" {
		return
	}
	for _, x := range n.items {
		if x == s {
			return
		}
	}
	if len(n.items) >= maxNotes {
		n.extra++
		return
	}
	n.items = append(n.items, s)
}

// Addf is Add with a format.
func (n *Notes) Addf(format string, a ...any) { n.Add(fmt.Sprintf(format, a...)) }

// Len is the number of notes held.
func (n Notes) Len() int { return len(n.items) }

// Copy returns an independent copy.
func (n Notes) Copy() Notes {
	return Notes{items: append([]string(nil), n.items...), extra: n.extra}
}

// MarshalJSON writes the notes as an array.
func (n Notes) MarshalJSON() ([]byte, error) {
	out := append([]string{}, n.items...)
	if n.extra > 0 {
		out = append(out, fmt.Sprintf("%d more notes were left out.", n.extra))
	}
	return json.Marshal(out)
}

// cleanText makes s safe to put in a message: invalid UTF-8 is dropped,
// control characters and runs of white space (newlines and tabs included)
// become one space, format
// characters (bidi overrides, zero-width, tag characters) are removed, and the
// result is cut at a rune boundary to at most maxBytes bytes, with "…" when it
// was cut.
func cleanText(s string, maxBytes int) string {
	s = strings.ToValidUTF8(s, "")
	var sb strings.Builder
	space := false
	for _, r := range s {
		switch {
		case unicode.IsControl(r) || unicode.IsSpace(r):
			if !space {
				sb.WriteByte(' ')
			}
			space = true
			continue
		case unicode.Is(unicode.Cf, r) || r == 0x061C || r == 0x180E:
			continue
		}
		space = false
		sb.WriteRune(r)
		if sb.Len() > maxBytes+utf8.UTFMax {
			break
		}
	}
	out := strings.TrimSpace(sb.String())
	if len(out) > maxBytes {
		cut := maxBytes
		for cut > 0 && !utf8.RuneStart(out[cut]) {
			cut--
		}
		out = out[:cut] + "…"
	}
	return out
}

// maxQuotedBytes bounds the caller text that quote puts in a sentence.
const maxQuotedBytes = 60

// quote returns s in double quotes, cleaned (cleanText) and cut to
// maxQuotedBytes, for the rare message that must repeat a caller's text.
// Prefer not to repeat it at all: a message that names the parameter is
// enough, and a value may be a path.
func quote(s string) string {
	return strconv.Quote(cleanText(s, maxQuotedBytes))
}

// fitItems keeps the leading items of a list whose JSON fits in budget bytes
// ON THE WIRE (see wireLen: the items are text inside the result, so they are
// measured as escaped text), and returns how many it dropped. It is how a
// handler trims a list itself: record the drop in the notes and continue after
// the last kept item.
//
// Contract: it always keeps at least one item of a non-empty list, so a cursor
// built from "the number of items kept" always advances. When the first item
// alone is over the budget, shrink (when not nil) is applied to it to remove its
// optional fields, and it is kept either way (the guard then refuses a response
// that is really too big; items are bounded by the display limits, so that does
// not happen). A caller must not treat len(kept) == 0 as possible for a
// non-empty list.
func fitItems[T any](items []T, budget int, shrink func(T) T) (kept []T, dropped int) {
	if len(items) == 0 {
		return items, 0
	}
	used := 2 // [ ]
	for i, it := range items {
		b, err := json.Marshal(it)
		if err != nil {
			b = nil
		}
		size := wireLen(string(b)) + 1
		if i == 0 && used+size > budget && shrink != nil {
			it = shrink(it)
			items[0] = it
			b, _ = json.Marshal(it)
			size = wireLen(string(b)) + 1
		}
		used += size
		if used > budget && i > 0 {
			return items[:i], len(items) - i
		}
	}
	return items, 0
}
