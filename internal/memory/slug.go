package memory

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// MaxSlugBytes is the longest slug.
const MaxSlugBytes = 60

// maxSlugInput bounds the work on a huge title; the slug never needs more.
const maxSlugInput = 1024

// Slug turns any text into a name that is legal as a file or folder name on
// Windows, macOS and Linux.
//
// The text is folded with NFKD and lowercased. Letters and digits of any
// script are kept; accents on Latin, Greek and Cyrillic letters are removed
// and the marks of other scripts are kept; everything else (punctuation,
// symbols, emoji, control and bidi characters, separators, dots) becomes "-",
// runs are collapsed and the ends trimmed. The result is at most 60 bytes cut
// on a rune boundary and is never empty: a text with no letter or digit gives
// "untitled-" and 8 hex digits of its hash. A Windows device name (con, prn,
// aux, nul, com0-9, lpt0-9) gets a trailing "-". Slug is idempotent.
func Slug(s string) string {
	s = cutBytes(s, maxSlugInput)
	orig := s
	s = strings.ToValidUTF8(s, "-")
	s = norm.NFKD.String(s)
	s = strings.ToLower(s)
	s = norm.NFKD.String(s) // lowering can produce a decomposable character

	var b strings.Builder
	dash := false
	var prev rune // last kept base letter
	for _, r := range s {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(r)
			prev = r
		case unicode.IsMark(r):
			if b.Len() == 0 || dash {
				dash = true // a mark with no base is a separator
				continue
			}
			if foldsAccent(prev) && unicode.Is(unicode.Mn, r) {
				continue // accent on a Latin, Greek or Cyrillic letter
			}
			b.WriteRune(r)
		case unicode.Is(unicode.Cf, r):
			continue // zero-width and bidi characters vanish
		default:
			dash = true
		}
	}
	out := norm.NFC.String(b.String())
	out = cutBytes(out, MaxSlugBytes)
	out = strings.TrimRight(out, "-")
	if out == "" {
		sum := sha256.Sum256([]byte(orig))
		return "untitled-" + hex.EncodeToString(sum[:4])
	}
	if reservedWindows(out) {
		out += "-"
	}
	return out
}

// foldsAccent reports whether accents on r are dropped.
func foldsAccent(r rune) bool {
	return unicode.In(r, unicode.Latin, unicode.Greek, unicode.Cyrillic)
}

// cutBytes cuts s to at most n bytes on a rune boundary.
func cutBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// reservedWindows reports whether name (without a dot) is a Windows device
// name, which cannot be a file name there, with or without an extension.
func reservedWindows(name string) bool {
	switch name {
	case "con", "prn", "aux", "nul", "conin", "conout":
		return true
	}
	if len(name) == 4 && (strings.HasPrefix(name, "com") || strings.HasPrefix(name, "lpt")) {
		return name[3] >= '0' && name[3] <= '9'
	}
	return false
}
