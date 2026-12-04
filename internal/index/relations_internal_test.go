package index

import (
	"strings"
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
)

func TestParseFrontmatterSizeGuard(t *testing.T) {
	block := func(pad int) string {
		return "---\ntitle: T\npad: " + strings.Repeat("a", pad) + "\nrelations:\n  k: \"[[X]]\"\n---\nBody [[Y]].\n"
	}
	big := parse("A.md", block(markdown.MaxFrontmatterBytes))
	if big.Frontmatter != nil {
		t.Errorf("oversized frontmatter was parsed: %d keys", len(big.Frontmatter))
	}
	for _, r := range big.refs {
		if r.rel != "" {
			t.Errorf("oversized frontmatter gave a typed ref %+v", r)
		}
	}
	if len(big.refs) != 2 {
		t.Errorf("oversized: %d refs, want the 2 plain links", len(big.refs))
	}
	small := parse("A.md", block(100))
	if small.Frontmatter["title"] != "T" {
		t.Errorf("small frontmatter = %v", small.Frontmatter)
	}
}
