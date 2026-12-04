package tools_test

import (
	"strings"
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/tools"
)

// breakingHeading is the section of the release notes that gathers every
// breaking change since v1.0.0.
const breakingHeading = "## Breaking changes"

// sectionOf returns the text from heading to the next "## " heading.
func sectionOf(text, heading string) string {
	i := strings.Index(text, heading+"\n")
	if i < 0 {
		return ""
	}
	tail := text[i+len(heading):]
	if j := strings.Index(tail, "\n## "); j >= 0 {
		return text[i : i+len(heading)+j]
	}
	return text[i:]
}

// The v2.0.0 release notes are the one place a user finds every breaking change
// of phases 1 to 6, and the migration table. They must keep up with the code.
func TestReleaseNotesHaveBreakingChanges(t *testing.T) {
	notes := readRepoText(t, "docs/releases/v2.0.0.md")
	breaking := sectionOf(notes, breakingHeading)
	if breaking == "" {
		t.Fatalf("docs/releases/v2.0.0.md has no %q section", breakingHeading)
	}

	for _, phase := range []string{
		"### Phase 1:", "### Phase 1 follow-up:", "### Phase 2:", "### Phase 3:",
		"### Phase 4:", "### Phase 5:", "### Phase 6:",
	} {
		if !strings.Contains(breaking, phase) {
			t.Errorf("the breaking changes have no %q subsection", phase)
		}
	}

	// Phase 6: each item, by a phrase that identifies it.
	for _, want := range []string{
		"github.com/nemesis312/obsidian-mcp/v2", // module path
		"`replace_note`",                        // the rename
		"`returned`", "`count`",                 // output unification
		"{path, frontmatter, notes}",                // get_frontmatter
		"`failed to ...: `",                         // error prefixes
		"A name of only digits is not a tag",        // pure-number tags
		"`serverInfo.version`",                      // v prefix
		"`relations_truncated`",                     // get_neighbors depth 1
		"U+200C",                                    // SR-14
		"`#heading` or `#^block` after a note path", // fragments
	} {
		if !strings.Contains(breaking, want) {
			t.Errorf("the phase 6 breaking changes do not mention %q", want)
		}
	}

	// The migration table: every row of internal/tools/migration.go, verbatim.
	for _, m := range tools.Migrations {
		for _, want := range []string{"`" + m.Old + "`", "`" + m.New + "`", m.Params, m.Result} {
			if !strings.Contains(notes, want) {
				t.Errorf("the release notes lack the migration row text %q", want)
			}
		}
	}
	if !strings.Contains(breaking, "unknown tool") {
		t.Error("the breaking changes do not say that an old tool name fails with unknown tool")
	}
}

// The upgrade steps tell the reader where the AGENTS.md template comes from.
func TestReleaseNotesUpgradeSteps(t *testing.T) {
	notes := readRepoText(t, "docs/releases/v2.0.0.md")
	up := sectionOf(notes, "## Upgrading")
	for _, want := range []string{
		"/v2/cmd/obsidian-mcp@latest", "get_agent_guide", "AGENTS.template.md",
		"{{memory_root}}", "{{readonly_folders}}", "checksums.txt",
	} {
		if !strings.Contains(up, want) {
			t.Errorf("the upgrade steps do not mention %q", want)
		}
	}
}
