package markdown

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Tag patterns:
// #tag
// #nested/tag
// frontmatter: tags: [tag1, tag2]

var inlineTagRegex = regexp.MustCompile(`(?:^|\s)#([a-zA-Z0-9/_-]+)`)

// ParseInlineTags extracts inline tags from markdown content
func ParseInlineTags(content string) []string {
	matches := inlineTagRegex.FindAllStringSubmatch(content, -1)
	var tags []string

	for _, match := range matches {
		if len(match) >= 2 {
			tags = append(tags, match[1])
		}
	}

	return uniqueTags(tags)
}

// ParseFrontmatterTags extracts tags from frontmatter data
func ParseFrontmatterTags(fmData map[string]interface{}) []string {
	if fmData == nil {
		return nil
	}

	var tags []string

	// Check "tags" field (can be array or single string)
	if val, ok := fmData["tags"]; ok {
		tags = append(tags, extractTagValues(val)...)
	}

	// Check "tag" field (alternate convention)
	if val, ok := fmData["tag"]; ok {
		tags = append(tags, extractTagValues(val)...)
	}

	return uniqueTags(tags)
}

// ParseAllTags extracts both inline and frontmatter tags
func ParseAllTags(content string, fmData map[string]interface{}) []string {
	inline := ParseInlineTags(content)
	frontmatter := ParseFrontmatterTags(fmData)

	all := append(inline, frontmatter...)
	return uniqueTags(all)
}

// extractTagValues handles various YAML tag formats
func extractTagValues(val interface{}) []string {
	var tags []string

	switch v := val.(type) {
	case string:
		// Single string tag
		tags = append(tags, strings.TrimSpace(v))
	case []interface{}:
		// Array of tags
		for _, item := range v {
			if str, ok := item.(string); ok {
				tags = append(tags, strings.TrimSpace(str))
			}
		}
	case []string:
		// String array
		for _, str := range v {
			tags = append(tags, strings.TrimSpace(str))
		}
	}

	return tags
}

// uniqueTags removes duplicates
func uniqueTags(tags []string) []string {
	seen := make(map[string]bool)
	var result []string

	for _, tag := range tags {
		tag = strings.TrimSpace(tag)
		tag = strings.TrimPrefix(tag, "#") // Normalize
		if tag != "" && !seen[tag] {
			seen[tag] = true
			result = append(result, tag)
		}
	}

	return result
}

// Limits of NoteTags, so one hostile note cannot make the index grow without a
// bound: it returns at most MaxNoteTags distinct tags and looks at no more than
// maxTagMatches inline matches.
const (
	MaxNoteTags   = 1024
	maxTagMatches = 4096
)

// NoteTags returns the distinct tags of a note, frontmatter first, then inline
// tags in document order, with the same rules rename_tag follows: inline tags
// inside fenced code and code spans are ignored, a tag may hold any Unicode
// letter or digit (#acción), "_", "-" and "/", and "#123" is a tag. Frontmatter
// "tags" and "tag" values are a string (split on commas and spaces), a list of
// such strings or both; a leading "#" is dropped and non-string values are
// ignored. Tags keep their case. content is the note body, without its
// frontmatter; fm is the decoded frontmatter, or nil. Every tag returned is one
// TagRenamer renames. The result never aliases content.
func NoteTags(content string, fm map[string]any) []string {
	var tags []string
	seen := map[string]struct{}{}
	add := func(t string) {
		if t == "" || len(tags) >= MaxNoteTags {
			return
		}
		if _, dup := seen[t]; dup {
			return
		}
		t = strings.Clone(t)
		seen[t] = struct{}{}
		tags = append(tags, t)
	}
	for _, key := range []string{"tags", "tag"} {
		if v, ok := fm[key]; ok {
			frontmatterTagTokens(v, add)
		}
	}
	budget := maxTagMatches
	scan := func(text string) {
		if budget > 0 {
			budget -= scanInlineTags(text, budget, add)
		}
	}
	if strings.Contains(content, "#") {
		last := 0
		if strings.ContainsAny(content, "`~") {
			for _, cr := range codeRanges(content) {
				scan(content[last:cr[0]])
				last = cr[1]
			}
		}
		scan(content[last:])
	}
	return tags
}

// isTagRune reports whether r can be part of an inline tag: a letter, a number,
// "_", "-" or "/" (the class of tagToken's tag).
func isTagRune(r rune) bool {
	if r < utf8.RuneSelf {
		return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' || r == '/'
	}
	return unicode.IsLetter(r) || unicode.IsNumber(r)
}

// scanInlineTags calls add for each inline tag of text, at most limit of them,
// and returns how many it found. It finds exactly what tagToken finds, in one
// pass without a regular expression: a '#' that starts the text or follows a
// rune that is not a letter, number, "_", "/", "#", "&" or "-" (the rune must
// lie after the previous tag), then one or more tag runes.
func scanInlineTags(text string, limit int, add func(string)) int {
	n, lastEnd := 0, 0
	for i := 0; i < len(text) && n < limit; {
		h := strings.IndexByte(text[i:], '#')
		if h < 0 {
			break
		}
		i += h
		ok := i == 0
		if !ok && i > lastEnd {
			r, _ := utf8.DecodeLastRuneInString(text[:i])
			ok = !isTagRune(r) && r != '#' && r != '&'
		}
		j := i + 1
		if ok {
			for j < len(text) {
				r, w := utf8.DecodeRuneInString(text[j:])
				if !isTagRune(r) {
					break
				}
				j += w
			}
			if j > i+1 {
				add(text[i+1 : j])
				n++
				lastEnd = j
			}
		}
		i = j
	}
	return n
}

// frontmatterTagTokens calls add for each tag of a "tags" or "tag" value, the
// way TagRenamer reads it: scalar strings only, split like listToken.
func frontmatterTagTokens(v any, add func(string)) {
	split := func(s string) {
		for _, tok := range listToken.FindAllString(s, -1) {
			add(strings.TrimPrefix(tok, "#"))
		}
	}
	switch x := v.(type) {
	case string:
		split(x)
	case []any:
		for _, item := range x {
			if s, ok := item.(string); ok {
				split(s)
			}
		}
	case []string:
		for _, s := range x {
			split(s)
		}
	}
}
