package tools

import (
	"errors"
	"strings"
	"testing"
)

// A keyset key holds any bytes and comes back exactly.
func TestEncKeyRoundTripsAnyBytes(t *testing.T) {
	for _, parts := range [][]string{
		{"plain"},
		{"a.b.c", "d.e"},
		{"", ""},
		{"\x00\xff\xfe invalid utf-8", "tab\there\nnewline"},
		{"quote\" backslash\\ ‮ bidi", "日本語 ñ ß"},
		{strings.Repeat("x", 300), "."},
	} {
		key := encKey(parts...)
		got, ok := decKey(key, len(parts))
		if !ok || len(got) != len(parts) {
			t.Fatalf("%q: decode failed", parts)
		}
		for i := range parts {
			if got[i] != parts[i] {
				t.Errorf("part %d: %q, want %q", i, got[i], parts[i])
			}
		}
	}
	for _, bad := range []string{"", "a", "a.b.c", "!!.??", "YQ.Yg.Yw"} {
		if _, ok := decKey(bad, 2); ok {
			t.Errorf("decKey(%q, 2) accepted a key with the wrong shape", bad)
		}
	}
}

func TestStartAt(t *testing.T) {
	list := []string{"a", "b", "d", "e"}
	after := func(p []string) (func(int) bool, bool) {
		return func(i int) bool { return list[i] > p[0] }, true
	}
	cases := []struct {
		name string
		cur  cursor
		want int
		err  bool
	}{
		{"first page", cursor{}, 0, false},
		{"keyset", cursor{Set: true, After: encKey("b")}, 2, false},
		{"keyset on a key that was removed", cursor{Set: true, After: encKey("c")}, 2, false},
		{"keyset past the end", cursor{Set: true, After: encKey("z")}, 4, false},
		{"keyset before the start", cursor{Set: true, After: encKey("")}, 0, false},
		{"offset", cursor{Set: true, Off: 3}, 3, false},
		{"offset past the end", cursor{Set: true, Off: 99}, 4, false},
		{"a key of the wrong shape", cursor{Set: true, After: "a.b"}, 0, true},
		{"a key that is not base64", cursor{Set: true, After: "***"}, 0, true},
	}
	for _, c := range cases {
		got, err := c.cur.startAt(len(list), 1, after)
		if (err != nil) != c.err || got != c.want {
			t.Errorf("%s: start %d err %v, want %d (err %v)", c.name, got, err, c.want, c.err)
		}
		if err != nil && !errors.Is(err, errCursorInvalid) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

func TestShownPaths(t *testing.T) {
	var sp shownPaths
	if got := sp.show("dir/a.md"); got != "dir/a.md" {
		t.Errorf("a short path must not change: %q", got)
	}
	long := strings.Repeat("p", maxPathBytes+10)
	if got := sp.show(long); len(got) > maxPathBytes+len("…") || !strings.HasSuffix(got, "…") {
		t.Errorf("a long path is cut: %d bytes", len(got))
	}
	sp.show("a\nb.md")
	var n Notes
	sp.addNotes(&n)
	if n.Len() != 2 {
		t.Errorf("want one note for the cut path and one for the odd one, got %d", n.Len())
	}
}

// The size of an item is measured in wire bytes, like fitItems does.
func TestWsizeCountsEscapes(t *testing.T) {
	plain := wsize(struct{ A string }{"aaaa"})
	escaped := wsize(struct{ A string }{"<<<<"})
	if escaped-plain < 4*5 {
		t.Errorf("four < cost %d more bytes, want at least 20", escaped-plain)
	}
	if q := wsize(struct{ A string }{`""""`}); q-plain < 4*3 {
		t.Errorf("four quotes cost %d more bytes, want at least 12 (escaped twice)", q-plain)
	}
}
