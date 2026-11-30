package markdown

import (
	"bytes"
	"errors"
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

const frontmatterDelimiter = "---"

// Frontmatter represents YAML metadata at the start of a note
type Frontmatter struct {
	Data map[string]interface{}
	Raw  string
}

// ParseFrontmatter extracts YAML frontmatter from markdown content. A leading
// byte order mark is skipped. A frontmatter that is invalid, repeats a key or
// is too complex to decode in bounded time (see checkYAMLNode) is an error,
// so every caller refuses it alike.
func ParseFrontmatter(content string) (*Frontmatter, string, error) {
	lines := strings.Split(strings.TrimPrefix(content, bom), "\n")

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

	var body string
	if endIdx+1 < len(lines) {
		body = strings.Join(lines[endIdx+1:], "\n")
	}

	// Parse YAML
	var data map[string]interface{}
	if len(fmRaw) > 0 {
		var doc yaml.Node
		if err := yaml.Unmarshal([]byte(fmRaw), &doc); err != nil {
			return nil, content, fmt.Errorf("invalid frontmatter YAML: %w", err)
		}
		if err := checkYAMLNode(&doc); err != nil {
			return nil, content, fmt.Errorf("invalid frontmatter YAML: %w", err)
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

	return fm, body, nil
}

// maxMappingWork bounds the sum, over every mapping of a frontmatter, of the
// square of its number of keys. yaml.v3 compares every pair of keys of a
// mapping when it decodes one, so this bounds the decode time. Measured on an
// Apple M5 Pro without -race: the worst accepted input (one mapping of 5,000
// distinct keys, or 25 mappings of 1,000) decodes in about 25 to 35 ms; 20,000
// distinct flow keys took 310 ms. A legitimate note has tens of keys (200
// keys use 40,000 of the 25,000,000).
const maxMappingWork = 25_000_000

var (
	errDuplicateKey = errors.New("duplicate key")
	errTooComplex   = errors.New("too complex to parse")
)

type mapKey struct {
	kind  yaml.Kind
	value string
}

// checkYAMLNode refuses a parsed frontmatter that yaml.v3 would take long to
// decode: a mapping with a repeated key (decoding it fails anyway, but only
// after quadratic time and a quadratic number of errors) or too many keys
// (see maxMappingWork). It walks the tree once, iteratively, and never
// follows an alias, so it costs time linear in the size of the text.
func checkYAMLNode(doc *yaml.Node) error {
	work := 0
	stack := []*yaml.Node{doc}
	for len(stack) > 0 {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if n.Kind == yaml.MappingNode {
			k := len(n.Content) / 2
			work += k * k
			if work > maxMappingWork {
				return errTooComplex
			}
			seen := make(map[mapKey]struct{}, k)
			for i := 0; i+1 < len(n.Content); i += 2 {
				key := mapKey{n.Content[i].Kind, n.Content[i].Value}
				if _, dup := seen[key]; dup {
					return errDuplicateKey
				}
				seen[key] = struct{}{}
			}
		}
		stack = append(stack, n.Content...)
	}
	return nil
}

// UpdateFrontmatter replaces frontmatter in markdown while preserving body
func UpdateFrontmatter(content string, updates map[string]interface{}) (string, error) {
	if strings.HasPrefix(content, bom) {
		// The byte order mark stays first, once.
		out, err := UpdateFrontmatter(strings.TrimPrefix(content, bom), updates)
		if err != nil {
			return "", err
		}
		return bom + out, nil
	}
	fm, body, err := ParseFrontmatter(content)
	if err != nil {
		return "", err
	}

	// Merge updates
	if fm == nil {
		fm = &Frontmatter{Data: make(map[string]interface{})}
	}
	if fm.Data == nil {
		fm.Data = make(map[string]interface{})
	}

	for k, v := range updates {
		if v == nil {
			delete(fm.Data, k)
		} else {
			fm.Data[k] = v
		}
	}

	// Serialize updated frontmatter
	var yamlBuf bytes.Buffer
	encoder := yaml.NewEncoder(&yamlBuf)
	encoder.SetIndent(2)

	if err := encoder.Encode(fm.Data); err != nil {
		return "", fmt.Errorf("failed to encode frontmatter: %w", err)
	}
	encoder.Close()

	yamlStr := strings.TrimSpace(yamlBuf.String())

	// Reconstruct note
	var result strings.Builder
	result.WriteString(frontmatterDelimiter + "\n")
	result.WriteString(yamlStr + "\n")
	result.WriteString(frontmatterDelimiter + "\n")
	result.WriteString(body)

	return result.String(), nil
}

// HasFrontmatter checks if content has frontmatter
func HasFrontmatter(content string) bool {
	lines := strings.Split(strings.TrimPrefix(content, bom), "\n")
	return len(lines) >= 3 && strings.TrimSpace(lines[0]) == frontmatterDelimiter
}
