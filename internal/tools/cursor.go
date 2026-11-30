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
// A cursor is NOT secret and is not opaque to a determined reader: it is base64
// of a small JSON, so the key it carries (After, a note path) can be read by
// whoever holds it. That is the caller's own data coming back to the caller,
// and the checksum is there to catch corruption, not to hide anything or to
// stop a deliberate forgery. A forged cursor can only choose where in the
// caller's own list a page starts; keys are compared with index strings and
// never opened as files. A cursor is stable across index refreshes (it holds
// no index position) and does not survive a restart in a way a tool relies on:
// after one, Gen differs and the tool says the vault may have changed.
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
//
// Gen is the index generation the page was read at (0 when the tool does not
// track one): the tool compares it on the next page, which detects a change
// that leaves Total the same (a note deleted and another added). After holds
// the last key returned, which lets a tool say whether it still exists.
type cursor struct {
	Off   int
	After string
	Total int
	Gen   uint64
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
	G uint64 `json:"g,omitempty"`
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
		"obsidian-mcp-cursor", strconv.Itoa(w.V), w.T, w.F, strconv.Itoa(w.O), w.A, strconv.Itoa(w.N), strconv.FormatUint(w.G, 10),
	}, "\x00")))
	return hex.EncodeToString(h[:4])
}

// errCursorInvalid is shown for a cursor that is cut, edited or invented.
var errCursorInvalid = errors.New("cursor is not valid. Pass the next_cursor value from the previous response unchanged, or leave cursor empty to start from the first page")

// encodeCursor makes the cursor text for the request fp of tool. It fails when
// the key is too long to fit in maxCursorBytes.
func encodeCursor(tool, fp string, c cursor) (string, error) {
	w := cursorWire{V: cursorVersion, T: tool, F: fp, O: c.Off, A: c.After, N: c.Total, G: c.Gen}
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
	return cursor{Off: w.O, After: w.A, Total: w.N, Gen: w.G, Set: true}, nil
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

// changed reports whether the list a cursor was issued for may have changed:
// the generation differs (when both are known) or the total does.
func (c cursor) changed(total int, gen uint64) bool {
	if !c.Set {
		return false
	}
	return c.Total != total || (c.Gen != 0 && gen != 0 && c.Gen != gen)
}

// noteIfChanged adds the "list changed between pages" note when cur came from
// an earlier page and the list is no longer the one it was cut from. For an
// offset-paged (ranked) list that means the page may repeat or skip entries.
func (n *Notes) noteIfChanged(cur cursor, total int, gen uint64) {
	if !cur.changed(total, gen) {
		return
	}
	if cur.Total != total {
		n.Addf("The vault changed since the previous page: there were %d entries then and there are %d now. Results may repeat or skip some notes. Repeat the first call without cursor for a consistent list.", cur.Total, total)
		return
	}
	n.Add("The vault changed since the previous page (a note was added, removed or edited), so results may repeat or skip some notes. Repeat the first call without cursor for a consistent list.")
}
