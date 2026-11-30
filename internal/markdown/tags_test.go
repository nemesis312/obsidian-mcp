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

func TestParseInlineTags(t *testing.T) {
	content := `
Some text with #tag1 and #tag2/nested.
Also #another-tag here.
`

	tags := ParseInlineTags(content)

	expected := []string{"tag1", "tag2/nested", "another-tag"}
	if !reflect.DeepEqual(tags, expected) {
		t.Errorf("ParseInlineTags() = %v, want %v", tags, expected)
	}
}

func TestParseFrontmatterTags(t *testing.T) {
	fmData := map[string]interface{}{
		"tags": []interface{}{"tag1", "tag2"},
	}

	tags := ParseFrontmatterTags(fmData)

	expected := []string{"tag1", "tag2"}
	if !reflect.DeepEqual(tags, expected) {
		t.Errorf("ParseFrontmatterTags() = %v, want %v", tags, expected)
	}
}

func TestRenameTag(t *testing.T) {
	content := `Some text with #oldtag and other content.
Another line with #oldtag here.`

	result := RenameTag(content, "oldtag", "newtag")

	tags := ParseInlineTags(result)

	hasNewTag := false
	hasOldTag := false

	for _, tag := range tags {
		if tag == "newtag" {
			hasNewTag = true
		}
		if tag == "oldtag" {
			hasOldTag = true
		}
	}

	if !hasNewTag {
		t.Error("result should contain #newtag")
	}

	if hasOldTag {
		t.Error("result should not contain #oldtag")
	}
}

func TestNoteTags(t *testing.T) {
	tests := []struct {
		name    string
		content string
		fm      map[string]any
		want    []string
	}{
		{"inline", "text #a and #b/c.\n", nil, []string{"a", "b/c"}},
		{"code span and fence ignored", "x `#no` y #yes\n```\n#fenced\n```\n~~~\n#tilde\n~~~\n", nil, []string{"yes"}},
		{"unicode", "una #acción y #año\n", nil, []string{"acción", "año"}},
		{"numeric kept", "see #123 and #a1\n", nil, []string{"123", "a1"}},
		{"url fragment and heading ignored", "# Title\nhttp://x.y/page#frag a#b\n", nil, nil},
		{"consecutive", "#a #b #a\n", nil, []string{"a", "b"}},
		{"frontmatter list", "", map[string]any{"tags": []any{"x", "#y", 3, "z w"}}, []string{"x", "y", "z", "w"}},
		{"frontmatter string", "", map[string]any{"tags": "x, #y z"}, []string{"x", "y", "z"}},
		{"frontmatter tag key", "", map[string]any{"tag": "solo"}, []string{"solo"}},
		{"both keys then inline, deduped", "#solo #more\n", map[string]any{"tags": []string{"a"}, "tag": "solo"}, []string{"a", "solo", "more"}},
		{"case kept", "#Foo #foo\n", nil, []string{"Foo", "foo"}},
		{"null and nested ignored", "", map[string]any{"tags": []any{[]any{"n"}, nil}}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := NoteTags(tt.content, tt.fm)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("NoteTags = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestNoteTagsBounded(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 20000; i++ {
		fmt.Fprintf(&b, "#t%d ", i)
	}
	got := NoteTags(b.String(), nil)
	if len(got) != MaxNoteTags {
		t.Errorf("len = %d, want %d", len(got), MaxNoteTags)
	}
}

// renamesTag reports whether RenameNote would rename tag in content.
func renamesTag(t *testing.T, content, tag string) bool {
	t.Helper()
	_, changed, err := NewTagRenamer(tag, "zz-renamed").RenameNote(content)
	if err != nil {
		t.Fatalf("RenameNote(%q): %v", tag, err)
	}
	return changed
}

func TestNoteTagsMatchRenamer(t *testing.T) {
	notes := map[string]string{
		"inline":  "---\ntitle: x\n---\nBody #alpha, #beta/gamma and #acción.\n`#hidden`\n#last",
		"fm list": "---\ntags: [one, '#two', three/four]\n---\ntext\n",
		"fm str":  "---\ntags: \"a, b c\"\ntag: single\n---\nbody #inline\n",
		"fence":   "---\ntags: [k]\n---\n```\n#no\n```\n#yes\n",
	}
	root := filepath.Join("..", "index", "testdata", "linkvault")
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".md") {
			if data, rerr := os.ReadFile(p); rerr == nil {
				notes[p] = string(data)
			}
		}
		return nil
	})
	total := 0
	for name, content := range notes {
		fm, body, err := ParseFrontmatter(content)
		if err != nil {
			continue
		}
		var data map[string]any
		if fm != nil {
			data = fm.Data
		}
		for _, tag := range NoteTags(body, data) {
			total++
			if !renamesTag(t, content, tag) {
				t.Errorf("%s: NoteTags returned %q but RenameNote does not rename it", name, tag)
			}
		}
	}
	if total < 10 {
		t.Errorf("only %d tags checked", total)
	}
}

// TestScanInlineTagsMatchesTagToken pins the hand-written scanner to the
// regular expression rename_tag uses, on random text full of edge cases.
func TestScanInlineTagsMatchesTagToken(t *testing.T) {
	alphabet := []string{"#", "#", "a", "B", "1", "_", "-", "/", "&", " ", "\n", ".", "é", "ñ", "٣", "`", "中", "\xff", "ǅ", "²", "x/y", "#t", " #t"}
	r := rand.New(rand.NewSource(7))
	for n := 0; n < 20000; n++ {
		var b strings.Builder
		for i, m := 0, r.Intn(14); i < m; i++ {
			b.WriteString(alphabet[r.Intn(len(alphabet))])
		}
		text := b.String()
		var want []string
		for _, m := range tagToken.FindAllStringSubmatchIndex(text, -1) {
			want = append(want, text[m[4]:m[5]])
		}
		var got []string
		scanInlineTags(text, 1<<20, func(s string) { got = append(got, s) })
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("text %q: scanner %q, regexp %q", text, got, want)
		}
	}
}

func TestScanInlineTagsLimit(t *testing.T) {
	n := scanInlineTags("#a #b #c #d", 2, func(string) {})
	if n != 2 {
		t.Errorf("found %d, want the limit 2", n)
	}
}
