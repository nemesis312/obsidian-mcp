package memory

import (
	"strings"
	"time"

	"github.com/nemesis312/obsidian-mcp/internal/markdown"
)

const (
	updatesHeading = "Updates"
	relatedHeading = "Related"
	entryPrefix    = "### "
)

// UpdatesEntry is one dated entry of the "## Updates" section:
// "### <time>\n\n<text>\n". The text is trimmed, and a heading of level 1 or 2
// in it is escaped so it cannot end the section.
func UpdatesEntry(now time.Time, text string) string {
	return entryPrefix + stamp(now) + "\n\n" + entryText(text) + "\n"
}

// entryText normalizes the text of an entry: line breaks as "\n", trimmed,
// and every ATX heading of level 1 or 2 outside code escaped with a
// backslash.
func entryText(text string) string {
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if !strings.Contains(text, "#") {
		return text
	}
	masked := markdown.MaskCode(text)
	var b strings.Builder
	for pos := 0; pos <= len(text); {
		end := strings.IndexByte(text[pos:], '\n')
		if end < 0 {
			end = len(text)
		} else {
			end += pos
		}
		if lvl, _, ok := atxHeading(masked[pos:end]); ok && lvl <= 2 {
			b.WriteByte('\\')
		}
		b.WriteString(text[pos:end])
		if end < len(text) {
			b.WriteByte('\n')
		}
		pos = end + 1
	}
	return b.String()
}

// ContainsEntry reports whether body already has a dated entry of the
// "## Updates" section whose text equals text, both trimmed. It is the check
// that makes a retried or raced save idempotent.
func ContainsEntry(body, text string) bool {
	want := entryText(text)
	if want == "" {
		return false
	}
	body = strings.ReplaceAll(body, "\r\n", "\n")
	secs, _ := sectionRanges(body, updatesHeading)
	for _, r := range secs {
		var cur []string
		in := false
		flush := func() bool {
			return in && strings.TrimSpace(strings.Join(cur, "\n")) == want
		}
		for pos := r[0]; pos < r[1]; {
			end := strings.IndexByte(body[pos:r[1]], '\n')
			next := r[1]
			if end >= 0 {
				end += pos
				next = end + 1
			} else {
				end = r[1]
			}
			line := body[pos:end]
			if isEntryDelimiter(line) {
				if flush() {
					return true
				}
				cur, in = cur[:0], true
			} else if in {
				cur = append(cur, line)
			}
			pos = next
		}
		if flush() {
			return true
		}
	}
	return false
}

// isEntryDelimiter reports whether line is "### <timestamp>" as the server
// writes it. Only these lines split entries, so a "###" heading inside the
// text of an entry does not.
func isEntryDelimiter(line string) bool {
	rest, ok := strings.CutPrefix(strings.TrimRight(line, " \t"), entryPrefix)
	if !ok {
		return false
	}
	_, err := time.Parse(TimeLayout, rest)
	return err == nil
}

// atxHeading parses an ATX heading line: up to 3 leading spaces, 1 to 6 "#",
// then a space, a tab or the end of the line. text has its closing "#"s and
// surrounding space removed.
func atxHeading(line string) (level int, text string, ok bool) {
	line = strings.TrimRight(line, "\r")
	i := 0
	for i < len(line) && i < 4 && line[i] == ' ' {
		i++
	}
	if i > 3 {
		return 0, "", false
	}
	n := 0
	for i+n < len(line) && line[i+n] == '#' {
		n++
	}
	if n == 0 || n > 6 {
		return 0, "", false
	}
	rest := line[i+n:]
	if rest != "" && rest[0] != ' ' && rest[0] != '\t' {
		return 0, "", false
	}
	rest = strings.TrimSpace(rest)
	if t := strings.TrimRight(rest, "#"); t == "" || t != rest && (t[len(t)-1] == ' ' || t[len(t)-1] == '\t') {
		rest = strings.TrimSpace(t)
	}
	return n, rest, true
}

// sectionRanges returns the byte ranges [start, end) of the body of every
// level 2 section called name (compared like a link), from the line after the
// heading to the next heading of level 1 or 2 or the end. Headings in code
// are ignored. It makes one pass, so its cost is linear in the body. The
// second result is the code-masked body it scanned.
func sectionRanges(body, name string) ([][2]int, string) {
	want := markdown.Key(name)
	masked := markdown.MaskCode(body)
	var out [][2]int
	start := -1
	for pos := 0; pos < len(masked); {
		end := strings.IndexByte(masked[pos:], '\n')
		next := len(masked)
		if end >= 0 {
			end += pos
			next = end + 1
		} else {
			end = len(masked)
		}
		if lvl, text, ok := atxHeading(masked[pos:end]); ok && lvl <= 2 {
			if start >= 0 {
				out = append(out, [2]int{start, pos})
				start = -1
			}
			if lvl == 2 && markdown.Key(text) == want {
				start = next
			}
		}
		pos = next
	}
	if start >= 0 {
		out = append(out, [2]int{start, len(masked)})
	}
	return out, masked
}

// eolOf returns the line ending of s: "\r\n" when its first line break is
// one, else "\n".
func eolOf(s string) string {
	if i := strings.IndexByte(s, '\n'); i > 0 && s[i-1] == '\r' {
		return "\r\n"
	}
	return "\n"
}

func toEOL(s, eol string) string {
	if eol == "\n" {
		return s
	}
	return strings.ReplaceAll(s, "\n", eol)
}

// addToSection appends add (lines ending in "\n") at the end of the level 2
// section called name, after its last non-blank line, or creates "## name" at
// the end of body when there is none. A list item (add starting with "- ")
// joins a list that ends the section with no blank line between them. Bytes
// before and after the insertion are kept as they are.
func addToSection(body, name, add string) string {
	eol := eolOf(body)
	add = toEOL(add, eol)
	secs, _ := sectionRanges(body, name)
	if len(secs) == 0 {
		pre := body
		if pre != "" {
			pre = padBlank(pre, eol)
		}
		return pre + "## " + name + eol + eol + add
	}
	start, pos := secs[0][0], secs[0][1]
	for pos > start { // back up over the section's trailing blank lines
		ls := strings.LastIndexByte(body[:pos-1], '\n') + 1
		if ls < start || strings.TrimSpace(body[ls:pos]) != "" {
			break
		}
		pos = ls
	}
	pre, post := body[:pos], body[pos:]
	switch {
	case strings.HasPrefix(add, "- ") && endsWithListItem(pre):
		if !strings.HasSuffix(pre, "\n") {
			pre += eol
		}
	default:
		pre = padBlank(pre, eol)
	}
	if post != "" && !strings.HasPrefix(post, "\n") && !strings.HasPrefix(post, "\r\n") {
		add += eol // a blank line before the next heading
	}
	return pre + add + post
}

// endsWithListItem reports whether the last non-empty line of s is a "- "
// list item.
func endsWithListItem(s string) bool {
	s = strings.TrimRight(s, "\r\n")
	line := s[strings.LastIndexByte(s, '\n')+1:]
	return strings.HasPrefix(strings.TrimLeft(line, " "), "- ")
}

// padBlank makes s end with a blank line (or leaves an empty s alone).
func padBlank(s, eol string) string {
	switch {
	case s == "":
		return s
	case strings.HasSuffix(s, "\n\n"), strings.HasSuffix(s, "\n\r\n"):
		return s
	case strings.HasSuffix(s, "\n"):
		return s + eol
	}
	return s + eol + eol
}

// appendUpdate adds a dated entry at the end of the "## Updates" section of
// body, creating the section at the end of the body when it is missing.
func appendUpdate(body, entry string) string { return addToSection(body, updatesHeading, entry) }

// hasLink reports whether the code-masked, lowercased body already links to
// target, with or without a heading or alias.
func hasLink(maskedKey, target string) bool {
	t := markdown.Key(target)
	return strings.Contains(maskedKey, "[["+t+"]]") ||
		strings.Contains(maskedKey, "[["+t+"|") ||
		strings.Contains(maskedKey, "[["+t+"#")
}

// addRelated adds a "- [[target]]" line to the "## Related" section for each
// target that body does not link to yet. It returns body itself when there is
// nothing to add.
func addRelated(body string, targets []string) string {
	var add strings.Builder
	key := markdown.Key(markdown.MaskCode(body))
	for _, t := range targets {
		if t != "" && !hasLink(key, t) {
			add.WriteString("- " + RelationValue(t) + "\n")
		}
	}
	if add.Len() == 0 {
		return body
	}
	return addToSection(body, relatedHeading, add.String())
}
