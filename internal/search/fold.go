// Package search folds, tokenizes and ranks note text. It is pure: no file or
// index access, so the index owns the corpus and the callers read snippets.
package search

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Fold lowercases s, decomposes it (NFD), removes combining marks (Mn) and
// recomposes the rest (NFC), so "Apagón", its decomposed spelling and "apagon"
// all give "apagon". Letters that do not decompose (ß, ł, ø, æ) stay as
// written. ASCII input takes a fast path that allocates only when it holds
// upper-case letters.
func Fold(s string) string {
	upper := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 0x80 {
			return foldUnicode(s)
		}
		if 'A' <= c && c <= 'Z' {
			upper = true
		}
	}
	if upper {
		return strings.ToLower(s)
	}
	return s
}

// latinFold holds the folded form of every rune below latinMax (ASCII, Latin-1
// and Latin Extended-A/B). Text made only of those runes is folded by table.
const latinMax = 0x250

var latinFold = func() (t [latinMax]string) {
	for r := rune(0); r < latinMax; r++ {
		t[r] = foldSlow(string(r))
	}
	return t
}()

func foldUnicode(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r >= latinMax || r == utf8.RuneError {
			return foldSlow(s)
		}
		b.WriteString(latinFold[r])
	}
	return b.String()
}

// foldSlow is the reference implementation of Fold for any text.
func foldSlow(s string) string {
	d := norm.NFD.String(strings.ToLower(s))
	var b strings.Builder
	b.Grow(len(d))
	for _, r := range d {
		if !unicode.Is(unicode.Mn, r) {
			b.WriteRune(r)
		}
	}
	return norm.NFC.String(b.String())
}
