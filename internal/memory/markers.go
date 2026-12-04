package memory

import (
	"fmt"
	"slices"
	"strings"

	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
)

// The markers of the generated lessons block. They sit on lines of their own.
const (
	LessonsStart = "<!-- obsidian-mcp:lessons:start -->"
	LessonsEnd   = "<!-- obsidian-mcp:lessons:end -->"
)

// ReplaceBlock returns file with the generated block replaced by block.
//
//   - A file with no markers gets block appended at the end, after a blank
//     line (an empty file becomes the block and a line break).
//   - A file with one start and one end marker, each on a line of its own and
//     the start first, has the lines from the start marker to the end marker
//     replaced. Every other byte is kept, and the block takes the file's line
//     ending.
//   - Anything else is refused and nothing is returned: a marker with no
//     partner, an end before a start, a repeated or nested marker, a marker
//     inside a fenced block or an inline code span, inside the frontmatter, or
//     sharing its line with other text.
//
// block must be the output of RenderLessons: it starts with the start marker
// and ends with the end marker, each once. The cost is linear in the file.
func ReplaceBlock(file, block string) (string, error) {
	if !strings.HasPrefix(block, LessonsStart+"\n") || !strings.HasSuffix(block, LessonsEnd) ||
		strings.Count(block, LessonsStart) != 1 || strings.Count(block, LessonsEnd) != 1 {
		return "", fmt.Errorf("the generated block is malformed")
	}
	starts := indexAll(file, LessonsStart)
	ends := indexAll(file, LessonsEnd)
	eol := eolOf(file)
	if len(starts) == 0 && len(ends) == 0 {
		// The appended block is ours: it is in code only when the file ends
		// inside a fence that never closes. No mask of the file is built.
		if _, open := markdown.CodeScan(file, nil); open {
			return "", fmt.Errorf("the file ends inside an unclosed code block; close it so the block can be appended")
		}
		return padBlank(file, eol) + toEOL(block, eol) + eol, nil
	}

	at := append(append([]int(nil), starts...), ends...)
	slices.Sort(at)
	in, _ := markdown.CodeScan(file, at)
	if slices.Contains(in, true) {
		return "", fmt.Errorf("a lessons marker is inside a code block or code span; " +
			"move it out, or remove it so a new block is appended")
	}
	switch {
	case len(starts) == 1 && len(ends) == 0:
		return "", fmt.Errorf("unbalanced markers: %s has no matching %s", LessonsStart, LessonsEnd)
	case len(starts) == 0 && len(ends) == 1:
		return "", fmt.Errorf("unbalanced markers: %s has no matching %s", LessonsEnd, LessonsStart)
	case len(starts) != 1 || len(ends) != 1:
		return "", fmt.Errorf("the lessons markers are repeated or nested (%d start, %d end); keep one block",
			len(starts), len(ends))
	case ends[0] < starts[0]:
		return "", fmt.Errorf("the end marker comes before the start marker")
	}
	if _, _, blockEnd, ok := markdown.FrontmatterSpan(file); ok && starts[0] < blockEnd {
		return "", fmt.Errorf("a lessons marker is inside the frontmatter")
	}

	if _, ok := ownLine(file, starts[0], len(LessonsStart)); !ok {
		return "", fmt.Errorf("the start marker must be on a line of its own")
	}
	if _, ok := ownLine(file, ends[0], len(LessonsEnd)); !ok {
		return "", fmt.Errorf("the end marker must be on a line of its own")
	}
	to := ends[0] + len(LessonsEnd)
	// Everything before the start marker, its line's indentation included, and
	// everything after the end marker (trailing blanks too) is kept.
	return file[:starts[0]] + toEOL(block, lineEOL(file, starts[0])) + file[to:], nil
}

// indexAll returns the offsets of every non-overlapping occurrence of sub.
func indexAll(s, sub string) []int {
	var out []int
	for pos := 0; ; {
		i := strings.Index(s[pos:], sub)
		if i < 0 {
			return out
		}
		out = append(out, pos+i)
		pos += i + len(sub)
	}
}

// ownLine reports whether the marker at [at, at+n) is the only text of its
// line (blanks aside) and returns the offset of the line start.
func ownLine(s string, at, n int) (lineStart int, ok bool) {
	lineStart = strings.LastIndexByte(s[:at], '\n') + 1
	if strings.TrimLeft(s[lineStart:at], " \t") != "" {
		return 0, false
	}
	rest := s[at+n:]
	if i := strings.IndexByte(rest, '\n'); i >= 0 {
		rest = rest[:i]
	}
	if strings.Trim(rest, " \t\r") != "" {
		return 0, false
	}
	return lineStart, true
}

// lineEOL returns the line ending of the line that holds offset at.
func lineEOL(s string, at int) string {
	i := strings.IndexByte(s[at:], '\n')
	if i > 0 && s[at+i-1] == '\r' {
		return "\r\n"
	}
	if i < 0 {
		return eolOf(s)
	}
	return "\n"
}
