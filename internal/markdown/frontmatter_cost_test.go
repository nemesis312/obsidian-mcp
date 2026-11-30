package markdown_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/internal/markdown"
	"github.com/nemesis312/obsidian-mcp/internal/testvault"
)

// limit scales a time limit under the race detector.
func limit(d time.Duration) time.Duration {
	if testvault.RaceEnabled {
		return d * 15
	}
	return d
}

func flowNote(entry func(i int) string, n int) string {
	var b strings.Builder
	b.WriteString("---\nx: {")
	for i := 0; i < n; i++ {
		b.WriteString(entry(i))
		b.WriteString(", ")
	}
	b.WriteString("}\n---\nbody\n")
	return b.String()
}

func blockNote(n int) string {
	var b strings.Builder
	b.WriteString("---\n")
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "key%d: v\n", i)
	}
	b.WriteString("---\nbody\n")
	return b.String()
}

func nestedNote(maps, keys int) string {
	var b strings.Builder
	b.WriteString("---\n")
	for m := 0; m < maps; m++ {
		fmt.Fprintf(&b, "m%d:\n", m)
		for i := 0; i < keys; i++ {
			fmt.Fprintf(&b, "  k%d: v\n", i)
		}
	}
	b.WriteString("---\nbody\n")
	return b.String()
}

// A frontmatter under 256 KiB must never make parsing slow. yaml.v3 checks
// duplicate keys in quadratic time, and much slower when they do repeat.
func TestParseFrontmatterBoundedCost(t *testing.T) {
	tests := []struct {
		name    string
		content string
		wantErr bool
	}{
		{"20000 repeated flow keys", flowNote(func(int) string { return "a: 1" }, 20000), true},
		{"4000 repeated block keys", "---\n" + strings.Repeat("a: 1\n", 4000) + "---\n", true},
		{"22000 distinct flow keys", flowNote(func(i int) string { return fmt.Sprintf("a%d: 1", i) }, 22000), true},
		{"20000 distinct block keys", blockNote(20000), true},
		{"12 maps of 2000 keys", nestedNote(12, 2000), true},
		{"nested repeated keys", "---\na:\n  b: {c: 1, c: 2}\n---\n", true},
		{"worst accepted: 4900 block keys", blockNote(4900), false},
		{"worst accepted: 5 maps of 2000 keys", nestedNote(5, 2000), false},
		{"legit: 200 keys", blockNote(200), false},
		{"legit: lists and maps", "---\ntags: [a, b]\nrelations:\n  supersedes: [\"[[A]]\"]\nnested:\n  x: {y: [1, 2, {z: 3}]}\n---\n", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if len(tt.content) >= markdown.MaxFrontmatterBytes {
				t.Fatalf("test input is %d bytes, want under the 256 KiB frontmatter limit", len(tt.content))
			}
			start := time.Now()
			fm, _, err := markdown.ParseFrontmatter(tt.content)
			if d := time.Since(start); d > limit(150*time.Millisecond) {
				t.Errorf("ParseFrontmatter took %v", d)
			}
			if (err != nil) != tt.wantErr {
				t.Errorf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr && (fm == nil || len(fm.Data) == 0) {
				t.Errorf("legitimate frontmatter not parsed: %v", fm)
			}
			start = time.Now()
			markdown.ParseRelations(tt.content)
			if d := time.Since(start); d > limit(150*time.Millisecond) {
				t.Errorf("ParseRelations took %v", d)
			}
		})
	}
}

func TestParseFrontmatterLegitLargeKeepsData(t *testing.T) {
	fm, _, err := markdown.ParseFrontmatter(blockNote(200))
	if err != nil || fm == nil || len(fm.Data) != 200 || fm.Data["key199"] != "v" {
		t.Fatalf("200 keys: %v, %v", fm, err)
	}
}

func TestParseFrontmatterAliases(t *testing.T) {
	lines := []string{"x: &a0 [z, z, z, z, z, z, z, z, z]"}
	for i := 1; i < 40; i++ {
		prev := fmt.Sprintf("*a%d", i-1)
		lines = append(lines, fmt.Sprintf("x%d: &a%d [%s]", i, i, strings.TrimSuffix(strings.Repeat(prev+", ", 9), ", ")))
	}
	lines = append(lines, "relations:", "  bomb: *a39")
	content := note(lines...)
	start := time.Now()
	markdown.ParseFrontmatter(content)
	markdown.ParseRelations(content)
	if d := time.Since(start); d > limit(150*time.Millisecond) {
		t.Errorf("alias bomb took %v", d)
	}
}

func TestParseFrontmatterBOM(t *testing.T) {
	const bom = "\ufeff"
	fm, body, err := markdown.ParseFrontmatter(bom + "---\ntitle: T\n---\nbody\n")
	if err != nil || fm == nil || fm.Data["title"] != "T" || body != "body\n" {
		t.Errorf("BOM note: fm=%v body=%q err=%v", fm, body, err)
	}
	if !markdown.HasFrontmatter(bom + "---\ntitle: T\n---\nbody\n") {
		t.Errorf("HasFrontmatter ignores a BOM-prefixed note")
	}
	// No frontmatter: the content comes back untouched.
	fm, body, err = markdown.ParseFrontmatter(bom + "text\n")
	if err != nil || fm != nil || body != bom+"text\n" {
		t.Errorf("BOM note without frontmatter: fm=%v body=%q err=%v", fm, body, err)
	}
}

func TestUpdateFrontmatterKeepsBOM(t *testing.T) {
	const bom = "\ufeff"
	got, err := markdown.UpdateFrontmatter(bom+"---\ntitle: T\n---\nbody\n", map[string]interface{}{"a": 1})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got, bom+"---\n") || strings.Count(got, bom) != 1 || !strings.HasSuffix(got, "---\nbody\n") {
		t.Errorf("with frontmatter: %q", got)
	}
	got, err = markdown.UpdateFrontmatter(bom+"body\n", map[string]interface{}{"a": 1})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got, bom+"---\n") || strings.Count(got, bom) != 1 || !strings.HasSuffix(got, "---\nbody\n") {
		t.Errorf("without frontmatter: %q", got)
	}
}
