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

// MaxNoteTags is the most distinct tags NoteTags returns for one note. A note
// with more is cut and NoteTags reports it.
const MaxNoteTags = 128

// NoteTags returns the distinct tags of a note, frontmatter first, then inline
// tags in document order, with the same rules rename_tag follows: inline tags
// inside fenced code and code spans are ignored, a tag is made of Unicode
// letters and digits, "_", "-" and "/" (#acción), "#123" is a tag, and case
// matters. Frontmatter "tags" and "tag" values are a string (split on commas
// and spaces), a list of such strings or both; a leading "#" is dropped, and
// a token that is not a valid tag name, or any non-string value, is ignored
// (rename_tag could never name it). content is the note body, without its
// frontmatter; fm is the decoded frontmatter, or nil, and must come from
// ParseFrontmatter, which refuses what rename_tag refuses.
//
// A tag repeated is free: only distinct tags count toward MaxNoteTags.
// truncated is true when a further distinct tag was left out. The result never
// aliases content.
func NoteTags(content string, fm map[string]any) (tags []string, truncated bool) {
	seen := map[string]struct{}{}
	add := func(t string) {
		if t == "" {
			return
		}
		if _, dup := seen[t]; dup {
			return
		}
		if len(tags) >= MaxNoteTags {
			truncated = true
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
	if strings.Contains(content, "#") {
		last := 0
		if strings.ContainsAny(content, "`~") {
			for _, cr := range codeRanges(content) {
				scanInlineTags(content[last:cr[0]], add)
				last = cr[1]
			}
		}
		scanInlineTags(content[last:], add)
	}
	return tags, truncated
}

// isTagRune reports whether r can be part of an inline tag: a letter, a number,
// "_", "-" or "/" (the class of tagToken's tag).
func isTagRune(r rune) bool {
	if r < utf8.RuneSelf {
		return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' || r == '/'
	}
	return unicode.IsLetter(r) || unicode.IsNumber(r)
}

// scanInlineTags calls add for each inline tag of text. It finds exactly what tagToken finds, in one
// pass without a regular expression: a '#' that starts the text or follows a
// rune that is not a letter, number, "_", "/", "#", "&" or "-" (the rune must
// lie after the previous tag), then one or more tag runes.
func scanInlineTags(text string, add func(string)) {
	lastEnd := 0
	for i := 0; i < len(text); {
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
				lastEnd = j
			}
		}
		i = j
	}
}

// isTagName reports whether s is made only of tag runes.
func isTagName(s string) bool {
	for _, r := range s {
		if !isTagRune(r) {
			return false
		}
	}
	return s != ""
}

// frontmatterTagTokens calls add for each tag of a "tags" or "tag" value, the
// way TagRenamer reads it: scalar strings only, split like listToken.
func frontmatterTagTokens(v any, add func(string)) {
	split := func(s string) {
		for _, tok := range listToken.FindAllString(s, -1) {
			if name := strings.TrimPrefix(tok, "#"); isTagName(name) {
				add(name)
			}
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
