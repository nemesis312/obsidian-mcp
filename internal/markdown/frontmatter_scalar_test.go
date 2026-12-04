package markdown_test

import (
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
)

func TestScalarTextIsTheSourceText(t *testing.T) {
	const doc = "---\nd: 2026-12-01\nz: 007\ne: 1e3\nh: 0x1F\nf: 1.50\nq: \"quoted  text\"\nb: yes\nn: ~\nl: [a]\nm: {a: b}\nbase: &x 0o17\nref: *x\n---\nbody\n"
	fm, _, err := markdown.ParseFrontmatter(doc)
	if err != nil || fm == nil {
		t.Fatalf("ParseFrontmatter: %v", err)
	}
	want := map[string]string{"d": "2026-12-01", "z": "007", "e": "1e3", "h": "0x1F", "f": "1.50", "q": "quoted  text", "b": "yes", "base": "0o17", "ref": "0o17"}
	for k, w := range want {
		if got, ok := fm.ScalarText(k); !ok || got != w {
			t.Errorf("ScalarText(%q) = %q, %v; want %q", k, got, ok, w)
		}
	}
	for _, k := range []string{"n", "l", "m", "missing"} {
		if got, ok := fm.ScalarText(k); ok {
			t.Errorf("ScalarText(%q) = %q, true; want false", k, got)
		}
	}
	var none *markdown.Frontmatter
	if _, ok := none.ScalarText("d"); ok {
		t.Error("a nil Frontmatter has no text")
	}
}
