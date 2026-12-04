package guide_test

import (
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/nemesis312/obsidian-mcp/v2/internal/guide"
)

func mentions(text, word string) bool {
	return regexp.MustCompile(`\b` + regexp.QuoteMeta(word) + `\b`).MatchString(text)
}

func TestTemplateVendorNeutral(t *testing.T) {
	for _, w := range guide.VendorWords {
		if mentions(guide.Template(), w) {
			t.Errorf("the template names %q", w)
		}
	}
}

func TestInstructionsVendorNeutral(t *testing.T) {
	for _, w := range guide.VendorWords {
		if mentions(guide.Instructions(), w) {
			t.Errorf("the instructions name %q", w)
		}
	}
}

// A vault's AGENTS.md sets project conventions; it never overrides the safety
// rules, and the guide text never uses the word the leak sweep looks for.
func TestVaultAgentsMDDoesNotOverrideSafetyRules(t *testing.T) {
	for name, text := range map[string]string{"instructions": guide.Instructions(), "template": guide.Template()} {
		low := strings.ToLower(text)
		for _, bad := range []string{"override", "wins", "secret"} {
			if mentions(low, bad) {
				t.Errorf("the %s say %q", name, bad)
			}
		}
		if !strings.Contains(low, "always apply") {
			t.Errorf("the %s do not say the safety rules always apply", name)
		}
	}
	for _, want := range []string{"read-only folders", "expected_version", "passwords"} {
		if !strings.Contains(guide.Template(), want) {
			t.Errorf("the template does not name %q in the always-apply rule", want)
		}
	}
}

func TestInstructionsLength(t *testing.T) {
	s := guide.Instructions()
	n := utf8.RuneCountInString(s)
	if n < guide.InstructionsMin || n > guide.InstructionsMax {
		t.Errorf("the instructions are %d characters, want %d to %d", n, guide.InstructionsMin, guide.InstructionsMax)
	}
	if guide.InstructionsMin != 1200 || guide.InstructionsMax != 1500 {
		t.Errorf("the range is %d to %d, the decided range is 1200 to 1500", guide.InstructionsMin, guide.InstructionsMax)
	}
	if !utf8.ValidString(s) {
		t.Error("the instructions are not valid UTF-8")
	}
	if strings.Contains(s, "{{") || strings.Contains(s, "}}") {
		t.Error("the instructions hold a placeholder")
	}
	for _, bad := range []string{"/Users/", "/home/", "/tmp/", `C:\`, `C:/`, "file://"} {
		if strings.Contains(s, bad) {
			t.Errorf("the instructions hold %q", bad)
		}
	}
	for _, r := range s {
		if r < ' ' && r != '\n' {
			t.Errorf("control character %U in the instructions", r)
		}
	}
}

// The instructions carry the loop, the three rules that matter most and the
// pointer to the guide, so a client that shows them still gets the safety
// rules.
func TestInstructionsCarryTheRules(t *testing.T) {
	s := guide.Instructions()
	for _, want := range []string{"get_session_context", "save_memory", "get_agent_guide", "expected_version", "read-only", "[[", "backticks"} {
		if !strings.Contains(s, want) {
			t.Errorf("the instructions do not mention %q", want)
		}
	}
}

func TestTemplatePlaceholders(t *testing.T) {
	tpl := guide.Template()
	for _, p := range []string{"{{memory_root}}", "{{readonly_folders}}"} {
		if !strings.Contains(tpl, p) {
			t.Errorf("the template has no %s", p)
		}
	}
	rest := strings.NewReplacer("{{memory_root}}", "", "{{readonly_folders}}", "").Replace(tpl)
	if strings.Contains(rest, "{{") || strings.Contains(rest, "}}") {
		t.Error("the template holds a placeholder that Render does not fill")
	}
}

func TestRender(t *testing.T) {
	out := guide.Render("wiki-mem", []string{"raw", "sources/papers"})
	if strings.Contains(out, "{{") || strings.Contains(out, "}}") {
		t.Error("a placeholder is left unfilled")
	}
	for _, want := range []string{"wiki-mem/<project>", "`raw`", "`sources/papers`"} {
		if !strings.Contains(out, want) {
			t.Errorf("the guide does not contain %q", want)
		}
	}
	none := guide.Render("memory", nil)
	if strings.Contains(none, "{{") || !strings.Contains(none, "No read-only folder is configured") {
		t.Error("with no read-only folders the guide must say so")
	}
	// A value is inserted once: a folder named like a placeholder is not
	// expanded again.
	hostile := guide.Render("memory", []string{"{{memory_root}}"})
	if !strings.Contains(hostile, "`{{memory_root}}`") {
		t.Error("a folder named like a placeholder was expanded")
	}
}

// A memory root with Markdown syntax cannot break the text or make a link.
func TestRenderSanitizesMemoryRoot(t *testing.T) {
	out := guide.Render("a`b[[c]]d\ne", nil)
	for _, bad := range []string{"a`b", "[[c]]", "c]]d"} {
		if strings.Contains(out, bad) {
			t.Errorf("the guide holds %q from the memory root", bad)
		}
	}
	if !strings.Contains(out, "a'b((c))d e/<project>") {
		t.Errorf("the sanitized root is not in the guide")
	}
}

// The index.md and log.md lines of the template are the lines the acceptance
// checker accepts (it uses the same expressions), so the two cannot drift.
func TestTemplateFormats(t *testing.T) {
	var headings, items, logs int
	inFence := false
	for _, line := range strings.Split(guide.Template(), "\n") {
		if strings.HasPrefix(line, "```") {
			inFence = !inFence
			continue
		}
		if !inFence {
			continue
		}
		switch {
		case strings.HasPrefix(line, "## ["):
			logs++
			if !guide.LogEntryRE.MatchString(line) {
				t.Errorf("log.md example does not match the format: %q", line)
			}
		case strings.HasPrefix(line, "## "):
			if strings.Contains(line, "Updates") || strings.Contains(line, "Related") {
				continue // headings of a memory note, not of index.md
			}
			headings++
			if !guide.IndexHeadingRE.MatchString(line) {
				t.Errorf("index.md example heading does not match the format: %q", line)
			}
		case strings.HasPrefix(line, "- [["):
			items++
			if !guide.IndexLineRE.MatchString(line) {
				t.Errorf("index.md example line does not match the format: %q", line)
			}
		}
	}
	if headings < 2 || items < 2 || logs < 2 {
		t.Errorf("the template shows %d index headings, %d index lines and %d log entries, want at least 2 of each", headings, items, logs)
	}
	for _, cat := range []string{"Sources", "Entities", "Concepts", "Synthesis", "Other"} {
		if !strings.Contains(guide.Template(), "## "+cat) {
			t.Errorf("the template shows no %q category", cat)
		}
	}
	for _, op := range []string{"ingest", "query", "lint"} {
		if !strings.Contains(guide.Template(), "] "+op+" | ") {
			t.Errorf("the template shows no %q log entry", op)
		}
	}
}

func TestFormatExpressions(t *testing.T) {
	good := map[*regexp.Regexp][]string{
		guide.IndexHeadingRE: {"## Sources", "## Other"},
		guide.IndexLineRE:    {"- [[Page Name]] - a summary", "- [[memory/p/concept/x]] - ok"},
		guide.LogEntryRE:     {"## [2026-12-01] ingest | Alpha notes", "## [2026-01-31] lint | Weekly pass"},
	}
	bad := map[*regexp.Regexp][]string{
		guide.IndexHeadingRE: {"## sources", "## Misc", "# Sources"},
		guide.IndexLineRE:    {"- [[Page]]", "* [[Page]] - x", "- [[Page]] -x", "- Page - x"},
		guide.LogEntryRE:     {"## [2026-12-01] review | X", "## 2026-12-01 ingest | X", "## [26-12-01] ingest | X", "## [2026-12-01] ingest |"},
	}
	for re, lines := range good {
		for _, l := range lines {
			if !re.MatchString(l) {
				t.Errorf("%s rejects %q", re, l)
			}
		}
	}
	for re, lines := range bad {
		for _, l := range lines {
			if re.MatchString(l) {
				t.Errorf("%s accepts %q", re, l)
			}
		}
	}
}

// Plain markdown: no HTML, no client-specific syntax, ASCII only, so every
// client and model reads it the same way.
func TestTemplatePlainMarkdown(t *testing.T) {
	tpl := guide.Template()
	for _, bad := range []string{"<details", "<div", "<br", "<img", "@import", "{%"} {
		if strings.Contains(tpl, bad) {
			t.Errorf("the template holds %q", bad)
		}
	}
	for _, r := range tpl {
		if r > 0x7e {
			t.Fatalf("the template holds the non-ASCII character %q", r)
		}
	}
	if len(tpl) > 24<<10 {
		t.Errorf("the template is %d bytes, which is a lot of tokens to pay for", len(tpl))
	}
	if strings.Contains(tpl, "\r") {
		t.Error("the template has carriage returns")
	}
}
