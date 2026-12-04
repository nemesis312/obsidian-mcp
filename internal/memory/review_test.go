package memory_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/unicode/norm"

	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
	"github.com/nemesis312/obsidian-mcp/v2/internal/memory"
)

// applyAll applies a plan the way the vault does: the frontmatter keys by
// markdown.UpdateFrontmatter, then the new body.
var t0 = time.Date(2026, 12, 1, 14, 5, 0, 0, time.UTC)

func applyAll(t testing.TB, existing string, p memory.Plan) string {
	t.Helper()
	out := existing
	if len(p.Frontmatter) > 0 {
		var err error
		if out, err = markdown.UpdateFrontmatter(out, p.Frontmatter); err != nil {
			t.Fatalf("UpdateFrontmatter: %v", err)
		}
	}
	if p.HasBody {
		if _, _, blockEnd, ok := markdown.FrontmatterSpan(out); ok {
			out = out[:blockEnd] + p.NewBody
		} else {
			out = p.NewBody
		}
	}
	return out
}

func fmData(t testing.TB, note string) map[string]any {
	t.Helper()
	fm, _, err := markdown.ParseFrontmatter(note)
	if err != nil || fm == nil {
		t.Fatalf("frontmatter: %v", err)
	}
	return fm.Data
}

// saveTwice applies s to note and then the same save again later; the second
// must be a no-op. It returns the note after the first save.
func saveTwice(t testing.TB, note string, s memory.Save) string {
	t.Helper()
	at := time.Date(2026, 12, 3, 8, 0, 0, 0, time.UTC)
	p, err := memory.PlanUpdate(s, note, fmData(t, note), at)
	if err != nil {
		t.Fatalf("first save: %v", err)
	}
	n2 := applyAll(t, note, p)
	p2, err := memory.PlanUpdate(s, n2, fmData(t, n2), at.Add(time.Hour))
	if err != nil {
		t.Fatalf("second save: %v", err)
	}
	if !p2.Unchanged {
		t.Fatalf("repeat save is not a no-op: %+v\nnote after first save:\n%s", p2, n2)
	}
	return n2
}

func TestDerivedIDsOfDifferentMemoriesDiffer(t *testing.T) {
	type pt struct{ project, title string }
	groups := [][]pt{
		{{"a", "b-c"}, {"a-b", "c"}},            // project/title dash ambiguity
		{{"p", "C"}, {"p", "C++"}, {"p", "C#"}}, // dropped symbol
		{{"p", "a\u00f1o"}, {"p", "ano"}},       // folded accent
		{{"p", "x\u00b2"}, {"p", "x2"}},         // compatibility fold
		{{"p", "\u0439"}, {"p", "\u0438"}},      // \u0439 is not \u0438
		{{"C", "t"}, {"C++", "t"}},              // lossy project
		{{"p", strings.Repeat("a", 60) + " one"}, {"p", strings.Repeat("a", 60) + " two"}}, // cut at 60 bytes
		{{"p", "con"}, {"p", "con-"}}, // device-name suffix
	}
	for _, g := range groups {
		seen := map[string]pt{}
		for _, x := range g {
			id := memory.DeriveID(x.project, x.title)
			if err := memory.ValidID(id); err != nil {
				t.Errorf("DeriveID(%q, %q) = %q is not a valid id: %v", x.project, x.title, id, err)
			}
			if y, dup := seen[id]; dup {
				t.Errorf("DeriveID(%q, %q) and DeriveID(%q, %q) are both %q", x.project, x.title, y.project, y.title, id)
			}
			seen[id] = x
		}
	}
}

func TestDerivedIDStaysReadableWithoutLoss(t *testing.T) {
	for _, tc := range []struct{ project, title, want string }{
		{"api", "JWT refresh strategy", "api-jwt-refresh-strategy"},
		{"api", "Hello, World!", "api-hello-world"},
		{"api", "Use (new) cache: v2", "api-use-new-cache-v2"},
		{"\u65e5\u672c", "\u30bf\u30a4\u30c8\u30eb", "\u65e5\u672c-\u30bf\u30a4\u30c8\u30eb"},
	} {
		if got := memory.DeriveID(tc.project, tc.title); got != tc.want {
			t.Errorf("DeriveID(%q, %q) = %q, want %q", tc.project, tc.title, got, tc.want)
		}
	}
	// A project with "-" and a lossy title both get exactly "-" and 4 hex.
	for _, id := range []string{memory.DeriveID("my-api", "t"), memory.DeriveID("api", "C++")} {
		i := strings.LastIndexByte(id, '-')
		if len(id)-i-1 != 4 {
			t.Errorf("%q has no 4-hex suffix", id)
		}
	}
}

func TestDeriveIDIsStable(t *testing.T) {
	a := memory.DeriveID("My-API", "Caf\u00e9  R\u00e9sum\u00e9")
	b := memory.DeriveID("  my-api ", "cafe\u0301 re\u0301sume\u0301")
	if a != b {
		t.Errorf("same texts give %q and %q", a, b)
	}
}

func TestSameTitle(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{"JWT", "jwt", true},
		{"Caf\u00e9", "Cafe\u0301", true},
		{" a   b ", "a b", true},
		{"a\u200bb", "ab", true}, // zero-width characters are not part of a title
		{"ano", "a\u00f1o", false},
		{"C", "C++", false},
		{"", "", false},
		{"x", "", false},
		{strings.Repeat("a", 300), strings.Repeat("a", 256) + "zzz", true}, // the index keeps 256 bytes
	} {
		if got := memory.SameTitle(tc.a, tc.b); got != tc.want {
			t.Errorf("SameTitle(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestSlugFoldsOnlyDiacritics(t *testing.T) {
	if memory.Slug("\u0439") == memory.Slug("\u0438") {
		t.Error("\u0439 and \u0438 share a slug")
	}
	if memory.Slug("\u0451") == memory.Slug("\u0435") {
		t.Error("\u0451 and \u0435 share a slug")
	}
	if got := memory.Slug("\u00c1rbol \u03ac"); got != "arbol-\u03b1" {
		t.Errorf("Latin and Greek accents: %q", got)
	}
	// Variation selectors carry no text.
	if got := memory.Slug("a\ufe0fb"); got != "ab" {
		t.Errorf("variation selector: %q", got)
	}
	if got := memory.Slug("\u2764\ufe0f love"); got != "love" {
		t.Errorf("emoji with selector: %q", got)
	}
	if memory.Slug("\u0e01\u0e47") != "\u0e01\u0e47" {
		t.Error("Thai marks are part of the letter")
	}
	if got := memory.Slug("\ufe0f\ufe0f"); !strings.HasPrefix(got, "untitled-") {
		t.Errorf("only selectors: %q", got)
	}
}

func TestSlugLossy(t *testing.T) {
	for in, want := range map[string]bool{
		"Hello, World!": false, "JWT refresh strategy": false, "Use (new) cache: v2": false,
		"a_b": false, "\u65e5\u672c\u8a9e": false, "\u0439": false, "\u00bfQu\u00e9?": true,
		"C++": true, "C#": true, "a\u00f1o": true, "x\u00b2": true, "\ufb01le": true, "\uff23\uff2f\uff2e": true,
		"con": true, "\U0001F600 hi": true, "a&b": true, "100%": true, "!!!": true,
		strings.Repeat("a", 61): true, strings.Repeat("a", 60): false,
		"a\u200db": true, "a\xffb": true,
	} {
		if got := memory.SlugLossy(in); got != want {
			t.Errorf("SlugLossy(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestSlugUntitledHashIsOfNFC(t *testing.T) {
	// No letter or digit: the fallback hash must not depend on the Unicode
	// form of the text.
	for _, s := range []string{"\u0301\u0301", "\u2260", "\u2260\u0301", "?\u0303", "\u00a9"} {
		a, b := memory.Slug(norm.NFC.String(s)), memory.Slug(norm.NFD.String(s))
		if !strings.HasPrefix(a, "untitled-") || a != b {
			t.Errorf("%q: NFC gives %q, NFD gives %q", s, a, b)
		}
	}
}

func TestKnownOutcome(t *testing.T) {
	for in, want := range map[string]bool{
		"useful": true, "corrected": true, "dead_end": true, " Dead_End ": true, "USEFUL": true,
		"": false, "failed": false, "dead-end": false, "corrected\u200b": true,
	} {
		if got := memory.KnownOutcome(in); got != want {
			t.Errorf("KnownOutcome(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestUnclosedFenceInContent(t *testing.T) {
	fences := []string{"```", "````", "~~~", "~~~~~", "   ```go", "```js title", "~~~ x"}
	for _, f := range fences {
		f := f
		t.Run(f, func(t *testing.T) {
			save := memory.Save{Project: "p", Title: "T", Type: "decision", Content: f + "\ncode", Related: []string{"x"}}
			_, note, err := memory.PlanCreate(save, t0)
			if err != nil {
				t.Fatal(err)
			}
			if heads := markdown.Headings(note); len(heads) != 1 || heads[0].Text != "Related" {
				t.Errorf("headings after create = %+v\n%s", heads, note)
			}
			// Update with an entry that opens a fence, then others, then a repeat.
			cur := note
			for i, text := range []string{f + "\nnext", "plain", f + "\n## Pwn\n- [[evil]]"} {
				at := t0.Add(time.Duration(i+1) * time.Hour)
				p, err := memory.PlanUpdate(memory.Save{Content: text}, cur, fmData(t, cur), at)
				if err != nil {
					t.Fatal(err)
				}
				cur = applyAll(t, cur, p)
				cur = saveTwice(t, cur, memory.Save{Content: text})
			}
			for _, h := range markdown.Headings(cur) {
				if h.Text == "Pwn" {
					t.Errorf("an entry made a heading:\n%s", cur)
				}
			}
			if !closedFence(cur) {
				t.Errorf("the note ends inside a fence:\n%s", cur)
			}
		})
	}
}

// closedFence is true when the last fence line of s closes a fence.
func closedFence(s string) bool {
	open := false
	var ch byte
	n := 0
	for _, line := range strings.Split(s, "\n") {
		l := strings.TrimRight(strings.TrimLeft(line, " "), " \t\r")
		if indent := len(line) - len(strings.TrimLeft(line, " ")); indent > 3 || l == "" || (l[0] != '`' && l[0] != '~') {
			continue
		}
		c, k := l[0], 0
		for k < len(l) && l[k] == c {
			k++
		}
		switch {
		case open && c == ch && k >= n && strings.TrimSpace(l[k:]) == "":
			open = false
		case !open && k >= 3 && !(c == '`' && strings.Contains(l[k:], "`")):
			open, ch, n = true, c, k
		}
	}
	return !open
}

func TestUnclosedFenceInExistingBody(t *testing.T) {
	// A note a human left with an open fence: the append must close it first,
	// so the new section is not code, and a repeat is a no-op.
	note := noteHead + "\nbody\n```\nleft open\n"
	got := saveTwice(t, note, memory.Save{Content: "hello", Related: []string{"x"}})
	var top []string
	for _, h := range markdown.Headings(got) {
		if h.Level <= 2 {
			top = append(top, h.Text)
		}
	}
	if fmt.Sprint(top) != "[Updates Related]" {
		t.Errorf("headings = %v\n%s", top, got)
	}
}

func TestUnclosedFenceInReplaceBody(t *testing.T) {
	note := noteHead + "\nold\n"
	s := memory.Save{Content: "~~~~\nnever closed", ReplaceBody: true, Related: []string{"x"}}
	got := saveTwice(t, note, s)
	if !strings.Contains(got, "never closed\n~~~~\n\n## Related") {
		t.Errorf("replace body not closed:\n%s", got)
	}
}

func TestEntryTextEscapes(t *testing.T) {
	for name, tc := range map[string]struct{ in, want string }{
		"setext dash":       {"Next steps\n---\nmore", "Next steps\n\\---\nmore"},
		"setext equals":     {"Title\n=\nmore", "Title\n\\=\nmore"},
		"setext spaces":     {"Title\n  ===   \nmore", "Title\n\\  ===   \nmore"},
		"underline first":   {"---\nmore", "---\nmore"}, // a thematic break, no heading
		"underline in code": {"```\nTitle\n---\n```", "```\nTitle\n---\n```"},
		"delimiter":         {"a\n\n### 2026-01-01T00:00:00Z\n\nb", "a\n\n\\### 2026-01-01T00:00:00Z\n\nb"},
		"delimiter in code": {"```\n### 2026-01-01T00:00:00Z\n```", "```\n\\### 2026-01-01T00:00:00Z\n```"},
		"other ### kept":    {"### not a stamp", "### not a stamp"},
		"lone CR":           {"x\r## Evil\rmore", "x\n\\## Evil\nmore"},
		"CRLF":              {"x\r\ny", "x\ny"},
		"comment opener":    {"a <!-- b", "a < !-- b"},
		"two openers":       {"<!--<!--", "< !--< !--"},
		"open fence":        {"```\ncode", "```\ncode\n```"},
		"open long fence":   {"````go\ncode\n```", "````go\ncode\n```\n````"},
		"open tilde":        {"~~~\nx", "~~~\nx\n~~~"},
		"closed fence":      {"```\nx\n```", "```\nx\n```"},
		"atx 1 and 2":       {"# a\n## b\n### c", "\\# a\n\\## b\n### c"},
	} {
		t.Run(name, func(t *testing.T) {
			got := strings.TrimSuffix(strings.TrimPrefix(memory.UpdatesEntry(t0, tc.in), "### "+t0.Format(memory.TimeLayout)+"\n\n"), "\n")
			if got != tc.want {
				t.Errorf("entry text of %q\n got  %q\n want %q", tc.in, got, tc.want)
			}
		})
	}
}

// TestEntriesAddNoHeadings: whatever an entry says, the note's headings stay
// the ones the server wrote.
func TestEntriesAddNoHeadings(t *testing.T) {
	texts := []string{
		"Next steps\n---\nmore", "Title\n===", "x\r## Evil\rmore", "para\n  --  \n", "a\n\n### 2026-01-01T00:00:00Z\n\nb",
		"<!-- hide", "```\n# in code\n", "text\n-\n", "- item\n---\n", "> quote\n===",
	}
	for _, text := range texts {
		note := noteHead + "\nbody\n"
		got := saveTwice(t, note, memory.Save{Content: text})
		for _, h := range markdown.Headings(got) {
			if h.Text != "Updates" && !strings.HasPrefix(h.Text, "2026-12-03T08:00:00Z") {
				t.Errorf("text %q made heading %q (level %d):\n%s", text, h.Text, h.Level, got)
			}
		}
		if strings.Count(got, "<!--") != 0 {
			t.Errorf("text %q left a comment opener:\n%s", text, got)
		}
		if n := strings.Count(got, "\n### 2026"); n != 1 {
			t.Errorf("text %q made %d entries:\n%s", text, n, got)
		}
	}
}

func TestForgedDelimiterRepeatIsNoOp(t *testing.T) {
	text := "a\n\n### 2026-01-01T00:00:00Z\n\nb"
	got := saveTwice(t, noteHead+"\nbody\n", memory.Save{Content: text})
	if !memory.RepeatsLastEntry(got, text) {
		t.Error("the entry is not found again")
	}
	if memory.RepeatsLastEntry(got, "b") {
		t.Error("a forged delimiter split the entry")
	}
}

// TestSectionScannerAgreesWithHeadings: the section scanner finds the same
// level 1 and 2 headings as markdown.Headings, setext included.
func TestSectionScannerAgreesWithHeadings(t *testing.T) {
	for _, body := range sectionCorpus {
		note := "---\nid: a\n---\n" + body
		var want []string
		for _, h := range markdown.Headings(note) {
			if h.Level <= 2 && markdown.Key(h.Text) == "updates" && h.Level == 2 {
				want = append(want, fmt.Sprintf("%d", h.BodyStart-len("---\nid: a\n---\n")))
			}
		}
		got := memory.SectionStarts(body, "Updates")
		if fmt.Sprint(got) != fmt.Sprint(toInts(want)) {
			t.Errorf("body %q: SectionStarts = %v, markdown.Headings says %v", body, got, want)
		}
	}
}

func toInts(ss []string) []int {
	out := []int{}
	for _, s := range ss {
		var n int
		fmt.Sscan(s, &n)
		out = append(out, n)
	}
	return out
}

var sectionCorpus = []string{
	"## Updates\n\nx\n",
	"Updates\n---\n\nx\n",
	"Updates\n===\n\nx\n## Updates\ny\n",
	"intro\nUpdates\n-----\nx\n",
	"- item\nUpdates\n---\nx\n",
	"> quote\nUpdates\n---\nx\n",
	"```\nUpdates\n---\n```\n## Updates\nz",
	"Updates\n---\n```\n## Updates\n```\n",
	"## Updates\nfoo\nbar\n---\nbaz\n## Next\n",
	"## Updates\r\nfoo\r\nbar\r\n===\r\n",
	"## `x` Updates\n",
	"Para\n\n---\n## Updates\n",
	"Updates   \n  ---  \n",
	"    Updates\n---\n",
	"# Top\n## Updates\n### Sub\n## Updates\n",
}
