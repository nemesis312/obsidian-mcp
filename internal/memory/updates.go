package memory

import (
	"strings"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
)

const (
	updatesHeading = "Updates"
	relatedHeading = "Related"
	entryPrefix    = "### "
)

// UpdatesEntry is one dated entry of the "## Updates" section:
// "### <time>\n\n<text>\n". The text is normalized by entryText so it can
// neither end the section nor change the structure of the note.
func UpdatesEntry(now time.Time, text string) string {
	return entryPrefix + stamp(now) + "\n\n" + entryText(text) + "\n"
}

// entryText normalizes the text of an entry so that, once written, it stays
// inside its entry and inside the "## Updates" section:
//
//   - line breaks are "\n" (CRLF and a lone CR), and the text is trimmed;
//   - "<!--" becomes "< !--", so the text cannot open a comment that hides
//     the rest of the note;
//   - outside code, an ATX heading of level 1 or 2 and a setext underline (a
//     line of only "=" or only "-" that follows a text line) get a leading
//     backslash, so no heading starts and no text line turns into one;
//   - a line that looks like an entry delimiter ("### <timestamp>") gets the
//     backslash too, wherever it is, so it cannot split the entry;
//   - a fence left open at the end is closed with a matching fence line.
//
// An entry written once is found again by RepeatsLastEntry, which compares
// with entryText of the same text.
func entryText(text string) string {
	text = strings.TrimSpace(strings.ReplaceAll(loneCRToLF(text), "\r\n", "\n"))
	if text == "" {
		return ""
	}
	text = strings.ReplaceAll(text, "<!--", "< !--")
	masked := markdown.MaskCode(text)
	var b strings.Builder
	prevBlank := true
	for pos := 0; pos <= len(text); {
		end := strings.IndexByte(text[pos:], '\n')
		if end < 0 {
			end = len(text)
		} else {
			end += pos
		}
		line, m := text[pos:end], masked[pos:end]
		lvl, _, isATX := atxHeading(m)
		if isEntryDelimiter(line) || (isATX && lvl <= 2) || (!prevBlank && setextLevel(m) > 0) {
			b.WriteByte('\\')
		}
		b.WriteString(line)
		if end < len(text) {
			b.WriteByte('\n')
		}
		prevBlank = strings.TrimSpace(m) == ""
		pos = end + 1
	}
	return closeFence(b.String())
}

// RepeatsLastEntry reports whether the last dated entry of the first
// "## Updates" section of body (the one an append goes to) has the text of
// entryText(text), compared trimmed. It makes a retried or raced save
// idempotent. The same text after another entry is not a repeat: it is a new
// entry, because an agent can legitimately say the same thing again later.
func RepeatsLastEntry(body, text string) bool {
	body = normalizeLF(body)
	return repeatsLastEntry(body, markdown.MaskCode(body), text)
}

// normalizeLF turns CRLF and a lone CR into "\n". A body with no CR is
// returned as it is, with no copy.
func normalizeLF(body string) string {
	if !strings.Contains(body, "\r") {
		return body
	}
	return strings.ReplaceAll(loneCRToLF(body), "\r\n", "\n")
}

// repeatsLastEntry is RepeatsLastEntry for a body already through
// normalizeLF and its code-masked form, so a caller that needs the mask for
// more than one question computes it once.
func repeatsLastEntry(body, masked, text string) bool {
	want := entryText(text)
	if want == "" {
		return false
	}
	secs, _ := sectionRangesM(body, masked, updatesHeading)
	if len(secs) == 0 {
		return false
	}
	r := secs[0]
	last := -1 // start of the lines after the last delimiter
	for pos := r[0]; pos < r[1]; {
		end := strings.IndexByte(body[pos:r[1]], '\n')
		next := r[1]
		if end >= 0 {
			end += pos
			next = end + 1
		} else {
			end = r[1]
		}
		if isEntryDelimiter(body[pos:end]) {
			last = next
		}
		pos = next
	}
	return last >= 0 && strings.TrimSpace(body[last:r[1]]) == want
}

// RepeatsBody reports whether text is the content a create wrote into the
// body of a memory that has no "## Updates" section yet: it makes an
// identical retry of a create unchanged. The body is read without the
// "Derived from:" line and the "## Related" section a create adds, and both
// sides go through entryText, the normalization RepeatsLastEntry uses. Once
// "## Updates" exists it is always false: only the last entry counts then.
// A body a human edited does not match.
func RepeatsBody(body, text string) bool {
	body = normalizeLF(body)
	return repeatsBody(body, markdown.MaskCode(body), text)
}

// repeatsBody is RepeatsBody for a body already through normalizeLF and its
// code-masked form.
func repeatsBody(body, masked, text string) bool {
	want := entryText(text)
	if want == "" {
		return false
	}
	if secs, _ := sectionRangesM(body, masked, updatesHeading); len(secs) > 0 {
		return false
	}
	if secs, _ := sectionRangesM(body, masked, relatedHeading); len(secs) > 0 {
		body = body[:strings.LastIndexByte(body[:secs[0][0]-1], '\n')+1]
	}
	if rest, ok := strings.CutPrefix(strings.TrimLeft(body, "\n"), "Derived from: "); ok {
		if _, after, found := strings.Cut(rest, "\n\n"); found {
			body = after
		} else {
			body = ""
		}
	}
	// entryText never shrinks text, so a body longer than the wanted text
	// cannot match; saying so here spares a pass over a big body.
	if len(strings.TrimSpace(body)) > len(want) {
		return false
	}
	return entryText(body) == want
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
// are ignored, and setext headings count, as in markdown.Headings. It makes
// one pass, so its cost is linear in the body. The second result is the
// code-masked body it scanned.
func sectionRanges(body, name string) ([][2]int, string) {
	return sectionRangesM(body, markdown.MaskCode(body), name)
}

// sectionRangesM is sectionRanges with the code-masked body given (it must be
// markdown.MaskCode(body)), so the mask can be shared.
func sectionRangesM(body, masked, name string) ([][2]int, string) {
	want := markdown.Key(name)
	var out [][2]int
	start := -1
	eachHeading(body, masked, func(level int, text string, at, next int) {
		if level > 2 {
			return
		}
		if start >= 0 {
			out = append(out, [2]int{start, at})
			start = -1
		}
		if level == 2 && markdown.Key(text) == want {
			start = next
		}
	})
	if start >= 0 {
		out = append(out, [2]int{start, len(masked)})
	}
	return out, masked
}

// eachHeading calls fn for every ATX and setext heading of body outside code,
// in order, with its level, its text, the offset of its first line and the
// offset after its last line (the underline of a setext heading). It follows
// markdown.Headings line for line (the two are tested against each other) but
// keeps no list of lines. masked must be markdown.MaskCode(body).
func eachHeading(body, masked string, fn func(level int, text string, at, next int)) {
	// lineAt returns the bounds of the line at pos: end excludes "\n" and a
	// trailing "\r"; next is the start of the following line.
	lineAt := func(pos int) (end, next int) {
		end, next = len(masked), len(masked)
		if nl := strings.IndexByte(masked[pos:], '\n'); nl >= 0 {
			end, next = pos+nl, pos+nl+1
		}
		if end > pos && masked[end-1] == '\r' {
			end--
		}
		return end, next
	}
	pendingBlock := false // see markdown.Headings
	for pos := 0; pos < len(masked); {
		end, next := lineAt(pos)
		m := masked[pos:end]
		if lvl, _, ok := atxHeading(m); ok {
			_, text, _ := atxHeading(body[pos:end])
			fn(lvl, text, pos, next)
			pendingBlock = false
			pos = next
			continue
		}
		if strings.TrimSpace(m) == "" || setextLevel(m) > 0 {
			pendingBlock = false
			pos = next
			continue
		}
		opens := opensBlock(m)
		if next < len(masked) && isParagraphLine(m) && !pendingBlock && !opens {
			uEnd, uNext := lineAt(next)
			if lvl := setextLevel(masked[next:uEnd]); lvl > 0 {
				fn(lvl, strings.TrimSpace(body[pos:end]), pos, uNext)
				pendingBlock = false
				pos = uNext
				continue
			}
		}
		pendingBlock = pendingBlock || opens
		pos = next
	}
}

// setextLevel returns 1 for a "===" underline, 2 for "---", 0 otherwise: a
// line of only one of the two characters, indented at most 3 spaces, with
// optional trailing blanks.
func setextLevel(line string) int {
	s := strings.TrimRight(line, " \t")
	indent := len(s) - len(strings.TrimLeft(s, " "))
	s = strings.TrimLeft(s, " ")
	if indent > 3 || s == "" {
		return 0
	}
	if strings.Trim(s, "=") == "" {
		return 1
	}
	if strings.Trim(s, "-") == "" {
		return 2
	}
	return 0
}

// isParagraphLine reports whether a (masked) line can be the text of a setext
// heading: non-blank, indented less than 4, and not itself an underline.
func isParagraphLine(line string) bool {
	if strings.TrimSpace(line) == "" || setextLevel(line) > 0 {
		return false
	}
	return len(line)-len(strings.TrimLeft(line, " ")) < 4
}

// opensBlock reports whether a (masked) line, after up to 3 spaces, starts a
// block other than a paragraph: a list item, a block quote, a table row, a
// code fence or a thematic break. Such a line keeps the lines after it from
// being the text of a setext heading.
func opensBlock(line string) bool {
	s := strings.TrimLeft(line, " ")
	if len(line)-len(s) > 3 || s == "" {
		return false
	}
	markerEnd := func(i int) bool { return i == len(s) || s[i] == ' ' || s[i] == '\t' }
	switch s[0] {
	case '>', '|':
		return true
	case '-', '*', '+':
		if markerEnd(1) {
			return true
		}
	}
	if strings.HasPrefix(s, "```") || strings.HasPrefix(s, "~~~") {
		return true
	}
	if isThematicBreak(s) {
		return true
	}
	n := 0
	for n < len(s) && n < 9 && s[n] >= '0' && s[n] <= '9' {
		n++
	}
	return n > 0 && n < len(s) && (s[n] == '.' || s[n] == ')') && markerEnd(n+1)
}

// isThematicBreak reports whether s is three or more of the same '-', '*'
// or '_', with only spaces or tabs between them.
func isThematicBreak(s string) bool {
	s = strings.TrimRight(s, " \t")
	if s == "" || (s[0] != '-' && s[0] != '*' && s[0] != '_') {
		return false
	}
	n := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case s[0]:
			n++
		case ' ', '\t':
		default:
			return false
		}
	}
	return n >= 3
}

// closeFence closes a code fence that s leaves open, with a fence line of the
// same character and length, so what is written after s is not code. An s
// that leaves no fence open is returned as it is. The result has no line
// break added after the closing line.
func closeFence(s string) string {
	ch, n, open := openFenceAtEnd(s)
	if !open {
		return s
	}
	eol := eolOf(s)
	if s != "" && !strings.HasSuffix(s, "\n") {
		s += eol
	}
	return s + strings.Repeat(string(ch), n)
}

// openFenceAtEnd reports whether s ends inside a fenced code block and the
// character and length of its opening fence. It reads fences the way
// markdown.MaskCode does (at most 3 spaces of indent, an info string after a
// backtick fence cannot hold a backtick, a closing fence is at least as long
// and has nothing after it).
func openFenceAtEnd(s string) (ch byte, n int, open bool) {
	for pos := 0; pos <= len(s); {
		end := strings.IndexByte(s[pos:], '\n')
		next := 0
		if end < 0 {
			end, next = len(s), len(s)+1
		} else {
			end += pos
			next = end + 1
		}
		line := s[pos:end]
		stripped := strings.TrimLeft(line, " ")
		indent := len(line) - len(stripped)
		trimmed := strings.TrimRight(stripped, "\r")
		if open {
			if indent < 4 && closesFence(trimmed, ch, n) {
				open = false
			}
		} else if c, k := opensFence(trimmed); indent < 4 && k >= 3 {
			ch, n, open = c, k, true
		}
		pos = next
	}
	return ch, n, open
}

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
		return 0, 0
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
//
// masked is markdown.MaskCode(body) when the caller has it, else "".
func addToSection(body, masked, name, add string) string {
	eol := eolOf(body)
	add = toEOL(add, eol)
	if closed := closeFence(body); closed != body {
		body = closed + eol // what follows must not be code
		masked = ""
	}
	if masked == "" {
		masked = markdown.MaskCode(body)
	}
	secs, _ := sectionRangesM(body, masked, name)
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
func appendUpdate(body, masked, entry string) string {
	return addToSection(body, masked, updatesHeading, entry)
}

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
	if len(targets) == 0 {
		return body // no mask of the whole body for nothing
	}
	var add strings.Builder
	masked := markdown.MaskCode(body)
	key := markdown.Key(masked)
	for _, t := range targets {
		if t != "" && !hasLink(key, t) {
			add.WriteString("- " + RelationValue(t) + "\n")
		}
	}
	if add.Len() == 0 {
		return body
	}
	return addToSection(body, masked, relatedHeading, add.String())
}
