// Package guide holds the texts that teach an agent how to use the vault: the
// AGENTS.md template that get_agent_guide returns and the instructions the
// server sends when a client connects. Both are plain Markdown or plain text,
// name no vendor and no client file, and contain no path of the machine they
// run on. The server never writes the template anywhere.
package guide

import (
	_ "embed"
	"regexp"
	"strings"
)

//go:embed agents_template.md
var embeddedTemplate string

// template is the embedded text with CRLF turned into LF. The guide is served
// to clients as LF whatever the line endings of the checkout the binary was
// built from (.gitattributes asks for LF; this is the second line of defence).
var template = strings.ReplaceAll(embeddedTemplate, "\r\n", "\n")

// Placeholders of the template. Render fills them from the running
// configuration, and only from it: they are the memory root and the read-only
// folders, both vault-relative.
const (
	PlaceholderMemoryRoot = "{{memory_root}}"
	PlaceholderReadOnly   = "{{readonly_folders}}"
)

// VendorWords are the words no guide text and no tool description may contain:
// a vendor, a model family, a client, or the name of a client's instruction
// file. A test checks the template, the instructions and every tool.
var VendorWords = []string{
	"Claude", "Anthropic", "OpenAI", "GPT", "Gemini", "Codex", "Cursor", "Copilot",
	"CLAUDE.md", ".cursorrules",
}

// The line formats of index.md and log.md the template teaches (spec section
// 7.8). The acceptance checker uses the same expressions, so the template and
// the checker cannot drift.
var (
	// IndexHeadingRE matches a category heading of index.md.
	IndexHeadingRE = regexp.MustCompile(`^## (Sources|Entities|Concepts|Synthesis|Other)$`)
	// IndexLineRE matches a page line of index.md: a link, a hyphen and a
	// summary.
	IndexLineRE = regexp.MustCompile(`^- \[\[[^\[\]\n]+\]\] - \S.*$`)
	// LogEntryRE matches the heading that starts an entry of log.md.
	LogEntryRE = regexp.MustCompile(`^## \[\d{4}-\d{2}-\d{2}\] (ingest|query|lint) \| \S.*$`)
)

// Template returns the AGENTS.md template with its placeholders unfilled.
func Template() string { return template }

// Render returns the template with the memory root and the read-only folders
// filled in. readOnly holds vault-relative folder names; each is shown once, in
// backticks, and a value is never expanded a second time (a folder named like
// a placeholder stays as written).
func Render(memoryRoot string, readOnly []string) string {
	ro := "No read-only folder is configured on this server (the default), so every folder can be written."
	if len(readOnly) > 0 {
		parts := make([]string, 0, len(readOnly))
		for _, f := range readOnly {
			parts = append(parts, "`"+safeFolder(f)+"`")
		}
		ro = "Read-only folders on this server (no write tool can change them): " + strings.Join(parts, ", ") +
			". `get_vault_overview` shows the full current list in `read_only_folders`."
	}
	return strings.NewReplacer(PlaceholderMemoryRoot, safeFolder(memoryRoot), PlaceholderReadOnly, ro).Replace(template)
}

// safeFolder keeps a folder name from breaking the Markdown it is written
// into: a backtick would end a code span, a line break would end the line, and
// a bracket could turn the text into a link.
func safeFolder(s string) string {
	return strings.NewReplacer("`", "'", "\n", " ", "\r", " ", "[", "(", "]", ")").Replace(s)
}
