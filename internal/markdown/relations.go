package markdown

import (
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
	pos := 0
	if strings.HasPrefix(content, bom) {
		pos = len(bom)
	}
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
// order. span is the byte range of the relations value in content, [0,0] when
// there is none; a comment on the last line of the value is part of it.
// Everything it cannot use (numbers, booleans, null, nested maps and lists,
// aliases, the reserved name, anything past 64 names or 256 strings) is
// skipped and reported in issues. A frontmatter over MaxFrontmatterBytes is
// not parsed. Aliases are never expanded.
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
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(text), &doc); err != nil {
		return nil, span, []RelationIssue{{"frontmatter", "invalid YAML"}}
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, span, nil
	}
	top := doc.Content[0].Content
	var value *yaml.Node
	var nextKey *yaml.Node
	for i := 0; i+1 < len(top); i += 2 {
		k := top[i]
		if k.Kind != yaml.ScalarNode || k.Value != "relations" {
			continue
		}
		if value != nil {
			issues = append(issues, RelationIssue{"relations", "duplicate key"})
			continue
		}
		value = top[i+1]
		if i+2 < len(top) {
			nextKey = top[i+2]
		}
	}
	if value == nil {
		return nil, span, issues
	}
	switch {
	case value.Kind == yaml.AliasNode:
		return nil, span, append(issues, RelationIssue{"relations", "alias not supported"})
	case value.Kind == yaml.ScalarNode && value.ShortTag() == "!!null":
		return nil, span, issues
	case value.Kind != yaml.MappingNode:
		return nil, span, append(issues, RelationIssue{"relations", "must be a mapping"})
	}

	p := relationParser{}
	p.walk(value)
	rels, issues = p.rels, append(issues, p.issues...)
	if len(rels) > 0 || len(p.issues) > 0 {
		span = relationsSpan(content, ys, text, value, nextKey)
	}
	return rels, span, issues
}

type relationParser struct {
	rels    []Relation
	issues  []RelationIssue
	names   map[string]bool
	targets int

	namesFull, targetsFull bool // the limit issue was reported
}

func (p *relationParser) issue(key, reason string) {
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
// top-level key, to a byte range of content. text is content[ys:ys+len(text)].
func relationsSpan(content string, ys int, text string, value, nextKey *yaml.Node) [2]int {
	start, ok := nodeOffset(text, value)
	if !ok {
		return [2]int{}
	}
	end := len(text)
	if nextKey != nil {
		if off, ok := lineOffset(text, nextKey.Line); ok && off >= start {
			end = off
		}
	}
	// Trim blank lines and whole-line comments off the end.
	seg := text[start:end]
	for {
		seg = strings.TrimRight(seg, " \t\r\n")
		i := strings.LastIndexByte(seg, '\n')
		if !strings.HasPrefix(strings.TrimSpace(seg[i+1:]), "#") || i < 0 {
			break
		}
		seg = seg[:i]
	}
	if seg == "" {
		return [2]int{}
	}
	return [2]int{ys + start, ys + start + len(seg)}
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
