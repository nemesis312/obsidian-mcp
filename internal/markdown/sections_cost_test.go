package markdown_test

import (
	"strings"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
)

// headingsWithin fails when Headings(content) takes longer than d (scaled for
// the race detector by limit) and returns its result.
func headingsWithin(t *testing.T, content string, d time.Duration) []markdown.Heading {
	t.Helper()
	start := time.Now()
	hs := markdown.Headings(content)
	if el := time.Since(start); el > limit(d) {
		t.Fatalf("Headings on %d bytes took %v, want under %v", len(content), el, limit(d))
	}
	return hs
}

const costLimit = 2 * time.Second

func TestHeadingsCostParagraphLines(t *testing.T) {
	content := strings.Repeat("some words\n", 100_000)
	if hs := headingsWithin(t, content, costLimit); len(hs) != 0 {
		t.Fatalf("got %d headings, want 0", len(hs))
	}
}

func TestHeadingsCostParagraphEndingInSetext(t *testing.T) {
	content := strings.Repeat("some words\n", 100_000) + "---\n"
	hs := headingsWithin(t, content, costLimit)
	if len(hs) != 1 || hs[0].Level != 2 || hs[0].Start != len(content)-len("some words\n---\n") {
		t.Fatalf("got %+v, want one level-2 heading on the last paragraph line", hs)
	}
}

func TestHeadingsCostManySetext(t *testing.T) {
	content := strings.Repeat("Title\n=====\n", 50_000)
	if hs := headingsWithin(t, content, costLimit); len(hs) != 50_000 {
		t.Fatalf("got %d headings, want 50000", len(hs))
	}
}

func TestHeadingsCostAlternatingLevels(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 50_000; i++ {
		b.WriteString("# deep\n###### shallow\n")
	}
	hs := headingsWithin(t, b.String(), costLimit)
	if len(hs) != 100_000 {
		t.Fatalf("got %d headings, want 100000", len(hs))
	}
}

func TestHeadingsCostDeepeningThenFlat(t *testing.T) {
	content := "# a\n## b\n### c\n#### d\n##### e\n" + strings.Repeat("###### f\n", 100_000)
	if hs := headingsWithin(t, content, costLimit); len(hs) != 100_005 {
		t.Fatalf("got %d headings, want 100005", len(hs))
	}
}

func TestHeadingsCostCRLF(t *testing.T) {
	content := strings.Repeat("some words\r\n", 100_000) + "===\r\n"
	if hs := headingsWithin(t, content, costLimit); len(hs) != 1 || hs[0].Level != 1 {
		t.Fatalf("got %d headings, want one level-1", len(hs))
	}
}

func TestHeadingsCostOneGiantLine(t *testing.T) {
	content := strings.Repeat("word ", 200_000) // ~1 MB, no newline
	if hs := headingsWithin(t, content, costLimit); len(hs) != 0 {
		t.Fatalf("got %d headings, want 0", len(hs))
	}
}

func TestHeadingsCostListLines(t *testing.T) {
	// A list item early in a long paragraph makes every later setext
	// candidate "not plain"; the scan must still be linear.
	content := "- item\n" + strings.Repeat("some words\n", 100_000)
	if hs := headingsWithin(t, content, costLimit); len(hs) != 0 {
		t.Fatalf("got %d headings, want 0", len(hs))
	}
}
