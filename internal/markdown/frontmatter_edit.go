package markdown

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// EditRefusedError is an edit UpdateFrontmatter will not make: the note cannot
// be changed one key at a time without risking other keys. Nothing was
// written. Callers that know a way out (another tool, another input) append it
// to the message.
type EditRefusedError struct {
	Msg string
	Err error
}

func (e *EditRefusedError) Error() string { return e.Msg + "; nothing was written" }
func (e *EditRefusedError) Unwrap() error { return e.Err }

func refuse(format string, a ...any) error {
	return &EditRefusedError{Msg: fmt.Sprintf(format, a...)}
}

// Each refusal cause has its own message.
const (
	msgNotBlockMapping = "the frontmatter is not a block mapping of keys (it is a flow mapping such as {a: 1}, a list or a plain value), " +
		"so a key cannot be changed without rewriting all of it"
	msgMultiDocument = "the frontmatter holds more than one YAML document, or a line that is just ... (a document end), " +
		"and an edit would lose what follows the first document"
)

// yamlText encodes one value the way the file's keys are written.
func yamlText(v any) (string, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	if err := enc.Close(); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// sameYAML reports whether two decoded values encode to the same text, so
// JSON's 3.0 and YAML's 3 agree.
func sameYAML(a, b any) bool {
	x, err1 := yamlText(a)
	y, err2 := yamlText(b)
	return err1 == nil && err2 == nil && x == y
}

// fmDoc is a frontmatter located inside a note without a BOM. Spans are byte
// offsets into text, and lines are the lines yaml.v3 counts (see
// yamlLineStarts), so a node's Line finds its bytes.
type fmDoc struct {
	text    string
	from    int    // start of the first line after the opening delimiter
	to      int    // start of the closing delimiter line
	raw     string // text[from:to], with its final line break
	starts  []int  // offset in raw of the start of each yaml line
	nLines  int    // yaml lines in raw
	eol     string
	rootDoc *yaml.Node
	root    *yaml.Node // block mapping, or nil when there are no keys
	data    map[string]any
	keyIdx  map[string]int // key name to index of its node in root.Content
}

// yamlLineStarts returns the offset of the start of every line of s, with the
// breaks yaml.v3 knows: LF, CR, CRLF, NEL (U+0085), LS (U+2028) and PS
// (U+2029). The last element is len(s) when s ends with a break.
func yamlLineStarts(s string) []int {
	starts := []int{0}
	for i := 0; i < len(s); {
		switch c := s[i]; {
		case c == '\n':
			i++
		case c == '\r':
			i++
			if i < len(s) && s[i] == '\n' {
				i++
			}
		case c == 0xC2 && i+1 < len(s) && s[i+1] == 0x85:
			i += 2
		case c == 0xE2 && i+2 < len(s) && s[i+1] == 0x80 && (s[i+2] == 0xA8 || s[i+2] == 0xA9):
			i += 3
		default:
			i++
			continue
		}
		starts = append(starts, i)
	}
	return starts
}

// scanFrontmatter finds and parses the frontmatter of content with every
// check ParseFrontmatter makes. found is false when the note has none. The
// YAML text keeps its final line break, so a block scalar at the end decodes
// the same before and after an edit.
func scanFrontmatter(content string) (d *fmDoc, found bool, err error) {
	lines := strings.SplitAfter(content, "\n")
	if len(lines) < 3 || strings.TrimSpace(lines[0]) != frontmatterDelimiter {
		return nil, false, nil
	}
	from := len(lines[0])
	to, off := -1, from
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == frontmatterDelimiter {
			to = off
			break
		}
		off += len(lines[i])
	}
	if to == -1 {
		return nil, true, fmt.Errorf("unclosed frontmatter delimiter")
	}
	raw := content[from:to]
	if err := checkFrontmatterSize(len(strings.TrimSuffix(raw, "\n"))); err != nil {
		return nil, true, err
	}
	d = &fmDoc{text: content, from: from, to: to, raw: raw, eol: "\n", keyIdx: map[string]int{}}
	if strings.HasSuffix(lines[0], "\r\n") {
		d.eol = "\r\n"
	}
	d.starts = yamlLineStarts(raw)
	d.nLines = len(d.starts)
	if d.starts[d.nLines-1] == len(raw) {
		d.nLines--
	}
	if len(raw) == 0 {
		return d, true, nil
	}
	dec := yaml.NewDecoder(strings.NewReader(raw))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		if err == io.EOF {
			return d, true, nil // comments only
		}
		return nil, true, fmt.Errorf("invalid frontmatter YAML: %w", err)
	}
	if err := checkYAMLNode(&doc); err != nil {
		return nil, true, err
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); err != io.EOF || d.hasDocumentEnd() {
		return nil, true, refuse("%s", msgMultiDocument)
	}
	if len(doc.Content) == 0 {
		return d, true, nil
	}
	d.rootDoc = &doc
	root := doc.Content[0]
	if root.Kind == yaml.ScalarNode && root.Tag == "!!null" {
		return d, true, nil
	}
	if root.Kind != yaml.MappingNode || root.Style&yaml.FlowStyle != 0 {
		return nil, true, refuse("%s", msgNotBlockMapping)
	}
	if err := doc.Decode(&d.data); err != nil {
		return nil, true, fmt.Errorf("invalid frontmatter YAML: %w", err)
	}
	d.root = root
	for i := 0; i+1 < len(root.Content); i += 2 {
		if k := root.Content[i]; k.Kind == yaml.ScalarNode {
			d.keyIdx[k.Value] = i
		}
	}
	return d, true, nil
}

// lineText is yaml line l of the frontmatter, break included.
func (d *fmDoc) lineText(l int) string { return d.raw[d.lineOff(l):d.lineOff(l+1)] }

func (d *fmDoc) lineOff(l int) int {
	if l >= d.nLines {
		return len(d.raw)
	}
	return d.starts[l]
}

// hasDocumentEnd reports whether a line of the frontmatter is a YAML document
// end marker: "..." alone, or followed by a space or a tab.
func (d *fmDoc) hasDocumentEnd() bool {
	for l := 0; l < d.nLines; l++ {
		t := strings.TrimRight(d.lineText(l), "\r\n\u0085  ")
		if strings.HasPrefix(t, "...") && (len(t) == 3 || t[3] == ' ' || t[3] == '\t') {
			return true
		}
	}
	return false
}

func indentOf(s string) int { return len(s) - len(strings.TrimLeft(s, " \t")) }

// checkKey refuses a root key whose lines cannot be told apart from its
// neighbours': an explicit key (a "?" before it, on its line or on the line
// above), or an anchor or tag on a line of its own above it. The node's line
// then holds only part of the key, and a span cut from it would swallow or
// leave behind a line of the next or the previous key.
func (d *fmDoc) checkKey(i int) error {
	k := d.root.Content[i]
	l := k.Line - 1
	if l < 0 || l >= d.nLines {
		return d.lineBreakRefusal(k)
	}
	text := d.lineText(l)
	col := 0
	for n := 0; n < k.Column-1; n++ {
		if col >= len(text) {
			return d.lineBreakRefusal(k)
		}
		_, w := utf8.DecodeRuneInString(text[col:])
		col += w
	}
	if strings.TrimLeft(text[:col], " \t") != "" {
		return refuse("frontmatter key %s is written as an explicit key (a ? before it) or has other text before it on its line, so its lines cannot be told apart from the next key's", keyText(k))
	}
	rest := text[col:]
	if rest != "" && !strings.ContainsRune("&!\"'", rune(rest[0])) && !strings.HasPrefix(rest, k.Value) {
		return d.lineBreakRefusal(k)
	}
	if l > 0 {
		p := d.lineText(l - 1)
		if t := strings.TrimSpace(p); indentOf(p) <= indentOf(text) && (t == "?" || onlyAnchorsAndTags(t)) {
			return refuse("frontmatter key %s follows a line with only %s (an explicit key, an anchor or a tag), so its lines cannot be told apart from the previous key's", keyText(k), keyName(t))
		}
	}
	return nil
}

func (d *fmDoc) lineBreakRefusal(k *yaml.Node) error {
	return refuse("the lines of frontmatter key %s cannot be located: the frontmatter has line-break characters (NEL U+0085, U+2028, U+2029 or a lone CR) the editor does not follow", keyText(k))
}

func onlyAnchorsAndTags(t string) bool {
	f := strings.Fields(t)
	for _, w := range f {
		if w[0] != '&' && w[0] != '!' {
			return false
		}
	}
	return len(f) > 0
}

// span is the byte range [start, end) of one top-level key: from its line to
// the line before the next key, less the blank and column-0 comment lines
// that sit just before that next key.
func (d *fmDoc) span(i int) (start, end int) {
	sl := d.root.Content[i].Line - 1
	el := d.nLines
	if i+2 < len(d.root.Content) {
		el = d.root.Content[i+2].Line - 1
	}
	for el > sl+1 {
		t := d.lineText(el - 1)
		if strings.TrimSpace(t) == "" || strings.HasPrefix(t, "#") {
			el--
			continue
		}
		break
	}
	return d.from + d.lineOff(sl), d.from + d.lineOff(el)
}

// aliasedKeys returns the root keys (by index in root.Content) that hold an
// anchored node an alias in another key refers to. It walks the document once
// and never follows an alias.
func (d *fmDoc) aliasedKeys() map[int]bool {
	anchorOwner := map[*yaml.Node]int{}
	type use struct {
		target *yaml.Node
		owner  int
	}
	var uses []use
	var walk func(n *yaml.Node, owner int)
	walk = func(n *yaml.Node, owner int) {
		if n.Kind == yaml.AliasNode {
			uses = append(uses, use{n.Alias, owner})
			return
		}
		if n.Anchor != "" {
			anchorOwner[n] = owner
		}
		for _, c := range n.Content {
			walk(c, owner)
		}
	}
	for i := 0; i+1 < len(d.root.Content); i += 2 {
		walk(d.root.Content[i], i)
		walk(d.root.Content[i+1], i)
	}
	out := map[int]bool{}
	for _, u := range uses {
		if o, ok := anchorOwner[u.target]; ok && o != u.owner {
			out[o] = true
		}
	}
	return out
}

// hasBreak reports whether s holds a character yaml.v3 ends a line at, other
// than LF.
func hasBreak(s string) bool { return strings.ContainsAny(s, "\r\u0085  ") }

// quoteBreaks sets every string scalar of n that holds a break character
// other than LF to double quotes, where yaml.v3 writes them as escapes.
// Written raw, such a character would start a new line for every reader that
// counts it.
func quoteBreaks(n *yaml.Node) {
	if n.Kind == yaml.ScalarNode && n.Tag == "!!str" && hasBreak(n.Value) {
		n.Style = yaml.DoubleQuotedStyle
	}
	for _, c := range n.Content {
		quoteBreaks(c)
	}
}

// encodeKeys encodes m as YAML keys (sorted by name, indent 2) in the given
// line ending. A string (or key) with NEL, LS, PS or CR is written
// double-quoted and escaped, never raw.
func encodeKeys(m map[string]any, eol string) (string, error) {
	out, err := yamlText(m)
	if err != nil {
		return "", fmt.Errorf("failed to encode frontmatter: %w", err)
	}
	if hasBreak(out) {
		var n yaml.Node
		if err := n.Encode(m); err != nil {
			return "", fmt.Errorf("failed to encode frontmatter: %w", err)
		}
		quoteBreaks(&n)
		if out, err = yamlText(&n); err != nil {
			return "", fmt.Errorf("failed to encode frontmatter: %w", err)
		}
	}
	if eol != "\n" {
		out = strings.ReplaceAll(out, "\n", eol)
	}
	return out, nil
}

// delimiterLine reports whether a line of text would end the frontmatter.
func delimiterLine(text string) bool {
	for _, l := range strings.Split(text, "\n") {
		if strings.TrimSpace(l) == frontmatterDelimiter {
			return true
		}
	}
	return false
}

// encodeKey encodes one key and refuses a text that has a line of only ---,
// which would close the frontmatter early.
func encodeKey(key string, value any, eol string) (string, error) {
	text, err := encodeKeys(map[string]any{key: value}, eol)
	if err != nil {
		return "", err
	}
	if delimiterLine(text) {
		return "", refuse("the value for frontmatter key %s has a line that is just ---, which would end the frontmatter early", keyName(key))
	}
	return text, nil
}

// checkNewKey refuses a key name YAML can only write as an explicit "? " key,
// which this editor could not edit afterwards.
func checkNewKey(k string) error {
	if strings.Contains(k, "\n") {
		return refuse("frontmatter key %s has a line break, which YAML can only write as an explicit ? key; such a key cannot be edited later", keyName(k))
	}
	return nil
}

func sortedKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// UpdateFrontmatter merges updates into the frontmatter of content and keeps
// the body. Only the lines of the keys that really change are rewritten: the
// order, comments, quoting and layout of every other key stay as they were.
// A nil value deletes a key; new keys go after the last line of the
// frontmatter in name order. When nothing changes, content is returned as it
// is. A trailing comment on the lines of a replaced key goes with its old
// value, and so does a comment indented inside those lines (one at column 0
// before the next key stays). A frontmatter that cannot be edited one key at
// a time is refused with an *EditRefusedError and nothing changed: one that
// is not a block mapping, holds more than one YAML document or a "..." line,
// has an explicit "?" key, or a key whose value an alias elsewhere depends on.
func UpdateFrontmatter(content string, updates map[string]interface{}) (string, error) {
	// The byte order mark, if any, stays first, once. A second one is part of
	// the first line, so the note has no frontmatter.
	prefix := ""
	body := content
	if strings.HasPrefix(content, bom) {
		prefix, body = bom, stripBOM(content)
	}
	d, found, err := scanFrontmatter(body)
	if err != nil {
		return "", err
	}
	if !found {
		return updateWithoutFrontmatter(content, prefix, body, updates)
	}

	type edit struct {
		key    string
		value  any
		delete bool
	}
	var changes []edit
	for _, k := range sortedKeys(updates) {
		v := updates[k]
		idx, present := d.keyIdx[k]
		if v != nil && !present {
			if err := checkNewKey(k); err != nil {
				return "", err
			}
		}
		if v == nil {
			if present {
				changes = append(changes, edit{key: k, delete: true})
			} else if _, merged := d.data[k]; merged {
				return "", refuse("frontmatter key %s comes from a merge key (<<) and cannot be deleted one key at a time", keyName(k))
			}
			continue
		}
		if present {
			node := d.root.Content[idx+1]
			if s, ok := v.(string); ok && node.Kind == yaml.ScalarNode && node.Tag == "!!timestamp" && node.Value == s {
				continue // the same date, written as text
			}
			if sameYAML(d.data[k], v) {
				continue // also for an alias key: its value is already the one asked for
			}
		}
		changes = append(changes, edit{key: k, value: v})
	}
	if len(changes) == 0 {
		return content, nil
	}

	if d.root != nil {
		for i := 0; i+1 < len(d.root.Content); i += 2 {
			if err := d.checkKey(i); err != nil {
				return "", err
			}
		}
	}

	type piece struct {
		start, end int
		text       string
	}
	var pieces []piece
	appendKeys := map[string]any{}
	touched := map[string]bool{}
	var aliased map[int]bool
	for _, c := range changes {
		touched[c.key] = true
		idx, present := d.keyIdx[c.key]
		if !present {
			appendKeys[c.key] = c.value
			continue
		}
		if !c.delete && d.root.Content[idx+1].Kind == yaml.AliasNode {
			return "", refuse("frontmatter key %s is an alias of another value", keyText(d.root.Content[idx]))
		}
		if aliased == nil {
			aliased = d.aliasedKeys() // once per edit, not once per key
		}
		if aliased[idx] {
			return "", refuse("frontmatter key %s has a value that other keys refer to by alias", keyText(d.root.Content[idx]))
		}
		start, end := d.span(idx)
		text := ""
		if !c.delete {
			if text, err = encodeKey(c.key, c.value, d.eol); err != nil {
				return "", err
			}
		}
		pieces = append(pieces, piece{start, end, text})
	}
	sort.Slice(pieces, func(i, j int) bool { return pieces[i].start < pieces[j].start })

	var out strings.Builder
	out.WriteString(prefix)
	pos := 0
	for _, p := range pieces {
		out.WriteString(d.text[pos:p.start])
		out.WriteString(p.text)
		pos = p.end
	}
	out.WriteString(d.text[pos:d.to])
	if len(appendKeys) > 0 {
		text, err := encodeKeys(appendKeys, d.eol)
		if err != nil {
			return "", err
		}
		if delimiterLine(text) {
			for _, k := range sortedKeys(appendKeys) {
				if _, err := encodeKey(k, appendKeys[k], d.eol); err != nil {
					return "", err
				}
			}
		}
		out.WriteString(text)
	}
	out.WriteString(d.text[d.to:])
	result := out.String()

	// Never leave a note whose frontmatter cannot be read back, and never
	// change a key the caller did not name. The old and the new text are read
	// the same way (scanFrontmatter), final line break included.
	back, _, err := scanFrontmatter(stripBOM(result))
	if err != nil {
		var r *EditRefusedError
		if errors.As(err, &r) {
			return "", err
		}
		return "", &EditRefusedError{Msg: fmt.Sprintf("the frontmatter to write would not be readable back (%v)", err), Err: err}
	}
	if back == nil || !verifyEdit(d.data, back.data, updates, touched) {
		return "", refuse("the frontmatter could not be edited without changing other keys")
	}
	return result, nil
}

// verifyEdit checks the edited frontmatter against the old one: an untouched
// key decodes to its old value and a touched key to the new one, or is gone.
func verifyEdit(old, got map[string]any, updates map[string]any, touched map[string]bool) bool {
	want := 0
	for k, v := range old {
		if touched[k] {
			continue
		}
		g, ok := got[k]
		if !ok || !sameYAML(v, g) {
			return false
		}
		want++
	}
	for k := range touched {
		v := updates[k]
		g, ok := got[k]
		if v == nil {
			if ok {
				return false
			}
			continue
		}
		if !ok || !sameYAML(v, g) {
			return false
		}
		want++
	}
	return len(got) == want
}

// updateWithoutFrontmatter handles a note that has none: no real change
// returns it as it is, otherwise a new block is prepended.
func updateWithoutFrontmatter(content, prefix, body string, updates map[string]interface{}) (string, error) {
	set := map[string]any{}
	for k, v := range updates {
		if v != nil {
			if err := checkNewKey(k); err != nil {
				return "", err
			}
			set[k] = v
		}
	}
	if len(set) == 0 {
		return content, nil
	}
	text, err := encodeKeys(set, "\n")
	if err != nil {
		return "", err
	}
	if delimiterLine(text) {
		for _, k := range sortedKeys(set) {
			if _, err := encodeKey(k, set[k], "\n"); err != nil {
				return "", err
			}
		}
	}
	header := frontmatterDelimiter + "\n" + text + frontmatterDelimiter + "\n"
	// The read side refuses some frontmatter it can be asked to write (a "<<"
	// key with a scalar value, thousands of keys).
	if _, _, err := parseFrontmatter(header); err != nil {
		return "", &EditRefusedError{Msg: fmt.Sprintf("the frontmatter to write would not be readable back (%v)", err), Err: err}
	}
	return prefix + header + body, nil
}
