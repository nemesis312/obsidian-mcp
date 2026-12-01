package markdown

import (
	"fmt"
	"io/fs"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// equalHeadings compares every field of both results, naming the first
// difference.
func equalHeadings(got, want []Heading) error {
	if len(got) != len(want) {
		return fmt.Errorf("got %d headings, want %d", len(got), len(want))
	}
	for i := range got {
		if got[i] != want[i] {
			return fmt.Errorf("heading %d: got %+v, want %+v", i, got[i], want[i])
		}
	}
	return nil
}

func TestHeadingsMatchReferenceOnFixtureVaults(t *testing.T) {
	roots := []string{"../index/testdata", "../links/testdata"}
	n := 0
	for _, root := range roots {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.EqualFold(filepath.Ext(path), ".md") {
				return err
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			n++
			if err := equalHeadings(Headings(string(b)), headingsRef(string(b))); err != nil {
				t.Errorf("%s: %v", path, err)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if n < 20 {
		t.Fatalf("only %d fixture notes found, the walk is probably broken", n)
	}
	t.Logf("compared %d fixture notes", n)
}

var fuzzLines = []string{
	"# H1", "## H2 ##", "### H3", "#### H4", "##### H5", "###### H6", "####### seven", "#tag", "#", "##\t", "   # indented", "    # code",
	"Setext", "Title text", "plain paragraph line", "  two spaces", "    four spaces",
	"===", "---", "--", "-", "   ---   ", "    ---", "= =", "***", "___", "- - -", "* * *",
	"- item", "* item", "+ item", "1. one", "2) two", "10. ten", "- ", "-\t", "1.", "12345678901. long",
	"> quote", ">", "| a | b |", "|---|---|",
	"```", "```go", "~~~", "~~~~", "`inline # x`", "text `# in code` text", "``", "`",
	"", "", "", "   ", "\t", "trailing  ", "tab\there", "\ttab start", "ünï # cödé", "[[link]] #tag",
	"---", "title: x", "a: [1, 2]",
}

var fuzzEndings = []string{"\n", "\n", "\n", "\r\n", "  \n", "\t\n"}

func randomDoc(r *rand.Rand) string {
	var b strings.Builder
	switch r.Intn(6) {
	case 0:
		b.WriteString("---\ntitle: t\n---\n")
	case 1:
		b.WriteString("\xef\xbb\xbf---\n# not heading\n---\n")
	case 2:
		b.WriteString("---\nunclosed: frontmatter\n")
	}
	n := r.Intn(30)
	for i := 0; i < n; i++ {
		b.WriteString(fuzzLines[r.Intn(len(fuzzLines))])
		if i < n-1 || r.Intn(3) > 0 {
			b.WriteString(fuzzEndings[r.Intn(len(fuzzEndings))])
		}
	}
	return b.String()
}

func TestHeadingsMatchReferenceRandomDocs(t *testing.T) {
	r := rand.New(rand.NewSource(20261130))
	const docs = 5000
	withHeadings := 0
	for i := 0; i < docs; i++ {
		doc := randomDoc(r)
		got, want := Headings(doc), headingsRef(doc)
		if err := equalHeadings(got, want); err != nil {
			t.Fatalf("doc %d %q: %v", i, doc, err)
		}
		if len(want) > 0 {
			withHeadings++
		}
	}
	if withHeadings < docs/2 {
		t.Fatalf("only %d of %d documents had headings; generator is too weak", withHeadings, docs)
	}
	t.Logf("compared %d random documents (%d with headings)", docs, withHeadings)
}

// Both implementations must agree on the exact edge cases the walk-back
// logic distinguishes.
func TestHeadingsMatchReferenceEdgeCases(t *testing.T) {
	cases := []string{
		"- item\ntext\n---\n",
		"text\n- item\n---\n",
		"> q\ntext\n===\n",
		"para\n***\ntext\n---\n",
		"# H\npara\n---\n",
		"a\nb\nc\n===\n",
		"a\n===\nb\n---\n",
		"a\n---\n---\n",
		"```\ncode\n```\ntext\n---\n",
		"text\n```\ncode\n```\n---\n",
		"1. x\ncont\n===\n",
		"a\r\nb\r\n---\r\n",
		"last line setext\n===",
		"x\n\n===\n",
	}
	for _, c := range cases {
		if err := equalHeadings(Headings(c), headingsRef(c)); err != nil {
			t.Errorf("%q: %v", c, err)
		}
	}
}

func FuzzHeadingsMatchReference(f *testing.F) {
	r := rand.New(rand.NewSource(7))
	for i := 0; i < 60; i++ {
		f.Add(randomDoc(r))
	}
	f.Add("a\nb\n---\n")
	f.Add("- x\ny\n===\n")
	f.Fuzz(func(t *testing.T, s string) {
		if len(s) > 4096 {
			t.Skip()
		}
		got, want := Headings(s), headingsRef(s)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%q: %v", s, equalHeadings(got, want))
		}
	})
}
