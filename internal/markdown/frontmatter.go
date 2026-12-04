package markdown

import (
	"fmt"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

const frontmatterDelimiter = "---"

// Frontmatter represents YAML metadata at the start of a note
type Frontmatter struct {
	Data map[string]interface{}
	Raw  string
	// doc is the parsed YAML, kept so ScalarText can read a value as it is
	// written. It is nil when there is no YAML.
	doc *yaml.Node
}

// ScalarText returns the text of the top-level scalar value of key as the
// YAML source writes it, not as YAML decodes it: 2026-12-01, 007, 1e3, 0x1F,
// 1.50 and 12345678901234567890123 come back unchanged, where Data holds a
// time, 7, 1000, 31, 1.5 and a float. A quoted or block string is its
// unescaped text. ok is false when the key is absent, is not a top-level
// string, integer, float, boolean or timestamp (a null, a list, a map), or
// is only reached through a merge key; the caller falls back to Data.
func (f *Frontmatter) ScalarText(key string) (text string, ok bool) {
	if f == nil || f.doc == nil || f.doc.Kind != yaml.DocumentNode || len(f.doc.Content) == 0 {
		return "", false
	}
	m := f.doc.Content[0]
	if m.Kind != yaml.MappingNode {
		return "", false
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		k := m.Content[i]
		if k.Kind != yaml.ScalarNode || k.Value != key {
			continue
		}
		v := m.Content[i+1]
		for depth := 0; v.Kind == yaml.AliasNode && v.Alias != nil && depth < 8; depth++ {
			v = v.Alias
		}
		if v.Kind != yaml.ScalarNode {
			return "", false
		}
		switch v.ShortTag() {
		case "!!str", "!!int", "!!float", "!!bool", "!!timestamp":
			return v.Value, true
		}
		return "", false
	}
	return "", false
}

// stripBOM removes exactly one leading byte order mark.
func stripBOM(content string) string { return strings.TrimPrefix(content, bom) }

// ParseFrontmatter extracts YAML frontmatter from markdown content. One
// leading byte order mark is skipped. A frontmatter that is invalid, repeats a
// key, is over MaxFrontmatterBytes or is too complex to decode in bounded time
// (see checkYAMLNode) is an error, so every caller refuses it alike.
func ParseFrontmatter(content string) (*Frontmatter, string, error) {
	fm, body, err := parseFrontmatter(stripBOM(content))
	if fm == nil {
		body = content // no frontmatter: the whole content, BOM included
	}
	return fm, body, err
}

// parseFrontmatter is ParseFrontmatter for content without a BOM.
func parseFrontmatter(content string) (*Frontmatter, string, error) {
	lines := strings.Split(content, "\n")

	// Must start with ---
	if len(lines) < 3 || strings.TrimSpace(lines[0]) != frontmatterDelimiter {
		return nil, content, nil // No frontmatter
	}

	// Find closing ---
	endIdx := -1
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == frontmatterDelimiter {
			endIdx = i
			break
		}
	}

	if endIdx == -1 {
		return nil, content, fmt.Errorf("unclosed frontmatter delimiter")
	}

	// Extract frontmatter and body
	fmLines := lines[1:endIdx]
	fmRaw := strings.Join(fmLines, "\n")
	if err := checkFrontmatterSize(len(fmRaw)); err != nil {
		return nil, content, err
	}

	var body string
	if endIdx+1 < len(lines) {
		body = strings.Join(lines[endIdx+1:], "\n")
	}

	// Parse YAML
	var data map[string]interface{}
	var doc yaml.Node
	if len(fmRaw) > 0 {
		// The line break before the closing delimiter belongs to the YAML
		// text: a block scalar in the last key ends with it (clip, keep).
		if err := yaml.Unmarshal([]byte(fmRaw+"\n"), &doc); err != nil {
			return nil, content, fmt.Errorf("invalid frontmatter YAML: %w", err)
		}
		if err := checkYAMLNode(&doc); err != nil {
			return nil, content, err
		}
		if doc.Kind != 0 {
			if err := doc.Decode(&data); err != nil {
				return nil, content, fmt.Errorf("invalid frontmatter YAML: %w", err)
			}
		}
	}

	fm := &Frontmatter{
		Data: data,
		Raw:  fmRaw,
	}
	if doc.Kind != 0 {
		fm.doc = &doc
	}

	return fm, body, nil
}

// checkFrontmatterSize refuses a frontmatter over MaxFrontmatterBytes.
func checkFrontmatterSize(n int) error {
	if n > MaxFrontmatterBytes {
		return fmt.Errorf("frontmatter is too large to parse (%d bytes, the limit is %d)", n, MaxFrontmatterBytes)
	}
	return nil
}

// maxFrontmatterWork bounds the cost of decoding a frontmatter, in abstract
// units that checkYAMLNode adds up: the square of the number of keys of each
// mapping (yaml.v3 compares every pair of keys of a mapping it decodes), plus
// yamlNodeWork per node. An alias is charged the whole cost of what it points
// to every time it is used, because yaml.v3 decodes it again at each use.
// Measured on an Apple M5 Pro without -race, the worst input under the budget
// (flat 3,900 keys, or the same keys in an anchored mapping used a few times)
// decodes in under 30 ms; before aliases were charged, 4,900 keys aliased 100
// times took 1.7 s. A legitimate note has tens of keys: 200 keys cost 60,000.
const (
	maxFrontmatterWork = 16_000_000
	yamlNodeWork       = 100
)

// frontmatterError is a frontmatter refused by checkYAMLNode. Reason is a
// short phrase for RelationIssue; Error has the detail.
type frontmatterError struct{ Reason, msg string }

func (e *frontmatterError) Error() string { return e.msg }

var errTooManyKeys = &frontmatterError{"too many keys",
	"frontmatter has too many keys to parse safely (an alias counts the keys it points to each time it is used)"}

type mapKey struct {
	kind  yaml.Kind
	value string
}

// keyText shows a mapping key in an error: at most 40 runes, with control
// characters escaped.
func keyText(n *yaml.Node) string {
	if n.Kind != yaml.ScalarNode {
		return "(not a string)"
	}
	return keyName(n.Value)
}

// keyName is keyText for a key that is already a string.
func keyName(v string) string {
	if r := []rune(v); len(r) > 40 {
		v = string(r[:40]) + "..."
	}
	return strconv.Quote(v)
}

type nodeChecker struct {
	cost   map[*yaml.Node]int  // cost of each anchored node, once computed
	active map[*yaml.Node]bool // anchored nodes being computed: an alias to one is a cycle
}

// checkYAMLNode refuses a parsed frontmatter that yaml.v3 would take long to
// decode: a mapping with a repeated key (decoding fails anyway, but only
// after quadratic time and a quadratic number of errors) or a cost over
// maxFrontmatterWork (see there). The walk is linear in the size of the text:
// every node is visited once and the cost of an anchored node is remembered,
// so an alias costs a lookup. It never expands an alias. A node that
// contains an alias to itself is refused.
func checkYAMLNode(doc *yaml.Node) error {
	c := nodeChecker{cost: map[*yaml.Node]int{}, active: map[*yaml.Node]bool{}}
	_, err := c.walk(doc)
	return err
}

func (c *nodeChecker) walk(n *yaml.Node) (int, error) {
	if n.Kind == yaml.AliasNode {
		t := n.Alias
		if t == nil || c.active[t] {
			return 0, errTooManyKeys
		}
		cost, ok := c.cost[t]
		if !ok {
			var err error
			if cost, err = c.walk(t); err != nil {
				return 0, err
			}
		}
		return cost + yamlNodeWork, nil
	}
	if n.Anchor != "" {
		if cost, ok := c.cost[n]; ok {
			return cost, nil
		}
		c.active[n] = true
		defer delete(c.active, n)
	}
	total := yamlNodeWork
	if n.Kind == yaml.MappingNode {
		k := len(n.Content) / 2
		total += k * k
		seen := make(map[mapKey]*yaml.Node, k)
		for i := 0; i+1 < len(n.Content); i += 2 {
			key := n.Content[i]
			id := mapKey{key.Kind, key.Value}
			if first, dup := seen[id]; dup {
				return 0, &frontmatterError{"duplicate key", fmt.Sprintf(
					"invalid frontmatter YAML: line %d: mapping key %s already defined at line %d", key.Line, keyText(key), first.Line)}
			}
			seen[id] = key
		}
	}
	if total > maxFrontmatterWork {
		return 0, errTooManyKeys
	}
	for _, child := range n.Content {
		cost, err := c.walk(child)
		if err != nil {
			return 0, err
		}
		total += cost
		if total > maxFrontmatterWork {
			return 0, errTooManyKeys
		}
	}
	if n.Anchor != "" {
		c.cost[n] = total
	}
	return total, nil
}

// HasFrontmatter checks if content has frontmatter
func HasFrontmatter(content string) bool {
	lines := strings.Split(stripBOM(content), "\n")
	return len(lines) >= 3 && strings.TrimSpace(lines[0]) == frontmatterDelimiter
}
