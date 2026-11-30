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

func aliasLines(n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "c%d: *l\n", i)
	}
	return b.String()
}

// aliasNote has one anchored mapping of keys keys (keys with a long common
// prefix, as in a flow mapping) and uses of it written by use(i).
func aliasNote(keys, uses int, use func(i int) string) string {
	var b strings.Builder
	b.WriteString("---\nbase: &a {")
	for i := 0; i < keys; i++ {
		fmt.Fprintf(&b, "pppppppppppppppppppp%05d: 1, ", i)
	}
	b.WriteString("}\n")
	for i := 0; i < uses; i++ {
		b.WriteString(use(i))
		b.WriteString("\n")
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
		{"4900 keys aliased 100 times", aliasNote(4900, 100, func(i int) string { return fmt.Sprintf("c%d: *a", i) }), true},
		{"4900 keys merged 100 times", aliasNote(4900, 100, func(i int) string { return fmt.Sprintf("c%d: {<<: *a}", i) }), true},
		{"4900 keys merged by list 100 times", aliasNote(4900, 100, func(i int) string { return fmt.Sprintf("c%d: {<<: [*a, *a]}", i) }), true},
		{"3000 keys aliased 200 times", aliasNote(3000, 200, func(i int) string { return fmt.Sprintf("c%d: *a", i) }), true},
		{"1000 keys aliased 240 times", aliasNote(1000, 240, func(i int) string { return fmt.Sprintf("c%d: *a", i) }), true},
		{"alias of an alias", aliasNote(3000, 40, func(i int) string {
			if i == 0 {
				return "b0: &b0 *a"
			}
			return fmt.Sprintf("b%d: &b%d *b%d", i, i, i-1)
		}), true},
		{"self-containing anchor", "---\na: &x [*x]\n---\n", true},
		{"long anchored list aliased 100 times", "---\nl: &l [" + strings.Repeat("1, ", 20000) + "]\n" + aliasLines(100) + "---\n", true},
		{"worst accepted: 3900 block keys", blockNote(3900), false},
		{"worst accepted: 2600 keys aliased once", aliasNote(2600, 1, func(i int) string { return "c: *a" }), false},
		{"worst accepted: 1300 keys aliased 6 times", aliasNote(1300, 6, func(i int) string { return fmt.Sprintf("c%d: *a", i) }), false},
		{"worst accepted: 4900 block keys", blockNote(4900), true},
		{"worst accepted: 3 maps of 2000 keys", nestedNote(3, 2000), false},
		{"legit: 200 keys", blockNote(200), false},
		{"legit: small anchors and merges", "---\ndefaults: &d {a: 1}\nx: *d\ny: {<<: *d, b: 2}\nz:\n  <<: [*d]\n  c: 3\ntags: &t [a, b]\nalso: *t\n---\n", false},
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

func TestParseFrontmatterAliasesStillWork(t *testing.T) {
	fm, _, err := markdown.ParseFrontmatter("---\ndefaults: &d {a: 1}\nx: *d\ny: {<<: *d, b: 2}\ntags: &t [a, b]\nalso: *t\n---\n")
	if err != nil {
		t.Fatal(err)
	}
	x, _ := fm.Data["x"].(map[string]interface{})
	y, _ := fm.Data["y"].(map[string]interface{})
	if x["a"] != 1 || y["a"] != 1 || y["b"] != 2 {
		t.Errorf("aliases not expanded: x=%v y=%v", x, y)
	}
}

func TestParseFrontmatterErrorTexts(t *testing.T) {
	_, _, err := markdown.ParseFrontmatter("---\ntitle: x\na: 1\nb: 2\na: 3\n---\n")
	if err == nil || !strings.Contains(err.Error(), `line 4: mapping key "a" already defined at line 2`) {
		t.Errorf("duplicate key error = %v", err)
	}
	long := strings.Repeat("k", 500)
	_, _, err = markdown.ParseFrontmatter("---\n" + long + ": 1\n" + long + ": 2\n---\n")
	if err == nil || len(err.Error()) > 200 || !strings.Contains(err.Error(), "already defined at line 1") {
		t.Errorf("long key error = %v", err)
	}
	_, _, err = markdown.ParseFrontmatter("---\n\"a\\tb\\u0001\": 1\n\"a\\tb\\u0001\": 2\n---\n")
	if err == nil || strings.ContainsAny(err.Error(), "\t\x01") {
		t.Errorf("control characters in the error: %q", err)
	}
	_, _, err = markdown.ParseFrontmatter(blockNote(20000))
	if err == nil || !strings.Contains(err.Error(), "too many keys") {
		t.Errorf("budget error = %v", err)
	}
}

func TestParseFrontmatterSizeLimit(t *testing.T) {
	big := "---\npad: " + strings.Repeat("a", markdown.MaxFrontmatterBytes) + "\n---\nbody\n"
	fm, _, err := markdown.ParseFrontmatter(big)
	if err == nil || fm != nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("ParseFrontmatter(big) = %v, %v", fm, err)
	}
	if _, err := markdown.UpdateFrontmatter(big, map[string]interface{}{"a": 1}); err == nil {
		t.Errorf("UpdateFrontmatter must refuse an oversized frontmatter, not strip it")
	}
	small := "---\npad: " + strings.Repeat("a", 1000) + "\n---\nbody\n"
	if _, _, err := markdown.ParseFrontmatter(small); err != nil {
		t.Errorf("small frontmatter: %v", err)
	}
}

func TestTwoBOMs(t *testing.T) {
	const bom = "\ufeff"
	two := bom + bom + "---\ntitle: T\n---\nbody\n"
	if fm, body, err := markdown.ParseFrontmatter(two); fm != nil || err != nil || body != two {
		t.Errorf("ParseFrontmatter(two BOMs) = %v, %q, %v; want no frontmatter", fm, body, err)
	}
	if markdown.HasFrontmatter(two) {
		t.Errorf("HasFrontmatter(two BOMs) = true")
	}
	if _, _, _, ok := markdown.FrontmatterSpan(two); ok {
		t.Errorf("FrontmatterSpan(two BOMs) ok")
	}
	got, err := markdown.UpdateFrontmatter(two, map[string]interface{}{"a": 1})
	if err != nil {
		t.Fatal(err)
	}
	// Treated as a note without frontmatter: a new block goes first, after
	// the first BOM, and every original byte is still there.
	want := bom + "---\na: 1\n---\n" + bom + "---\ntitle: T\n---\nbody\n"
	if got != want {
		t.Errorf("UpdateFrontmatter(two BOMs) = %q, want %q", got, want)
	}
}

func TestRenameNoteBOM(t *testing.T) {
	const bom = "\ufeff"
	r := markdown.NewTagRenamer("foo", "bar")
	got, changed, err := r.RenameNote(bom + "---\ntitle: A\ntags: [foo]\n---\nbody #foo\n")
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if !strings.HasPrefix(got, bom+"---\n") || strings.Count(got, bom) != 1 ||
		!strings.Contains(got, "bar") || strings.Contains(got, "foo") || !strings.HasSuffix(got, "body #bar\n") {
		t.Errorf("RenameNote(BOM note) = %q", got)
	}
	// Byte-exact when only the body changes.
	got, _, _ = r.RenameNote(bom + "---\ntitle: A\n---\nbody #foo\n")
	if got != bom+"---\ntitle: A\n---\nbody #bar\n" {
		t.Errorf("body-only rename = %q", got)
	}
	// A note without frontmatter keeps its BOM.
	got, _, _ = r.RenameNote(bom + "#foo\n")
	if got != bom+"#bar\n" {
		t.Errorf("no frontmatter = %q", got)
	}
	// An oversized frontmatter is refused, not rewritten.
	big := "---\npad: " + strings.Repeat("a", markdown.MaxFrontmatterBytes) + "\ntags: [foo]\n---\nbody\n"
	if out, changed, err := r.RenameNote(big); err == nil || changed || out != big {
		t.Errorf("oversized: changed=%v err=%v", changed, err)
	}
}
