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

func TestInlineTags(t *testing.T) {
	content := `
Some text with #tag1 and #tag2/nested.
Also #another-tag here.
`

	tags, _ := NoteTags(content, nil)

	expected := []string{"tag1", "tag2/nested", "another-tag"}
	if !reflect.DeepEqual(tags, expected) {
		t.Errorf("NoteTags() = %v, want %v", tags, expected)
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

	tags, _ := NoteTags(result, nil)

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
		{"pure number is not a tag", "see #123 and #a1 and #2024/q1 and #1984_\n", nil, []string{"a1", "2024/q1", "1984_"}},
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
			got, _ := NoteTags(tt.content, tt.fm)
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
	got, truncated := NoteTags(b.String(), nil)
	if len(got) != MaxNoteTags || !truncated {
		t.Errorf("len = %d truncated = %v, want %d and true", len(got), truncated, MaxNoteTags)
	}
	if got, truncated := NoteTags("#a #b", nil); truncated || len(got) != 2 {
		t.Errorf("small note: %v %v", got, truncated)
	}
}

// A tag repeated costs nothing: five thousand copies of one tag do not hide a
// tag that comes after them, which rename_tag would rename.
func TestNoteTagsRepeatsAreFree(t *testing.T) {
	got, truncated := NoteTags(strings.Repeat("#x ", 5000)+" #late2", nil)
	if truncated || !reflect.DeepEqual(got, []string{"x", "late2"}) {
		t.Errorf("tags = %q truncated = %v", got, truncated)
	}
	if !renamesTag(t, strings.Repeat("#x ", 5000)+" #late2", "late2") {
		t.Error("rename_tag does not rename late2: the test is wrong")
	}
}

func TestNoteTagsIgnoresNonTagTokens(t *testing.T) {
	got, _ := NoteTags("", map[string]any{"tags": []any{"ok", "bad\x1b[31m", "a.b", "x#y", "a/b.c", "good/sub"}})
	if want := []string{"ok", "good/sub"}; !reflect.DeepEqual(got, want) {
		t.Errorf("tags = %q, want %q", got, want)
	}
	// rename_tag agrees: a token that is not a tag name is never renamed.
	r := NewTagRenamer("a", "z")
	if out, changed, _, err := r.RenameNoteSkipping("---\ntags: [a/b.c, a.b]\n---\nx"); err != nil || changed {
		t.Errorf("renamed a non-tag token: %q %v %v", out, changed, err)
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
		tags, _ := NoteTags(body, data)
		for _, tag := range tags {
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
		scanInlineTags(text, func(s string) { got = append(got, s) })
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("text %q: scanner %q, regexp %q", text, got, want)
		}
	}
}

// A tag needs a character that is not a number, as in Obsidian: #1984 is not a
// tag, #y1984, #1984_ and #2024/q1 are. Unicode digits count as numbers.
func TestPureNumberIsNotATag(t *testing.T) {
	tests := []struct {
		name    string
		content string
		fm      map[string]any
		want    []string
	}{
		{"inline", "#1984 #y1984 #1984_ #2024/q1 #12 #\u0661\u0662\u0663 #\u00b2\n", nil, []string{"y1984", "1984_", "2024/q1"}},
		{"nested", "#a/1984 #1984/a #1984/1985\n", nil, []string{"a/1984", "1984/a", "1984/1985"}},
		{"frontmatter list", "", map[string]any{"tags": []any{"2024", "#2024", "q1", "2024/q1"}}, []string{"q1", "2024/q1"}},
		{"frontmatter string", "", map[string]any{"tags": "2024, #1984 z9"}, []string{"z9"}},
		{"number then tag", "#123#abc #123 #abc\n", nil, []string{"abc"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, _ := NoteTags(tt.content, tt.fm)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("NoteTags = %q, want %q", got, tt.want)
			}
		})
	}
}

// NoteTags and the renamer read the same tags, on random text full of digits
// and the characters around tags.
func TestNoteTagsAndRenamerAgree(t *testing.T) {
	alphabet := []string{"#", "#", "1", "9", "a", "Z", "_", "-", "/", " ", "\n", ".", ",", "\u0663", "\u00b2", "\u00e9", "2024", "y1", "#1984", " #q", "`"}
	r := rand.New(rand.NewSource(11))
	checked := 0
	for n := 0; n < 5000; n++ {
		var b strings.Builder
		for i, m := 0, 1+r.Intn(16); i < m; i++ {
			b.WriteString(alphabet[r.Intn(len(alphabet))])
		}
		text := b.String()
		tags, _ := NoteTags(text, nil)
		listed := map[string]bool{}
		for _, tag := range tags {
			listed[tag] = true
			if !hasNonNumber(tag) {
				t.Fatalf("%q: NoteTags lists the number %q", text, tag)
			}
			if !renamesTag(t, text, tag) {
				t.Fatalf("%q: NoteTags lists %q, RenameNote does not rename it", text, tag)
			}
			checked++
		}
		// The renamer changes nothing for a tag (or parent) the list does not hold.
		for _, probe := range []string{"1984", "2024", "12", "123", "9", "1"} {
			covered := listed[probe]
			for tag := range listed {
				covered = covered || strings.HasPrefix(tag, probe+"/")
			}
			if !covered && renamesTag(t, text, probe) {
				t.Fatalf("%q: RenameNote renames %q, NoteTags does not list it", text, probe)
			}
		}
	}
	if checked < 500 {
		t.Errorf("only %d tags checked", checked)
	}
}

// A pure-number name is refused by rename_tag's name rules, on either side.
func TestRenameTagSkipsPureNumber(t *testing.T) {
	for _, name := range []string{"123", "#2024", "1984", "\u0661\u0662"} {
		if _, err := NormalizeTagName(name); err == nil {
			t.Errorf("NormalizeTagName(%q) accepted a number", name)
		}
		if !IsPureNumberTag(strings.TrimPrefix(name, "#")) {
			t.Errorf("IsPureNumberTag(%q) = false", name)
		}
	}
	for _, name := range []string{"y1984", "1984_", "2024/q1", "#a", "a1"} {
		if _, err := NormalizeTagName(name); err != nil {
			t.Errorf("NormalizeTagName(%q): %v", name, err)
		}
	}
	// Renaming a number finds no tag, and renaming a tag to a number is the
	// caller's refusal: the renamer never rewrites a pure-number token.
	got := NewTagRenamer("123", "x").RenameInline("#123 #a\n")
	if got != "#123 #a\n" {
		t.Errorf("rename 123: %q", got)
	}
	out, changed, err := NewTagRenamer("2024", "x").RenameNote("---\ntags: [2024, q]\n---\n#2024 #q\n")
	if err != nil || changed {
		t.Errorf("rename 2024 in a note: %q %v %v", out, changed, err)
	}
}
