package search_test

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/nemesis312/obsidian-mcp/v2/internal/search"
)

func TestSnippet(t *testing.T) {
	t.Run("wraps matches", func(t *testing.T) {
		got, ok := search.Snippet("The Apagón happened twice.", []string{"apagon"}, 200)
		if !ok || got != "The **Apagón** happened twice." {
			t.Errorf("got %q, %v", got, ok)
		}
	})
	t.Run("window holds the most distinct terms", func(t *testing.T) {
		filler := strings.Repeat("lorem ipsum dolor sit amet ", 40)
		body := "alpha " + filler + "middle " + filler + "alpha and beta together " + filler
		got, ok := search.Snippet(body, []string{"alpha", "beta"}, 80)
		if !ok || !strings.Contains(got, "**alpha**") || !strings.Contains(got, "**beta**") {
			t.Errorf("got %q", got)
		}
		if strings.Contains(got, "middle") {
			t.Errorf("picked the wrong window: %q", got)
		}
	})
	t.Run("never splits a word or a rune", func(t *testing.T) {
		body := "ñandúñandú aaaaaaaaaaaa target ñandúñandú bbbbbbbbbbbb ccccccccccc"
		words := map[string]bool{}
		for _, w := range strings.Fields(body) {
			words[w] = true
		}
		for max := 8; max <= 60; max++ {
			got, ok := search.Snippet(body, []string{"target"}, max)
			if !ok || !utf8.ValidString(got) {
				t.Fatalf("max %d: %q %v", max, got, ok)
			}
			plain := strings.ReplaceAll(got, "**", "")
			if n := utf8.RuneCountInString(plain); n > max && !strings.Contains(plain, "target") {
				t.Errorf("max %d: %d runes", max, n)
			}
			if n := utf8.RuneCountInString(plain); n > max+0 && len(strings.Fields(plain)) > 1 {
				t.Errorf("max %d: %q has %d runes", max, plain, n)
			}
			for _, w := range strings.Fields(plain) {
				if !words[w] {
					t.Errorf("max %d: %q is not a whole word of the body (%q)", max, w, got)
				}
			}
		}
	})
	t.Run("collapses whitespace and CRLF", func(t *testing.T) {
		got, ok := search.Snippet("a\r\nfoo\r\n\r\n bar\t baz", []string{"foo"}, 200)
		if !ok || got != "a **foo** bar baz" {
			t.Errorf("got %q", got)
		}
	})
	t.Run("camelCase and CJK", func(t *testing.T) {
		got, _ := search.Snippet("call refreshToken now", []string{"token"}, 200)
		if got != "call **refreshToken** now" {
			t.Errorf("camel: %q", got)
		}
		got, ok := search.Snippet("今日は天気です", []string{"天"}, 200)
		if !ok || got != "今日は**天**気です" {
			t.Errorf("cjk: %q", got)
		}
	})
	t.Run("skips frontmatter", func(t *testing.T) {
		if got, ok := search.Snippet("---\ntitle: secret foo\n---\nbody text", []string{"secret"}, 50); ok || got != "" {
			t.Errorf("matched inside frontmatter: %q", got)
		}
		got, ok := search.Snippet("\uFEFF---\r\ntitle: secret\r\n---\r\nthe secret body", []string{"secret"}, 50)
		if !ok || got != "the **secret** body" {
			t.Errorf("got %q, %v", got, ok)
		}
		// An unterminated block is not frontmatter.
		if got, ok := search.Snippet("---\ntitle: secret foo", []string{"secret"}, 50); !ok || !strings.Contains(got, "**secret**") {
			t.Errorf("unterminated: %q, %v", got, ok)
		}
	})
	t.Run("empty terms are ignored", func(t *testing.T) {
		if got, ok := search.Snippet("abc", []string{""}, 10); ok || got != "" {
			t.Errorf("got %q, %v", got, ok)
		}
		got, ok := search.Snippet("abc def", []string{"", "def"}, 20)
		if !ok || got != "abc **def**" {
			t.Errorf("got %q, %v", got, ok)
		}
	})
	t.Run("existing asterisks cannot fake markers", func(t *testing.T) {
		got, ok := search.Snippet("bold **foo** text and *foo* and foo*bar", []string{"foo"}, 100)
		if !ok || strings.Count(got, "**") != 6 || strings.Contains(got, "****") {
			t.Errorf("got %q", got)
		}
		if want := "bold **foo** text and **foo** and **foo** bar"; got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})
	t.Run("a word wider than the window keeps balanced markers", func(t *testing.T) {
		got, ok := search.Snippet("see extraordinary things", []string{"extraordinary"}, 5)
		if !ok || got != "**extra**" {
			t.Errorf("got %q, %v", got, ok)
		}
		if got, _ := search.Snippet("ñandúñandú", []string{"nandunandu"}, 3); got != "**ñan**" {
			t.Errorf("got %q", got)
		}
	})
	t.Run("no match", func(t *testing.T) {
		if got, ok := search.Snippet("nothing here", []string{"absent"}, 200); ok || got != "" {
			t.Errorf("got %q, %v", got, ok)
		}
		if _, ok := search.Snippet("text", nil, 200); ok {
			t.Error("no terms matched")
		}
		if _, ok := search.Snippet("text", []string{"text"}, 0); ok {
			t.Error("zero width matched")
		}
	})
	t.Run("huge body in linear time", func(t *testing.T) {
		unit := "Lorem ipsum dolor sit amet, consectetur adipiscing elit. "
		body := strings.Repeat(unit, (20<<20)/len(unit))
		for name, b := range map[string]string{"no match": body, "match at the end": body + " needle"} {
			start := time.Now()
			got, ok := search.Snippet(b, []string{"needle"}, 200)
			if d := time.Since(start); d > scaled(200*time.Millisecond) {
				t.Errorf("%s: took %v", name, d)
			}
			if ok != (name != "no match") || (ok && !strings.Contains(got, "**needle**")) {
				t.Errorf("%s: got %q, %v", name, got, ok)
			}
		}
		// Many matches: the window queue stays bounded.
		start := time.Now()
		search.Snippet(strings.Repeat("needle ", 3_000_000), []string{"needle", "other"}, 200)
		if d := time.Since(start); d > scaled(500*time.Millisecond) {
			t.Errorf("dense matches took %v", d)
		}
	})
}

func FuzzSnippet(f *testing.F) {
	f.Add("The Apagón happened twice.", "apagon", 50)
	f.Add("abc", ",", 10)
	f.Add("---\na: foo\n---\nfoo", "foo,", 20)
	f.Add("refreshToken 今日は\xff**x**", "token 日", 10)
	f.Add(strings.Repeat("ñ", 300), "ñ", 20)
	f.Fuzz(func(t *testing.T, body, query string, max int) {
		max = min(max, 2000)
		q, _ := search.ParseQuery(query, false)
		search.Snippet(body, strings.Split(query, ","), max) // raw terms: empty, unfolded, repeated
		got, ok := search.Snippet(body, q.Terms, max)
		if !utf8.ValidString(got) {
			t.Fatalf("invalid UTF-8: %q", got)
		}
		if !ok && got != "" {
			t.Fatalf("no match but %q", got)
		}
		if strings.Count(got, "**")%2 != 0 {
			t.Fatalf("unbalanced markers: %q", got)
		}
		// maxRunes of text plus 4 marker bytes per highlighted word (at most one per rune).
		if n := utf8.RuneCountInString(got); n > max+4*max && n > 0 {
			t.Fatalf("%d runes for max %d", n, max)
		}
	})
}
