package vault

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxErrText is the most bytes of caller input or note-derived text that an
// error message or a note of a result carries.
const MaxErrText = 200

// errText makes s safe to put in an error message or a note: at most
// MaxErrText bytes (cut on a rune boundary, with "…" when it was cut), with
// every control character, newline, format character (bidi overrides,
// zero-width, tag characters) and invalid UTF-8 byte written as an escape
// (\n, \x1b, ‮), so the text can neither flood a response nor carry a
// terminal sequence. The cost is O(MaxErrText), however long s is.
func errText(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		if b.Len() >= MaxErrText {
			b.WriteString("…")
			break
		}
		r, w := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && w == 1:
			fmt.Fprintf(&b, `\x%02x`, s[i])
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == 0x2028 || r == 0x2029 || r == 0x061C || r == 0x180E:
			if r < 0x100 {
				fmt.Fprintf(&b, `\x%02x`, r)
			} else {
				fmt.Fprintf(&b, `\u%04x`, r)
			}
		default:
			b.WriteString(s[i : i+w])
		}
		i += w
	}
	return b.String()
}

// quoted is errText between double quotes, for a name in a sentence.
func quoted(s string) string { return `"` + errText(s) + `"` }

// errTexts maps errText over a list.
func errTexts(list []string) []string {
	out := make([]string, len(list))
	for i, s := range list {
		out[i] = errText(s)
	}
	return out
}
