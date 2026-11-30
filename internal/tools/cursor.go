package tools

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// A cursor is the opaque text a paged tool hands back as next_cursor and takes
// again as cursor. It carries where the next page starts, which tool issued it
// and a fingerprint of the request it was issued for (every argument except
// limit and cursor), and a checksum, so that:
//
//   - a cursor from another tool, or for other arguments (a different query or
//     filter), is refused with a sentence that says so, never read as another
//     page of a different list;
//   - a cursor that was cut, edited or invented is refused as not valid;
//   - a cursor is not a path, a command or a secret: its keys are only ever
//     compared with index strings, never opened.
//
// Where a page starts is either an offset (ranked lists) or the last key
// served (lists sorted by a key). A keyset cursor stays right when notes are
// added or removed between pages and after the index refreshes; an offset one
// may overlap or skip, and the Total field lets a tool say so.

// Bounds of a cursor.
const (
	// maxCursorBytes is the longest cursor accepted or issued.
	maxCursorBytes = 1024
	// maxCursorOffset is the largest offset a cursor may hold. A tool with a
	// smaller reach (search stops at index.MaxSearchDepth) checks its own.
	maxCursorOffset = 1_000_000
	cursorVersion   = 1
)

// cursor is where the next page starts. Off is an offset, After the last key
// served; a tool uses one of them. Total is how many items the list had when
// the cursor was issued, so a later page can say the list changed. Set is
// true for a cursor that came from the caller (false for "first page").
type cursor struct {
	Off   int
	After string
	Total int
	Set   bool
}

// cursorWire is the JSON form inside the encoded cursor.
type cursorWire struct {
	V int    `json:"v"`
	T string `json:"t"`
	F string `json:"f"`
	O int    `json:"o"`
	A string `json:"a,omitempty"`
	N int    `json:"n"`
	K string `json:"k"`
}

// fingerprint hashes the parts (length-prefixed, so no two lists of parts give
// the same input) to a short hex text.
func fingerprint(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		fmt.Fprintf(h, "%d:%s;", len(p), p)
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}

func (w cursorWire) checksum() string {
	h := sha256.Sum256([]byte(strings.Join([]string{
		"obsidian-mcp-cursor", strconv.Itoa(w.V), w.T, w.F, strconv.Itoa(w.O), w.A, strconv.Itoa(w.N),
	}, "\x00")))
	return hex.EncodeToString(h[:4])
}

// errCursorInvalid is shown for a cursor that is cut, edited or invented.
var errCursorInvalid = errors.New("cursor is not valid. Pass the next_cursor value from the previous response unchanged, or leave cursor empty to start from the first page")

// encodeCursor makes the cursor text for the request fp of tool. It fails when
// the key is too long to fit in maxCursorBytes.
func encodeCursor(tool, fp string, c cursor) (string, error) {
	w := cursorWire{V: cursorVersion, T: tool, F: fp, O: c.Off, A: c.After, N: c.Total}
	w.K = w.checksum()
	b, err := json.Marshal(w)
	if err != nil {
		return "", err
	}
	s := base64.RawURLEncoding.EncodeToString(b)
	if len(s) > maxCursorBytes {
		return "", errors.New("the continuation key is too long to fit in a cursor")
	}
	return s, nil
}

// decodeCursor reads the cursor text s for the request fp of tool. An empty s
// is the first page (the zero cursor). Every other failure is a sentence for
// the caller; none echoes s.
func decodeCursor(s, tool, fp string) (cursor, error) {
	if s == "" {
		return cursor{}, nil
	}
	if len(s) > maxCursorBytes {
		return cursor{}, errCursorInvalid
	}
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
	if err != nil {
		return cursor{}, errCursorInvalid
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var w cursorWire
	if err := dec.Decode(&w); err != nil {
		return cursor{}, errCursorInvalid
	}
	if _, err := dec.Token(); err != io.EOF { // nothing may follow the object
		return cursor{}, errCursorInvalid
	}
	if w.V != cursorVersion || w.K != w.checksum() || w.O < 0 || w.O > maxCursorOffset || w.N < 0 {
		return cursor{}, errCursorInvalid
	}
	if w.T != tool {
		return cursor{}, fmt.Errorf("cursor was issued by another tool (%s), not %s. Use a cursor only with the tool that returned it, or leave cursor empty", quote(w.T), tool)
	}
	if w.F != fp {
		return cursor{}, errors.New("cursor does not match this request: it was issued for different arguments (another query, filter or option). Repeat the first call without cursor, or send the same arguments as the call that returned it")
	}
	return cursor{Off: w.O, After: w.A, Total: w.N, Set: true}, nil
}

// Cursor reads the "cursor" parameter, bound to this tool and to the other
// arguments of this call. The zero cursor (Set false) means the first page.
func (a *args) Cursor() (cursor, error) {
	return decodeCursor(a.Str("cursor"), a.def.name, a.fingerprint())
}

// NextCursor encodes c as the next_cursor of this call (set c.Total to the
// size of the list so a later page can tell it changed). It returns "" and adds
// a note when the cursor cannot be made, so a response never claims there is
// no more without saying why.
func (a *args) NextCursor(n *Notes, c cursor) string {
	s, err := encodeCursor(a.def.name, a.fingerprint(), c)
	if err != nil {
		n.Add("There are more results but no cursor could be made for them. Narrow the request with a filter or a more specific query.")
		return ""
	}
	return s
}

// noteIfChanged adds the "list changed between pages" note when cur came from
// an earlier page and the list had a different size then.
func (n *Notes) noteIfChanged(cur cursor, total int) {
	if cur.Set && cur.Total != total {
		n.Addf("The vault changed since the previous page: there were %d entries then and there are %d now. Results may repeat or skip some notes. Repeat the first call without cursor for a consistent list.", cur.Total, total)
	}
}
