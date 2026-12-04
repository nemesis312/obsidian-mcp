package index

import (
	"path"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
	"github.com/nemesis312/obsidian-mcp/v2/internal/search"
)

const (
	summaryBytes = 200
	// The caps below are at least the ones internal/memory writes with
	// (MaxTitleBytes 300, MaxFieldBytes 200, MaxIDBytes 128), so a value the
	// memory package accepted is never cut here and a lookup with the same
	// text finds it. Raise them together.
	maxTitleBytes = 300 // Meta.Title
	maxKeyBytes   = 200 // Meta.Project, Type, Status and Outcome
	maxIDBytes    = 128 // Meta.ID (a memory id is 1 to 128 bytes)
	// maxCorrectionBytes caps Meta.Correction.
	maxCorrectionBytes = 500
	maxAliases         = 100
	maxAliasBytes      = 256
	// MaxReadBytes is the most the index reads of one note when its source is
	// a BoundedSource. A longer note is indexed from its first MaxReadBytes
	// and flagged Partial.
	MaxReadBytes = 8 << 20
)

// Meta is what the index keeps about a note besides its links. The note's body
// is not kept: callers that need text read the file.
type Meta struct {
	// Title is the frontmatter title, else the first H1 outside code, else the
	// file name without ".md", cleaned (see below) and cut to 300 bytes.
	Title string
	// Summary is the start of the body: the first 200 bytes of the text left
	// once the frontmatter, the headings and the blank lines are skipped, cleaned.
	Summary string
	// Project, Type and Status are the frontmatter's values, cleaned and cut
	// to 200 bytes. A string is trimmed; an integer, a float, a boolean or a
	// timestamp is the text the YAML source writes (007 stays 007, 1e3 stays
	// 1e3, 2026-12-01 stays 2026-12-01); a list, a map and null are empty.
	Project, Type, Status string
	// ID is the frontmatter "id" (a memory's identity), cleaned and cut to 128
	// bytes. Outcome is the frontmatter "outcome" (useful, corrected,
	// dead_end), cleaned and cut to 200 bytes. Correction is the frontmatter
	// "correction", cleaned and cut to 500 bytes (the length of a lesson line).
	// A number, a boolean or a date is its source text; a list, a map and null
	// are empty, as for Project.
	ID, Outcome, Correction string
	// Memory is true when the note has both a project and a type: such a note
	// is a memory wherever it is filed.
	Memory bool
	// Tags are the note's distinct tags, frontmatter first (markdown.NoteTags),
	// at most markdown.MaxNoteTags of them and only those the vault-wide tag
	// cap (MaxIndexedTags) still had room for. The slice is the caller's copy.
	Tags []string
	// Updated is the frontmatter "updated" value: the time YAML makes of a
	// timestamp, or a string in RFC 3339, in "2006-01-02T15:04[:05]" or
	// "2006-01-02 15:04[:05]" without a zone (taken as UTC), or in
	// "2006-01-02" (UTC). Anything else, or no value, is the zero time and the
	// note's date is its file modification time.
	Updated time.Time
	// Partial is true when the note is indexed in part: it was longer than
	// MaxReadBytes, or a cap cut its text, its terms or its tags.
	Partial bool
	//
	// "Cleaned" text (Title, Summary, Project, Type, Status, ID, Outcome,
	// Correction) has every run of Unicode white space, including NBSP,
	// U+0085, U+2028 and U+2029, turned into one space, and every control
	// character (C0, DEL, C1, so the ESC byte of a terminal sequence), every
	// Unicode format character (category Cf: zero-width, bidi, soft hyphen,
	// U+FEFF), U+061C, U+180E and invalid UTF-8 removed, so a note cannot put
	// escapes or hidden text in a result. This is the rule of internal/memory's
	// cleanLine, so an identity it writes is the one the index reads.
}

// metaKeys holds the folded forms the filters compare, computed once.
type metaKeys struct {
	path, project, typ, status string
	// id and outcome are the folded ID and Outcome. triple is project, type
	// and title folded and joined, set only for a memory with no ID (the
	// notes ByTriple finds).
	id, outcome, triple string
}

// BoundedSource is a Source that can read the start of a note. The index uses
// it, when the source has it, to read at most MaxReadBytes of any note.
type BoundedSource interface {
	// ReadNoteHead returns at most max bytes of the note, cut on a rune
	// boundary, and whether the note was longer.
	ReadNoteHead(path string, max int) (content string, partial bool, err error)
}

// prepareHook, when set by a test, runs at the start of every prepare, so a
// test can park a Refresh inside it and look at the index.
var prepareHook func()

// prepare parses a note outside the index lock: its links (parse), its
// metadata and its search document. readPartial says the source cut content.
func prepare(p, content string, readPartial bool) *entry {
	if prepareHook != nil {
		prepareHook()
	}
	e := parse(p, content)
	body := search.StripFrontmatter(content)
	scan := body
	partial := readPartial || e.refsCut
	if len(scan) > search.MaxBodyBytes {
		partial = true
		n := search.MaxBodyBytes
		for n > 0 && !utf8.RuneStart(scan[n]) {
			n--
		}
		scan = scan[:n]
	}
	fm := e.Frontmatter
	name := cleanText(fileTitle(p), maxTitleBytes)

	m := Meta{
		Project: fmField(e, "project", maxKeyBytes),
		Type:    fmField(e, "type", maxKeyBytes),
		Status:  fmField(e, "status", maxKeyBytes),
		Updated: parseUpdated(fm["updated"]),

		ID:         fmField(e, "id", maxIDBytes),
		Outcome:    fmField(e, "outcome", maxKeyBytes),
		Correction: fmField(e, "correction", maxCorrectionBytes),
	}
	m.Memory = m.Project != "" && m.Type != ""
	m.Title = fmField(e, "title", maxTitleBytes)
	if m.Title == "" {
		m.Title = cleanText(firstH1(scan), maxTitleBytes)
	}
	if m.Title == "" {
		m.Title = name
	}
	m.Summary = summaryOf(scan)
	tags, tagsCut := markdown.NoteTags(scan, fm)
	m.Tags = tags
	if tagsCut {
		partial = true
	}

	titleText := m.Title
	if m.Title != name {
		titleText += " " + name
	}
	prep := search.Analyze(search.Fields{
		Title:    titleText,
		Aliases:  aliasesOf(fm),
		Tags:     m.Tags,
		Headings: search.ExtractHeadings(scan),
		Body:     content,
	})
	if partial {
		prep.Partial = true
	}
	m.Partial = prep.Partial
	e.fmSrc = nil // the YAML nodes are not kept
	e.meta = m
	e.keys = newMetaKeys(p, m)
	e.prep = prep
	return e
}

func newMetaKeys(p string, m Meta) metaKeys {
	k := metaKeys{
		path: markdown.Key(p), project: markdown.Key(m.Project), typ: markdown.Key(m.Type), status: markdown.Key(m.Status),
		id: markdown.Key(m.ID), outcome: markdown.Key(m.Outcome),
	}
	if m.Memory && m.ID == "" {
		k.triple = tripleKey(k.project, k.typ, markdown.Key(m.Title))
	}
	return k
}

// tripleKey joins a folded project, type and title. A NUL cannot occur in
// them (cleanText drops control characters), so no two triples share a key.
func tripleKey(project, typ, title string) string {
	return project + "\x00" + typ + "\x00" + title
}

// fileTitle is the file name of p without a ".md" extension of any case.
func fileTitle(p string) string {
	b := path.Base(p)
	if len(b) > 3 && strings.EqualFold(b[len(b)-3:], ".md") {
		return b[:len(b)-3]
	}
	return b
}

// fmField returns the cleaned text of the note's frontmatter value of key, at
// most max bytes. A scalar is read from the YAML source (so an unquoted
// 2026-12-01, 007, 1e3, 0x1F or 12345678901234567890123 is exactly what was
// written); anything the source cannot give falls back to fmString.
func fmField(e *entry, key string, max int) string {
	if t, ok := e.fmSrc.ScalarText(key); ok {
		return cleanText(t, max)
	}
	return fmString(e.Frontmatter, key, max)
}

// fmString returns the cleaned text of key's value, at most max bytes: a
// string, or the text of an integer, a float or a boolean. Any other value is "".
func fmString(fm map[string]any, key string, max int) string {
	var s string
	switch v := fm[key].(type) {
	case string:
		s = v
	case int:
		s = strconv.Itoa(v)
	case int64:
		s = strconv.FormatInt(v, 10)
	case uint64:
		s = strconv.FormatUint(v, 10)
	case float64:
		s = strconv.FormatFloat(v, 'g', -1, 64)
	case bool:
		s = strconv.FormatBool(v)
	}
	return cleanText(s, max)
}

// cleanText returns s with every run of white space turned into one space,
// control, zero-width and bidi characters and invalid UTF-8 dropped, and the
// ends trimmed, cut to at most max bytes on a rune boundary. It always returns
// a new string, so a note's text is never retained.
func cleanText(s string, max int) string {
	var b strings.Builder
	pending := false
	for _, r := range s {
		switch {
		case r == utf8.RuneError || dropRune(r):
			continue
		case unicode.IsSpace(r):
			pending = b.Len() > 0
			continue
		}
		need := utf8.RuneLen(r)
		if pending {
			need++
		}
		if b.Len()+need > max {
			break
		}
		if pending {
			b.WriteByte(' ')
			pending = false
		}
		b.WriteRune(r)
	}
	return b.String()
}

// dropRune reports whether r is a control or format character that never
// belongs in a one-line field. It is internal/memory's dropRune: every control
// and every Unicode Cf character (soft hyphen, zero-width, bidi, BOM), plus
// U+061C and U+180E. White space is not dropped here; cleanText folds it.
func dropRune(r rune) bool {
	if unicode.IsSpace(r) {
		return false
	}
	return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == 0x061C || r == 0x180E
}

// aliasesOf returns the note's frontmatter aliases ("aliases" or "alias", a
// string or a list of strings), at most maxAliases of at most maxAliasBytes.
func aliasesOf(fm map[string]any) []string {
	var out []string
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || len(out) >= maxAliases {
			return
		}
		if len(s) > maxAliasBytes {
			n := maxAliasBytes
			for n > 0 && !utf8.RuneStart(s[n]) {
				n--
			}
			s = s[:n]
		}
		out = append(out, s)
	}
	for _, key := range []string{"aliases", "alias"} {
		switch v := fm[key].(type) {
		case string:
			add(v)
		case []any:
			for _, x := range v {
				if s, ok := x.(string); ok {
					add(s)
				}
			}
		}
	}
	return out
}

// Date layouts of frontmatter "updated" and of a filter bound.
const dateOnly = "2006-01-02"

// parseUpdated reads a frontmatter "updated" value: the time.Time YAML makes of
// a timestamp, or a string in RFC 3339 or "2006-01-02" (UTC). Anything else is
// the zero time.
func parseUpdated(v any) time.Time {
	switch x := v.(type) {
	case time.Time:
		return x
	case string:
		return parseTime(strings.TrimSpace(x))
	}
	return time.Time{}
}

// timeLayouts are the forms of an "updated" string, tried in order. The ones
// without a zone are UTC.
var timeLayouts = []string{
	time.RFC3339,
	"2006-01-02T15:04:05",
	"2006-01-02T15:04",
	"2006-01-02 15:04:05",
	"2006-01-02 15:04",
	dateOnly,
}

func parseTime(s string) time.Time {
	for _, l := range timeLayouts {
		if t, err := time.Parse(l, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

// firstH1 returns the text of the first level-1 ATX heading of body outside
// fenced code, or "". It is one linear pass that allocates nothing but the
// result.
func firstH1(body string) string {
	var fenceChar byte
	fenceLen := 0
	for pos := 0; pos < len(body); {
		end := strings.IndexByte(body[pos:], '\n')
		if end < 0 {
			end = len(body)
		} else {
			end += pos
		}
		line := strings.TrimRight(body[pos:end], "\r")
		pos = end + 1
		stripped := strings.TrimLeft(line, " ")
		indent := len(line) - len(stripped)
		if indent >= 4 {
			continue
		}
		if fenceLen > 0 {
			if c, n := fenceRun(stripped); c == fenceChar && n >= fenceLen && strings.TrimLeft(stripped[n:], " \t") == "" {
				fenceLen = 0
			}
			continue
		}
		if c, n := fenceRun(stripped); n >= 3 {
			fenceChar, fenceLen = c, n
			continue
		}
		if t, ok := h1Text(stripped); ok {
			return t
		}
	}
	return ""
}

// fenceRun returns the fence character and the length of the run of it that
// starts s, or 0 when s does not start with a backtick or tilde.
func fenceRun(s string) (byte, int) {
	if s == "" || (s[0] != '`' && s[0] != '~') {
		return 0, 0
	}
	n := 1
	for n < len(s) && s[n] == s[0] {
		n++
	}
	return s[0], n
}

// h1Text returns the text of an ATX level-1 heading line (already left
// trimmed), without its closing hashes.
func h1Text(s string) (string, bool) {
	if s == "" || s[0] != '#' || (len(s) > 1 && s[1] != ' ' && s[1] != '\t') {
		return "", false
	}
	t := strings.TrimSpace(s[1:])
	if i := strings.TrimRight(t, "#"); len(i) < len(t) && (i == "" || i[len(i)-1] == ' ' || i[len(i)-1] == '\t') {
		t = strings.TrimSpace(i)
	}
	return t, t != ""
}

// summaryOf returns the cleaned first summaryBytes bytes of the text of body
// once its heading and blank lines are skipped. body has no frontmatter.
func summaryOf(body string) string {
	var raw strings.Builder
	for pos := 0; pos < len(body) && raw.Len() < 4*summaryBytes; {
		end := strings.IndexByte(body[pos:], '\n')
		if end < 0 {
			end = len(body)
		} else {
			end += pos
		}
		line := strings.TrimSpace(body[pos:end])
		pos = end + 1
		if line == "" || line[0] == '#' && isHeadingLine(line) {
			continue
		}
		raw.WriteString(line[:min(len(line), 4*summaryBytes)]) // a cut inside a rune is dropped by cleanText
		raw.WriteByte(' ')
	}
	return cleanText(raw.String(), summaryBytes)
}

// isHeadingLine reports whether a trimmed line starting with '#' is an ATX
// heading: 1 to 6 hashes, then a space, a tab or the end of the line.
func isHeadingLine(s string) bool {
	n := 0
	for n < len(s) && s[n] == '#' {
		n++
	}
	return n <= 6 && (n == len(s) || s[n] == ' ' || s[n] == '\t')
}
