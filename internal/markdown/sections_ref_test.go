package markdown

import "strings"

// headingsRef is the original, quadratic implementation of Headings, kept
// verbatim as the reference the equivalence tests compare the linear one to.
// It returns the ATX and setext headings of content in document order.
func headingsRef(content string) []Heading {
	masked := MaskCode(content)
	type line struct{ start, end, next int } // end excludes "\n" and a trailing "\r"
	var lines []line
	for pos := frontmatterEnd(content); pos < len(content); {
		nl := strings.IndexByte(content[pos:], '\n')
		next := len(content)
		end := len(content)
		if nl >= 0 {
			next = pos + nl + 1
			end = pos + nl
		}
		if end > pos && content[end-1] == '\r' {
			end--
		}
		lines = append(lines, line{pos, end, next})
		pos = next
	}

	var hs []Heading
	for i := 0; i < len(lines); i++ {
		l := lines[i]
		m := masked[l.start:l.end]
		if level, ok := atxLevel(m); ok {
			hs = append(hs, Heading{
				Level: level, Text: atxText(content[l.start:l.end], level),
				Start: l.start, BodyStart: l.next,
			})
			continue
		}
		if i+1 < len(lines) && isParagraphLine(m) {
			// The underline makes a heading only of a plain paragraph: walk
			// back to the paragraph's first line (after a blank line, a
			// heading, an underline or thematic break, or the start) and
			// give up when a line on the way opens a list item, a quote, a
			// table row or a fence, which would end the paragraph there.
			plain := true
			for j := i; j >= 0; j-- {
				mj := masked[lines[j].start:lines[j].end]
				if j < i {
					if _, ok := atxLevel(mj); ok || strings.TrimSpace(mj) == "" || setextLevel(mj) > 0 {
						break
					}
				}
				if opensBlock(mj) {
					plain = false
					break
				}
			}
			if !plain {
				continue
			}
			u := lines[i+1]
			if level := setextLevel(masked[u.start:u.end]); level > 0 {
				hs = append(hs, Heading{
					Level: level, Text: strings.TrimSpace(content[l.start:l.end]),
					Start: l.start, BodyStart: u.next,
				})
				i++
			}
		}
	}

	var stack []Heading
	for i := range hs {
		for len(stack) > 0 && stack[len(stack)-1].Level >= hs[i].Level {
			stack = stack[:len(stack)-1]
		}
		path := hs[i].Text
		if len(stack) > 0 {
			path = stack[len(stack)-1].Path + " > " + path
		}
		hs[i].Path = path
		stack = append(stack, hs[i])
		hs[i].End = len(content)
		for j := i + 1; j < len(hs); j++ {
			if hs[j].Level <= hs[i].Level {
				hs[i].End = hs[j].Start
				break
			}
		}
	}
	return hs
}
