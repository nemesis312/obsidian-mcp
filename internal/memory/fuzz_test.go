package memory_test

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
	"github.com/nemesis312/obsidian-mcp/v2/internal/memory"
)

// FuzzPlanUpdateRepeatIsNoOp: after any save, the same save again changes
// nothing. The note body, the content and the related target are arbitrary:
// open fences, setext underlines, forged delimiters, lone CRs and comment
// openers are all fair game.
func FuzzPlanUpdateRepeatIsNoOp(f *testing.F) {
	f.Add("```\nx", "y", "t", "# H\n---\n===", "r", false)
	f.Add("a\r\nb", "a", "t", "## Updates", "", false)
	f.Add("Next\n---\nmore", "~~~~\nz", "t", "text\n```\nopen", "r", true)
	f.Add("a\n\n### 2026-01-01T00:00:00Z\n\nb", "<!-- c", "t", "\n## Updates\n\n### 2026-01-01T00:00:00Z\n\nq\n\n```", "x", false)
	f.Add("x\r## Evil\rmore", "", "t", "", "r", true)
	f.Fuzz(func(t *testing.T, content, content2, title, body0, rel string, replace bool) {
		now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		s := memory.Save{Project: "p", Title: title, Type: "decision", Content: content}
		if rel != "" {
			s.Related = []string{rel}
		}
		_, note, err := memory.PlanCreate(s, now)
		if err != nil {
			return
		}
		note += "\n" + body0 + "\n"
		fm, _, err := markdown.ParseFrontmatter(note)
		if err != nil || fm == nil {
			return
		}
		s2 := memory.Save{Content: content2, ReplaceBody: replace, Tags: []string{"x"}}
		if rel != "" {
			s2.Related = []string{rel}
		}
		p, err := memory.PlanUpdate(s2, note, fm.Data, now.Add(time.Hour))
		if err != nil {
			return
		}
		n2 := applyAll(t, note, p)
		fm2, _, err := markdown.ParseFrontmatter(n2)
		if err != nil || fm2 == nil {
			t.Fatalf("the update broke the frontmatter: %v\n%q", err, n2)
		}
		p2, err := memory.PlanUpdate(s2, n2, fm2.Data, now.Add(2*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		if !p2.Unchanged {
			t.Fatalf("repeat save is not a no-op: %+v\nnote=%q\nn2=%q", p2, note, n2)
		}
	})
}

// FuzzEntryTextKeepsStructure: an entry never adds a heading of level 1 or 2
// to the note, never adds a second entry, never leaves a comment opener or an
// open fence, and is found again as the last entry.
func FuzzEntryTextKeepsStructure(f *testing.F) {
	for _, s := range []string{"Next\n---\nmore", "x\r## Evil\rmore", "```\n## x", "a\n\n### 2026-01-01T00:00:00Z\n\nb", "<!-- <!--", "~~~~\n```\n", "para\n  =  \n"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, text string) {
		text = strings.ToValidUTF8(text, "")
		note := "---\nid: a\nproject: p\ntype: decision\n---\n\nbody\n"
		now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		p, err := memory.PlanUpdate(memory.Save{Content: text}, note, map[string]any{"id": "a", "project": "p", "type": "decision"}, now)
		if err != nil || p.Unchanged {
			return
		}
		got := applyAll(t, note, p)
		for _, h := range markdown.Headings(got) {
			if h.Level <= 2 && h.Text != "Updates" {
				t.Fatalf("text %q made heading %q\n%q", text, h.Text, got)
			}
		}
		if strings.Contains(got, "<!--") {
			t.Fatalf("comment opener kept: %q", got)
		}
		if n := strings.Count(got, "\n### 2026-01-02T03:04:05Z"); n != 1 {
			t.Fatalf("text %q made %d entries: %q", text, n, got)
		}
		if !closedFence(got) {
			t.Fatalf("open fence: %q", got)
		}
		// (The text a save writes is cleaned first, so the repeat is asked of
		// the plan, which cleans it the same way.)
		if again, err := memory.PlanUpdate(memory.Save{Content: text}, got, fmData(t, got), now.Add(time.Hour)); err != nil || !again.Unchanged {
			t.Fatalf("the entry is not found as the last one (%v): %q", err, got)
		}
	})
}

// FuzzDeriveID: a derived id is valid and the same for the NFC and the NFD
// form of its texts.
func FuzzDeriveID(f *testing.F) {
	for _, s := range hostileTexts {
		f.Add(s, s)
	}
	f.Add("a-b", "c")
	f.Fuzz(func(t *testing.T, project, title string) {
		id := memory.DeriveID(project, title)
		// (A text of only combining marks has no letter: its fallback hash is of
		// the NFC form, which differs from the NFD form only for such text
		// beyond the stream-safe limit of 30 marks, so it is left out.)
		if utf8.ValidString(project) && utf8.ValidString(title) && !strings.Contains(id, "untitled-") {
			if id2 := memory.DeriveID(norm.NFD.String(project), norm.NFD.String(title)); id2 != id {
				t.Fatalf("NFC and NFD give %q and %q", id, id2)
			}
		}
		if p, ti := strings.TrimSpace(project), strings.TrimSpace(title); p != "" && ti != "" {
			if err := memory.ValidID(id); err != nil {
				t.Fatalf("DeriveID(%q, %q) = %q: %v", project, title, id, err)
			}
		}
	})
}

// FuzzSectionScannerAgreesWithHeadings: the scanner that finds "## Updates"
// finds the same sections as markdown.Headings, for any body.
func FuzzSectionScannerAgreesWithHeadings(f *testing.F) {
	for _, s := range sectionCorpus {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, body string) {
		const fmBlock = "---\nid: a\n---\n"
		note := fmBlock + body
		if _, _, end, ok := markdown.FrontmatterSpan(note); !ok || end != len(fmBlock) {
			return // the body changes the frontmatter block
		}
		var want []int
		for _, h := range markdown.Headings(note) {
			if h.Level == 2 && markdown.Key(h.Text) == "updates" {
				want = append(want, h.BodyStart-len(fmBlock))
			}
		}
		got := memory.SectionStarts(body, "Updates")
		if len(got) != len(want) {
			t.Fatalf("body %q: SectionStarts = %v, Headings say %v", body, got, want)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("body %q: SectionStarts = %v, Headings say %v", body, got, want)
			}
		}
	})
}
