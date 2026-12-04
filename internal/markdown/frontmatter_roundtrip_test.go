package markdown_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
)

// UpdateFrontmatter never returns frontmatter that ParseFrontmatter refuses.
func TestUpdateFrontmatterRefusesWhatCannotBeReadBack(t *testing.T) {
	many := map[string]any{}
	for i := 0; i < 5000; i++ {
		many[fmt.Sprintf("key%d", i)] = i
	}
	for name, updates := range map[string]map[string]any{
		"merge key with a scalar": {"<<": "str"},
		"5000 keys":               many,
	} {
		out, err := markdown.UpdateFrontmatter("body\n", updates)
		if err == nil {
			// Whatever it wrote must parse.
			if _, _, perr := markdown.ParseFrontmatter(out); perr != nil {
				t.Errorf("%s: wrote frontmatter the read side refuses: %v", name, perr)
			}
			t.Errorf("%s: want an error", name)
			continue
		}
		if !strings.Contains(err.Error(), "nothing was written") {
			t.Errorf("%s: err = %v, want it to say nothing was written", name, err)
		}
	}
	out, err := markdown.UpdateFrontmatter("body\n", map[string]any{"title": "ok", "tags": []string{"a"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := markdown.ParseFrontmatter(out); err != nil {
		t.Errorf("valid frontmatter is refused on read: %v", err)
	}
}
