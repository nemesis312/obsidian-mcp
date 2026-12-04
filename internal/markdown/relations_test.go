package markdown_test

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
)

func note(yamlLines ...string) string {
	return "---\n" + strings.Join(yamlLines, "\n") + "\n---\nbody\n"
}

func TestParseRelationsShapes(t *testing.T) {
	rel := func(name, value string) markdown.Relation { return markdown.Relation{Name: name, Value: value} }
	iss := func(key, reason string) markdown.RelationIssue {
		return markdown.RelationIssue{Key: key, Reason: reason}
	}

	tests := []struct {
		name       string
		content    string
		wantRels   []markdown.Relation
		wantIssues []markdown.RelationIssue
	}{
		{"no frontmatter", "[[A]]\n", nil, nil},
		{"no relations key", note("title: x"), nil, nil},
		{"block list", note("relations:", "  supersedes:", `    - "[[A]]"`, `    - "[[B]]"`),
			[]markdown.Relation{rel("supersedes", "[[A]]"), rel("supersedes", "[[B]]")}, nil},
		{"flow list", note("relations:", `  caused_by: ["[[A]]", "[[B]]"]`),
			[]markdown.Relation{rel("caused_by", "[[A]]"), rel("caused_by", "[[B]]")}, nil},
		{"flow map on one line", note(`relations: {supersedes: "[[A]]", blocks: ["[[B]]"]}`),
			[]markdown.Relation{rel("supersedes", "[[A]]"), rel("blocks", "[[B]]")}, nil},
		{"scalar", note("relations:", `  supersedes: "[[A]]"`),
			[]markdown.Relation{rel("supersedes", "[[A]]")}, nil},
		{"scalar with two links", note("relations:", `  related: "[[a]] and [[b]]"`),
			[]markdown.Relation{rel("related", "[[a]] and [[b]]")}, nil},
		{"markdown link value", note("relations:", `  supersedes: "[x](Old.md)"`),
			[]markdown.Relation{rel("supersedes", "[x](Old.md)")}, nil},
		{"name is normalized", note("relations:", `  Caused By: "[[A]]"`),
			[]markdown.Relation{rel("caused_by", "[[A]]")}, nil},
		{"nested map", note("relations:", "  bad:", `    inner: "[[A]]"`), nil,
			[]markdown.RelationIssue{iss("bad", "nested map")}},
		{"number", note("relations:", "  n: 3"), nil,
			[]markdown.RelationIssue{iss("n", "not a string")}},
		{"bool", note("relations:", "  b: true"), nil,
			[]markdown.RelationIssue{iss("b", "not a string")}},
		{"null", note("relations:", "  z: null"), nil,
			[]markdown.RelationIssue{iss("z", "not a string")}},
		{"null as empty value", note("relations:", "  z:"), nil,
			[]markdown.RelationIssue{iss("z", "not a string")}},
		{"list of lists", note("relations:", "  k: [[A]]"), nil,
			[]markdown.RelationIssue{iss("k", "nested list")}},
		{"mixed list keeps the strings", note("relations:", "  k:", `    - "[[A]]"`, "    - 4", `    - "[[B]]"`),
			[]markdown.Relation{rel("k", "[[A]]"), rel("k", "[[B]]")},
			[]markdown.RelationIssue{iss("k", "not a string")}},
		{"empty list", note("relations:", "  k: []"), nil, nil},
		{"empty relations", note("relations:"), nil, nil},
		{"relations is a list", note("relations:", `  - "[[A]]"`), nil,
			[]markdown.RelationIssue{iss("relations", "must be a mapping")}},
		// ParseFrontmatter refuses a frontmatter with a repeated key, so no
		// typed edge may come from one.
		{"duplicate relations key", note("relations:", `  a: "[[A]]"`, "relations:", `  b: "[[B]]"`), nil,
			[]markdown.RelationIssue{iss("frontmatter", "duplicate key")}},
		{"duplicate key elsewhere", note("title: a", "title: b", "relations:", `  a: "[[A]]"`), nil,
			[]markdown.RelationIssue{iss("frontmatter", "duplicate key")}},
		{"value with no link", note("relations:", `  plain: "just words"`),
			[]markdown.Relation{rel("plain", "just words")}, nil},
		{"reserved name", note("relations:", `  links_to: "[[A]]"`), nil,
			[]markdown.RelationIssue{iss("links_to", "links_to is reserved")}},
		{"quoted null is a string", note("relations:", `  k: "null"`),
			[]markdown.Relation{rel("k", "null")}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rels, _, issues := markdown.ParseRelations(tt.content)
			if !reflect.DeepEqual(rels, tt.wantRels) {
				t.Errorf("rels = %#v, want %#v", rels, tt.wantRels)
			}
			if !reflect.DeepEqual(issues, tt.wantIssues) {
				t.Errorf("issues = %#v, want %#v", issues, tt.wantIssues)
			}
		})
	}
}

func TestNormalizeRelationName(t *testing.T) {
	for _, in := range []string{"Caused By", "caused-by", "CAUSED_BY", "  caused by "} {
		if got, ok := markdown.NormalizeRelationName(in); !ok || got != "caused_by" {
			t.Errorf("NormalizeRelationName(%q) = %q, %v; want caused_by", in, got, ok)
		}
	}
	if got, ok := markdown.NormalizeRelationName(strings.Repeat("a", 64)); !ok || len(got) != 64 {
		t.Errorf("64-byte name = %q, %v; want accepted", got, ok)
	}
	for _, in := range []string{"links_to", "Links-To", "", "   ", strings.Repeat("a", 65)} {
		if got, ok := markdown.NormalizeRelationName(in); ok {
			t.Errorf("NormalizeRelationName(%q) = %q, want rejected", in, got)
		}
	}
}

func TestRelationsSpan(t *testing.T) {
	const bom = "\ufeff"
	tests := []struct {
		name    string
		content string
		want    string
	}{
		{"block", "---\ntitle: x\nrelations:\n  supersedes: \"[[A]]\"\n  blocks:\n    - \"[[B]]\"\ntags: [a]\n---\nbody", "supersedes: \"[[A]]\"\n  blocks:\n    - \"[[B]]\""},
		{"flow", "---\nrelations: {supersedes: \"[[A]]\"}\ntags: [a]\n---\nbody", "{supersedes: \"[[A]]\"}"},
		{"last key", "---\nrelations:\n  supersedes: \"[[A]]\"\n---\nbody", "supersedes: \"[[A]]\""},
		{"trailing comment line is not in the span", "---\nrelations:\n  supersedes: \"[[A]]\"\n# see [[B]]\ntags: [a]\n---\nbody", "supersedes: \"[[A]]\""},
		{"crlf", "---\r\nrelations:\r\n  supersedes: \"[[A]]\"\r\n  blocks: \"[[B]]\"\r\ntags: [a]\r\n---\r\nbody", "supersedes: \"[[A]]\"\r\n  blocks: \"[[B]]\""},
		{"bom", bom + "---\nrelations:\n  supersedes: \"[[A]]\"\ntags: [a]\n---\nbody", "supersedes: \"[[A]]\""},
		{"non-ascii before the value", "---\ntitle: año ñandú\nrelations: {supersedes: \"[[Á]]\"}\n---\nbody", "{supersedes: \"[[Á]]\"}"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rels, span, _ := markdown.ParseRelations(tt.content)
			if len(rels) == 0 {
				t.Fatalf("no relations parsed from %q", tt.content)
			}
			if span[0] < 0 || span[1] > len(tt.content) || span[0] >= span[1] {
				t.Fatalf("span = %v for content of %d bytes", span, len(tt.content))
			}
			if got := tt.content[span[0]:span[1]]; got != tt.want {
				t.Errorf("span text = %q, want %q", got, tt.want)
			}
		})
	}
	if _, span, _ := markdown.ParseRelations(note("title: x")); span != [2]int{0, 0} {
		t.Errorf("span without relations = %v, want [0 0]", span)
	}
}

func TestRelationsLimits(t *testing.T) {
	var names []string
	for i := 0; i < 65; i++ {
		names = append(names, fmt.Sprintf("  r%02d: \"[[N%d]]\"", i, i))
	}
	rels, _, issues := markdown.ParseRelations(note(append([]string{"relations:"}, names...)...))
	if len(rels) != 64 {
		t.Errorf("65 names kept %d relations, want 64", len(rels))
	}
	if len(issues) != 1 {
		t.Errorf("65 names gave issues %v, want one", issues)
	}

	var items []string
	for i := 0; i < 300; i++ {
		items = append(items, fmt.Sprintf("    - \"[[T%d]]\"", i))
	}
	rels, _, issues = markdown.ParseRelations(note(append([]string{"relations:", "  many:"}, items...)...))
	if len(rels) != 256 {
		t.Errorf("300 targets kept %d relations, want 256", len(rels))
	}
	if len(issues) != 1 {
		t.Errorf("300 targets gave issues %v, want one", issues)
	}
	if len(rels) == 256 && rels[255].Value != "[[T255]]" {
		t.Errorf("last kept target = %q, want the 256th in order", rels[255].Value)
	}
}

func TestRelationsYAMLAliasBomb(t *testing.T) {
	// a39 expands to 9^40 scalars if anything follows its aliases. Aliases sit
	// in values, in a relation name's list and as the relation value itself.
	lines := []string{"x: &a0 [z, z, z, z, z, z, z, z, z]"}
	for i := 1; i < 40; i++ {
		prev := fmt.Sprintf("*a%d", i-1)
		lines = append(lines, fmt.Sprintf("x%d: &a%d [%s]", i, i, strings.TrimSuffix(strings.Repeat(prev+", ", 9), ", ")))
	}
	lines = append(lines, "relations:", "  bomb: *a39", "  ok: \"[[A]]\"", "  list: [*a38, *a39]", "  deep:", "    - *a39")
	content := note(lines...)
	start := time.Now()
	rels, _, issues := markdown.ParseRelations(content)
	if d := time.Since(start); d > limit(100*time.Millisecond) {
		t.Errorf("alias bomb took %v, want under 100ms", d)
	}
	// The bomb is refused as a whole: its cost is charged per alias use.
	if len(rels) != 0 || len(issues) != 1 || issues[0].Key != "frontmatter" {
		t.Errorf("bomb: rels = %v, issues = %v; want the frontmatter refused", rels, issues)
	}

	// Small aliases inside relations are skipped one by one.
	rels, _, issues = markdown.ParseRelations(note("x: &a [z]", "relations:", "  bomb: *a", `  ok: "[[A]]"`, "  list: [*a, *a]", "  deep:", "    - *a"))
	if len(rels) != 1 || rels[0].Name != "ok" || len(issues) != 4 {
		t.Errorf("small aliases: rels = %v, issues = %v; want only ok and 4 issues", rels, issues)
	}

	// An alias as the whole relations value, and as a name's value.
	for _, c := range []string{
		note("a: &r {k: \"[[A]]\"}", "relations: *r"),
		note("a: &r \"[[A]]\"", "relations:", "  k: *r"),
	} {
		rels, span, issues := markdown.ParseRelations(c)
		if len(rels) != 0 || len(issues) != 1 {
			t.Errorf("alias value: rels=%v issues=%v for %q", rels, issues, c)
		}
		if span != [2]int{} {
			t.Errorf("alias value gave span %v", span)
		}
	}
}

func TestParseRelationsHugeFrontmatterSkipped(t *testing.T) {
	big := "x: " + strings.Repeat("a", markdown.MaxFrontmatterBytes) + "\nrelations:\n  k: \"[[A]]\"\n"
	rels, span, issues := markdown.ParseRelations("---\n" + big + "---\nbody\n")
	if len(rels) != 0 || span != [2]int{0, 0} {
		t.Errorf("oversized frontmatter parsed: %v %v", rels, span)
	}
	if len(issues) != 1 {
		t.Errorf("issues = %v, want one", issues)
	}
}

func TestFrontmatterSpan(t *testing.T) {
	c := "---\na: 1\n---\nbody"
	ys, ye, be, ok := markdown.FrontmatterSpan(c)
	if !ok || c[ys:ye] != "a: 1\n" || c[be:] != "body" {
		t.Errorf("FrontmatterSpan = %d %d %d %v", ys, ye, be, ok)
	}
	for _, c := range []string{"", "body", "---\nunclosed\n", "---\n---", "text\n---\na: 1\n---\n"} {
		if _, _, _, ok := markdown.FrontmatterSpan(c); ok {
			t.Errorf("FrontmatterSpan(%q) ok, want none", c)
		}
	}
	// Parity with ParseFrontmatter.
	for _, c := range []string{"---\n---\nx", "---\r\na: 1\r\n---\r\nx", "---\na: 1\n---"} {
		fm, _, _ := markdown.ParseFrontmatter(c)
		_, _, _, ok := markdown.FrontmatterSpan(c)
		if (fm != nil) != ok {
			t.Errorf("%q: ParseFrontmatter found=%v, FrontmatterSpan ok=%v", c, fm != nil, ok)
		}
	}
}

func TestRelationsSpanUnsureIsZero(t *testing.T) {
	tests := []struct {
		name    string
		content string
	}{
		{"U+2028 before the value", "---\ntitle: \"a\u2028b\"\nrelations:\n  supersedes: \"[[A]]\"\ntags: [x]\n---\nbody"},
		{"U+0085 before the value", "---\ntitle: \"a\u0085b\"\nrelations:\n  supersedes: \"[[A]]\"\ntags: [x]\n---\nbody"},
		{"U+2029 before the value", "---\ntitle: \"a\u2029b\"\nrelations:\n  supersedes: \"[[A]]\"\ntags: [x]\n---\nbody"},
		{"lone CR before the value", "---\ntitle: \"a\rb\"\nrelations:\n  supersedes: \"[[A]]\"\ntags: [x]\n---\nbody"},
		{"top-level flow mapping", "---\n{relations: {supersedes: \"[[A]]\"}, b: 1}\n---\nbody"},
		{"literal scalar ending in a #", "---\nrelations:\n  k: |\n    [[A]]\n    # not a comment\ntags: [x]\n---\nbody"},
		{"folded scalar ending in a #", "---\nrelations:\n  k: >\n    [[A]]\n    # not a comment\ntags: [x]\n---\nbody"},
		{"anchor on the value", "---\nrelations: &r\n  supersedes: \"[[A]]\"\ntags: [x]\n---\nbody"},
		{"tag on the value", "---\nrelations: !!map\n  supersedes: \"[[A]]\"\ntags: [x]\n---\nbody"},
		{"document end marker", "---\nrelations:\n  supersedes: \"[[A]]\"\n...\n--- other\nb: 1\n---\nbody"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rels, span, _ := markdown.ParseRelations(tt.content)
			if len(rels) == 0 {
				t.Fatalf("relations not parsed from %q", tt.content)
			}
			if span != [2]int{} {
				t.Errorf("span = %v (%q), want [0 0]: it cannot be guaranteed", span, tt.content[span[0]:span[1]])
			}
		})
	}
}

func TestRelationsIssuesAreCapped(t *testing.T) {
	lines := []string{"relations:", "  k:"}
	for i := 0; i < 15000; i++ {
		lines = append(lines, "    - 1")
	}
	_, _, issues := markdown.ParseRelations(note(lines...))
	if len(issues) < 2 || len(issues) > 40 {
		t.Fatalf("%d issues, want a small capped list", len(issues))
	}
	last := issues[len(issues)-1]
	if last.Key != "relations" || !strings.Contains(last.Reason, "omitted") {
		t.Errorf("last issue = %+v, want an overflow note", last)
	}
}
