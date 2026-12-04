package memory_test

import (
	"flag"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
	"github.com/nemesis312/obsidian-mcp/v2/internal/memory"
)

func TestZeroWidthCannotForgeLessonsMarkers(t *testing.T) {
	zw := "\u200b"
	forgedEnd := "<!" + zw + "-- obsidian-mcp:lessons:end -" + zw + "->"
	forgedStart := "<!--" + zw + " obsidian-mcp:lessons:start -->"
	items := []memory.Lesson{
		{Path: "memory/p/bug/x" + forgedEnd + ".md", Title: "t", Text: "ok", Outcome: "corrected"},
		{Title: forgedEnd, Text: "ok"},
		{Path: "a.md", Text: forgedEnd + forgedStart, Outcome: forgedStart},
	}
	blk := memory.RenderLessons(items)
	if strings.Count(blk, memory.LessonsStart) != 1 || strings.Count(blk, memory.LessonsEnd) != 1 {
		t.Fatalf("forged markers in the block:\n%s", blk)
	}
	if out, err := memory.ReplaceBlock("hello\n", blk); err != nil || strings.Count(out, memory.LessonsEnd) != 1 {
		t.Errorf("ReplaceBlock = %q, %v", out, err)
	}
	// A link target is cleaned before its comment markers are neutralized.
	if got := memory.RelationValue(forgedEnd); strings.Contains(got, "<!--") || strings.Contains(got, zw) {
		t.Errorf("RelationValue = %q", got)
	}
}

func TestLessonsFinalPassNeutralizesMarkersInText(t *testing.T) {
	// Whatever form a marker takes in the text, the block has each marker once.
	text := memory.LessonsStart + memory.LessonsEnd + "<!-- obsidian-mcp:lessons:end -->"
	blk := memory.RenderLessons([]memory.Lesson{{Path: "a.md", Text: text}, {Path: "b.md", Title: text}})
	if strings.Count(blk, memory.LessonsStart) != 1 || strings.Count(blk, memory.LessonsEnd) != 1 {
		t.Errorf("markers not neutralized:\n%s", blk)
	}
	if !strings.HasPrefix(blk, memory.LessonsStart+"\n") || !strings.HasSuffix(blk, memory.LessonsEnd) {
		t.Errorf("the real markers are gone:\n%s", blk)
	}
}

func FuzzRenderLessons(f *testing.F) {
	f.Add("a/b.md", "T", "text", "corrected", "# head\n", false)
	f.Add("x<!\u200b-- obsidian-mcp:lessons:end -\u200b->.md", "t", "<!-- obsidian-mcp:lessons:end -->", "o", "", false)
	f.Add("a.md", "", "``` x", "o", "text ` tick\n", true)
	f.Fuzz(func(t *testing.T, path, title, text, outcome, file string, crlf bool) {
		if crlf {
			file = strings.ReplaceAll(file, "\n", "\r\n")
		}
		items := []memory.Lesson{{Path: "a/b.md", Title: title, Text: text, Outcome: outcome}, {Path: "c.md", Text: path}, {Title: title, Outcome: path}, {Path: path, Title: text}}
		blk := memory.RenderLessons(items)
		if strings.Count(blk, memory.LessonsStart) != 1 || strings.Count(blk, memory.LessonsEnd) != 1 {
			t.Fatalf("block markers forged: %q", blk)
		}
		out1, err := memory.ReplaceBlock(file, blk)
		if err != nil {
			return
		}
		out2, err := memory.ReplaceBlock(out1, blk)
		if err != nil {
			t.Fatalf("second run refused: %v\nfile=%q\nout1=%q", err, file, out1)
		}
		if out2 != out1 {
			t.Fatalf("not idempotent\nout1=%q\nout2=%q", out1, out2)
		}
	})
}

func TestMergeRelationsRefusesNonMapping(t *testing.T) {
	for name, rel := range map[string]any{"list": []any{"[[x]]"}, "text": "[[x]]", "number": 3} {
		old := map[string]any{"id": "a", "project": "p", "type": "decision", "relations": rel}
		_, _, err := memory.MergeFrontmatter(old, memory.Save{Supersedes: []string{"y"}}, t0)
		if err == nil || !strings.Contains(err.Error(), "relations") || !strings.Contains(err.Error(), "update_frontmatter") {
			t.Errorf("%s: error = %v", name, err)
		}
		// Nothing to add: the odd value is left alone and is not an error.
		u, changed, err := memory.MergeFrontmatter(old, memory.Save{Tags: []string{"t"}}, t0)
		if err != nil || !changed || u["relations"] != nil {
			t.Errorf("%s: no relations to add: %v %v %v", name, u, changed, err)
		}
	}
	// A null or missing value is fine.
	old := map[string]any{"id": "a", "project": "p", "type": "decision", "relations": nil}
	if u, _, err := memory.MergeFrontmatter(old, memory.Save{Supersedes: []string{"y"}}, t0); err != nil || u["relations"] == nil {
		t.Errorf("null relations: %v %v", u, err)
	}
}

func TestMergeTags(t *testing.T) {
	base := func(tags any) map[string]any {
		return map[string]any{"id": "a", "project": "p", "type": "decision", "tags": tags}
	}
	tests := []struct {
		name        string
		old         any
		add         []string
		wantChanged bool
		want        []any
	}{
		{"scalar split on commas and spaces", "a, b c", []string{"a", "c"}, false, nil},
		{"scalar split adds one", "a, b c", []string{"d"}, true, []any{"a", "b", "c", "d"}},
		{"hash form in the note", []any{"#go"}, []string{"go"}, false, nil},
		{"hash form sent", []any{"go"}, []string{"#go"}, false, nil},
		{"number in the note", []any{1, 2.5, true}, []string{"1", "true", "2.5"}, false, nil},
		{"list", []any{"a"}, []string{"b", "a"}, true, []any{"a", "b"}},
		{"null", nil, []string{"a"}, true, []any{"a"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			u, changed, err := memory.MergeFrontmatter(base(tc.old), memory.Save{Tags: tc.add}, t0)
			if err != nil || changed != tc.wantChanged {
				t.Fatalf("changed = %v, err = %v, updates %v", changed, err, u)
			}
			if tc.wantChanged && fmt.Sprint(u["tags"]) != fmt.Sprint(tc.want) {
				t.Errorf("tags = %v, want %v", u["tags"], tc.want)
			}
		})
	}
}

func TestMergeComparesDatesAsDates(t *testing.T) {
	note := "---\nid: a\nproject: p\ntype: decision\ntitle: 2024-01-01\nstatus: 2024-05-06T10:00:00Z\n---\n\nbody\n"
	fm := fmData(t, note)
	if _, ok := fm["title"].(time.Time); !ok {
		t.Fatalf("test premise: title decoded as %T", fm["title"])
	}
	for _, s := range []memory.Save{
		{Title: "2024-01-01"}, {Status: "2024-05-06T10:00:00Z"}, {Status: "2024-05-06"[:0] + "2024-05-06T10:00:00Z"},
	} {
		if u, changed, err := memory.MergeFrontmatter(fm, s, t0); err != nil || changed {
			t.Errorf("%+v: changed = %v, %v, updates %v", s, changed, err, u)
		}
	}
	if _, changed, _ := memory.MergeFrontmatter(fm, memory.Save{Title: "2024-01-02"}, t0); !changed {
		t.Error("a different date is a change")
	}
	// And the whole save is a no-op, twice.
	saveTwice(t, note, memory.Save{Title: "2024-01-01"})
}

func TestValidIDAgreesWithTheIndex(t *testing.T) {
	ids := []string{
		"plain-id", "two words", "two  words", "a   b", " lead", "trail ", "tab\there", "nb\u00a0sp", "nl\nid", "ls\u2028x",
		"zw\u200bx", "bidi\u202ex", "soft\u00adhyphen", "bom\ufeffx", "repl\ufffdx", "\u65e5\u672c-id", "a/b", "a\\b", "x\x00y",
		"caf\u00e9", "cafe\u0301", strings.Repeat("a", 128), strings.Repeat("a", 129), strings.Repeat("\u00e9", 64), strings.Repeat("\u00e9", 65),
		"..", "C:", "esc\x1bx", "c1\u0085x", "mark\u0301",
	}
	for _, id := range ids {
		valid := memory.ValidID(id) == nil
		if !valid {
			continue
		}
		// A valid id must be found, under the very same text, by the index.
		ix := indexOf(t, id)
		if got := ix.ByID(id); len(got) != 1 {
			t.Errorf("ValidID accepts %q but index.ByID finds %v", id, got)
		}
		if got, err := memory.ResolveID(memory.Save{ID: id}); err != nil || got != id {
			t.Errorf("ResolveID(%q) = %q, %v", id, got, err)
		}
	}
	// And what the index would clean differently is refused.
	for _, id := range []string{"two  words", "a   b", "zw\u200bx", "repl\ufffdx", "nb\u00a0sp"} {
		if memory.ValidID(id) == nil {
			t.Errorf("ValidID accepts %q, which the index cleans to something else", id)
		}
	}
}

// indexOf builds a real index holding one memory whose frontmatter id is id.
func indexOf(t *testing.T, id string) *index.Index {
	t.Helper()
	y, err := yaml.Marshal(map[string]any{"id": id, "project": "p", "type": "decision", "title": "T"})
	if err != nil {
		t.Fatal(err)
	}
	ix, err := index.Build(oneNote{"m/a.md", "---\n" + string(y) + "---\n\nbody\n"})
	if err != nil {
		t.Fatal(err)
	}
	return ix
}

type oneNote struct{ path, content string }

func (o oneNote) StatNotes() ([]index.FileStat, error) {
	return []index.FileStat{{Path: o.path, Size: int64(len(o.content)), ModTime: time.Unix(1700000000, 0)}}, nil
}
func (o oneNote) StatAttachments() ([]index.FileStat, error) { return nil, nil }
func (o oneNote) ReadNote(string) (string, error)            { return o.content, nil }

var tsvEscape = strings.NewReplacer("\n", "\\n", "\t", "\\t")

var updateGolden = flag.Bool("update", false, "rewrite testdata/slug_golden.tsv")

// TestSlugGolden pins the slug, whether it lost information and the derived
// ids (for the project "api" and for the project "my-api") of titles in
// several scripts. A change here changes the file name or the identity of
// every note saved with such a title: do not update it lightly.
func TestSlugGolden(t *testing.T) {
	titles := goldenTitles()
	var out strings.Builder
	out.WriteString("# title\tslug\tlossy\tid(api)\tid(my-api)\n")
	for _, title := range titles {
		lossy := "0"
		if memory.SlugLossy(title) {
			lossy = "1"
		}
		fmt.Fprintf(&out, "%s\t%s\t%s\t%s\t%s\n", tsvEscape.Replace(title), memory.Slug(title), lossy,
			memory.DeriveID("api", title), memory.DeriveID("my-api", title))
	}
	const path = "testdata/slug_golden.tsv"
	if *updateGolden {
		if err := os.WriteFile(path, []byte(out.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// A checkout with autocrlf (Windows) turns the golden's LF into CRLF.
	want := strings.ReplaceAll(string(raw), "\r\n", "\n")
	if got := out.String(); got != want {
		gl, wl := strings.Split(got, "\n"), strings.Split(want, "\n")
		for i := range gl {
			if i >= len(wl) || gl[i] != wl[i] {
				t.Fatalf("golden line %d differs (run with -update after a deliberate change)\n got  %q\n want %q", i+1, gl[i], func() string {
					if i < len(wl) {
						return wl[i]
					}
					return ""
				}())
			}
		}
		t.Fatalf("golden has %d lines, got %d", len(wl), len(gl))
	}
	for _, title := range titles {
		if a, b := memory.Slug(title), memory.Slug(memory.Slug(title)); a != b {
			t.Errorf("Slug(%q) = %q is not idempotent (%q)", title, a, b)
		}
		if !utf8.ValidString(memory.DeriveID("api", title)) {
			t.Errorf("DeriveID for %q is not UTF-8", title)
		}
	}
}

func goldenTitles() []string {
	return []string{
		// Latin
		"JWT refresh strategy", "Hello, World!", "Use (new) cache: v2", "Release 2.0.1", "Don't panic", "a/b\\c:d",
		"Caf\u00e9 R\u00e9sum\u00e9", "Cafe\u0301 Re\u0301sume\u0301", "a\u00f1o", "ano", "\u00c1rbol", "\u00d1and\u00fa", "\u0130stanbul", "Stra\u00dfe", "\u00c5ngstr\u00f6m", "\u0142\u00f3d\u017a",
		// Symbols
		"C", "C++", "C#", "100%", "a&b", "x\u00b2", "x2", "\ufb01le", "\uff23\uff2f\uff2e", "\U0001F600 emoji", "\u2764\ufe0f love",
		// Cyrillic and Greek
		"\u041f\u0440\u0438\u0432\u0435\u0442 \u041c\u0438\u0440", "\u0439", "\u0438", "\u0451\u0436", "\u03ac\u03bd\u03b8\u03c1\u03c9\u03c0\u03bf\u03c2", "\u0391\u03b8\u03ae\u03bd\u03b1",
		// CJK, Hangul, Thai, Devanagari, Arabic, Hebrew
		"\u65e5\u672c\u8a9e\u306e\u30bf\u30a4\u30c8\u30eb", "\u4e2d\u6587\u6807\u9898", "\ud55c\uad6d\uc5b4 \uc81c\ubaa9", "\u0e2a\u0e27\u0e31\u0e2a\u0e14\u0e35", "\u0928\u092e\u0938\u094d\u0924\u0947", "\u0645\u0631\u062d\u0628\u0627", "\u05e9\u05dc\u05d5\u05dd",
		// Windows device names and punctuation-only
		"con", "CON", "con-", "nul.txt", "com1", "COM\u00b9", "!!!", "???", "..", "",
		// Length
		strings.Repeat("a", 60), strings.Repeat("a", 61), strings.Repeat("a", 60) + " one", strings.Repeat("a", 60) + " two",
		"Decisi\u00f3n sobre la autenticaci\u00f3n de usuarios en el servicio de pagos primera",
		"Decisi\u00f3n sobre la autenticaci\u00f3n de usuarios en el servicio de pagos segunda",
		// Hostile
		"a\u202eb", "a\u200bb", "tab\there\nnewline",
	}
}

var _ = markdown.Key
