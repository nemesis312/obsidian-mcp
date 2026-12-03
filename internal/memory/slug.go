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
// script are kept. Only diacritics (nonspacing marks) on Latin and Greek
// letters are removed; Cyrillic keeps its marks, so "й" and "и" stay distinct
// letters, and so do the marks of every other script. Everything else
// (punctuation, symbols, emoji, control, bidi and variation-selector
// characters, separators, dots) becomes "-" or vanishes, runs are collapsed
// and the ends trimmed. The result is at most 60 bytes cut on a rune
// boundary and is never empty: a text with no letter or digit gives
// "untitled-" and 8 hex digits of the hash of its NFC form. A Windows device
// name (con, prn, aux, nul, com0-9, lpt0-9) gets a trailing "-". Slug is
// idempotent, and equal for the NFC and the NFD form of a text.
//
// The slug does not identify the text: "Cafe" and "Café" share one, and so
// do "C" and "C++". SlugLossy says when that can happen.
func Slug(s string) string {
	out, _ := slugInfo(s)
	return out
}

// SlugLossy reports whether Slug(s) lost information, so that another text
// can have the same slug: the text was cut (at 60 bytes of slug), a symbol
// was dropped ("C++", "C#", an emoji), an accent or a compatibility form was
// folded ("año", "x²", "ﬁ", full-width letters), a zero-width character or an
// invalid byte was dropped, or the name is a Windows device name. Plain
// punctuation and white space between words ("Hello, World!") is not a loss.
func SlugLossy(s string) bool {
	_, lossy := slugInfo(s)
	return lossy
}

// slugInfo is Slug and whether it lost information (see SlugLossy).
func slugInfo(s string) (string, bool) {
	lossy := len(s) > maxSlugInput
	s = cutBytes(s, maxSlugInput)
	orig := s
	if !utf8.ValidString(s) {
		lossy = true
		s = strings.ToValidUTF8(s, "-")
	}
	d := norm.NFD.String(s)
	s = norm.NFKD.String(s)
	if d != s {
		lossy = true // a compatibility form (x², ﬁ, full width) was folded
	}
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
		case isVariationSelector(r):
			continue
		case unicode.IsMark(r):
			if b.Len() == 0 || dash {
				dash = true // a mark with no base is a separator
				lossy = true
				continue
			}
			if foldsAccent(prev) && unicode.Is(unicode.Mn, r) {
				lossy = true
				continue // accent on a Latin or Greek letter
			}
			b.WriteRune(r)
		case unicode.Is(unicode.Cf, r):
			lossy = true
			continue // zero-width and bidi characters vanish
		default:
			dash = true
			if !benignSeparator(r) {
				lossy = true
			}
		}
	}
	out := norm.NFC.String(b.String())
	if len(out) > MaxSlugBytes {
		lossy = true
		out = cutBytes(out, MaxSlugBytes)
	}
	out = strings.TrimRight(out, "-")
	if out == "" {
		sum := sha256.Sum256([]byte(norm.NFC.String(orig)))
		return "untitled-" + hex.EncodeToString(sum[:4]), true
	}
	if reservedWindows(out) {
		out += "-"
		lossy = true
	}
	return out, lossy
}

// isVariationSelector reports whether r is a variation selector, which only
// picks a glyph and carries no text.
func isVariationSelector(r rune) bool {
	return (r >= 0xFE00 && r <= 0xFE0F) || (r >= 0x180B && r <= 0x180D) || (r >= 0xE0100 && r <= 0xE01EF)
}

// benignSeparator reports whether a dropped r is plain word punctuation or
// white space, which does not make a slug lossy. Symbols such as "+", "#",
// "&", "%", "@", currency signs and emoji do.
func benignSeparator(r rune) bool {
	switch {
	case unicode.IsSpace(r):
		return true
	case unicode.In(r, unicode.Pd, unicode.Pc, unicode.Ps, unicode.Pe, unicode.Pi, unicode.Pf):
		return true
	case r < 0x80:
		return strings.ContainsRune(".,:;!?'\"/\\", r)
	}
	return strings.ContainsRune("\u00bf\u00a1\u00b7\u2026\u3001\u3002\uff0c\uff1b\uff1a\uff01\uff1f", r)
}

// foldsAccent reports whether accents on r are dropped: Latin and Greek
// only. Cyrillic marks are part of the letter (й is not и).
func foldsAccent(r rune) bool {
	return unicode.In(r, unicode.Latin, unicode.Greek)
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
