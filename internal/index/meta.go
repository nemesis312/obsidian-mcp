package index

import (
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nemesis312/obsidian-mcp/internal/markdown"
	"github.com/nemesis312/obsidian-mcp/internal/search"
)

const (
	summaryBytes  = 200
	maxAliases    = 100
	maxAliasBytes = 256
	// MaxReadBytes is the most the index reads of one note when its source is
	// a BoundedSource. A longer note is indexed from its first MaxReadBytes
	// and flagged Partial.
	MaxReadBytes = 8 << 20
)

// Meta is what the index keeps about a note besides its links. The note's body
// is not kept: callers that need text read the file.
type Meta struct {
	// Title is the frontmatter title, else the first H1 outside code, else the
	// file name without ".md".
	Title string
	// Summary is the start of the body: the first 200 bytes of the text left
	// once the frontmatter, the headings and the blank lines are skipped, with
	// each run of whitespace collapsed to one space.
	Summary string
	// Project, Type and Status are the frontmatter's string values, trimmed.
	Project, Type, Status string
	// Tags are the note's distinct tags, frontmatter first (markdown.NoteTags).
	Tags []string
	// Updated is the frontmatter "updated" value, zero when it is missing or
	// not a date.
	Updated time.Time
	// Partial is true when the note is indexed in part: it was longer than
	// MaxReadBytes, or a cap cut its text, its terms or its tags.
	Partial bool
}

// metaKeys holds the folded forms the filters compare, computed once.
type metaKeys struct {
	path, project, typ, status string
	tags                       []string
}

// BoundedSource is a Source that can read the start of a note. The index uses
// it, when the source has it, to read at most MaxReadBytes of any note.
type BoundedSource interface {
	// ReadNoteHead returns at most max bytes of the note, cut on a rune
	// boundary, and whether the note was longer.
	ReadNoteHead(path string, max int) (content string, partial bool, err error)
}

// prepare parses a note outside the index lock: its links (parse), its
// metadata and its search document. readPartial says the source cut content.
func prepare(p, content string, readPartial bool) *entry {
	e := parse(p, content)
	body := search.StripFrontmatter(content)
	scan := body
	partial := readPartial
	if len(scan) > search.MaxBodyBytes {
		partial = true
		n := search.MaxBodyBytes
		for n > 0 && !utf8.RuneStart(scan[n]) {
			n--
		}
		scan = scan[:n]
	}
	fm := e.Frontmatter
	name := fileTitle(p)

	m := Meta{
		Project: fmString(fm, "project"),
		Type:    fmString(fm, "type"),
		Status:  fmString(fm, "status"),
		Updated: parseUpdated(fm["updated"]),
	}
	m.Title = fmString(fm, "title")
	if m.Title == "" {
		m.Title = firstH1(scan)
	}
	if m.Title == "" {
		m.Title = name
	}
	m.Summary = summaryOf(scan)
	m.Tags = markdown.NoteTags(scan, fm)
	if len(m.Tags) >= markdown.MaxNoteTags {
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
	e.meta = m
	e.keys = newMetaKeys(p, m)
	e.prep = prep
	return e
}

func newMetaKeys(p string, m Meta) metaKeys {
	k := metaKeys{path: markdown.Key(p), project: markdown.Key(m.Project), typ: markdown.Key(m.Type), status: markdown.Key(m.Status)}
	if len(m.Tags) > 0 {
		k.tags = make([]string, len(m.Tags))
		for i, t := range m.Tags {
			k.tags[i] = markdown.Key(t)
		}
	}
	return k
}

// fileTitle is the file name of p without a ".md" extension of any case.
func fileTitle(p string) string {
	b := path.Base(p)
	if len(b) > 3 && strings.EqualFold(b[len(b)-3:], ".md") {
		return b[:len(b)-3]
	}
	return b
}

// fmString returns the trimmed string value of key, or "" for any other type.
func fmString(fm map[string]any, key string) string {
	s, _ := fm[key].(string)
	return strings.Clone(strings.TrimSpace(s))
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

func parseTime(s string) time.Time {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t
	}
	if t, err := time.Parse(dateOnly, s); err == nil {
		return t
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
			return strings.Clone(t)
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

// summaryOf returns the first summaryBytes bytes of the text of body once its
// heading and blank lines are skipped, whitespace collapsed, cut on a rune
// boundary. body has no frontmatter.
func summaryOf(body string) string {
	var b strings.Builder
	for pos := 0; pos < len(body) && b.Len() < summaryBytes; {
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
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		space := false
		for _, r := range line {
			if r == ' ' || r == '\t' || r == '\r' || r == '\v' || r == '\f' {
				space = true
				continue
			}
			if space {
				b.WriteByte(' ')
				space = false
			}
			b.WriteRune(r)
			if b.Len() >= summaryBytes+utf8.UTFMax {
				break
			}
		}
	}
	s := b.String()
	if len(s) > summaryBytes {
		n := summaryBytes
		for n > 0 && !utf8.RuneStart(s[n]) {
			n--
		}
		s = s[:n]
	}
	return strings.TrimSpace(s)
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
