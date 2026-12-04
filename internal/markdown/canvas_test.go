package markdown_test

import (
	"strings"
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
)

// Decode errors are plain words: no Go type or field names.
func TestParseCanvasErrorsArePlain(t *testing.T) {
	for _, in := range []string{
		`{"nodes":[{"id":5}],"edges":[]}`,
		`{"nodes":"x"}`,
		`[1,2]`,
		`{nope`,
		`{"nodes":[`,
		``,
	} {
		_, err := markdown.ParseCanvas([]byte(in))
		if err == nil {
			t.Errorf("%q: want an error", in)
			continue
		}
		for _, leak := range []string{"CanvasNode", "CanvasEdge", "markdown.", "Go struct", "Go value", "nodes.id"} {
			if strings.Contains(err.Error(), leak) {
				t.Errorf("%q: error leaks %q: %v", in, leak, err)
			}
		}
		if !strings.HasPrefix(err.Error(), "invalid canvas JSON") {
			t.Errorf("%q: error = %v", in, err)
		}
	}
}
