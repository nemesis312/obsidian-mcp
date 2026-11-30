package tools

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func TestCursorRoundTrip(t *testing.T) {
	fp := fingerprint("tool", "q=a")
	for _, c := range []cursor{{Off: 0}, {Off: 40, Total: 123}, {After: "dir/Note é.md", Total: 5}, {Off: maxCursorOffset}} {
		s, err := encodeCursor("search_notes", fp, c)
		if err != nil {
			t.Fatalf("encode %+v: %v", c, err)
		}
		if len(s) > maxCursorBytes || strings.ContainsAny(s, "+/= \n") {
			t.Errorf("cursor %q must be URL-safe and bounded", s)
		}
		got, err := decodeCursor(s, "search_notes", fp)
		c.Set = true
		if err != nil || got != c {
			t.Errorf("round trip %+v: got %+v err %v", c, got, err)
		}
	}
	if got, err := decodeCursor("", "t", fp); err != nil || got != (cursor{}) {
		t.Errorf("an empty cursor is the first page: %+v %v", got, err)
	}
	a, _ := encodeCursor("t", fp, cursor{Off: 3})
	b, _ := encodeCursor("t", fp, cursor{Off: 3})
	if a != b {
		t.Error("the same cursor must encode the same")
	}
}

// forge builds a cursor text with a valid checksum from w, so the checks after
// the checksum can be tested.
func forge(w cursorWire) string {
	if w.K == "" {
		w.K = w.checksum()
	}
	b, _ := json.Marshal(w)
	return base64.RawURLEncoding.EncodeToString(b)
}

func TestCursorRejects(t *testing.T) {
	fp := fingerprint("t")
	good := cursorWire{V: cursorVersion, T: "t", F: fp, O: 5}
	valid, _ := encodeCursor("t", fp, cursor{Off: 5})
	if _, err := decodeCursor(valid, "t", fp); err != nil {
		t.Fatal(err)
	}
	with := func(f func(*cursorWire)) string { w := good; f(&w); return forge(w) }
	extra := base64.RawURLEncoding.EncodeToString([]byte(`{"v":1,"t":"t","f":"` + fp + `","o":5,"n":0,"k":"` + good.checksum() + `","x":1}`))
	trailing := base64.RawURLEncoding.EncodeToString([]byte(`{"v":1,"t":"t","f":"` + fp + `","o":5,"n":0,"k":"` + good.checksum() + `"}{}`))

	invalid := map[string]string{
		"not base64":      "!!!not base64!!!",
		"empty json":      base64.RawURLEncoding.EncodeToString([]byte("{}")),
		"not json":        base64.RawURLEncoding.EncodeToString([]byte("hello")),
		"1 MB":            strings.Repeat("A", 1<<20),
		"just over":       strings.Repeat("A", maxCursorBytes+1),
		"negative offset": with(func(w *cursorWire) { w.O = -1 }),
		"offset too big":  with(func(w *cursorWire) { w.O = maxCursorOffset + 1 }),
		"negative total":  with(func(w *cursorWire) { w.N = -1 }),
		"bad version":     with(func(w *cursorWire) { w.V = 2 }),
		"bad checksum":    with(func(w *cursorWire) { w.K = "00000000" }),
		"edited offset":   forge(cursorWire{V: 1, T: "t", F: fp, O: 6, K: good.checksum()}),
		"extra field":     extra,
		"trailing data":   trailing,
		"null":            base64.RawURLEncoding.EncodeToString([]byte("null")),
	}
	for name, s := range invalid {
		_, err := decodeCursor(s, "t", fp)
		if err == nil {
			t.Errorf("%s: must be refused", name)
			continue
		}
		if !strings.Contains(err.Error(), "cursor is not valid") || !strings.Contains(err.Error(), "next_cursor") {
			t.Errorf("%s: %q must say the cursor is not valid and what to pass", name, err)
		}
		if len(err.Error()) > 300 {
			t.Errorf("%s: the error must not echo the cursor (%d bytes)", name, len(err.Error()))
		}
	}

	_, err := decodeCursor(valid, "t", fingerprint("other"))
	if err == nil || !strings.Contains(err.Error(), "does not match this request") || !strings.Contains(err.Error(), "different arguments") {
		t.Errorf("a cursor replayed with other arguments: %v", err)
	}
	_, err = decodeCursor(valid, "other_tool", fp)
	if err == nil || !strings.Contains(err.Error(), "issued by another tool") || !strings.Contains(err.Error(), `"t"`) {
		t.Errorf("a cursor from another tool: %v", err)
	}
	// The tool name in a cursor is quoted and bounded, whatever it holds.
	hostile := forge(cursorWire{V: 1, T: "a\x1b[31m" + strings.Repeat("z", 400), F: fp})
	if _, err := decodeCursor(hostile, "t", fp); err == nil || strings.Contains(err.Error(), "\x1b") || len(err.Error()) > 300 {
		t.Errorf("the tool name must be made safe: %v", err)
	}
}

// Changing any one character of a cursor must never give another page: it is
// refused, or it decodes to exactly the same cursor.
func TestCursorTamper(t *testing.T) {
	fp := fingerprint("t")
	valid, _ := encodeCursor("t", fp, cursor{Off: 30, After: "some/Note.md", Total: 77})
	want, _ := decodeCursor(valid, "t", fp)
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	for i := 0; i < len(valid); i++ {
		for _, r := range alphabet {
			if byte(r) == valid[i] {
				continue
			}
			mut := valid[:i] + string(r) + valid[i+1:]
			if got, err := decodeCursor(mut, "t", fp); err == nil && got != want {
				t.Fatalf("position %d -> %q decoded to a different cursor %+v", i, r, got)
			}
		}
	}
	for cut := 0; cut < len(valid); cut++ {
		if got, err := decodeCursor(valid[:cut], "t", fp); err == nil && cut > 0 && got != want {
			t.Fatalf("a cursor cut at %d decoded to %+v", cut, got)
		}
	}
}

func TestCursorKeyTooLong(t *testing.T) {
	if _, err := encodeCursor("t", "fp", cursor{After: strings.Repeat("p", 2000)}); err == nil {
		t.Fatal("a key that does not fit must fail to encode")
	}
	d := testDef(strParam("query", "q"), cursorParam())
	a := mustParse(t, d, map[string]any{"query": "x"})
	var n Notes
	if s := a.NextCursor(&n, cursor{After: strings.Repeat("p", 2000)}); s != "" || n.Len() != 1 {
		t.Errorf("an unmakeable cursor must be said in the notes, not hidden: %q %d", s, n.Len())
	}
}

// A cursor is bound to the tool and to every argument except limit and cursor.
func TestCursorBoundToRequest(t *testing.T) {
	mk := func(name string) *toolDef {
		return newReadTool(name, "d", strParam("query", "q"), strParam("folder", "f"), boolParam("flag", "b", false), limitParam(10, 50), cursorParam())
	}
	d := mk("a_tool")
	issue := func(in map[string]any) string {
		a := mustParse(t, d, in)
		var n Notes
		return a.NextCursor(&n, cursor{Off: 10, Total: 40})
	}
	accept := func(def *toolDef, cur string, in map[string]any) error {
		in["cursor"] = cur
		a := mustParse(t, def, in)
		_, err := a.Cursor()
		return err
	}
	c := issue(map[string]any{"query": "auth", "folder": "x"})

	for name, in := range map[string]map[string]any{
		"same":                     {"query": "auth", "folder": "x"},
		"another limit":            {"query": "auth", "folder": "x", "limit": 5},
		"limit as text":            {"query": "auth", "folder": "x", "limit": "50"},
		"spaces":                   {"query": " auth ", "folder": "x"},
		"default sent explicitly":  {"query": "auth", "folder": "x", "flag": "false"},
		"parameter name variation": {"Query": "auth", "folder": "x"},
	} {
		if err := accept(d, c, in); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, in := range map[string]map[string]any{
		"another query":  {"query": "other", "folder": "x"},
		"another filter": {"query": "auth", "folder": "y"},
		"filter dropped": {"query": "auth"},
		"flag changed":   {"query": "auth", "folder": "x", "flag": true},
	} {
		if err := accept(d, c, in); err == nil || !strings.Contains(err.Error(), "does not match this request") {
			t.Errorf("%s: want a mismatch error, got %v", name, err)
		}
	}
	if err := accept(mk("b_tool"), c, map[string]any{"query": "auth", "folder": "x"}); err == nil || !strings.Contains(err.Error(), "issued by another tool") {
		t.Errorf("another tool: %v", err)
	}
	a := mustParse(t, d, map[string]any{"query": "auth", "folder": "x", "cursor": c})
	if cur, err := a.Cursor(); err != nil || cur.Off != 10 || cur.Total != 40 || !cur.Set {
		t.Errorf("cursor = %+v %v", cur, err)
	}
	if cur, err := mustParse(t, d, nil).Cursor(); err != nil || cur.Set {
		t.Errorf("no cursor is the first page: %+v %v", cur, err)
	}
	if err := accept(d, strings.Repeat("A", 1<<20), map[string]any{}); err == nil || !strings.Contains(err.Error(), "cursor is not valid") {
		t.Errorf("a 1 MB cursor: %v", err)
	}
}

func TestNoteIfChanged(t *testing.T) {
	var n Notes
	n.noteIfChanged(cursor{}, 5, 7)
	n.noteIfChanged(cursor{Set: true, Total: 5, Gen: 7}, 5, 7)
	n.noteIfChanged(cursor{Set: true, Total: 5}, 5, 7) // a cursor with no generation is not compared
	n.noteIfChanged(cursor{Set: true, Total: 5, Gen: 7}, 5, 0)
	if n.Len() != 0 {
		t.Errorf("no note without a change: %d", n.Len())
	}
	n.noteIfChanged(cursor{Set: true, Total: 5, Gen: 7}, 6, 7)
	if n.Len() != 1 {
		t.Error("a changed total must be noted")
	}
	var g Notes
	g.noteIfChanged(cursor{Set: true, Total: 5, Gen: 7}, 5, 8)
	if g.Len() != 1 {
		t.Error("a changed generation with the same total must be noted")
	}
	if b, _ := json.Marshal(g); !strings.Contains(string(b), "may repeat or skip") || !strings.Contains(string(b), "without cursor") {
		t.Errorf("the note must say what may happen and what to do: %s", b)
	}
}

func TestCursorCarriesGeneration(t *testing.T) {
	s, err := encodeCursor("t", "fp", cursor{Off: 5, After: "a.md", Total: 9, Gen: 1234567890123})
	if err != nil {
		t.Fatal(err)
	}
	got, err := decodeCursor(s, "t", "fp")
	if err != nil || got.Gen != 1234567890123 || got.After != "a.md" {
		t.Errorf("got %+v %v", got, err)
	}
	// The generation is under the checksum: changing it is refused.
	b, _ := base64.RawURLEncoding.DecodeString(s)
	edited := strings.Replace(string(b), `"g":1234567890123`, `"g":1234567890124`, 1)
	if edited == string(b) {
		t.Fatal("test cursor has no g field")
	}
	if _, err := decodeCursor(base64.RawURLEncoding.EncodeToString([]byte(edited)), "t", "fp"); err == nil {
		t.Error("an edited generation must be refused")
	}
}
