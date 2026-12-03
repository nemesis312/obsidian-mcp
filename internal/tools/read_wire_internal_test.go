package tools

import (
	"math/rand"
	"strings"
	"testing"
	"unicode/utf8"
)

// wireDelta is how many bytes s adds to the wire size of a result whose text
// is the JSON of an object holding s: what get_note's budget must predict.
func wireDelta(s string) int {
	type holder struct {
		C string `json:"c"`
	}
	return wireSize(jsonResult(holder{s})) - wireSize(jsonResult(holder{}))
}

// The table that prices a byte of note text is the real cost: for a string, the
// least budget cutByWire needs to take all of it is exactly what encoding it
// adds to a response, and one byte less leaves part of it out.
func TestCutByWireMatchesTheEncoders(t *testing.T) {
	frags := []string{"a", "\"", "\\", "\n", "\r", "\t", "<", ">", "&", "\x00", "\x01", "\x1f", "\x7f", "é", "日", "😀",
		" ", " ", "\xef\xbb\xbf", "�", "\xff", "\x80", "\xc3", "\xe2\x82", "\xed\xa0\x80", "\x1b", "'", "/"}
	check := func(s string) {
		t.Helper()
		want := wireDelta(s)
		if n, _ := cutByWire(s, want); n != len(s) {
			t.Fatalf("%q: budget %d (the real cost) takes %d of %d bytes", s, want, n, len(s))
		}
		if n, _ := cutByWire(s, want-1); n >= len(s) && utf8.RuneCountInString(s) > 1 {
			t.Fatalf("%q: budget %d (one under the real cost) still takes everything", s, want-1)
		}
	}
	for _, f := range frags {
		check(strings.Repeat(f, 25)) // each fragment alone, so a wrong price shows
	}
	rng := rand.New(rand.NewSource(1))
	for i := 0; i < 300; i++ {
		var sb strings.Builder
		for j := 0; j < 1+rng.Intn(80); j++ {
			sb.WriteString(frags[rng.Intn(len(frags))])
		}
		check(sb.String())
	}
}

// cutByWire cuts on character boundaries, always takes at least one character
// (so a reader that continues after it advances) and counts invalid bytes.
func TestCutByWireBoundariesAndProgress(t *testing.T) {
	s := "a😀é\xff\xe2\x82z"
	boundary := map[int]bool{}
	for i := 0; i < len(s); {
		_, w := utf8.DecodeRuneInString(s[i:])
		i += w
		boundary[i] = true
	}
	for budget := 0; budget < 40; budget++ {
		n, _ := cutByWire(s, budget)
		if n < 1 || !boundary[n] {
			t.Fatalf("budget %d: n = %d is not the end of a character", budget, n)
		}
	}
	if n, bad := cutByWire("\xff\xff\xff", 1<<20); n != 3 || bad != 3 {
		t.Errorf("invalid bytes: n=%d bad=%d, want 3 and 3", n, bad)
	}
	if n, bad := cutByWire("\xe2\x82\xac", 1<<20); n != 3 || bad != 0 { // a valid euro sign
		t.Errorf("euro sign: n=%d bad=%d", n, bad)
	}
	if n, _ := cutByWire("😀😀", 0); n != 4 {
		t.Errorf("budget 0 over an emoji takes %d bytes, want one whole character (4)", n)
	}
	if n, bad := cutByWire("", 10); n != 0 || bad != 0 {
		t.Errorf("empty: %d %d", n, bad)
	}
}

// A path longer than the display limit is shown cut and counted, never
// silently; a bare string list has no per-item flag, so the note and the
// count say it.
func TestPathItemsTooLong(t *testing.T) {
	var c clipper
	long := strings.Repeat("d/", 600) + "x.md" // 1,204 bytes
	items := pathItems(&c, []string{"a.md", long, "é\x01.md"})
	if items[0] != "a.md" || len(items[1]) <= maxPathBytes || !strings.HasSuffix(items[1], "…") || items[2] != "é\x01.md" {
		t.Errorf("items = %q", items)
	}
	var n Notes
	if got := addPathNotes(&c, &n); got != 1 {
		t.Errorf("addPathNotes = %d, want 1", got)
	}
	b, _ := n.MarshalJSON()
	text := string(b)
	if !strings.Contains(text, "1 paths are longer than 1024 bytes") || !strings.Contains(text, "control") || strings.Contains(text, "path_too_long is true") {
		t.Errorf("notes = %s", text)
	}
}
