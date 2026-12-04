package search_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/search"
)

// A query cut at the byte limit never keeps half a word as a term.
func TestParseQueryCutsAtAWordBoundary(t *testing.T) {
	q, info := search.ParseQuery(strings.TrimSpace(strings.Repeat("token ", 200)), true)
	if !reflect.DeepEqual(q.Terms, []string{"token"}) || !info.Truncated {
		t.Errorf("200 x token: terms %q truncated %v, want [token] true", q.Terms, info.Truncated)
	}
	// 85 whole words and the start of the 86th: the 86th is dropped.
	q, _ = search.ParseQuery(strings.Repeat("abcde ", 85)+"abcdefgh", true)
	if !reflect.DeepEqual(q.Terms, []string{"abcde"}) {
		t.Errorf("terms %q", q.Terms)
	}
	// One unbroken word over the limit is dropped, not kept in part.
	q, info = search.ParseQuery(strings.Repeat("a", 600), true)
	if len(q.Terms) != 0 || !info.Truncated {
		t.Errorf("unbroken word: terms %q truncated %v", q.Terms, info.Truncated)
	}
	// Characters of a script without spaces are terms one by one: the cut keeps them.
	q, _ = search.ParseQuery(strings.Repeat("日", 300), true)
	if len(q.Terms) != 1 || q.Terms[0] != "日" {
		t.Errorf("CJK: terms %q", q.Terms)
	}
	// Punctuation is a boundary too.
	q, _ = search.ParseQuery(strings.Repeat("alpha,", 100)+"beta", true)
	if !reflect.DeepEqual(q.Terms, []string{"alpha"}) {
		t.Errorf("comma separated: %q", q.Terms)
	}
}
