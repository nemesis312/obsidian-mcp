package tools

import (
	"encoding/json"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/mark3labs/mcp-go/mcp"
)

// Wire size. The hard cap is on what the client receives, so every size in
// this package is measured in the units of the wire. What mcp-go v1.5.0 does
// (server/stdio.go writeResponse): it marshals the whole JSON-RPC response with
// encoding/json's json.Marshal, which escapes <, > and & as <, > and
// & (6 bytes each), quotes and backslashes as 2 bytes, control characters
// as 2 or 6, U+2028 and U+2029 as 6, and each invalid UTF-8 byte as 6 (�).
// CallToolResult.MarshalJSON writes _meta, content, structuredContent and
// isError. There is no option to turn the escaping off.
//
// The text of a tool result is itself JSON, and it is a string inside the
// result, so it is escaped a second time: a quote in it costs 2 bytes in the
// text and 4 on the wire. A handler that budgets bytes must therefore count
// wireLen(text), not len(text).
//
// The definition used everywhere (the guard, fitItems, the budgets of
// handlers): the size of a result is len(json.Marshal(result)), the JSON-RPC
// "result" member as the server writes it, without the 40-odd bytes of the
// envelope around it. HardCapBytes is a limit on that number.

// wireSize is the size in bytes on the wire of res, as the server writes it.
func wireSize(res *mcp.CallToolResult) int {
	b, err := json.Marshal(res)
	if err != nil {
		return HardCapBytes + 1
	}
	return len(b)
}

// wireLen is the number of bytes s takes inside a JSON string on the wire
// (the quotes not counted), with the escaping json.Marshal applies.
func wireLen(s string) int {
	n := 0
	for i := 0; i < len(s); {
		c := s[i]
		if c < utf8.RuneSelf {
			switch {
			case c == '"' || c == '\\' || c == '\n' || c == '\r' || c == '\t':
				n += 2
			case c < 0x20 || c == '<' || c == '>' || c == '&':
				n += 6
			default:
				n++
			}
			i++
			continue
		}
		r, w := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && w == 1 || r == 0x2028 || r == 0x2029 {
			n += 6
		} else {
			n += w
		}
		i += w
	}
	return n
}

// Display strings. Everything that comes from a note and goes into a response
// (a tag, a title, a project, a relation, a path) has a byte limit by kind, so
// one note cannot make a response large. A value cut to its limit ends with
// "…" and the response says so in its notes (clipper.addNotes).
const (
	maxTagBytes   = 64
	maxTitleBytes = 200
	maxNameBytes  = 64 // project, type, status, relation, any other name
	// maxPathBytes is the longest path returned. A path is never cut to fit:
	// a longer one is not returned (see clipper.path), because a cut path
	// cannot be passed back to another tool.
	maxPathBytes = 1024
)

// clipText cuts s to at most max bytes on a rune boundary, adding "…" when it
// cut, and drops invalid UTF-8. It reports whether it cut.
func clipText(s string, max int) (string, bool) {
	s = strings.ToValidUTF8(s, "")
	if len(s) <= max {
		return s, false
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…", true
}

// clipper applies the display limits to the values of one response and counts
// what it cut, so the response can say so. The zero value is ready.
type clipper struct {
	cut      map[string]int
	longPath int
	oddPath  int
}

func (c *clipper) field(kind, s string, max int) string {
	out, cut := clipText(s, max)
	if cut {
		if c.cut == nil {
			c.cut = map[string]int{}
		}
		c.cut[kind]++
	}
	return out
}

// tag clips a tag name; title a note title; name a project, type, status or
// relation name.
func (c *clipper) tag(s string) string   { return c.field("tags", s, maxTagBytes) }
func (c *clipper) title(s string) string { return c.field("titles", s, maxTitleBytes) }

// name cleans the text first (cleanText: control, bidi and zero-width
// characters out, white space collapsed) because the names of projects,
// types, statuses and relations come from notes. Accented and non-Latin
// letters are kept.
func (c *clipper) name(s string) string {
	return c.field("names", cleanText(s, 4*maxNameBytes), maxNameBytes)
}

// path returns the note path to put in an item and whether it is too long to
// be returned. A path that fits maxPathBytes is returned byte for byte (it is
// JSON-escaped on the wire, so control characters in it are harmless there, and
// it stays addressable). A longer one is returned cut, with tooLong true: the
// item must say path_too_long, and the response says how to find the note.
func (c *clipper) path(s string) (out string, tooLong bool) {
	if hasUnusualRune(s) {
		c.oddPath++
	}
	if len(s) <= maxPathBytes {
		return s, false
	}
	c.longPath++
	out, _ = clipText(s, maxPathBytes)
	return out, true
}

// odd counts the paths of a write result that hold control or direction-changing
// characters, so addNotes says so. The paths themselves are returned as they
// are: a result path is passed back to other tools, so it is never altered.
func (c *clipper) odd(paths ...string) {
	for _, p := range paths {
		if hasUnusualRune(p) {
			c.oddPath++
		}
	}
}

// hasUnusualRune reports whether s holds a control, format or bidi character,
// or invalid UTF-8.
func hasUnusualRune(s string) bool {
	if !utf8.ValidString(s) {
		return true
	}
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == 0x2028 || r == 0x2029 || r == 0x061C || r == 0x180E {
			return true
		}
	}
	return false
}

// addNotes says what was cut or unusual. Call it once, after the items are built.
func (c *clipper) addNotes(n *Notes) {
	limits := map[string]int{"tags": maxTagBytes, "titles": maxTitleBytes, "names": maxNameBytes}
	for _, kind := range []string{"tags", "titles", "names"} {
		if k := c.cut[kind]; k > 0 {
			n.Addf("%d %s were longer than %d bytes and are shown cut, ending in …. Use get_note on the note to see the full text.", k, kind, limits[kind])
		}
	}
	if c.longPath > 0 {
		n.Addf("%d notes have a path longer than %d bytes, which is not returned in full (path_too_long is true on them). Find such a note with search_notes and a folder filter, or rename it.", c.longPath, maxPathBytes)
	}
	if c.oddPath > 0 {
		n.Addf("%d paths contain control or direction-changing characters. They are returned exactly as the file system has them, so they can be passed back as they are; do not copy them into text.", c.oddPath)
	}
}

// display makes a path or a name safe to write inside a sentence: quoted,
// cut to maxQuotedBytes, with control and bidi characters removed. Use it for
// any note-derived or caller text in a hint or a note, never the raw value.
func display(s string) string { return quote(s) }
