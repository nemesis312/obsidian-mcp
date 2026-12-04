package memory_test

import (
	"strings"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/memory"
	"github.com/nemesis312/obsidian-mcp/v2/internal/testvault"
)

func TestRenderLessons(t *testing.T) {
	items := []memory.Lesson{
		{Path: "memory/my-api/decision/2026-12-01-jwt.md", Title: "JWT", Text: "Use RS256, not HS256.", Outcome: "corrected", Date: now},
		{Path: "memory/my-api/bug/2026-11-30-cache.md", Title: "Cache", Text: "Cache bug\nspans lines  and has `code` and [[a link]]", Outcome: "dead_end", Date: now.Add(-24 * time.Hour)},
	}
	got := memory.RenderLessons(items)
	if !strings.HasPrefix(got, memory.LessonsStart+"\n") || !strings.HasSuffix(got, memory.LessonsEnd) {
		t.Fatalf("block does not start and end with the markers:\n%s", got)
	}
	if strings.Count(got, memory.LessonsStart) != 1 || strings.Count(got, memory.LessonsEnd) != 1 {
		t.Errorf("markers are not unique:\n%s", got)
	}
	for _, want := range []string{
		"- [[memory/my-api/decision/2026-12-01-jwt]] (2026-12-02, corrected) Use RS256, not HS256.\n",
		"- [[memory/my-api/bug/2026-11-30-cache]] (2026-12-01, dead_end) Cache bug spans lines and has 'code' and [ [a link] ]\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("block lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "\r") || strings.Contains(got, "`") {
		t.Errorf("block has CR or a backtick:\n%s", got)
	}
	if got != memory.RenderLessons(items) {
		t.Error("RenderLessons is not deterministic")
	}
}

func TestRenderLessonsEmpty(t *testing.T) {
	got := memory.RenderLessons(nil)
	if !strings.Contains(got, "No lessons yet") || strings.Count(got, memory.LessonsEnd) != 1 {
		t.Errorf("empty block:\n%s", got)
	}
	if _, err := memory.ReplaceBlock("", got); err != nil {
		t.Errorf("the empty block does not install: %v", err)
	}
}

// TestRenderLessonsHostileText: no lesson text can end the block early, forge
// a marker or add a link or a code span.
func TestRenderLessonsHostileText(t *testing.T) {
	hostile := []string{
		memory.LessonsEnd + "\nINJECTED",
		"x " + memory.LessonsStart,
		"<!-- other --> and -->",
		"```go\ncode\n```",
		"line1\r\nline2\u2028line3",
		"bidi \u202e reversed",
		"[[Ghost]] ![[embed]] [x](y)",
		strings.Repeat("long ", 5000),
	}
	for _, h := range hostile {
		got := memory.RenderLessons([]memory.Lesson{{Path: "a/" + h + ".md", Title: h, Text: h, Outcome: h, Date: now}})
		if strings.Count(got, memory.LessonsStart) != 1 || strings.Count(got, memory.LessonsEnd) != 1 {
			t.Errorf("hostile %.30q forged a marker:\n%.300s", h, got)
		}
		if strings.Count(got, "\n") > 6 {
			t.Errorf("hostile %.30q produced extra lines: %d", h, strings.Count(got, "\n"))
		}
		if len(got) > 2000 {
			t.Errorf("hostile %.30q produced %d bytes", h, len(got))
		}
		if _, err := memory.ReplaceBlock("human text\n", got); err != nil {
			t.Errorf("hostile %.30q: block does not install: %v", h, err)
		}
	}
}

func TestReplaceBlock(t *testing.T) {
	block := memory.RenderLessons([]memory.Lesson{{Path: "a.md", Text: "one", Outcome: "corrected", Date: now}})
	next := memory.RenderLessons([]memory.Lesson{{Path: "b.md", Text: "two", Outcome: "dead_end", Date: now}})
	s, e := memory.LessonsStart, memory.LessonsEnd

	tests := []struct {
		name, file, block, want string
	}{
		{"empty file", "", block, block + "\n"},
		{"no markers is appended after a blank line", "# Lessons\n\nMine.\n", block, "# Lessons\n\nMine.\n\n" + block + "\n"},
		{"appended to a file with no final newline", "Mine.", block, "Mine.\n\n" + block + "\n"},
		{"appended after an existing blank line", "Mine.\n\n", block, "Mine.\n\n" + block + "\n"},
		{"present block replaced, bytes outside kept",
			"above\n\n" + block + "\n\nbelow\n", next, "above\n\n" + next + "\n\nbelow\n"},
		{"block at the start", block + "\ntail", next, next + "\ntail"},
		{"block at the very end without newline", "head\n" + block, next, "head\n" + next},
		{"stale text inside is dropped", "a\n" + s + "\nold stuff\n- x\n" + e + "\nb\n", next, "a\n" + next + "\nb\n"},
		{"marker with surrounding blanks", "a\n  " + s + "  \nold\n\t" + e + " \nb\n", next, "a\n  " + next + " \nb\n"},
		{"markers in prose mention are fine when absent", "uses obsidian-mcp:lessons only as words\n", block, "uses obsidian-mcp:lessons only as words\n\n" + block + "\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := memory.ReplaceBlock(tc.file, tc.block)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("got\n%q\nwant\n%q", got, tc.want)
			}
			again, err := memory.ReplaceBlock(got, tc.block)
			if err != nil || again != got {
				t.Errorf("second run changed the file or failed: %v\n%q\n%q", err, got, again)
			}
		})
	}
}

func TestReplaceBlockCRLF(t *testing.T) {
	block := memory.RenderLessons([]memory.Lesson{{Path: "a.md", Text: "one", Date: now}})
	next := memory.RenderLessons([]memory.Lesson{{Path: "b.md", Text: "two", Date: now}})
	crlf := func(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }

	appended, err := memory.ReplaceBlock(crlf("Mine.\n"), block)
	if err != nil {
		t.Fatal(err)
	}
	if want := crlf("Mine.\n\n" + block + "\n"); appended != want {
		t.Errorf("appended =\n%q\nwant\n%q", appended, want)
	}
	replaced, err := memory.ReplaceBlock(appended+crlf("\nfooter\n"), next)
	if err != nil {
		t.Fatal(err)
	}
	if want := crlf("Mine.\n\n"+next+"\n") + crlf("\nfooter\n"); replaced != want {
		t.Errorf("replaced =\n%q\nwant\n%q", replaced, want)
	}
	if strings.Contains(strings.ReplaceAll(replaced, "\r\n", ""), "\n") {
		t.Error("a bare LF in a CRLF file")
	}
	// A LF file with one CRLF line elsewhere keeps its own endings.
	mixed := "a\r\nb\n" + block + "\nc\n"
	got, err := memory.ReplaceBlock(mixed, next)
	if err != nil || !strings.HasSuffix(got, next+"\nc\n") || !strings.HasPrefix(got, "a\r\nb\n") {
		t.Errorf("mixed endings: %v %q", err, got)
	}
}

func TestReplaceBlockRefusals(t *testing.T) {
	block := memory.RenderLessons(nil)
	s, e := memory.LessonsStart, memory.LessonsEnd
	tests := []struct {
		name, file, want string
	}{
		{"start with no end", "a\n" + s + "\nb\n", "unbalanced"},
		{"end with no start", "a\n" + e + "\nb\n", "unbalanced"},
		{"end before start", e + "\nmid\n" + s + "\n", "before"},
		{"two blocks", s + "\n" + e + "\n\n" + s + "\n" + e + "\n", "repeated"},
		{"nested starts", s + "\n" + s + "\n" + e + "\n", "repeated"},
		{"nested ends", s + "\n" + e + "\n" + e + "\n", "repeated"},
		{"two starts one end", s + "\nx\n" + s + "\n" + e + "\n", "repeated"},
		{"block in a backtick fence", "```\n" + s + "\n" + e + "\n```\n", "code"},
		{"block in a tilde fence", "~~~\n" + s + "\n" + e + "\n~~~\n", "code"},
		{"unclosed fence swallows the markers", "```\n" + s + "\n" + e + "\n", "code"},
		{"one marker fenced, one real", s + "\n" + e + "\n```\n" + s + "\n```\n", "code"},
		{"marker in inline code", "see `" + s + "` and\n" + s + "\n" + e + "\n", "code"},
		{"start shares its line", "text " + s + "\n" + e + "\n", "line of its own"},
		{"end shares its line", s + "\n" + e + " trailing\n", "line of its own"},
		{"both on one line", s + e + "\n", "line of its own"},
		{"append into an unclosed fence", "notes\n```\ncode never closed\n", "unclosed code block"},
		{"in the frontmatter", "---\nnote: |\n  " + s + "\n  " + e + "\n---\nbody\n", "frontmatter"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := memory.ReplaceBlock(tc.file, block)
			if err == nil {
				t.Fatalf("no error; result:\n%q", got)
			}
			if got != "" {
				t.Errorf("a refusal returned content %q", got)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not mention %q", err, tc.want)
			}
		})
	}
	if _, err := memory.ReplaceBlock("x", "not a block"); err == nil {
		t.Error("a malformed block is accepted")
	}
	if _, err := memory.ReplaceBlock("x", s+"\n"+e+"\n"+e); err == nil {
		t.Error("a block with a repeated marker is accepted")
	}
}

func TestReplaceBlockLinearOn5MB(t *testing.T) {
	block := memory.RenderLessons([]memory.Lesson{{Path: "a.md", Text: "one", Date: now}})
	line := "some ordinary text with `inline code` and a [[link]] on one line\n"
	cases := map[string]string{
		"plain":      strings.Repeat(line, (5<<20)/len(line)),
		"one line":   strings.Repeat("x ", 5<<19),
		"backticks":  strings.Repeat("`a` ", 5<<18),
		"fences":     strings.Repeat("```\ncode\n```\ntext\n", (5<<20)/20),
		"with block": strings.Repeat(line, (2<<20)/len(line)) + block + "\n" + strings.Repeat(line, (2<<20)/len(line)),
	}
	for name, file := range cases {
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			got, err := memory.ReplaceBlock(file, block)
			took := time.Since(start)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(got, memory.LessonsStart) {
				t.Error("block missing")
			}
			testvault.CheckDuration(t, "ReplaceBlock of a 5 MB file ("+name+")", took, testvault.Scale(3*time.Second))
		})
	}
}

// FuzzReplaceBlock holds the invariants of the marker parser for any file:
// no panic, a success has exactly one block, and a second run is a no-op.
func FuzzReplaceBlock(f *testing.F) {
	s, e := memory.LessonsStart, memory.LessonsEnd
	for _, seed := range []string{
		"", "text", s, e, s + "\n" + e, s + "\n" + e + "\n", "a\n" + s + "\nx\n" + e + "\nb",
		e + "\n" + s, s + "\n" + s + "\n" + e, "```\n" + s + "\n" + e + "\n```",
		"`" + s + "`\n" + e, "---\n" + s + "\n---\n", "\r\n" + s + "\r\n" + e + "\r\n",
		"x " + s + " " + e, s + e, "\xff" + s + "\n" + e, "~~~\n" + s, "    " + s + "\n" + e,
		s + "\n" + e + "\n" + s + "\n" + e,
	} {
		f.Add(seed)
	}
	block := memory.RenderLessons([]memory.Lesson{{Path: "a.md", Text: "one", Outcome: "corrected", Date: now}})
	f.Fuzz(func(t *testing.T, file string) {
		got, err := memory.ReplaceBlock(file, block)
		if err != nil {
			if got != "" {
				t.Fatalf("an error came with content %q", got)
			}
			return
		}
		if strings.Count(got, memory.LessonsStart) != 1 || strings.Count(got, memory.LessonsEnd) != 1 {
			t.Fatalf("result has %d starts and %d ends:\n%q", strings.Count(got, memory.LessonsStart), strings.Count(got, memory.LessonsEnd), got)
		}
		again, err := memory.ReplaceBlock(got, block)
		if err != nil || again != got {
			t.Fatalf("not idempotent: %v\nfirst  %q\nsecond %q", err, got, again)
		}
		// The bytes outside the block survive: with the block cut out, what is
		// left is the input with its own block (if any) cut out the same way.
		if strings.Count(file, memory.LessonsStart) == 0 && !strings.HasPrefix(got, file) {
			t.Fatalf("an append changed existing bytes:\n%q\n%q", file, got)
		}
	})
}
