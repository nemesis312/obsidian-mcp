package markdown

import (
	"bytes"
	"fmt"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// errNotBlockMapping is the refusal for a frontmatter that cannot be edited
// one key at a time.
const errNotBlockMapping = "the frontmatter is not a block mapping of keys (it is a flow mapping such as {a: 1}, a list or a plain value), " +
	"so a key cannot be changed without rewriting all of it; nothing was written. Edit it with patch_note"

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

// fmDoc is a frontmatter located inside a note without a BOM.
type fmDoc struct {
	lines   []string // the whole note, one element per line, terminators kept
	first   int      // index of the first line after the opening delimiter
	end     int      // index of the closing delimiter line
	eol     string
	rootDoc *yaml.Node
	root    *yaml.Node // block mapping, or nil when there are no keys
	data    map[string]any
	keyIdx  map[string]int // key name to index of its node in root.Content
}

// scanFrontmatter finds and parses the frontmatter of content with every
// check ParseFrontmatter makes. found is false when the note has none.
func scanFrontmatter(content string) (d *fmDoc, found bool, err error) {
	lines := strings.SplitAfter(content, "\n")
	if len(lines) < 3 || strings.TrimSpace(lines[0]) != frontmatterDelimiter {
		return nil, false, nil
	}
	end := -1
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == frontmatterDelimiter {
			end = i
			break
		}
	}
	if end == -1 {
		return nil, true, fmt.Errorf("unclosed frontmatter delimiter")
	}
	raw := strings.TrimSuffix(strings.Join(lines[1:end], ""), "\n")
	if err := checkFrontmatterSize(len(raw)); err != nil {
		return nil, true, err
	}
	d = &fmDoc{lines: lines, first: 1, end: end, eol: "\n", keyIdx: map[string]int{}}
	if strings.HasSuffix(lines[0], "\r\n") {
		d.eol = "\r\n"
	}
	if len(raw) == 0 {
		return d, true, nil
	}
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(raw), &doc); err != nil {
		return nil, true, fmt.Errorf("invalid frontmatter YAML: %w", err)
	}
	if err := checkYAMLNode(&doc); err != nil {
		return nil, true, err
	}
	if doc.Kind == 0 || len(doc.Content) == 0 {
		return d, true, nil // comments only
	}
	d.rootDoc = &doc
	root := doc.Content[0]
	if root.Kind == yaml.ScalarNode && root.Tag == "!!null" {
		return d, true, nil
	}
	if root.Kind != yaml.MappingNode || root.Style&yaml.FlowStyle != 0 {
		return nil, true, fmt.Errorf("%s", errNotBlockMapping)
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

// span is the line range [start, end) of one top-level key: from its line
// to the line before the next key, less the blank and column-0 comment lines
// that sit just before that next key.
func (d *fmDoc) span(i int) (start, end int) {
	start = d.first + d.root.Content[i].Line - 1
	limit := d.end
	if i+2 < len(d.root.Content) {
		limit = d.first + d.root.Content[i+2].Line - 1
	}
	end = limit
	for end > start+1 {
		t := d.lines[end-1]
		if strings.TrimSpace(t) == "" || strings.HasPrefix(t, "#") {
			end--
			continue
		}
		break
	}
	return start, end
}

// aliasedElsewhere reports whether a node inside sub is the target of an
// alias outside it. The walk never follows an alias.
func aliasedElsewhere(doc, sub *yaml.Node) bool {
	inside := map[*yaml.Node]bool{}
	var mark func(n *yaml.Node)
	mark = func(n *yaml.Node) {
		inside[n] = true
		if n.Kind == yaml.AliasNode {
			return
		}
		for _, c := range n.Content {
			mark(c)
		}
	}
	mark(sub)
	found := false
	var walk func(n *yaml.Node)
	walk = func(n *yaml.Node) {
		if found {
			return
		}
		if n.Kind == yaml.AliasNode {
			if !inside[n] && inside[n.Alias] {
				found = true
			}
			return
		}
		for _, c := range n.Content {
			walk(c)
		}
	}
	walk(doc)
	return found
}

// encodeKeys encodes m as YAML keys (sorted by name, indent 2) in the given
// line ending.
func encodeKeys(m map[string]any, eol string) (string, error) {
	out, err := yamlText(m)
	if err != nil {
		return "", fmt.Errorf("failed to encode frontmatter: %w", err)
	}
	if eol != "\n" {
		out = strings.ReplaceAll(out, "\n", eol)
	}
	return out, nil
}

// UpdateFrontmatter merges updates into the frontmatter of content and keeps
// the body. Only the lines of the keys that really change are rewritten: the
// order, comments, quoting and layout of every other key stay as they were.
// A nil value deletes a key; new keys go after the last line of the
// frontmatter in name order. When nothing changes, content is returned as it
// is. A trailing comment on the lines of a replaced key goes with its old
// value. A frontmatter that is not a block mapping, and a key whose value
// an alias elsewhere depends on, are refused with nothing changed.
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
	for k, v := range updates {
		idx, present := d.keyIdx[k]
		if v == nil {
			if present {
				changes = append(changes, edit{key: k, delete: true})
			} else if _, merged := d.data[k]; merged {
				return "", fmt.Errorf("frontmatter key %q comes from a merge key (<<) and cannot be deleted one key at a time; nothing was written. Edit it with patch_note", k)
			}
			continue
		}
		if present {
			node := d.root.Content[idx+1]
			if node.Kind == yaml.AliasNode {
				return "", fmt.Errorf("frontmatter key %q is an alias of another value; nothing was written. Edit it with patch_note", k)
			}
			if s, ok := v.(string); ok && node.Kind == yaml.ScalarNode && node.Tag == "!!timestamp" && node.Value == s {
				continue // the same date, written as text
			}
			if sameYAML(d.data[k], v) {
				continue
			}
		}
		changes = append(changes, edit{key: k, value: v})
	}
	if len(changes) == 0 {
		return content, nil
	}
	sort.Slice(changes, func(i, j int) bool { return changes[i].key < changes[j].key })

	replace := map[int]string{} // first line of a span -> new text ("" deletes)
	skip := map[int]int{}       // first line of a span -> line after it
	appendKeys := map[string]any{}
	touched := map[string]bool{}
	for _, c := range changes {
		touched[c.key] = true
		idx, present := d.keyIdx[c.key]
		if !present {
			appendKeys[c.key] = c.value
			continue
		}
		if aliasedElsewhere(d.rootDoc, d.root.Content[idx+1]) {
			return "", fmt.Errorf("frontmatter key %q has a value that other keys refer to by alias; nothing was written. Edit it with patch_note", c.key)
		}
		start, end := d.span(idx)
		skip[start] = end
		if c.delete {
			replace[start] = ""
			continue
		}
		text, err := encodeKeys(map[string]any{c.key: c.value}, d.eol)
		if err != nil {
			return "", err
		}
		replace[start] = text
	}

	var out strings.Builder
	out.WriteString(prefix)
	for i := 0; i < d.end; i++ {
		if end, ok := skip[i]; ok {
			out.WriteString(replace[i])
			i = end - 1
			continue
		}
		out.WriteString(d.lines[i])
	}
	if len(appendKeys) > 0 {
		text, err := encodeKeys(appendKeys, d.eol)
		if err != nil {
			return "", err
		}
		out.WriteString(text)
	}
	for _, l := range d.lines[d.end:] {
		out.WriteString(l)
	}
	result := out.String()

	// Never leave a note whose frontmatter cannot be read back, and never
	// change a key the caller did not name.
	back, _, err := parseFrontmatter(stripBOM(result))
	if err != nil {
		return "", fmt.Errorf("the frontmatter to write would not be readable back (%w); nothing was written", err)
	}
	if back == nil || !verifyEdit(d.data, back.Data, updates, touched) {
		return "", fmt.Errorf("the frontmatter could not be edited without changing other keys; nothing was written. Edit it with patch_note")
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
	header := frontmatterDelimiter + "\n" + text + frontmatterDelimiter + "\n"
	// The read side refuses some frontmatter it can be asked to write (a "<<"
	// key with a scalar value, thousands of keys, a "---" line inside a
	// string).
	if _, _, err := parseFrontmatter(header); err != nil {
		return "", fmt.Errorf("the frontmatter to write would not be readable back (%w); nothing was written", err)
	}
	return prefix + header + body, nil
}
