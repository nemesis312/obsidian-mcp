package markdown

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// MaxFrontmatterBytes is the largest frontmatter (the YAML between the
// delimiters) that is parsed for metadata or relations. A larger one still
// yields links, as plain ones.
const MaxFrontmatterBytes = 256 << 10

const (
	maxRelationNames   = 64
	maxRelationTargets = 256
	maxRelationName    = 64 // bytes, after normalization
	reservedRelation   = "links_to"
	bom                = "\ufeff"
)

// Relation is one string under the frontmatter's relations: key. Name is
// normalized (see NormalizeRelationName); Value is the string as YAML decoded
// it and may hold zero, one or several links.
type Relation struct{ Name, Value string }

// RelationIssue says why part of the relations: value was ignored. Key is the
// relation name as written ("relations" for the key itself, "frontmatter" for
// a frontmatter that could not be read).
type RelationIssue struct{ Key, Reason string }

// NormalizeRelationName trims s, lowercases it and turns spaces and "-" into
// "_". It rejects an empty name, one over 64 bytes and the reserved name
// "links_to", which stands for plain links.
func NormalizeRelationName(s string) (string, bool) {
	n, reason := normalizeRelationName(s)
	return n, reason == ""
}

func normalizeRelationName(s string) (name, reason string) {
	n := strings.Map(func(r rune) rune {
		if r == ' ' || r == '-' {
			return '_'
		}
		return r
	}, strings.ToLower(strings.TrimSpace(s)))
	switch {
	case n == "":
		return "", "empty name"
	case len(n) > maxRelationName:
		return "", "name longer than 64 bytes"
	case n == reservedRelation:
		return "", reservedRelation + " is reserved"
	}
	return n, ""
}

// FrontmatterSpan locates the frontmatter block the way ParseFrontmatter
// does, except that a leading byte order mark is skipped. content[yamlStart:
// yamlEnd] is the YAML text (the lines between the delimiters, line breaks
// included) and content[blockEnd:] is what follows the closing delimiter's
// line. ok is false when there is no closed frontmatter.
func FrontmatterSpan(content string) (yamlStart, yamlEnd, blockEnd int, ok bool) {
	pos := len(content) - len(stripBOM(content))
	line, next, more := nextLine(content, pos)
	if strings.TrimSpace(line) != frontmatterDelimiter || !more {
		return 0, 0, 0, false
	}
	yamlStart = next
	for idx := 1; ; idx++ {
		if next >= len(content) {
			return 0, 0, 0, false
		}
		start := next
		line, next, more = nextLine(content, next)
		if strings.TrimSpace(line) != frontmatterDelimiter {
			continue
		}
		// ParseFrontmatter wants three lines: "---\n---" is not frontmatter.
		if idx == 1 && !more {
			return 0, 0, 0, false
		}
		return yamlStart, start, next, true
	}
}

// nextLine returns the line starting at pos without its "\n", the offset of
// the next line and whether the line ended with "\n".
func nextLine(s string, pos int) (line string, next int, more bool) {
	i := strings.IndexByte(s[pos:], '\n')
	if i < 0 {
		return s[pos:], len(s), false
	}
	return s[pos : pos+i], pos + i + 1, true
}

// ParseRelations reads the top-level relations: key of the frontmatter. It
// accepts a mapping from a relation name to a string or to a list of strings,
// in block or flow style, and returns one Relation per string, in document
// order. Everything it cannot use (numbers, booleans, null, nested maps and
// lists, aliases, the reserved name, anything past 64 names or 256 strings)
// is skipped and reported in issues, at most maxRelationIssues of them and a
// last one that says how many more there were. A frontmatter over
// MaxFrontmatterBytes, one that repeats a key or one too complex to decode
// (the cases where ParseFrontmatter fails) gives no relations. Aliases are
// never expanded.
//
// span is the byte range of the relations value in content, [0,0] when there
// is none or when it cannot be guaranteed: a Unicode line break (U+0085,
// U+2028, U+2029, a lone CR) in the frontmatter, a top-level flow mapping, an
// anchor or tag on the value, a YAML document marker, or any case where the
// range, parsed again as the value of a lone relations: key, does not give
// the same relations. A zero span means "unknown, do not edit in place". A
// comment on the last line of the value is part of the span.
func ParseRelations(content string) (rels []Relation, span [2]int, issues []RelationIssue) {
	ys, ye, _, ok := FrontmatterSpan(content)
	if !ok {
		return nil, span, nil
	}
	if ye-ys > MaxFrontmatterBytes {
		return nil, span, []RelationIssue{{"frontmatter", "too large to parse"}}
	}
	text := content[ys:ye]
	if !strings.Contains(text, "relations") {
		return nil, span, nil
	}
	r := parseRelationsYAML(text)
	if r.value != nil && (len(r.rels) > 0 || len(r.issues) > 0) {
		span = relationsSpan(ys, text, r)
	}
	return r.rels, span, r.issues
}

// maxRelationIssues caps the issues of one note.
const maxRelationIssues = 32

type parsedRelations struct {
	rels     []Relation
	issues   []RelationIssue
	top      *yaml.Node // the frontmatter's top-level mapping
	value    *yaml.Node // the relations value, when it is a mapping
	nextKey  *yaml.Node // the top-level key after relations
	nameless int        // number of top-level keys
}

// parseRelationsYAML reads the relations of the YAML text of a frontmatter.
func parseRelationsYAML(text string) (r parsedRelations) {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(text), &doc); err != nil {
		r.issues = []RelationIssue{{"frontmatter", "invalid YAML"}}
		return r
	}
	if err := checkYAMLNode(&doc); err != nil {
		reason := "invalid YAML"
		var fe *frontmatterError
		if errors.As(err, &fe) {
			reason = fe.Reason
		}
		r.issues = []RelationIssue{{"frontmatter", reason}}
		return r
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return r
	}
	r.top = doc.Content[0]
	r.nameless = len(r.top.Content) / 2
	top := r.top.Content
	var value *yaml.Node
	for i := 0; i+1 < len(top); i += 2 {
		k := top[i]
		if k.Kind != yaml.ScalarNode || k.Value != "relations" {
			continue
		}
		value = top[i+1]
		if i+2 < len(top) {
			r.nextKey = top[i+2]
		}
		break // checkYAMLNode guarantees there is only one
	}
	if value == nil {
		return r
	}
	switch {
	case value.Kind == yaml.AliasNode:
		r.issues = []RelationIssue{{"relations", "alias not supported"}}
		return r
	case value.Kind == yaml.ScalarNode && value.ShortTag() == "!!null":
		return r
	case value.Kind != yaml.MappingNode:
		r.issues = []RelationIssue{{"relations", "must be a mapping"}}
		return r
	}
	r.value = value

	p := relationParser{}
	p.walk(value)
	r.rels, r.issues = p.rels, p.issues
	if p.dropped > 0 {
		r.issues = append(r.issues, RelationIssue{"relations", fmt.Sprintf("%d more issues omitted", p.dropped)})
	}
	return r
}

type relationParser struct {
	rels    []Relation
	issues  []RelationIssue
	names   map[string]bool
	targets int

	namesFull, targetsFull bool // the limit issue was reported
	dropped                int  // issues past maxRelationIssues
}

func (p *relationParser) issue(key, reason string) {
	if len(p.issues) >= maxRelationIssues {
		p.dropped++
		return
	}
	p.issues = append(p.issues, RelationIssue{key, reason})
}

func (p *relationParser) walk(m *yaml.Node) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		k, v := m.Content[i], m.Content[i+1]
		if k.Kind != yaml.ScalarNode {
			p.issue("relations", "name is not a string")
			continue
		}
		name, reason := normalizeRelationName(k.Value)
		if reason != "" {
			p.issue(k.Value, reason)
			continue
		}
		if p.names == nil {
			p.names = map[string]bool{}
		}
		if !p.names[name] {
			if len(p.names) >= maxRelationNames {
				if !p.namesFull {
					p.namesFull = true
					p.issue("relations", "more than 64 names: the rest is ignored")
				}
				continue
			}
			p.names[name] = true
		}
		if v.Kind == yaml.SequenceNode {
			for _, item := range v.Content {
				p.add(name, item)
			}
			continue
		}
		p.add(name, v)
	}
}

// add records one string, or the reason it is not one.
func (p *relationParser) add(name string, n *yaml.Node) {
	switch n.Kind {
	case yaml.ScalarNode:
		if n.ShortTag() != "!!str" {
			p.issue(name, "not a string")
			return
		}
	case yaml.MappingNode:
		p.issue(name, "nested map")
		return
	case yaml.SequenceNode:
		p.issue(name, "nested list")
		return
	default:
		p.issue(name, "alias not supported")
		return
	}
	if p.targets >= maxRelationTargets {
		if !p.targetsFull {
			p.targetsFull = true
			p.issue("relations", "more than 256 values: the rest is ignored")
		}
		return
	}
	p.targets++
	p.rels = append(p.rels, Relation{Name: name, Value: n.Value})
}

// relationsSpan maps the value node's position, and the line of the next
// top-level key, to a byte range of content, or returns [0,0] when it cannot
// guarantee the range. text is the YAML text, starting at content offset ys.
func relationsSpan(ys int, text string, r parsedRelations) [2]int {
	if r.top.Style&yaml.FlowStyle != 0 || r.value.Anchor != "" || r.value.Style&yaml.TaggedStyle != 0 {
		return [2]int{}
	}
	if hasUnicodeBreak(text) || hasDocumentMarker(text) {
		return [2]int{}
	}
	start, ok := nodeOffset(text, r.value)
	if !ok {
		return [2]int{}
	}
	end := len(text)
	if r.nextKey != nil {
		if off, ok := lineOffset(text, r.nextKey.Line); ok && off >= start {
			end = off
		}
	}
	// Trim blank lines and whole-line comments off the end.
	seg := text[start:end]
	for {
		seg = strings.TrimRight(seg, " \t\r\n")
		i := strings.LastIndexByte(seg, '\n')
		if i < 0 || !strings.HasPrefix(strings.TrimSpace(seg[i+1:]), "#") {
			break
		}
		seg = seg[:i]
	}
	if seg == "" {
		return [2]int{}
	}
	// The range, alone under a relations: key, must say the same thing.
	again := parseRelationsYAML("relations:\n" + strings.Repeat(" ", r.value.Column-1) + seg + "\n")
	if again.value == nil || again.nameless != 1 ||
		!reflect.DeepEqual(again.rels, r.rels) || !reflect.DeepEqual(again.issues, r.issues) {
		return [2]int{}
	}
	return [2]int{ys + start, ys + start + len(seg)}
}

// hasUnicodeBreak reports whether text has a line break other than "\n" and
// "\r\n". yaml counts them as line ends, so line numbers would not match.
func hasUnicodeBreak(text string) bool {
	if strings.ContainsAny(text, "\u0085\u2028\u2029") {
		return true
	}
	for i := 0; i < len(text); i++ {
		if text[i] == '\r' && (i+1 >= len(text) || text[i+1] != '\n') {
			return true
		}
	}
	return false
}

// hasDocumentMarker reports whether a line starts a YAML document marker:
// "---" or "..." followed by a space, a tab or the end of the line.
func hasDocumentMarker(text string) bool {
	for len(text) > 0 {
		line := text
		if i := strings.IndexByte(text, '\n'); i >= 0 {
			line, text = text[:i], text[i+1:]
		} else {
			text = ""
		}
		if len(line) >= 3 && (line[:3] == "---" || line[:3] == "...") &&
			(len(line) == 3 || line[3] == ' ' || line[3] == '\t' || line[3] == '\r') {
			return true
		}
	}
	return false
}

// lineOffset returns the byte offset in text of the start of the 1-based line.
func lineOffset(text string, line int) (int, bool) {
	off := 0
	for l := 1; l < line; l++ {
		i := strings.IndexByte(text[off:], '\n')
		if i < 0 {
			return 0, false
		}
		off += i + 1
	}
	return off, line >= 1 && off <= len(text)
}

// nodeOffset returns the byte offset in text of a node's start. yaml counts
// columns in characters.
func nodeOffset(text string, n *yaml.Node) (int, bool) {
	off, ok := lineOffset(text, n.Line)
	if !ok || n.Column < 1 {
		return 0, false
	}
	for c := 1; c < n.Column; c++ {
		if off >= len(text) || text[off] == '\n' {
			return 0, false
		}
		_, w := utf8.DecodeRuneInString(text[off:])
		off += w
	}
	return off, true
}
