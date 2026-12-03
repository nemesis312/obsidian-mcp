package search

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Limits of the analysis and of a query.
const (
	MaxQueryBytes  = 512
	MaxQueryTerms  = 16
	MaxBodyBytes   = 1 << 20
	MaxTermsPerDoc = 20000
	MaxHeadings    = 10000 // ExtractHeadings returns at most this many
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
func FieldNames(mask Field) []string {
	var out []string
	for _, f := range []struct {
		f Field
		n string
	}{{FieldTitle, "title"}, {FieldTags, "tags"}, {FieldHeadings, "headings"}, {FieldBody, "body"}} {
		if mask&f.f != 0 {
			out = append(out, f.n)
		}
	}
	return out
}

// Fields is the text of one note, split by the part that gives it weight. Body
// may be the whole file: Analyze drops a leading frontmatter block (see
// StripFrontmatter), so frontmatter text is never indexed as body.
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
	body := StripFrontmatter(f.Body)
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
	tokenize(s, func(_ piece, b []byte, t string) {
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
	tokenize(text, func(_ piece, b []byte, s string) {
		if s == "" {
			s = string(b)
		}
		emit(s)
	})
}

// tokenize is Tokenize without the allocation for a term that needs only ASCII
// lowercasing: emit gets either s (non-empty) or b, a buffer valid until emit
// returns.
func tokenize(text string, emit func(p piece, b []byte, s string)) {
	var buf [maxTermBytes]byte
	scan(text, func(p piece) {
		if p.cjk {
			emit(p, nil, p.raw)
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
					emit(p, nil, raw)
					return
				}
				for i := 0; i < len(raw); i++ {
					c := raw[i]
					if 'A' <= c && c <= 'Z' {
						c += 'a' - 'A'
					}
					buf[i] = c
				}
				emit(p, buf[:len(raw)], "")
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
		emit(p, nil, t)
	})
}

// StripFrontmatter returns s without a leading frontmatter block: a first line
// that is "---" (a leading BOM, CRLF and surrounding spaces are tolerated), then
// any lines, then a closing line "---". It follows markdown.ParseFrontmatter:
// the file needs at least three lines, and a block that is never closed is not
// frontmatter, so s is returned unchanged. The cost is linear and nothing is
// copied.
func StripFrontmatter(s string) string {
	t := strings.TrimPrefix(s, "\uFEFF")
	nl := strings.IndexByte(t, '\n')
	if nl < 0 || strings.TrimSpace(t[:nl]) != "---" {
		return s
	}
	pos := nl + 1
	for line := 1; pos <= len(t); line++ {
		end := strings.IndexByte(t[pos:], '\n')
		last := end < 0
		if last {
			end = len(t) - pos
		}
		if strings.TrimSpace(t[pos:pos+end]) == "---" {
			if last {
				if line == 1 {
					return s // two lines only: not frontmatter
				}
				return ""
			}
			return t[pos+end+1:]
		}
		if last {
			break
		}
		pos += end + 1
	}
	return s
}

// ExtractHeadings returns the text of the ATX headings of body, outside fenced
// code, as sub-strings of body. Input past MaxBodyBytes is ignored and at most
// MaxHeadings headings are returned, which bounds the result. It is one
// linear pass that allocates only the result: it tracks fences line by line and
// never builds a masked copy of the note (markdown.MaskCode costs about 90x the
// input on a hostile note), and it does not use markdown.Headings, whose
// section-end scan is quadratic with 100,000 headings.
func ExtractHeadings(body string) []string {
	if len(body) > MaxBodyBytes {
		body = cutBody(body)
		if nl := strings.LastIndexByte(body, '\n'); nl >= 0 {
			body = body[:nl]
		}
	}
	var out []string
	var fenceChar byte
	fenceLen := 0
	for pos := 0; pos < len(body); {
		end := strings.IndexByte(body[pos:], '\n')
		if end < 0 {
			end = len(body)
		} else {
			end += pos
		}
		line := body[pos:end]
		pos = end + 1
		stripped := strings.TrimLeft(line, " ")
		indent := len(line) - len(stripped)
		trimmed := strings.TrimRight(stripped, "\r")
		if fenceLen > 0 {
			if indent < 4 && closesFence(trimmed, fenceChar, fenceLen) {
				fenceLen = 0
			}
			continue
		}
		if c, n := opensFence(trimmed); indent < 4 && n >= 3 {
			fenceChar, fenceLen = c, n
			continue
		}
		if h, ok := atxHeading(line); ok {
			out = append(out, h)
			if len(out) == MaxHeadings {
				break
			}
		}
	}
	return out
}

// opensFence reports the fence character and length when s opens a fenced block.
func opensFence(s string) (byte, int) {
	if s == "" || (s[0] != '`' && s[0] != '~') {
		return 0, 0
	}
	c := s[0]
	n := 0
	for n < len(s) && s[n] == c {
		n++
	}
	if c == '`' && strings.Contains(s[n:], "`") {
		return 0, 0 // a backtick info string cannot hold a backtick: inline code
	}
	return c, n
}

func closesFence(s string, c byte, minLen int) bool {
	n := 0
	for n < len(s) && s[n] == c {
		n++
	}
	return n >= minLen && strings.TrimSpace(s[n:]) == ""
}

// atxHeading reports the heading text of one line.
func atxHeading(line string) (string, bool) {
	i := 0
	for i < len(line) && line[i] == ' ' {
		i++
	}
	if i > 3 {
		return "", false
	}
	j := i
	for j < len(line) && line[j] == '#' {
		j++
	}
	if n := j - i; n < 1 || n > 6 {
		return "", false
	}
	if j < len(line) && line[j] != ' ' && line[j] != '\t' && line[j] != '\r' {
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

// ParseQuery tokenizes q with the same rules as the documents, except that a
// camelCase word contributes only its parts: documents index a compound whole
// and as parts, so "refreshToken" finds both a note that spells it so and one
// that writes "refresh token", under any and all, and uses fewer term slots. A query over
// MaxQueryBytes is cut at a word boundary (see cutQuery) and keeps at most MaxQueryTerms
// distinct terms. There are no operators, quotes or wildcards.
func ParseQuery(q string, all bool) (Query, QueryInfo) {
	var info QueryInfo
	if len(q) > MaxQueryBytes {
		q = cutQuery(q)
		info.Truncated = true
	}
	out := Query{All: all}
	seen := make(map[string]struct{}, MaxQueryTerms)
	tokenizeQuery(q, func(t string) {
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

// cutQuery cuts q, which is over MaxQueryBytes, to at most MaxQueryBytes bytes
// without leaving half a word: the cut is at the last place before the limit
// where a word ends (whitespace, punctuation, or next to a character of a
// script written without spaces, where each character is a term). A cut that
// would fall inside a word drops that partial word, so "token token token ..."
// never ends in "to". A query that is one unbroken word longer than the limit
// is cut to nothing.
func cutQuery(q string) string {
	n := MaxQueryBytes
	for n > 0 && !utf8.RuneStart(q[n]) {
		n--
	}
	next, _ := utf8.DecodeRuneInString(q[n:])
	if !isWordRune(next) {
		return q[:n] // the word before the cut ends exactly there
	}
	for i := n; i > 0; {
		r, size := utf8.DecodeLastRuneInString(q[:i])
		if !isWordRune(r) || isSpacelessScript(r) || isSpacelessScript(next) {
			return q[:i]
		}
		next = r
		i -= size
	}
	return ""
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r)
}

// isSpacelessScript reports a character of a script written without spaces
// between words, which the tokenizer takes one character at a time.
func isSpacelessScript(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana)
}

// tokenizeQuery is Tokenize for a query: a camelCase word emits its parts, or
// itself when none of its parts survives the term rules.
func tokenizeQuery(text string, emit func(term string)) {
	var pend string
	pendStart, havePend, partSeen := 0, false, false
	settle := func() {
		if havePend && !partSeen {
			emit(pend)
		}
		havePend = false
	}
	tokenize(text, func(p piece, b []byte, s string) {
		if s == "" {
			s = string(b)
		}
		if havePend && !(p.start == pendStart && !p.compound) {
			settle()
		}
		switch {
		case p.compound:
			pend, pendStart, havePend, partSeen = s, p.start, true, false
		case havePend: // a part of the pending word
			partSeen = true
			emit(s)
		default:
			emit(s)
		}
	})
	settle()
}
