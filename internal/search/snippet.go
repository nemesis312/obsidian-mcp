package search

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

type match struct {
	start, end int // byte range of the word
	rs, re     int // rune range of the word
	term       int // index of the query term
}

// Snippet returns the window of body, at most maxRunes runes, that holds the
// most distinct query terms (the first such window on a tie), with every match
// wrapped in "**". A leading frontmatter block of body is skipped (see
// StripFrontmatter), so pass the raw note text. Asterisks in the window are
// dropped, so a "**" in the output is always a marker, and the markers are
// balanced. Empty terms are ignored. terms must be folded, as ParseQuery
// returns them. The cut
// never splits a rune or a word, and whitespace (CRLF included) collapses to
// one space. matched is false when no term occurs in body. The cost is linear
// in len(body) and the memory is bounded by maxRunes.
func Snippet(body string, terms []string, maxRunes int) (text string, matched bool) {
	if maxRunes <= 0 || len(terms) == 0 {
		return "", false
	}
	body = StripFrontmatter(body)
	idx := make(map[string]int, len(terms))
	var sig [maxTermBytes + 1][utf8.RuneSelf]bool // (length, first byte) of the ASCII terms
	for _, t := range terms {
		if t == "" {
			continue
		}
		if _, dup := idx[t]; dup {
			continue
		}
		idx[t] = len(idx)
		if len(t) <= maxTermBytes && t[0] < utf8.RuneSelf {
			sig[len(t)][t[0]] = true
		}
	}
	nterms := len(idx)
	if nterms == 0 {
		return "", false
	}
	lookup := func(p piece) (int, bool) {
		raw := p.raw
		if p.cjk {
			i, ok := idx[raw]
			return i, ok
		}
		var buf [maxTermBytes]byte
		if len(raw) <= maxTermBytes && isASCII(raw) {
			for i := 0; i < len(raw); i++ {
				c := raw[i]
				if 'A' <= c && c <= 'Z' {
					c += 'a' - 'A'
				}
				buf[i] = c
			}
			if !sig[len(raw)][buf[0]] {
				return 0, false
			}
			i, ok := idx[string(buf[:len(raw)])]
			return i, ok
		}
		i, ok := idx[Fold(raw)]
		return i, ok
	}

	var (
		queue    []match
		counts   = make([]int, nterms)
		distinct int
		best     match // window: start/end bytes, rs/re runes
		bestN    int
		found    bool
	)
	scan(body, func(p piece) {
		if found && bestN == nterms {
			return
		}
		ti, ok := lookup(p)
		if !ok {
			return
		}
		m := match{start: p.start, end: p.end, rs: p.rs, re: p.re, term: ti}
		queue = append(queue, m)
		if counts[ti]++; counts[ti] == 1 {
			distinct++
		}
		for len(queue) > 1 && m.re-queue[0].rs > maxRunes {
			if counts[queue[0].term]--; counts[queue[0].term] == 0 {
				distinct--
			}
			queue = queue[1:]
		}
		if len(queue) == 0 {
			return
		}
		if !found || distinct > bestN {
			found, bestN = true, distinct
			best = match{start: queue[0].start, end: m.end, rs: queue[0].rs, re: m.re}
		}
	})
	if !found {
		return "", false
	}

	a, b := best.start, best.end
	spare := maxRunes - (best.re - best.rs)
	back := 0
	if spare > 0 {
		back = spare / 2
	}
	got := 0
	for got < back && a > 0 {
		_, w := utf8.DecodeLastRuneInString(body[:a])
		a -= w
		got++
	}
	fwd := maxRunes - (best.re - best.rs) - got
	for n := 0; n < fwd && b < len(body); n++ {
		_, w := utf8.DecodeRuneInString(body[b:])
		b += w
	}
	if over := (best.re - best.rs) - maxRunes; over > 0 { // a single word wider than the window
		b = best.start
		for n := 0; n < maxRunes && b < len(body); n++ {
			_, w := utf8.DecodeRuneInString(body[b:])
			b += w
		}
		return "**" + collapse(body[best.start:b]) + "**", true
	}
	// Do not split a word at either end, but never cut into the match itself.
	for a > 0 && a < best.start && insideWord(body, a) {
		_, w := utf8.DecodeRuneInString(body[a:])
		a += w
	}
	for b < len(body) && b > best.end && insideWord(body, b) {
		_, w := utf8.DecodeLastRuneInString(body[:b])
		b -= w
	}
	return highlight(collapse(body[a:b]), lookup), true
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func isWordChar(r rune) bool {
	return (unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r)) && !isCJK(r)
}

// insideWord reports whether a cut at offset i of s lies inside a word: the
// rune before it and the rune at it are both word characters.
func insideWord(s string, i int) bool {
	if i <= 0 || i >= len(s) {
		return false
	}
	before, _ := utf8.DecodeLastRuneInString(s[:i])
	at, _ := utf8.DecodeRuneInString(s[i:])
	return isWordChar(before) && isWordChar(at)
}

// collapse trims s and replaces every run of white space and asterisks by one
// space, so a "**" in the result can only be a highlight marker.
func collapse(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	space := false
	for _, r := range s {
		if r == '*' || unicode.IsSpace(r) {
			space = b.Len() > 0
			continue
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		b.WriteRune(r)
	}
	return b.String()
}

// highlight wraps every word of s that holds a query term in "**". scan yields
// a camelCase word whole and then in parts, all with the word's bounds, so a
// piece that starts before the end of the last wrapped word is skipped.
func highlight(s string, lookup func(piece) (int, bool)) string {
	var b strings.Builder
	b.Grow(len(s) + 16)
	last := 0
	scan(s, func(p piece) {
		if p.start < last {
			return
		}
		if _, ok := lookup(p); !ok {
			return
		}
		b.WriteString(s[last:p.start])
		b.WriteString("**")
		b.WriteString(s[p.start:p.end])
		b.WriteString("**")
		last = p.end
	})
	b.WriteString(s[last:])
	return b.String()
}
