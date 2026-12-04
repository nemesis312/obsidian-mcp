package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"

	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// Every write tool is declared with newWriteTool, so it is strict: an unknown
// or misspelt parameter is refused with nothing changed (never ignored while
// the write goes ahead), a case or separator variant of a declared name is
// honoured, and a guard parameter (expected_version, dry_run, mode) that is
// sent null or empty is refused instead of falling back to "unguarded". Note
// text is raw: byte for byte, so "" and "\n" are values.

// maxWriteContentBytes is the longest note text one write call takes. The
// vault itself has no limit, and a message of this size is far beyond what a
// model sends in one call.
const maxWriteContentBytes = 8 << 20

// maxObjectBytes is the longest frontmatter object (as JSON text) a call takes.
const maxObjectBytes = 1 << 20

// RegisterWriteTools registers all write/modification tools
func RegisterWriteTools(s *server.MCPServer, v *vault.Vault) {
	registerCreateNote(s, v)
	registerAppendToNote(s, v)
	registerEditSection(s, v)
	registerMoveNote(s, v)
	registerReplaceNote(s, v)
	registerUpdateFrontmatter(s, v)
	registerDeleteNote(s, v)
}

// versionParam is the expected_version parameter of a write tool. It is a
// guard: sent empty it is refused, never read as "no version check".
func versionParam(desc string) param {
	return strParam("expected_version", desc).guard().maxLen(256)
}

// contentParam is a raw (byte-exact) text parameter of a write tool.
func contentParam(name, desc string) param {
	return reqStrParam(name, desc).rawText().maxLen(maxWriteContentBytes)
}

// objectArg reads the object parameter name: the object, or nil when it was
// not sent. The text is the object as JSON, which is also how a client that
// sends nested values as strings sends it.
func objectArg(a *args, name string) (map[string]any, error) {
	text := a.Str(name)
	if text == "" {
		return nil, nil
	}
	bad := fmt.Errorf("%s must be an object of fields, or a JSON string that holds one. Nothing was changed", name)
	dec := json.NewDecoder(strings.NewReader(text))
	var m map[string]any
	if err := dec.Decode(&m); err != nil || m == nil {
		return nil, bad
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, bad
	}
	return m, nil
}

// objectArgsAsText returns req with each object value of the named parameters
// (found by exact name or by a case or separator variant) replaced by its JSON
// text. A string or null is left alone. Any other value (an array, a number,
// a boolean) becomes its JSON text too, so that it is refused as "must be an
// object", not as "must be text".
func objectArgsAsText(d *toolDef, req mcp.CallToolRequest, names []string) mcp.CallToolRequest {
	m, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return req
	}
	var out map[string]any
	for k, val := range m {
		switch val.(type) {
		case nil, string:
			continue // read as text: empty means not sent, other text is parsed as JSON
		}
		name := k
		if _, declared := d.byName[k]; !declared {
			alias, ok := d.alike(k)
			if !ok {
				continue
			}
			name = alias
		}
		if !slices.Contains(names, name) {
			continue
		}
		b, err := json.Marshal(val)
		if err != nil {
			continue
		}
		if out == nil {
			out = make(map[string]any, len(m))
			for k2, v2 := range m {
				out[k2] = v2
			}
		}
		out[k] = string(b)
	}
	if out != nil {
		req.Params.Arguments = out
	}
	return req
}

// addCustom is toolDef.add for a tool with object parameters (named in
// objects) and, optionally, a patch of its input schema. It does what add does
// (the declared parameters are read and checked, an error carries the argument
// notes, a result of a write tool always has notes) and, first, turns object
// arguments into text. The schema lists each object parameter as an object.
func (d *toolDef) addCustom(s *server.MCPServer, v *vault.Vault, objects []string, patch func(in *mcp.ToolInputSchema), h func(ctx context.Context, a *args) *mcp.CallToolResult) {
	tool := d.mcpTool()
	for _, name := range objects {
		if p, ok := tool.InputSchema.Properties[name].(map[string]any); ok {
			p["type"] = "object"
		}
	}
	if patch != nil {
		patch(&tool.InputSchema)
	}
	addToolWithHint(s, tool, capHint{Text: d.hintText, Needs: d.hintNeeds}, func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		a, err := d.parse(objectArgsAsText(d, req, objects))
		if err != nil {
			return errorResult(withNotes(err.Error(), a)), nil
		}
		d.noteIgnoredFragments(v, a)
		res := h(ctx, a)
		if res == nil {
			return nil, nil
		}
		if res.IsError {
			return errorResult(withNotes(text0(res), a)), nil
		}
		return ensureNotes(res, a), nil
	})
}

// requireInSchema lists the named parameters as required in the schema the
// client sees, although the argument reader treats them as optional: the vault
// refuses the call itself, after finding the note, with a sentence that says
// how to get the version ("expected_version is required ...; read it with
// get_note"), which is more useful than a generic "is required".
func requireInSchema(names ...string) func(in *mcp.ToolInputSchema) {
	return func(in *mcp.ToolInputSchema) { in.Required = append(in.Required, names...) }
}

// writeFailure is the error result of a failed write: the vault's message,
// with no prefix of its own, like every other tool.
func writeFailure(v *vault.Vault, err error) *mcp.CallToolResult {
	return toolError(v, err)
}

// writeResult is the result of a write that leaves a note behind.
func writeResult(snap vault.NoteSnapshot, n Notes) *mcp.CallToolResult {
	var c clipper
	c.odd(snap.Path)
	c.addNotes(&n)
	return jsonResult(struct {
		Success bool   `json:"success"`
		Path    string `json:"path"`
		Version string `json:"version"`
		Notes   Notes  `json:"notes"`
	}{true, snap.Path, snap.Version, n})
}

const versionDesc = "The version from get_note (a text such as sha256:0123456789abcdef). "

// create_note - Create a new note
func registerCreateNote(s *server.MCPServer, v *vault.Vault) {
	newWriteTool("create_note",
		"Create a new note. It fails, with nothing changed, when the note already exists, so it never overwrites. "+
			"path is vault-relative, with or without .md; missing folders are created; a leading / means the vault root. "+
			"content is written exactly as sent (an empty string is allowed; at most 8 MiB). "+
			"frontmatter is optional: an object of fields written as YAML at the top of the note. When content already has frontmatter, only the fields named here change and its other fields stay as written. "+
			linkRuleDesc+
			"Returns success, path (with .md), version (pass it as expected_version to later writes of this note) and notes. "+
			"Unknown or misspelt parameters are refused with nothing changed.",
		false,
		reqStrParam("path", "Path of the new note, for example folder/note.md. .md is added when missing. A leading / means the vault root."),
		contentParam("content", "Text of the note, written exactly as sent. An empty string is allowed. At most 8 MiB."),
		objectParam("frontmatter", "Fields to write as frontmatter, for example {\"title\": \"T\", \"tags\": [\"a\"]}. An object, or a JSON string that holds an object (for clients that send nested values as strings).", false),
	).addCustom(s, v, []string{"frontmatter"}, nil, func(ctx context.Context, a *args) *mcp.CallToolResult {
		fm, err := objectArg(a, "frontmatter")
		if err != nil {
			return errorResult(err.Error())
		}
		// Single, exclusive write: fails if the note already exists.
		snap, err := v.CreateNote(a.Str("path"), a.Str("content"), fm)
		if err != nil {
			return writeFailure(v, err)
		}
		return writeResult(snap, a.Notes())
	})
}

// linkRuleDesc is the sentence of every tool whose content can carry links.
const linkRuleDesc = `Write a link as plain [[name]] text: never put one inside backticks or a code fence, where it does not count as a link. `

// fragmentWriteDesc is the sentence of the write tools whose expected_version
// is optional: the "#" part of a note path is dropped for them only when
// expected_version is sent.
const fragmentWriteDesc = `A "#heading" after the path is dropped only when expected_version is sent; without it the call is refused and names the note before the #. `

// append_to_note - Append content to an existing note
func registerAppendToNote(s *server.MCPServer, v *vault.Vault) {
	newWriteTool("append_to_note",
		"Append content to the end of an existing note. A newline is added first when the note does not end with one. "+
			"content is written exactly as sent: a single newline is allowed, and an empty string changes nothing (not even the newline). "+
			"expected_version is optional: when sent and the note changed since, the write is refused and the current version is returned. "+
			fragmentWriteDesc+
			"A misspelt expected_version is an error, never a skipped check. "+
			linkRuleDesc+
			"Returns success, path, version (the new version) and notes. Unknown or misspelt parameters are refused with nothing changed.",
		false,
		reqStrParam("path", notePathDesc).notePathArg(),
		contentParam("content", "Text to append, written exactly as sent. At most 8 MiB."),
		versionParam(versionDesc+"Optional: when sent and the note changed since, the write is refused with the current version."),
	).add(s, v, func(ctx context.Context, a *args) *mcp.CallToolResult {
		snap, err := v.AppendToNote(a.Str("path"), a.Str("content"), a.Str("expected_version"))
		if err != nil {
			return writeFailure(v, err)
		}
		return writeResult(snap, a.Notes())
	})
}

// replace_note - Replace content in a note
func registerReplaceNote(s *server.MCPServer, v *vault.Vault) {
	newWriteTool("replace_note",
		"Replace the whole content of an existing note. It never creates a note. "+
			"Requires expected_version (the version from get_note); the call is refused, with nothing changed, and the current version is returned when the note changed. "+
			"content is written exactly as sent (an empty string empties the note). "+
			linkRuleDesc+
			"Returns success, path, version (the new version) and notes. Unknown or misspelt parameters are refused with nothing changed.",
		true,
		reqStrParam("path", notePathDesc).notePathArg(),
		contentParam("content", "New content of the note, written exactly as sent. At most 8 MiB."),
		versionParam(versionDesc+"Required: the call is refused with the current version if the note changed."),
	).addCustom(s, v, nil, requireInSchema("expected_version"), func(ctx context.Context, a *args) *mcp.CallToolResult {
		snap, err := v.ReplaceNote(a.Str("path"), a.Str("content"), a.Str("expected_version"))
		if err != nil {
			return writeFailure(v, err)
		}
		return writeResult(snap, a.Notes())
	})
}

// update_frontmatter - Update frontmatter fields
func registerUpdateFrontmatter(s *server.MCPServer, v *vault.Vault) {
	newWriteTool("update_frontmatter",
		"Merge fields into the frontmatter of an existing note and keep the body as it is. "+
			"updates is an object of field names and values; a null value deletes the field. "+
			"Only the fields named in updates change: the other fields keep their order, comments and quoting, and an update that changes nothing writes nothing (the version stays). "+
			"New fields are added after the existing ones, in name order. A comment on the lines of a field that changes (a trailing comment, or one indented inside its value) is replaced with the old value; comments at column 0 stay. "+
			"A frontmatter written as a flow mapping or a list, with more than one YAML document (a line that is just ...), with explicit ? keys, or whose changed field is an alias or the target of one, is refused with nothing written: edit it with replace_note. "+
			"expected_version is optional: when sent and the note changed since, the write is refused and the current version is returned. "+
			fragmentWriteDesc+
			"A misspelt expected_version is an error, never a skipped check. "+
			"Returns success, path, version (the new version) and notes. Unknown or misspelt parameters are refused with nothing changed.",
		true,
		reqStrParam("path", notePathDesc).notePathArg(),
		objectParam("updates", "Frontmatter fields to set, for example {\"status\": \"done\", \"old\": null}. A null value deletes the field. An object, or a JSON string that holds an object (for clients that send nested values as strings).", true),
		versionParam(versionDesc+"Optional: when sent and the note changed since, the write is refused with the current version."),
	).addCustom(s, v, []string{"updates"}, nil, func(ctx context.Context, a *args) *mcp.CallToolResult {
		updates, err := objectArg(a, "updates")
		if err != nil {
			return errorResult(err.Error())
		}
		if updates == nil {
			return errorResult("updates must be an object of fields, or a JSON string that holds one. Nothing was changed")
		}
		snap, err := v.UpdateFrontmatter(a.Str("path"), updates, a.Str("expected_version"))
		if err != nil {
			return writeFailure(v, err)
		}
		return writeResult(snap, a.Notes())
	})
}

// delete_note - Delete a note
func registerDeleteNote(s *server.MCPServer, v *vault.Vault) {
	newWriteTool("delete_note",
		"Delete a note from the vault. Requires expected_version (the version from get_note); the call is refused, with nothing changed, and the current version is returned when the note changed. "+
			"Returns success, path and notes. Unknown or misspelt parameters are refused with nothing changed.",
		true,
		reqStrParam("path", notePathDesc).notePathArg(),
		versionParam(versionDesc+"Required: the call is refused with the current version if the note changed."),
	).addCustom(s, v, nil, requireInSchema("expected_version"), func(ctx context.Context, a *args) *mcp.CallToolResult {
		path, err := v.DeleteNote(a.Str("path"), a.Str("expected_version"))
		if err != nil {
			return writeFailure(v, err)
		}
		return jsonResult(struct {
			Success bool   `json:"success"`
			Path    string `json:"path"`
			Notes   Notes  `json:"notes"`
		}{true, path, a.Notes()})
	})
}

// edit_section - Replace, append to or prepend to one section of a note
func registerEditSection(s *server.MCPServer, v *vault.Vault) {
	const modeDesc = "How to edit: replace swaps the body of the section (requires expected_version); append adds at the end of the section; prepend adds right after the heading. Required: there is no default."
	newWriteTool("edit_section",
		"Edit one section of a note, the part under a heading, leaving every other byte as it was. A section includes its subsections. "+
			"Use \"Parent > Child\" to pick between headings with the same text. "+
			"mode=replace needs expected_version (the version from get_note); append and prepend do not require it. "+
			fragmentWriteDesc+
			"content is written exactly as sent. "+
			linkRuleDesc+
			"Returns success, path, version (the new version) and notes. A misspelt mode or expected_version is an error, never a different action. Unknown or misspelt parameters are refused with nothing changed.",
		true,
		reqStrParam("path", notePathDesc).notePathArg(),
		reqStrParam("heading", "Heading text of the section, for example \"Risks\", or \"Plan > Risks\" when the text is not unique."),
		enumParam("mode", modeDesc, "append", "replace", "append", "prepend").req().guard(),
		contentParam("content", "Text to write, exactly as sent. At most 8 MiB."),
		versionParam(versionDesc+"Required for mode=replace; optional otherwise: when sent and the note changed since, the write is refused with the current version."),
	).addCustom(s, v, nil, func(in *mcp.ToolInputSchema) {
		if m, ok := in.Properties["mode"].(map[string]any); ok {
			delete(m, "default")
			m["description"] = modeDesc + " One of: replace, append, prepend."
		}
	}, func(ctx context.Context, a *args) *mcp.CallToolResult {
		snap, err := v.EditSection(a.Str("path"), a.Str("heading"), vault.SectionMode(a.Enum("mode")), a.Str("content"), a.Str("expected_version"))
		if err != nil {
			return writeFailure(v, err)
		}
		return writeResult(snap, a.Notes())
	})
}

// ---- move_note ----

type moveLinkEdit struct {
	Old string `json:"old"`
	New string `json:"new"`
}

type moveUpdatedOut struct {
	Path           string         `json:"path"`
	PathTooLong    bool           `json:"path_too_long,omitempty"`
	Links          []moveLinkEdit `json:"links"`
	LinksTotal     int            `json:"links_total"`
	LinksTruncated bool           `json:"links_truncated,omitempty"`
}

type moveResultOut struct {
	Success       bool                  `json:"success"`
	From          string                `json:"from"`
	FromTooLong   bool                  `json:"from_too_long,omitempty"`
	To            string                `json:"to"`
	ToTooLong     bool                  `json:"to_too_long,omitempty"`
	Version       string                `json:"version"`
	DryRun        bool                  `json:"dry_run"`
	Failed        []vault.RenameFailure `json:"failed"`
	FailedTotal   int                   `json:"failed_total"`
	Updated       []moveUpdatedOut      `json:"updated"`
	UpdatedTotal  int                   `json:"updated_total"`
	Warnings      []string              `json:"warnings"`
	WarningsTotal int                   `json:"warnings_total"`
	// SkippedReadOnly lists the notes inside a read-only folder whose links
	// were not rewritten (absent when there are none).
	SkippedReadOnly      []string `json:"skipped_read_only,omitempty"`
	SkippedReadOnlyTotal int      `json:"skipped_read_only_total,omitempty"`
	Truncated            bool     `json:"truncated"`
	Notes                Notes    `json:"notes"`
}

const (
	moveFailedBudget   = 35 * 1024
	moveUpdatedBudget  = 30 * 1024
	moveWarningsBudget = 12 * 1024
	moveSkippedBudget  = 8 * 1024
	maxLinksPerNote    = 20
	maxLinkEditBytes   = 300
	maxWarningBytes    = 400
)

// boundMoveResult makes the report of a move bounded: each of updated, failed
// and warnings lists at most reportMaxEntries entries (failures get their
// budget first, so a cut never hides an error), each updated note lists at
// most maxLinksPerNote edits, every text is cut to a limit, and the exact
// counts are added. The notes say what was left out.
func boundMoveResult(res vault.MoveResult, n *Notes) moveResultOut {
	var c clipper
	cutTexts := 0
	clip := func(s string, max int) string {
		out, cut := clipText(cleanForReport(s), max)
		if cut {
			cutTexts++
		}
		return out
	}

	failed := append([]vault.RenameFailure(nil), res.Failed...)
	sort.SliceStable(failed, func(i, j int) bool {
		if failed[i].Path != failed[j].Path {
			return failed[i].Path < failed[j].Path
		}
		return failed[i].Error < failed[j].Error
	})
	failedOut := make([]vault.RenameFailure, 0, min(len(failed), reportMaxEntries))
	for i := 0; i < len(failed) && i < reportMaxEntries; i++ {
		p, _ := c.path(failed[i].Path)
		failedOut = append(failedOut, vault.RenameFailure{Path: p, Error: clip(failed[i].Error, maxReportErrorBytes)})
	}
	failedKept, _ := fitItems(failedOut, moveFailedBudget, func(f vault.RenameFailure) vault.RenameFailure {
		f.Error = cleanText(f.Error, 80)
		return f
	})

	updated := append([]vault.LinkChange(nil), res.Updated...)
	sort.SliceStable(updated, func(i, j int) bool { return updated[i].Path < updated[j].Path })
	updatedOut := make([]moveUpdatedOut, 0, min(len(updated), reportMaxEntries))
	linksCut := 0
	for i := 0; i < len(updated) && i < reportMaxEntries; i++ {
		u := updated[i]
		p, long := c.path(u.Path)
		o := moveUpdatedOut{Path: p, PathTooLong: long, Links: []moveLinkEdit{}, LinksTotal: len(u.Links)}
		for j, l := range u.Links {
			if j == maxLinksPerNote {
				o.LinksTruncated = true
				linksCut++
				break
			}
			o.Links = append(o.Links, moveLinkEdit{Old: clip(l.Old, maxLinkEditBytes), New: clip(l.New, maxLinkEditBytes)})
		}
		updatedOut = append(updatedOut, o)
	}
	updatedKept, _ := fitItems(updatedOut, moveUpdatedBudget, func(o moveUpdatedOut) moveUpdatedOut {
		o.Links, o.LinksTruncated = []moveLinkEdit{}, true
		return o
	})

	warnings := append([]string(nil), res.Warnings...)
	sort.Strings(warnings)
	warnOut := make([]string, 0, min(len(warnings), reportMaxEntries))
	for i := 0; i < len(warnings) && i < reportMaxEntries; i++ {
		warnOut = append(warnOut, clip(warnings[i], maxWarningBytes))
	}
	warnKept, _ := fitItems(warnOut, moveWarningsBudget, nil)

	// The skipped paths and from/to are cut like every path, but they carry
	// no path_too_long flag, so they are counted apart from c and said in
	// their own words.
	var sc clipper
	skippedAll, skippedTooLong := pathStrings(&sc, res.SkippedReadOnly)
	skippedKept, _ := fitItems(skippedAll, moveSkippedBudget, nil)
	from, fromLong := sc.path(res.From)
	to, toLong := sc.path(res.To)
	c.oddPath += sc.oddPath

	c.addNotes(n)
	failedOmitted := len(failed) - len(failedKept)
	updatedOmitted := len(updated) - len(updatedKept)
	warnOmitted := len(warnings) - len(warnKept)
	if failedOmitted > 0 {
		n.Addf("%d of the %d notes that could not be updated are not listed in failed (only the first %d are, as many as fit the response size limit). failed_total is exact.", failedOmitted, len(failed), len(failedKept))
	}
	if updatedOmitted > 0 {
		n.Addf("%d of the %d updated notes are not listed in updated (only the first %d are, as many as fit the response size limit). updated_total is exact.", updatedOmitted, len(updated), len(updatedKept))
	}
	if warnOmitted > 0 {
		n.Addf("%d of the %d warnings are not listed in warnings (only the first %d are, as many as fit the response size limit). warnings_total is exact.", warnOmitted, len(warnings), len(warnKept))
	}
	if res.SkippedReadOnlyTotal > 0 {
		n.Addf("%d notes inside read-only folders link the moved note in a way the move would have rewritten. They were left as they are; their links may no longer lead to it. skipped_read_only_total is exact.", res.SkippedReadOnlyTotal)
		if omitted := res.SkippedReadOnlyTotal - len(skippedKept); omitted > 0 {
			n.Addf("%d of them are not listed in skipped_read_only (only the first %d are, sorted by path).", omitted, len(skippedKept))
		}
		if skippedTooLong > 0 {
			n.Addf("%d paths in skipped_read_only are longer than %d bytes and are shown cut, ending in ….", skippedTooLong, maxPathBytes)
		}
	}
	if fromLong || toLong {
		n.Addf("from or to is longer than %d bytes and is shown cut, ending in … (from_too_long or to_too_long says which). The move used the full paths.", maxPathBytes)
	}
	if linksCut > 0 {
		n.Addf("%d updated notes had more than %d links rewritten; only the first %d of each are listed. links_total on each entry is exact.", linksCut, maxLinksPerNote, maxLinksPerNote)
	}
	if cutTexts > 0 {
		n.Addf("%d texts in the report were longer than their limit and are shown cut, ending in ….", cutTexts)
	}
	return moveResultOut{
		Success: true, From: from, FromTooLong: fromLong, To: to, ToTooLong: toLong, Version: res.Version, DryRun: res.DryRun,
		Failed: failedKept, FailedTotal: len(failed), Updated: updatedKept, UpdatedTotal: len(updated),
		Warnings: warnKept, WarningsTotal: len(warnings),
		SkippedReadOnly: skippedKept, SkippedReadOnlyTotal: res.SkippedReadOnlyTotal,
		Truncated: failedOmitted > 0 || updatedOmitted > 0 || warnOmitted > 0 || linksCut > 0,
	}
}

// cleanForReport removes control and direction-changing characters from text a
// note put in a report, without changing its length class.
func cleanForReport(s string) string { return cleanText(s, 1<<20) }

// move_note - Move or rename a note and rewrite the links the move changes
func registerMoveNote(s *server.MCPServer, v *vault.Vault) {
	newWriteTool("move_note",
		"Move or rename a single .md note and keep the vault's links working. "+
			"Rewrites every link form the move affects, in other notes and in the moved note itself: wikilinks, embeds, markdown links, and links with an alias, a #heading or a ^block fragment keep their alias, fragment and form. "+
			"A ghost link that starts resolving because of the move (to the moved note, or for the moved note's own ./ links to another note) is reported in warnings, not rewritten. Links in .canvas files are not rewritten. "+
			"new_path is a vault-relative path (.md is optional; missing folders are created; an existing folder keeps its on-disk spelling). "+
			"The move is refused, with nothing written, when: the destination already exists; the source is a symlink; a folder on the destination path is a symlink; the destination is in a protected folder (.git, .obsidian, .obsidian-mcp); its name contains # | [ ] ^, a control character, or a leading or trailing space; or any note's links (the moved note's included) could not be rewritten safely or its frontmatter would break. "+
			"A note that fails to write after the move started is listed in failed; the move is not rolled back. "+
			"dry_run=true previews: the same result (failed lists every note that could not be rewritten), no lock, nothing written. "+
			"expected_version is optional, except when the destination is inside a hidden folder (a folder name starting with '.'), where it is required. "+
			fragmentWriteDesc+
			"The result has success, from, to, version, dry_run, and the lists failed, updated (each note whose links were rewritten, with its links as old and new text) and warnings. "+
			"A note inside a read-only folder is never rewritten and is not an error: those whose links the move would have changed are listed in skipped_read_only (at most 100; skipped_read_only_total is exact), in a dry run too. "+
			"Each list holds at most 100 entries, sorted by path (an updated entry lists at most 20 links); failed_total, updated_total, warnings_total and links_total are exact, truncated says a list was cut. "+
			"An unknown or misspelt parameter (for example dry_runn), or dry_run or expected_version sent empty, is refused with nothing moved.",
		true,
		reqStrParam("path", notePathDesc).notePathArg(),
		reqStrParam("new_path", "Vault-relative destination path, for example \"Archive/Old note\" (.md is optional). Must not exist yet."),
		versionParam(versionDesc+"Optional, but required when new_path is inside a hidden folder: when sent and the note changed since, the move is refused with the current version."),
		boolParam("dry_run", "When true, preview the move and its link rewrites and write nothing. Sent empty or null it is refused, never read as false.", false).guard(),
	).readOnlyMode(roBoth).add(s, v, func(ctx context.Context, a *args) *mcp.CallToolResult {
		res, err := v.MoveNote(ctx, a.Str("path"), a.Str("new_path"), a.Str("expected_version"), a.Bool("dry_run"))
		if err != nil {
			return writeFailure(v, err)
		}
		n := a.Notes()
		out := boundMoveResult(res, &n)
		out.Notes = n
		return jsonResult(out)
	})
}
