package search

import (
	"strings"
	"unicode/utf8"

	"github.com/nemesis312/obsidian-mcp/internal/markdown"
)

// Limits of the analysis and of a query.
const (
	MaxQueryBytes  = 512
	MaxQueryTerms  = 16
	MaxBodyBytes   = 1 << 20
	MaxTermsPerDoc = 20000
)

// Field names a part of a note. The values are bit flags, so a set of fields
// is a uint8 mask.
type Field uint8

const (
	FieldTitle Field = 1 << iota // title, file name and aliases
	FieldTags
	FieldHeadings
	FieldBody
)

const (
	weightTitle    = 5
	weightTags     = 3
	weightHeadings = 2
	weightBody     = 1
)

// FieldNames returns the names ("title", "tags", "headings", "body") of the
// fields in mask, in that order.
func FieldNames(mask uint8) []string {
	var out []string
	for _, f := range []struct {
		f Field
		n string
	}{{FieldTitle, "title"}, {FieldTags, "tags"}, {FieldHeadings, "headings"}, {FieldBody, "body"}} {
		if mask&uint8(f.f) != 0 {
			out = append(out, f.n)
		}
	}
	return out
}

// Fields is the text of one note, split by the part that gives it weight.
type Fields struct {
	Title    string
	Aliases  []string
	Tags     []string
	Headings []string
	Body     string
}

type termEntry struct {
	term string
	tf   uint16
	mask uint8
}

// Prepared is the analyzed form of a note: weighted term frequencies, the
// fields each term was found in and the token count. Only Analyze builds one.
type Prepared struct {
	terms  []termEntry
	length uint32
	// Partial is true when a cap cut the note: the body was longer than
	// MaxBodyBytes or it held more than MaxTermsPerDoc distinct terms.
	Partial bool
}

// Terms returns the number of distinct terms of p.
func (p Prepared) Terms() int { return len(p.terms) }

// Analyze tokenizes f and applies the per-document caps. It is pure and can
// run outside any lock.
func Analyze(f Fields) Prepared {
	a := analyzer{idx: make(map[string]int, 128)}
	a.text(f.Title, weightTitle, FieldTitle)
	for _, s := range f.Aliases {
		a.text(s, weightTitle, FieldTitle)
	}
	for _, s := range f.Tags {
		a.text(s, weightTags, FieldTags)
	}
	for _, s := range f.Headings {
		a.text(s, weightHeadings, FieldHeadings)
	}
	body := f.Body
	if len(body) > MaxBodyBytes {
		body = cutBody(body)
		a.partial = true
	}
	a.text(body, weightBody, FieldBody)
	return Prepared{terms: a.ents, length: a.length, Partial: a.partial}
}

// cutBody cuts s to MaxBodyBytes on a rune boundary.
func cutBody(s string) string {
	n := MaxBodyBytes
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

type analyzer struct {
	idx     map[string]int
	ents    []termEntry
	tf      []uint32
	length  uint32
	partial bool
}

func (a *analyzer) text(s string, weight uint32, f Field) {
	if s == "" {
		return
	}
	tokenize(s, func(b []byte, t string) {
		a.length++
		var i int
		var ok bool
		if t != "" {
			i, ok = a.idx[t]
		} else {
			i, ok = a.idx[string(b)] // no allocation: a lookup key
		}
		if !ok {
			if len(a.ents) >= MaxTermsPerDoc {
				a.partial = true
				return
			}
			// t may be a sub-slice of s: copy it so the note text is not retained.
			if t != "" {
				t = strings.Clone(t)
			} else {
				t = string(b)
			}
			i = len(a.ents)
			a.idx[t] = i
			a.ents = append(a.ents, termEntry{term: t})
			a.tf = append(a.tf, 0)
		}
		a.tf[i] += weight
		a.ents[i].mask |= uint8(f)
		if a.tf[i] > 0xFFFF {
			a.tf[i] = 0xFFFF
		}
		a.ents[i].tf = uint16(a.tf[i])
	})
}

// Tokenize calls emit for every term of text, in order. A term is a run of
// letters and digits; combining marks continue it and are dropped. Terms are
// lowercased and have diacritics removed (see Fold). A camelCase word is
// emitted whole and then as its parts. Each Han, Hiragana and Katakana letter
// is one term. Terms shorter than 2 runes are dropped (not CJK). A raw run over
// 256 bytes is dropped before any folding, and a term over 64 bytes is dropped.
// A term may share memory with text.
func Tokenize(text string, emit func(term string)) {
	tokenize(text, func(b []byte, s string) {
		if s == "" {
			s = string(b)
		}
		emit(s)
	})
}

// tokenize is Tokenize without the allocation for a term that needs only ASCII
// lowercasing: emit gets either s (non-empty) or b, a buffer valid until emit
// returns.
func tokenize(text string, emit func(b []byte, s string)) {
	var buf [maxTermBytes]byte
	scan(text, func(p piece) {
		if p.cjk {
			emit(nil, p.raw)
			return
		}
		raw := p.raw
		if len(raw) < 2 {
			if len(raw) == 1 || raw == "" {
				return
			}
		}
		if len(raw) <= maxTermBytes {
			upper, ascii := false, true
			for i := 0; i < len(raw); i++ {
				c := raw[i]
				if c >= utf8.RuneSelf {
					ascii = false
					break
				}
				if 'A' <= c && c <= 'Z' {
					upper = true
				}
			}
			if ascii {
				if !upper {
					emit(nil, raw)
					return
				}
				for i := 0; i < len(raw); i++ {
					c := raw[i]
					if 'A' <= c && c <= 'Z' {
						c += 'a' - 'A'
					}
					buf[i] = c
				}
				emit(buf[:len(raw)], "")
				return
			}
		}
		t := Fold(raw)
		if len(t) < 2 || len(t) > maxTermBytes {
			return
		}
		if t[0] >= utf8.RuneSelf && utf8.RuneCountInString(t) < 2 {
			return
		}
		emit(nil, t)
	})
}

// ExtractHeadings returns the text of the ATX headings of body, outside fenced
// code. It is a linear scan: markdown.Headings finds section ends in quadratic
// time, which a note with 100,000 headings would turn into a stall.
func ExtractHeadings(body string) []string {
	masked := markdown.MaskCode(body)
	var out []string
	for pos := 0; pos < len(body); {
		end := strings.IndexByte(body[pos:], '\n')
		if end < 0 {
			end = len(body)
		} else {
			end += pos
		}
		if h, ok := atxHeading(masked[pos:end], body[pos:end]); ok {
			out = append(out, h)
		}
		pos = end + 1
	}
	return out
}

// atxHeading reports the heading text of one line. masked decides whether the
// line is a heading (code is blanked); line supplies the text.
func atxHeading(masked, line string) (string, bool) {
	i := 0
	for i < len(masked) && masked[i] == ' ' {
		i++
	}
	if i > 3 {
		return "", false
	}
	j := i
	for j < len(masked) && masked[j] == '#' {
		j++
	}
	if n := j - i; n < 1 || n > 6 {
		return "", false
	}
	if j < len(masked) && masked[j] != ' ' && masked[j] != '\t' && masked[j] != '\r' {
		return "", false
	}
	text := strings.TrimRight(line[j:], " \t\r")
	if t := strings.TrimRight(text, "#"); len(t) < len(text) && (t == "" || t[len(t)-1] == ' ' || t[len(t)-1] == '\t') {
		text = strings.TrimRight(t, " \t")
	}
	text = strings.TrimLeft(text, " \t")
	return text, text != ""
}

// Query is a parsed search query: distinct folded terms, at most MaxQueryTerms.
type Query struct {
	Terms []string
	All   bool // every term must match; otherwise any term
}

// QueryInfo reports what ParseQuery left out.
type QueryInfo struct {
	Dropped   int  // distinct terms past MaxQueryTerms
	Truncated bool // the query was longer than MaxQueryBytes and was cut
}

// ParseQuery tokenizes q with the same rules as the documents. A query over
// MaxQueryBytes is cut on a rune boundary and keeps at most MaxQueryTerms
// distinct terms. There are no operators, quotes or wildcards.
func ParseQuery(q string, all bool) (Query, QueryInfo) {
	var info QueryInfo
	if len(q) > MaxQueryBytes {
		n := MaxQueryBytes
		for n > 0 && !utf8.RuneStart(q[n]) {
			n--
		}
		q = q[:n]
		info.Truncated = true
	}
	out := Query{All: all}
	seen := make(map[string]struct{}, MaxQueryTerms)
	Tokenize(q, func(t string) {
		if _, dup := seen[t]; dup {
			return
		}
		seen[t] = struct{}{}
		if len(out.Terms) < MaxQueryTerms {
			out.Terms = append(out.Terms, t)
		} else {
			info.Dropped++
		}
	})
	return out, info
}
