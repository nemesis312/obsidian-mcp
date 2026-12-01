package tools

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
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
// of a small binary record (see marshal), so the key it carries (After, a note path) can be read by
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
	// maxCursorBytes is the longest cursor accepted or issued. The key is
	// carried as raw bytes (no escaping), so the worst case is the key plus
	// about 100 bytes of tool name, fingerprint, checksum and numbers, times 4/3
	// for base64. The longest key a tool issues is the base64 of a 1,024-byte
	// path with a short suffix (about 1,400 bytes), which makes a cursor of about
	// 2,000 bytes; 4,096 leaves room for two such parts.
	maxCursorBytes = 4096
	// maxCursorOffset is the largest offset a cursor may hold. A tool with a
	// smaller reach (search stops at index.MaxSearchDepth) checks its own.
	maxCursorOffset = 1_000_000
	cursorVersion   = 2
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

// cursorWire is the decoded form of the record inside the encoded cursor.
type cursorWire struct {
	V int    // format version
	T string // tool that issued it
	F string // fingerprint of the request
	O int    // offset
	A string // last key served, raw bytes
	N int    // total when issued
	G uint64 // index generation
	K string // checksum of the fields above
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

// checksum covers every field but K, in the length-prefixed binary form, so no
// two different records (a key with NUL bytes included) share one.
func (w cursorWire) checksum() string {
	w.K = ""
	h := sha256.Sum256(append([]byte("obsidian-mcp-cursor\x00"), w.marshal()...))
	return hex.EncodeToString(h[:4])
}

// marshal writes w as the binary record: version (uvarint), then tool,
// fingerprint, offset (varint), key, total (varint), generation (uvarint) and
// checksum, each text as a uvarint length and its raw bytes. The key is never
// escaped, so any bytes (NUL, invalid UTF-8, control characters) round-trip
// exactly and cost one byte each.
func (w cursorWire) marshal() []byte {
	b := binary.AppendUvarint(nil, uint64(w.V))
	b = appendText(b, w.T)
	b = appendText(b, w.F)
	b = binary.AppendVarint(b, int64(w.O))
	b = appendText(b, w.A)
	b = binary.AppendVarint(b, int64(w.N))
	b = binary.AppendUvarint(b, w.G)
	return appendText(b, w.K)
}

func appendText(b []byte, s string) []byte {
	b = binary.AppendUvarint(b, uint64(len(s)))
	return append(b, s...)
}

// unmarshalCursor reads a record written by marshal. It fails on a cut record,
// on bytes after it and on a number that does not fit.
func unmarshalCursor(b []byte) (cursorWire, bool) {
	var w cursorWire
	ok := true
	uvar := func() uint64 {
		v, n := binary.Uvarint(b)
		if n <= 0 {
			ok = false
			return 0
		}
		b = b[n:]
		return v
	}
	svar := func() int64 {
		v, n := binary.Varint(b)
		if n <= 0 {
			ok = false
			return 0
		}
		b = b[n:]
		return v
	}
	text := func() string {
		n := uvar()
		if !ok || n > uint64(len(b)) {
			ok = false
			return ""
		}
		s := string(b[:n])
		b = b[n:]
		return s
	}
	v := uvar()
	w.T = text()
	w.F = text()
	o := svar()
	w.A = text()
	n := svar()
	w.G = uvar()
	w.K = text()
	if !ok || len(b) != 0 || v > 1<<16 || o < -1<<40 || o > 1<<40 || n < -1<<40 || n > 1<<40 {
		return cursorWire{}, false
	}
	w.V, w.O, w.N = int(v), int(o), int(n)
	return w, true
}

// errCursorInvalid is shown for a cursor that is cut, edited or invented.
var errCursorInvalid = errors.New("cursor is not valid. Pass the next_cursor value from the previous response unchanged, or leave cursor empty to start from the first page")

// encodeCursor makes the cursor text for the request fp of tool. It fails when
// the key is too long to fit in maxCursorBytes.
func encodeCursor(tool, fp string, c cursor) (string, error) {
	if c.Off < 0 || c.Total < 0 {
		return "", errors.New("the continuation position is not valid")
	}
	w := cursorWire{V: cursorVersion, T: tool, F: fp, O: c.Off, A: c.After, N: c.Total, G: c.Gen}
	w.K = w.checksum()
	b := w.marshal()
	if base64.RawURLEncoding.EncodedLen(len(b)) > maxCursorBytes {
		return "", errors.New("the continuation key is too long to fit in a cursor")
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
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
	w, ok := unmarshalCursor(b)
	if !ok {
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
		n.Add("There are more results but no cursor could be made for them, because the position to continue from is too long to encode. Repeat the request with narrower arguments, using the filters this tool has (for example folder, tags or a more specific query), and read the results in parts.")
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
// an earlier page and the list is no longer the one it was cut from. What can
// go wrong depends on the cursor: an offset one (ranked lists, or a key too
// long to carry) may repeat or skip entries, while a keyset one continues after
// the last entry shown, so only entries that changed since may be missed or
// appear in another place.
func (n *Notes) noteIfChanged(cur cursor, total int, gen uint64) {
	if !cur.changed(total, gen) {
		return
	}
	var effect string
	// A keyset cursor holds only the key; a ranked list's cursor holds an
	// offset (and may carry the last key as well, only to say if it still exists).
	if cur.After != "" && cur.Off == 0 {
		effect = "This page continues after the last note shown, so notes that were added, removed, edited or renamed since may be missing or in a different place."
	} else {
		effect = "Results may repeat or skip some notes."
	}
	if cur.Total != total {
		n.Addf("The vault changed since the previous page: there were %d entries then and there are %d now. %s Repeat the first call without cursor for a consistent list.", cur.Total, total, effect)
		return
	}
	n.Addf("The vault changed since the previous page (a note was added, removed or edited). %s Repeat the first call without cursor for a consistent list.", effect)
}
