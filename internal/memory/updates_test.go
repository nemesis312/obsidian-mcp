package memory_test

import (
	"strings"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
	"github.com/nemesis312/obsidian-mcp/v2/internal/memory"
	"github.com/nemesis312/obsidian-mcp/v2/internal/testvault"
)

const noteHead = "---\nid: my-api-jwt\ntitle: JWT\ntype: decision\nproject: my-api\nstatus: active\n---\n"

func fmOf(t *testing.T, content string) map[string]any {
	t.Helper()
	fm, _, err := markdown.ParseFrontmatter(content)
	if err != nil || fm == nil {
		t.Fatalf("frontmatter: %v", err)
	}
	return fm.Data
}

func apply(t *testing.T, existing string, p memory.Plan) string {
	t.Helper()
	if !p.HasBody {
		return existing
	}
	_, _, blockEnd, ok := markdown.FrontmatterSpan(existing)
	if !ok {
		return p.NewBody
	}
	return existing[:blockEnd] + p.NewBody
}

func TestUpdatesEntry(t *testing.T) {
	want := "### 2026-12-02T09:30:00Z\n\nFixed the thing.\n"
	if got := memory.UpdatesEntry(now, "  Fixed the thing.\n\n"); got != want {
		t.Errorf("UpdatesEntry = %q, want %q", got, want)
	}
	if got := memory.UpdatesEntry(now, "x\r\ny"); got != "### 2026-12-02T09:30:00Z\n\nx\ny\n" {
		t.Errorf("CRLF text: %q", got)
	}
	// A heading of level 1 or 2 in the text must not end the Updates section.
	got := memory.UpdatesEntry(now, "intro\n## Sneaky\n# Top\n### fine\n```\n## in code\n```")
	for _, bad := range []string{"\n## Sneaky", "\n# Top"} {
		if strings.Contains(got, bad) {
			t.Errorf("entry %q still has the heading %q", got, bad)
		}
	}
	if !strings.Contains(got, "\n### fine") || !strings.Contains(got, "\n## in code\n") {
		t.Errorf("entry %q changed headings it should keep", got)
	}
}

func TestPlanUpdateAdditive(t *testing.T) {
	t.Run("creates the section at the end", func(t *testing.T) {
		existing := noteHead + "\nBody text.\n"
		p, err := memory.PlanUpdate(memory.Save{Content: "Second thought."}, existing, fmOf(t, existing), now)
		if err != nil {
			t.Fatal(err)
		}
		if p.Unchanged || !p.HasBody {
			t.Fatalf("plan = %+v", p)
		}
		got := apply(t, existing, p)
		want := noteHead + "\nBody text.\n\n## Updates\n\n### " + nowStamp + "\n\nSecond thought.\n"
		if got != want {
			t.Errorf("note =\n%q\nwant\n%q", got, want)
		}
		if p.BodyAdd != "### "+nowStamp+"\n\nSecond thought.\n" {
			t.Errorf("BodyAdd = %q", p.BodyAdd)
		}
		if p.Frontmatter["updated"] != nowStamp || len(p.Frontmatter) != 1 {
			t.Errorf("frontmatter = %v", p.Frontmatter)
		}
	})
	t.Run("reuses the section before a later one", func(t *testing.T) {
		existing := noteHead + "\nBody.\n\n## Updates\n\n### 2026-12-01T10:00:00Z\n\nFirst.\n\n## Related\n\n- [[A]]\n"
		p, _ := memory.PlanUpdate(memory.Save{Content: "Second."}, existing, fmOf(t, existing), now)
		got := apply(t, existing, p)
		want := noteHead + "\nBody.\n\n## Updates\n\n### 2026-12-01T10:00:00Z\n\nFirst.\n\n### " + nowStamp + "\n\nSecond.\n\n## Related\n\n- [[A]]\n"
		if got != want {
			t.Errorf("note =\n%q\nwant\n%q", got, want)
		}
	})
	t.Run("ignores an Updates heading inside a fence", func(t *testing.T) {
		existing := noteHead + "\n```\n## Updates\n```\n"
		p, _ := memory.PlanUpdate(memory.Save{Content: "x"}, existing, fmOf(t, existing), now)
		got := apply(t, existing, p)
		if !strings.HasSuffix(got, "```\n\n## Updates\n\n### "+nowStamp+"\n\nx\n") {
			t.Errorf("note = %q", got)
		}
	})
	t.Run("keeps CRLF", func(t *testing.T) {
		existing := strings.ReplaceAll(noteHead+"\nBody.\n\n## Updates\n\n### 2026-12-01T10:00:00Z\n\nFirst.\n", "\n", "\r\n")
		p, _ := memory.PlanUpdate(memory.Save{Content: "Second."}, existing, fmOf(t, existing), now)
		got := apply(t, existing, p)
		if strings.Contains(strings.ReplaceAll(got, "\r\n", ""), "\n") {
			t.Errorf("a bare LF was written into a CRLF note: %q", got)
		}
		if !strings.HasPrefix(got, existing) {
			t.Errorf("existing bytes changed: %q", got)
		}
	})
	t.Run("empty note body", func(t *testing.T) {
		p, _ := memory.PlanUpdate(memory.Save{Content: "x"}, noteHead, fmOf(t, noteHead), now)
		if got := apply(t, noteHead, p); got != noteHead+"## Updates\n\n### "+nowStamp+"\n\nx\n" {
			t.Errorf("note = %q", got)
		}
	})
	t.Run("a note with no frontmatter", func(t *testing.T) {
		existing := "Just text.\n"
		p, err := memory.PlanUpdate(memory.Save{Content: "x"}, existing, nil, now)
		if err != nil || !p.HasBody {
			t.Fatalf("plan = %+v, %v", p, err)
		}
		if !strings.HasPrefix(p.NewBody, "Just text.\n\n## Updates") {
			t.Errorf("body = %q", p.NewBody)
		}
	})
}

func TestPlanUpdateEntryNotAddedTwice(t *testing.T) {
	existing := noteHead + "\nBody.\n"
	p1, _ := memory.PlanUpdate(memory.Save{Content: "Same text."}, existing, fmOf(t, existing), now)
	after := apply(t, existing, p1)
	// A retry, even a few seconds later, with the text padded by whitespace.
	p2, err := memory.PlanUpdate(memory.Save{Content: "\n  Same text.  \n"}, after, fmOf(t, after), now.Add(5*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if !p2.Unchanged || p2.Frontmatter != nil || p2.HasBody {
		t.Errorf("a repeated entry is not unchanged: %+v", p2)
	}
	// A different text is added.
	p3, _ := memory.PlanUpdate(memory.Save{Content: "Other text."}, after, fmOf(t, after), now.Add(time.Minute))
	if p3.Unchanged || strings.Count(apply(t, after, p3), "### 2026") != 2 {
		t.Errorf("a new entry was not added: %+v", p3)
	}
}

func TestPlanUpdateRepeatWithMultilineAndHeadings(t *testing.T) {
	text := "Plan:\n## Step list\n- a\n\n### sub heading\nmore\n"
	existing := noteHead + "\nBody.\n"
	p1, _ := memory.PlanUpdate(memory.Save{Content: text}, existing, fmOf(t, existing), now)
	after := apply(t, existing, p1)
	p2, _ := memory.PlanUpdate(memory.Save{Content: text}, after, fmOf(t, after), now.Add(time.Hour))
	if !p2.Unchanged {
		t.Errorf("a multi-line entry with headings is added twice: %+v\n%s", p2, after)
	}
}

func TestPlanUpdateFrontmatterOnly(t *testing.T) {
	existing := noteHead + "\nBody.\n"
	p, err := memory.PlanUpdate(memory.Save{Status: "resolved"}, existing, fmOf(t, existing), now)
	if err != nil {
		t.Fatal(err)
	}
	if p.HasBody || p.BodyAdd != "" || p.Unchanged || p.Frontmatter["status"] != "resolved" {
		t.Errorf("plan = %+v", p)
	}
	// Unchanged frontmatter and no content.
	p, _ = memory.PlanUpdate(memory.Save{Status: "active"}, existing, fmOf(t, existing), now)
	if !p.Unchanged {
		t.Errorf("same status: plan = %+v", p)
	}
}

func TestPlanUpdateBodyOnlySetsUpdated(t *testing.T) {
	existing := noteHead + "\nBody.\n"
	p, _ := memory.PlanUpdate(memory.Save{Content: "x"}, existing, fmOf(t, existing), now)
	if p.Frontmatter["updated"] != nowStamp {
		t.Errorf("a body change did not set updated: %v", p.Frontmatter)
	}
}

func TestPlanUpdateRelated(t *testing.T) {
	existing := noteHead + "\nSee [[Existing]] and [[Piped|alias]].\n\n```\n[[InCode]]\n```\n"
	p, err := memory.PlanUpdate(memory.Save{Related: []string{"existing", "Piped", "InCode", "New One"}}, existing, fmOf(t, existing), now)
	if err != nil {
		t.Fatal(err)
	}
	got := apply(t, existing, p)
	if !strings.HasSuffix(got, "```\n\n## Related\n\n- [[InCode]]\n- [[New One]]\n") {
		t.Errorf("note = %q", got)
	}
	// Again: nothing to add.
	p2, _ := memory.PlanUpdate(memory.Save{Related: []string{"New One", "InCode"}}, got, fmOf(t, got), now)
	if !p2.Unchanged {
		t.Errorf("repeating related links changed the note: %+v", p2)
	}
	// Into an existing Related section.
	with := noteHead + "\n## Related\n\n- [[A]]\n\n## Other\n\ntext\n"
	p3, _ := memory.PlanUpdate(memory.Save{Related: []string{"B"}}, with, fmOf(t, with), now)
	if got := apply(t, with, p3); got != noteHead+"\n## Related\n\n- [[A]]\n- [[B]]\n\n## Other\n\ntext\n" {
		t.Errorf("note = %q", got)
	}
}

func TestPlanUpdateReplaceBody(t *testing.T) {
	existing := noteHead + "\nOld body.\n\n## Updates\n\n### 2026-12-01T10:00:00Z\n\nOld entry.\n"
	p, err := memory.PlanUpdate(memory.Save{Content: "Brand new body.", ReplaceBody: true}, existing, fmOf(t, existing), now)
	if err != nil {
		t.Fatal(err)
	}
	if !p.HasBody || p.BodyAdd != "" {
		t.Fatalf("plan = %+v", p)
	}
	got := apply(t, existing, p)
	if got != noteHead+"\nBrand new body.\n" {
		t.Errorf("note = %q", got)
	}
	if strings.Contains(got, "Old entry") {
		t.Error("replace kept the old entry")
	}
	if p.Frontmatter["updated"] != nowStamp {
		t.Errorf("frontmatter = %v", p.Frontmatter)
	}
	// Replacing with the same body is a no-op.
	same := noteHead + "\nSame.\n"
	p2, _ := memory.PlanUpdate(memory.Save{Content: "Same.", ReplaceBody: true}, same, fmOf(t, same), now)
	if !p2.Unchanged {
		t.Errorf("same body: plan = %+v", p2)
	}
}

func TestPlanUpdateRefusals(t *testing.T) {
	existing := noteHead + "\nBody.\n"
	for name, s := range map[string]memory.Save{
		"type change":    {Type: "bug", Content: "x"},
		"project change": {Project: "other", Content: "x"},
		"too long":       {Content: strings.Repeat("x", memory.MaxContentBytes+1)},
	} {
		if _, err := memory.PlanUpdate(s, existing, fmOf(t, existing), now); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestRepeatsLastEntry(t *testing.T) {
	body := "text\n\n## Updates\n\n### 2026-12-01T10:00:00Z\n\nalpha\nbeta\n\n### 2026-12-01T11:00:00Z\n\ngamma\n\n## Other\n\n### 2026-12-01T12:00:00Z\n\ndelta\n"
	// D3: only the LAST entry of the Updates section counts.
	for text, want := range map[string]bool{
		"gamma": true, "  gamma \n": true, "alpha\nbeta": false, "alpha": false, "delta": false, "": false, "text": false,
	} {
		if got := memory.RepeatsLastEntry(body, text); got != want {
			t.Errorf("RepeatsLastEntry(%q) = %v, want %v", text, got, want)
		}
	}
	crlf := strings.ReplaceAll(body, "\n", "\r\n")
	if !memory.RepeatsLastEntry(crlf, "gamma") || memory.RepeatsLastEntry(crlf, "alpha\nbeta") {
		t.Error("CRLF body: wrong answer")
	}
	if memory.RepeatsLastEntry("no updates here\n", "x") {
		t.Error("a body with no Updates section repeats nothing")
	}
}

// TestSameTextAfterAnotherEntryIsAppended: A, then B, then A again is three
// entries (D3), and A twice in a row is one.
func TestSameTextAfterAnotherEntryIsAppended(t *testing.T) {
	note := noteHead + "\nBody.\n"
	at := now
	save := func(text string) bool {
		at = at.Add(time.Minute)
		p, err := memory.PlanUpdate(memory.Save{Content: text}, note, fmOf(t, note), at)
		if err != nil {
			t.Fatal(err)
		}
		note = apply(t, note, p)
		return !p.Unchanged
	}
	for i, step := range []struct {
		text string
		want bool
	}{{"A", true}, {"A", false}, {"B", true}, {"B", false}, {"A", true}, {"A", false}} {
		if got := save(step.text); got != step.want {
			t.Errorf("step %d (%q): wrote = %v, want %v", i, step.text, got, step.want)
		}
	}
	if n := strings.Count(note, "### 20"); n != 3 {
		t.Errorf("%d entries, want 3:\n%s", n, note)
	}
}

// TestPlanUpdateLinearOnHugeBody guards review focus 7: a note with many
// headings must not be scanned quadratically.
func TestPlanUpdateLinearOnHugeBody(t *testing.T) {
	var b strings.Builder
	b.WriteString(noteHead + "\n")
	for i := 0; i < 100000; i++ {
		b.WriteString("## h\n")
	}
	existing := b.String()
	start := time.Now()
	p, err := memory.PlanUpdate(memory.Save{Content: "x", Related: []string{"a"}}, existing, map[string]any{"id": "my-api-jwt", "type": "decision", "project": "my-api"}, now)
	if err != nil || !p.HasBody {
		t.Fatalf("plan = %+v, %v", p, err)
	}
	testvault.CheckDuration(t, "PlanUpdate on 100,000 headings", time.Since(start), testvault.Scale(5*time.Second))
}
