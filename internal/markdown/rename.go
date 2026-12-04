package markdown

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// tagToken finds inline tags: a '#' not preceded by a word character, '/', '#',
// '&' or '-' (so URL fragments, HTML entities and "a#b" are ignored), followed
// by tag characters. Headings ("# a") never match because a space follows '#'.
// The tag ends where tag characters stop, so punctuation after a tag and
// consecutive tags both work (nothing after the tag is consumed).
//
// A tag needs one character that is not a number (#1984 is not a tag, #y1984,
// #1984_ and #2024/q1 are): the middle class of the pattern is that character.
var tagToken = regexp.MustCompile(`(^|[^\p{L}\p{N}_/#&-])#([\p{L}\p{N}_/-]*[\p{L}_/-][\p{L}\p{N}_/-]*)`)

// listToken splits a scalar frontmatter value ("a, b c") into tag tokens.
var listToken = regexp.MustCompile(`[^,\s]+`)

// NormalizeTagName validates a tag name given to rename_tag: it strips one
// leading '#', and rejects empty names, whitespace, any other '#', and
// characters that cannot be part of an Obsidian tag.
func NormalizeTagName(name string) (string, error) {
	name = strings.TrimPrefix(name, "#")
	if name == "" {
		return "", fmt.Errorf("tag must not be empty")
	}
	for _, r := range name {
		switch {
		case unicode.IsSpace(r):
			return "", fmt.Errorf("tag %q must not contain whitespace", name)
		case r == '#':
			return "", fmt.Errorf("tag %q must not contain '#' (other than one leading '#')", name)
		case !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' || r == '/'):
			return "", fmt.Errorf("tag %q contains invalid character %q", name, r)
		}
	}
	if IsPureNumberTag(name) {
		return "", fmt.Errorf("tag %q is only digits, which Obsidian does not treat as a tag", name)
	}
	return name, nil
}

// TagRenamer renames one tag (and its nested children) in note content.
// Obsidian semantics: renaming "a" also renames "a/b" to "new/b".
type TagRenamer struct {
	old, new string
}

// NewTagRenamer returns a renamer; both names must already be normalized.
func NewTagRenamer(oldTag, newTag string) *TagRenamer {
	return &TagRenamer{old: oldTag, new: newTag}
}

// rename maps a bare tag name to its new name.
func (r *TagRenamer) rename(tag string) (string, bool) {
	if tag == r.old {
		return r.new, true
	}
	if strings.HasPrefix(tag, r.old+"/") {
		return r.new + tag[len(r.old):], true
	}
	return tag, false
}

// RenameTag renames inline tags in content (convenience wrapper).
func RenameTag(content, oldTag, newTag string) string {
	return NewTagRenamer(oldTag, newTag).RenameInline(content)
}

// RenameInline renames inline tags in markdown text, skipping fenced code
// blocks and inline code spans. Line endings and all other text are preserved.
func (r *TagRenamer) RenameInline(content string) string {
	var out strings.Builder
	last := 0
	for _, cr := range codeRanges(content) {
		out.WriteString(r.renameText(content[last:cr[0]]))
		out.WriteString(content[cr[0]:cr[1]])
		last = cr[1]
	}
	out.WriteString(r.renameText(content[last:]))
	return out.String()
}

func (r *TagRenamer) renameText(text string) string {
	if !strings.Contains(text, "#") {
		return text
	}
	matches := tagToken.FindAllStringSubmatchIndex(text, -1)
	if matches == nil {
		return text
	}
	var out strings.Builder
	last := 0
	for _, m := range matches {
		tagStart, tagEnd := m[4], m[5]
		if nt, ok := r.rename(text[tagStart:tagEnd]); ok {
			out.WriteString(text[last:tagStart])
			out.WriteString(nt)
			last = tagEnd
		}
	}
	out.WriteString(text[last:])
	return out.String()
}

// RenameNote renames the tag in a whole note: frontmatter "tags"/"tag" keys
// (only if present and non-null, keeping which key was used) and inline tags in
// the body. It returns the new content and whether anything changed. Text that
// is not modified is preserved byte for byte. A note whose frontmatter
// ParseFrontmatter refuses (invalid, repeated key, too large, too complex,
// unclosed) is not touched at all and is an error; RenameNoteSkipping renames
// its body instead.
func (r *TagRenamer) RenameNote(content string) (string, bool, error) {
	out, changed, skipped, err := r.RenameNoteSkipping(content)
	if err == nil && skipped != "" {
		return content, false, errors.New(skipped)
	}
	if err != nil {
		return content, false, err
	}
	return out, changed, nil
}

// RenameNoteSkipping is RenameNote for a note whose frontmatter may be
// refused. The frontmatter is edited only when markdown.ParseFrontmatter
// accepts it, so the notes this renames are exactly the ones NoteTags lists the
// tag for. When ParseFrontmatter refuses it, the frontmatter is left as it
// is, the inline tags of the body are still renamed, and skipped holds the
// reason (at most 200 bytes). err is only for failures that leave the note
// untouched.
func (r *TagRenamer) RenameNoteSkipping(content string) (out string, changed bool, skipped string, err error) {
	// One leading BOM is not part of the first line, as in ParseFrontmatter;
	// it is kept as it is.
	rest := stripBOM(content)
	o, ch, skipped, err := r.renameNote(rest)
	if err != nil || !ch {
		return content, false, skipped, err
	}
	return content[:len(content)-len(rest)] + o, true, skipped, nil
}

func (r *TagRenamer) renameNote(content string) (string, bool, string, error) {
	lines := strings.Split(content, "\n")

	if strings.TrimSpace(lines[0]) != frontmatterDelimiter {
		out := r.RenameInline(content)
		return out, out != content, "", nil
	}

	end := -1
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == frontmatterDelimiter {
			end = i
			break
		}
	}
	if end == -1 {
		// Not frontmatter: the whole text is body, as the index reads it.
		out := r.RenameInline(content)
		return out, out != content, skipReason(fmt.Errorf("unclosed frontmatter delimiter")), nil
	}

	fmLines := lines[1:end]
	fmRaw := strings.Join(fmLines, "\n")
	body := strings.Join(lines[end+1:], "\n")

	var newFM string
	var fmChanged bool
	var skipped string
	if len(lines) < 3 || strings.TrimSpace(fmRaw) == "" {
		// Nothing to parse.
	} else if _, _, perr := parseFrontmatter(content); perr != nil {
		skipped = skipReason(perr)
	} else {
		var err error
		newFM, fmChanged, err = r.renameFrontmatter(fmRaw)
		if err != nil {
			return content, false, "", err
		}
	}

	newBody := r.RenameInline(body)
	if !fmChanged && newBody == body {
		return content, false, skipped, nil
	}

	var b strings.Builder
	b.WriteString(lines[0])
	b.WriteString("\n")
	if fmChanged {
		b.WriteString(newFM)
	} else {
		b.WriteString(strings.Join(fmLines, "\n"))
	}
	if len(fmLines) > 0 || fmChanged {
		b.WriteString("\n")
	}
	b.WriteString(lines[end])
	if end+1 < len(lines) {
		b.WriteString("\n")
		b.WriteString(newBody)
	}
	return b.String(), true, skipped, nil
}

// skipReason is the text that says why a frontmatter was not edited.
func skipReason(err error) string {
	s := err.Error()
	if len(s) > 200 {
		n := 200
		for n > 0 && !utf8.RuneStart(s[n]) {
			n--
		}
		s = s[:n]
	}
	return s
}

// renameFrontmatter edits only the tags/tag values inside the YAML node tree so
// order, comments and every other key survive. Nothing is added or merged.
func (r *TagRenamer) renameFrontmatter(raw string) (string, bool, error) {
	if strings.TrimSpace(raw) == "" {
		return raw, false, nil
	}
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(raw), &doc); err != nil {
		return raw, false, fmt.Errorf("invalid frontmatter YAML: %w", err)
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return raw, false, nil
	}
	changed := false
	m := doc.Content[0]
	for i := 0; i+1 < len(m.Content); i += 2 {
		key, val := m.Content[i], m.Content[i+1]
		if key.Value != "tags" && key.Value != "tag" {
			continue
		}
		if r.renameValueNode(val) {
			changed = true
		}
	}
	if !changed {
		return raw, false, nil
	}
	var sb strings.Builder
	enc := yaml.NewEncoder(&sb)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return raw, false, fmt.Errorf("failed to encode frontmatter: %w", err)
	}
	if err := enc.Close(); err != nil {
		return raw, false, fmt.Errorf("failed to encode frontmatter: %w", err)
	}
	return strings.TrimRight(sb.String(), "\n"), true, nil
}

func (r *TagRenamer) renameValueNode(n *yaml.Node) bool {
	switch n.Kind {
	case yaml.ScalarNode:
		if n.Tag != "!!str" {
			return false // null, numbers, bools
		}
		nv := listToken.ReplaceAllStringFunc(n.Value, func(tok string) string {
			hash := strings.HasPrefix(tok, "#")
			name := strings.TrimPrefix(tok, "#")
			if !isTagName(name) {
				return tok // not a tag: NoteTags does not list it either
			}
			if nt, ok := r.rename(name); ok {
				if hash {
					return "#" + nt
				}
				return nt
			}
			return tok
		})
		if nv != n.Value {
			n.Value = nv
			return true
		}
	case yaml.SequenceNode:
		changed := false
		for _, c := range n.Content {
			if c.Kind == yaml.ScalarNode && r.renameValueNode(c) {
				changed = true
			}
		}
		return changed
	}
	return false
}
