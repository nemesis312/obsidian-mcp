package tools_test

import (
	"math/rand"
	"strings"
	"time"
	"unicode/utf8"
)

func newRand(seed int64) *rand.Rand { return rand.New(rand.NewSource(seed)) }

func nowSeconds() float64 { return float64(time.Now().UnixNano()) / 1e9 }

// decodeRune is utf8.DecodeRuneInString with -1 for a byte that is not a
// character.
func decodeRune(s string) (rune, int) {
	r, w := utf8.DecodeRuneInString(s)
	if r == utf8.RuneError && w <= 1 {
		return -1, 1
	}
	return r, w
}

var noteFragments = []string{
	"plain words ", "line one\r\n", "line two\n", "\xef\xbb\xbf", "\x00", "é", "ñ", "日本語", "😀", "👩‍👩‍👧",
	" ", "\\ud800", "<tag> & \"quote\"", "\t", "[[link]]", "# heading\n", "́", "\x1b[0m",
}

var badFragments = []string{"\xff", "\xc3", "\xe2\x82", "\xf0\x9f\x98", "\x80\x80\x80", "\xed\xa0\x80"}

// randomText is a note of about size bytes drawn from the fragments that are
// costly or hard to cut: escapes, control characters, multi-byte characters,
// line ends and, when invalid is true, bytes that are not UTF-8.
func randomText(rng *rand.Rand, size int, invalid bool) string {
	var sb strings.Builder
	for sb.Len() < size {
		if invalid && rng.Intn(6) == 0 {
			sb.WriteString(badFragments[rng.Intn(len(badFragments))])
			continue
		}
		sb.WriteString(noteFragments[rng.Intn(len(noteFragments))])
	}
	return sb.String()
}
