package tools

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// RegisterTagTools registers all tag-related tools
func RegisterTagTools(s *server.MCPServer, v *vault.Vault) {
	registerListAllTags(s, v)
	registerGetNotesByTag(s, v)
	registerRenameTag(s, v)
	registerListCanvases(s, v)
	registerGetCanvas(s, v)
}

// Limits of the tag, canvas and rename tools. They are the numbers the schema
// and the descriptions show.
const (
	tagsDefaultLimit      = 200
	tagsMaxLimit          = 1000
	notesByTagDefault     = 100
	notesByTagMax         = 500
	canvasesDefaultLimit  = 200
	canvasesMaxLimit      = 1000
	canvasNodesDefault    = 100
	canvasNodesMax        = 300
	canvasTextRunes       = 500
	reportMaxEntries      = 100 // entries per list of a rename_tag or move_note report
	maxCursorKeyBytes     = 300 // a longer key is paged by offset, so a cursor always fits
	tagBodyBudget         = HardCapBytes - 12*1024
	canvasNodeBudget      = 66 * 1024
	canvasEdgeBudget      = 22 * 1024
	renameFailedBudget    = 44 * 1024
	renameRenamedBudget   = 30 * 1024
	renameSkippedBudget   = 8 * 1024
	maxReportErrorBytes   = 300
	maxCanvasIDBytes      = 128
	maxCanvasShortBytes   = 64
	maxCanvasLabelBytes   = 200
	maxCanvasURLBytes     = 512
	tagArgMaxBytes        = 256
	keysetChangedAdvice   = "Repeat the first call without cursor for a consistent list."
	partialIndexMoreTags  = "%d notes are only partly indexed (they are very large, or hold more tags than the index keeps: 128 per note and 20,000 in the vault), so this list may be incomplete."
	partialIndexMoreNotes = "%d notes are only partly indexed (they are very large, or hold more tags than the index keeps: 128 per note and 20,000 in the vault), so a note may hold the tag without being listed."
)

// cursorKey returns key when it is short enough to travel in a cursor, else
// "": a cursor then pages by offset, so a long path or tag never leaves a
// response without a way to continue.
func cursorKey(key string) string {
	if len(key) > maxCursorKeyBytes {
		return ""
	}
	return key
}

// noteKeysetChanged says that the list changed since the previous page. A
// list paged by key continues after the last item served, so nothing is
// listed twice; one paged by offset (a key too long for a cursor) may repeat
// or skip entries.
func noteKeysetChanged(n *Notes, cur cursor, total int, gen uint64) {
	if !cur.changed(total, gen) {
		return
	}
	if cur.After != "" {
		n.Add("The vault changed since the previous page. This page continues after the last item of that page, so nothing is listed twice, but items added or removed in between are or are not included. " + keysetChangedAdvice)
		return
	}
	n.Add("The vault changed since the previous page, and this list is paged by position, so some entries may repeat or be skipped. " + keysetChangedAdvice)
}

// pathStrings clips each path to the display limit and counts the paths that
// were cut. A cut path ends in "…" and cannot be passed to another tool.
func pathStrings(c *clipper, paths []string) (out []string, tooLong int) {
	out = make([]string, 0, len(paths))
	for _, p := range paths {
		s, long := c.path(p)
		if long {
			tooLong++
		}
		out = append(out, s)
	}
	return out, tooLong
}

func noteLongPaths(n *Notes, tooLong int) {
	if tooLong > 0 {
		n.Addf("%d paths are longer than %d bytes and are shown cut, ending in …. A cut path cannot be passed to another tool; shorten the folder or file name.", tooLong, maxPathBytes)
	}
}

type tagEntry struct {
	Tag   string `json:"tag"`
	Count int    `json:"count"`
}

type listTagsResult struct {
	Tags       []tagEntry `json:"tags"`
	Count      int        `json:"count"`
	Total      int        `json:"total"`
	Truncated  bool       `json:"truncated"`
	NextCursor string     `json:"next_cursor,omitempty"`
	Notes      Notes      `json:"notes"`
}

// list_all_tags - List the tags of the vault, sorted, with their note counts
func registerListAllTags(s *server.MCPServer, v *vault.Vault) {
	newReadTool("list_all_tags",
		"List the distinct tags of the vault, sorted by name, each with the number of notes that hold it. "+
			"Returns at most 200 tags by default and 1,000 at most (limit). "+
			"Tags come from the frontmatter tags and tag fields and from inline #tags in the text; tags inside code blocks and code spans are ignored, and letters of any language are allowed (#acción). "+
			"Case matters: #Project and #project are two different tags, and a nested tag such as a/b is listed on its own; its count covers only the notes that hold a/b itself. "+
			"The response has tags (each with tag and count), count (tags returned), total (distinct tags in the vault), truncated and notes. "+
			"Paging: when next_cursor is present, call again with the same arguments and cursor set to next_cursor, unchanged. next_cursor is present only when more tags exist. "+
			"A tag longer than 64 bytes is shown cut, ending in …. "+
			"The vault index keeps at most 20,000 distinct tags; notes beyond that are flagged in notes. "+
			"To list the notes of one tag, call get_notes_by_tag.",
		limitParam(tagsDefaultLimit, tagsMaxLimit), cursorParam(),
	).add(s, func(ctx context.Context, a *args) *mcp.CallToolResult {
		cur, err := a.Cursor()
		if err != nil {
			return errorResult(err.Error())
		}
		page, err := v.TagsPage(cur.After, cur.Off, a.Int("limit"))
		if err != nil {
			return toolError(v, err)
		}
		n := a.Notes()
		var c clipper
		items := make([]tagEntry, 0, len(page.Tags))
		for _, t := range page.Tags {
			items = append(items, tagEntry{Tag: c.tag(t.Tag), Count: t.Count})
		}
		c.addNotes(&n)
		items, dropped := fitItems(items, tagBodyBudget, nil)
		end := page.Start + len(items)
		more := end < page.Total
		if dropped > 0 {
			n.Addf("%d tags were left out to keep the response under the size limit. The next page starts with them.", dropped)
		}
		next := ""
		if more {
			last := page.Tags[len(items)-1].Tag
			next = a.NextCursor(&n, cursor{Off: end, After: cursorKey(last), Total: page.Total, Gen: page.Generation})
			if next != "" {
				n.Add("Pass next_cursor as cursor, with the same other arguments, to get the next tags.")
			}
		}
		noteKeysetChanged(&n, cur, page.Total, page.Generation)
		if page.PartialDocs > 0 {
			n.Addf(partialIndexMoreTags, page.PartialDocs)
		}
		if page.Total == 0 {
			n.Add("The vault has no tags.")
		}
		return jsonResult(listTagsResult{Tags: items, Count: len(items), Total: page.Total, Truncated: more, NextCursor: next, Notes: n})
	})
}

type notesByTagResult struct {
	Tag        string   `json:"tag"`
	Notes      []string `json:"notes"`
	Count      int      `json:"count"`
	Total      int      `json:"total"`
	Truncated  bool     `json:"truncated"`
	NextCursor string   `json:"next_cursor,omitempty"`
	// Messages are the notes of the call (what was clamped, cut or may be
	// out of date). They are not called "notes" here because notes is the
	// list of paths, as it has always been.
	Messages Notes `json:"messages"`
}

// get_notes_by_tag - Get the notes that hold a tag
func registerGetNotesByTag(s *server.MCPServer, v *vault.Vault) {
	newReadTool("get_notes_by_tag",
		"List the notes that hold a tag, sorted by path. Returns at most 100 notes by default and 500 at most (limit). "+
			"tag is the tag name without the # sign. A tag also covers its children: a lists the notes that hold a or a/b. "+
			"Case matters: #Project and #project are different tags. Tags inside code blocks and code spans are ignored, and letters of any language are allowed. "+
			"These are the notes rename_tag changes for the same tag, except that the index keeps at most 128 distinct tags per note: a tag beyond them is not listed here, though rename_tag still renames it. "+
			"The response has tag, notes (the vault-relative paths; pass one to get_note), count (paths returned), total (all notes that hold the tag), truncated and messages (anything cut, ignored or out of date, in plain words). "+
			"Paging: when next_cursor is present, call again with the same arguments and cursor set to next_cursor, unchanged. next_cursor is present only when more notes exist. "+
			"An invalid tag name (spaces, symbols) is refused. To see which tags exist, call list_all_tags.",
		reqStrParam("tag", "Tag name without the # sign, for example project/api. Letters, digits, _, - and / only. Case matters.").maxLen(tagArgMaxBytes),
		limitParam(notesByTagDefault, notesByTagMax), cursorParam(),
	).add(s, func(ctx context.Context, a *args) *mcp.CallToolResult {
		cur, err := a.Cursor()
		if err != nil {
			return errorResult(err.Error())
		}
		page, err := v.NotesByTagPage(a.Str("tag"), cur.After, cur.Off, a.Int("limit"))
		if err != nil {
			return toolError(v, err)
		}
		n := a.Notes()
		var c clipper
		paths, tooLong := pathStrings(&c, page.Paths)
		c.longPath = 0 // reported below in words that fit a list of strings
		c.addNotes(&n)
		noteLongPaths(&n, tooLong)
		paths, dropped := fitItems(paths, tagBodyBudget, nil)
		end := page.Start + len(paths)
		more := end < page.Total
		if dropped > 0 {
			n.Addf("%d paths were left out to keep the response under the size limit. The next page starts with them.", dropped)
		}
		next := ""
		if more {
			next = a.NextCursor(&n, cursor{Off: end, After: cursorKey(page.Paths[len(paths)-1]), Total: page.Total, Gen: page.Generation})
			if next != "" {
				n.Add("Pass next_cursor as cursor, with the same other arguments, to get the next notes.")
			}
		}
		noteKeysetChanged(&n, cur, page.Total, page.Generation)
		if page.Total == 0 {
			n.Addf("No note holds the tag %s. Case matters (A and a are different tags). Call list_all_tags to see the tags that exist.", display(page.Tag))
		}
		if page.PartialDocs > 0 {
			n.Addf(partialIndexMoreNotes, page.PartialDocs)
		}
		return jsonResult(notesByTagResult{
			Tag: page.Tag, Notes: paths, Count: len(paths), Total: page.Total,
			Truncated: more, NextCursor: next, Messages: n,
		})
	})
}

// ---- rename_tag ----

type renameFailureOut struct {
	Path        string `json:"path"`
	PathTooLong bool   `json:"path_too_long,omitempty"`
	Error       string `json:"error"`
}

type renameTagResult struct {
	OldTag                  string             `json:"old_tag"`
	NewTag                  string             `json:"new_tag"`
	NotesUpdated            int                `json:"notes_updated"`
	FailedTotal             int                `json:"failed_total"`
	FrontmatterSkippedTotal int                `json:"frontmatter_skipped_total"`
	FailedFiles             []renameFailureOut `json:"failed_files"`
	FailedTruncated         bool               `json:"failed_truncated"`
	RenamedFiles            []string           `json:"renamed_files"`
	RenamedTruncated        bool               `json:"renamed_truncated"`
	// SkippedReadOnly lists the notes inside a read-only folder that hold the
	// tag and were left unchanged (absent when there are none).
	SkippedReadOnly      []string `json:"skipped_read_only,omitempty"`
	SkippedReadOnlyTotal int      `json:"skipped_read_only_total,omitempty"`
	Notes                Notes    `json:"notes"`
}

// capList keeps at most maxN leading items that also fit budget wire bytes,
// and returns how many it left out.
func capList[T any](items []T, maxN, budget int, shrink func(T) T) (kept []T, omitted int) {
	all := len(items)
	if len(items) > maxN {
		items = items[:maxN]
	}
	kept, _ = fitItems(items, budget, shrink)
	return kept, all - len(kept)
}

// rename_tag - Rename a tag across all notes
func registerRenameTag(s *server.MCPServer, v *vault.Vault) {
	newWriteTool("rename_tag",
		"Rename a tag in every note of the vault: inline #tags in the text and the frontmatter tags and tag fields. "+
			"A tag also covers its children: renaming a to b also renames a/x to b/x. "+
			"Case matters: #Project and #project are different tags. Tags inside code blocks and code spans are not changed, and #ab is not a. "+
			"Both names are checked first and nothing is changed when one is invalid (spaces, symbols, empty, or old_tag equal to new_tag). "+
			"There is no dry run: to preview, call get_notes_by_tag with old_tag, which lists the notes this tool changes (a note with more than 128 distinct tags may be missing from that list, because the index keeps at most 128 per note). "+
			"Every note is processed. A note that cannot be written is listed in failed_files and the others still change; there is no rollback. "+
			"A note whose frontmatter cannot be read is listed in failed_files with the error starting 'frontmatter skipped', while the tags in its text are renamed. "+
			"Returns old_tag, new_tag, notes_updated (the exact number of notes rewritten), failed_total, frontmatter_skipped_total, failed_files and renamed_files (each lists at most 100 entries sorted by path; failed_files comes first) with failed_truncated and renamed_truncated, and notes (it says how many entries were left out). "+
			"A note inside a read-only folder is never changed and is not a failure: the notes there that hold the tag are listed in skipped_read_only (at most 100, sorted; exact skipped_read_only_total; both absent when there are none). "+
			"The counts are exact even when a list is cut. Unknown or misspelt parameters are refused with nothing changed.",
		true,
		reqStrParam("old_tag", "Current tag name without the # sign. Case matters. A leading # is dropped.").maxLen(tagArgMaxBytes),
		reqStrParam("new_tag", "New tag name without the # sign. Letters, digits, _, - and / only. A leading # is dropped.").maxLen(tagArgMaxBytes),
	).readOnlyMode(roSkip).add(s, func(ctx context.Context, a *args) *mcp.CallToolResult {
		res, err := v.RenameTagContext(ctx, a.Str("old_tag"), a.Str("new_tag"))
		if err != nil {
			return errorResult(scrubRoot("failed to rename tag: "+err.Error(), v.Root()))
		}
		n := a.Notes()
		out := renameReportOf(a.Str("old_tag"), a.Str("new_tag"), res, &n)
		out.Notes = n
		return jsonResult(out)
	})
}

// isFrontmatterSkip reports whether f is a note whose frontmatter was not
// changed but whose text was renamed, not a failed write.
func isFrontmatterSkip(f vault.RenameFailure) bool {
	return strings.HasPrefix(f.Error, "frontmatter skipped: ")
}

// renameReportOf builds the bounded report of a rename: exact counts, and the
// first entries of each list, sorted. The notes say how many were left out.
func renameReportOf(oldTag, newTag string, res vault.RenameResult, n *Notes) renameTagResult {
	var c clipper
	renamed := append([]string(nil), res.Renamed...)
	sort.Strings(renamed)
	failed := append([]vault.RenameFailure(nil), res.Failed...)
	// Real write failures first, then the notes whose frontmatter was skipped
	// (their text was still renamed): a cut of the list must not hide a
	// failure behind many skipped notes.
	sort.SliceStable(failed, func(i, j int) bool {
		if si, sj := isFrontmatterSkip(failed[i]), isFrontmatterSkip(failed[j]); si != sj {
			return sj
		}
		if failed[i].Path != failed[j].Path {
			return failed[i].Path < failed[j].Path
		}
		return failed[i].Error < failed[j].Error
	})
	skipped := 0
	failedOut := make([]renameFailureOut, 0, min(len(failed), reportMaxEntries))
	for _, f := range failed {
		if isFrontmatterSkip(f) {
			skipped++
		}
	}
	for i := 0; i < len(failed) && i < reportMaxEntries; i++ {
		p, long := c.path(failed[i].Path)
		failedOut = append(failedOut, renameFailureOut{Path: p, PathTooLong: long, Error: cleanText(failed[i].Error, maxReportErrorBytes)})
	}
	failedKept, failedOmitted := capList(failedOut, reportMaxEntries, renameFailedBudget, func(f renameFailureOut) renameFailureOut {
		f.Error = cleanText(f.Error, 80)
		return f
	})
	_ = failedOmitted // counted again below against every failure, not only the first 100
	failedOmitted = len(failed) - len(failedKept)
	renamedOut, tooLong := pathStrings(&c, renamed[:min(len(renamed), reportMaxEntries)])
	renamedKept, _ := fitItems(renamedOut, renameRenamedBudget, nil)
	renamedOmitted := len(renamed) - len(renamedKept)
	var sc clipper
	skippedOut, skippedLong := pathStrings(&sc, res.SkippedReadOnly)
	skippedKept, _ := fitItems(skippedOut, renameSkippedBudget, nil)
	c.oddPath += sc.oddPath
	c.longPath = 0
	c.addNotes(n)
	noteLongPaths(n, tooLong)
	if skippedLong > 0 {
		n.Addf("%d paths in skipped_read_only are longer than %d bytes and are shown cut, ending in ….", skippedLong, maxPathBytes)
	}
	if res.SkippedReadOnlyTotal > 0 {
		n.Addf("%d notes inside read-only folders hold the tag and were left unchanged (skipped_read_only_total is exact).", res.SkippedReadOnlyTotal)
		if omitted := res.SkippedReadOnlyTotal - len(skippedKept); omitted > 0 {
			n.Addf("%d of them are not listed in skipped_read_only (only the first %d are, sorted by path).", omitted, len(skippedKept))
		}
	}
	if failedOmitted > 0 {
		n.Addf("%d of the %d failed notes are not listed in failed_files (only the first %d are, as many as fit the response size limit). failed_total is exact.", failedOmitted, len(failed), len(failedKept))
	}
	if renamedOmitted > 0 {
		n.Addf("%d of the %d renamed notes are not listed in renamed_files (only the first %d are, as many as fit the response size limit). notes_updated is exact. To see them all, list get_notes_by_tag for new_tag.", renamedOmitted, len(renamed), len(renamedKept))
	}
	return renameTagResult{
		OldTag: oldTag, NewTag: newTag, NotesUpdated: len(renamed), FailedTotal: len(failed), FrontmatterSkippedTotal: skipped,
		FailedFiles: failedKept, FailedTruncated: failedOmitted > 0, RenamedFiles: renamedKept, RenamedTruncated: renamedOmitted > 0,
		SkippedReadOnly: skippedKept, SkippedReadOnlyTotal: res.SkippedReadOnlyTotal,
	}
}

// ---- canvases ----

type listCanvasesResult struct {
	Canvases   []string `json:"canvases"`
	Count      int      `json:"count"`
	Total      int      `json:"total"`
	Truncated  bool     `json:"truncated"`
	NextCursor string   `json:"next_cursor,omitempty"`
	Notes      Notes    `json:"notes"`
}

// list_canvases - List the canvas files, sorted
func registerListCanvases(s *server.MCPServer, v *vault.Vault) {
	newReadTool("list_canvases",
		"List the .canvas files of the vault, sorted by path. Returns at most 200 paths by default and 1,000 at most (limit). "+
			"The response has canvases (vault-relative paths; pass one to get_canvas), count (paths returned), total (all canvas files), truncated and notes. "+
			"Paging: when next_cursor is present, call again with the same arguments and cursor set to next_cursor, unchanged. next_cursor is present only when more canvases exist.",
		limitParam(canvasesDefaultLimit, canvasesMaxLimit), cursorParam(),
	).add(s, func(ctx context.Context, a *args) *mcp.CallToolResult {
		cur, err := a.Cursor()
		if err != nil {
			return errorResult(err.Error())
		}
		all, err := v.ListCanvases()
		if err != nil {
			return toolError(v, fmt.Errorf("failed to list canvases: %w", err))
		}
		sort.Strings(all)
		start := cur.Off
		if cur.After != "" {
			start = sort.SearchStrings(all, cur.After)
			if start < len(all) && all[start] == cur.After {
				start++
			}
		}
		start = min(max(start, 0), len(all))
		end := min(len(all), start+a.Int("limit"))
		n := a.Notes()
		var c clipper
		page, tooLong := pathStrings(&c, all[start:end])
		c.longPath = 0
		c.addNotes(&n)
		noteLongPaths(&n, tooLong)
		page, dropped := fitItems(page, tagBodyBudget, nil)
		end = start + len(page)
		more := end < len(all)
		if dropped > 0 {
			n.Addf("%d paths were left out to keep the response under the size limit. The next page starts with them.", dropped)
		}
		next := ""
		if more {
			next = a.NextCursor(&n, cursor{Off: end, After: cursorKey(all[end-1]), Total: len(all)})
			if next != "" {
				n.Add("Pass next_cursor as cursor, with the same other arguments, to get the next canvases.")
			}
		}
		noteKeysetChanged(&n, cur, len(all), 0)
		if len(all) == 0 {
			n.Add("The vault has no .canvas files.")
		}
		return jsonResult(listCanvasesResult{Canvases: page, Count: len(page), Total: len(all), Truncated: more, NextCursor: next, Notes: n})
	})
}

type canvasNodeOut struct {
	ID            string  `json:"id"`
	Type          string  `json:"type"`
	X             float64 `json:"x"`
	Y             float64 `json:"y"`
	Width         float64 `json:"width"`
	Height        float64 `json:"height"`
	Color         string  `json:"color,omitempty"`
	Text          string  `json:"text,omitempty"`
	TextTruncated bool    `json:"text_truncated,omitempty"`
	TextChars     int     `json:"text_chars,omitempty"`
	File          string  `json:"file,omitempty"`
	URL           string  `json:"url,omitempty"`
	Label         string  `json:"label,omitempty"`
}

type canvasEdgeOut struct {
	ID       string `json:"id"`
	FromNode string `json:"fromNode"`
	ToNode   string `json:"toNode"`
	FromSide string `json:"fromSide,omitempty"`
	ToSide   string `json:"toSide,omitempty"`
	Color    string `json:"color,omitempty"`
	Label    string `json:"label,omitempty"`
}

type getCanvasResult struct {
	Path           string          `json:"path"`
	Nodes          []canvasNodeOut `json:"nodes"`
	Edges          []canvasEdgeOut `json:"edges"`
	Count          int             `json:"count"`
	Total          int             `json:"total"`
	EdgeCount      int             `json:"edge_count"`
	EdgesTotal     int             `json:"edges_total"`
	EdgesTruncated bool            `json:"edges_truncated,omitempty"`
	Truncated      bool            `json:"truncated"`
	NextCursor     string          `json:"next_cursor,omitempty"`
	Notes          Notes           `json:"notes"`
}

// textClip counts the canvas strings cut to their limit.
type textClip struct{ cut int }

func (t *textClip) bytes(s string, max int) string {
	out, cut := clipText(s, max)
	if cut {
		t.cut++
	}
	return out
}

// runes cuts s to at most max characters ("…" added) and returns the text,
// whether it was cut and its length in characters.
func clipRunes(s string, max int) (string, bool, int) {
	s = strings.ToValidUTF8(s, "")
	if len(s) <= max { // at most max bytes is at most max characters
		return s, false, utf8.RuneCountInString(s)
	}
	chars := utf8.RuneCountInString(s)
	if chars <= max {
		return s, false, chars
	}
	i, seen := 0, 0
	for seen < max && i < len(s) {
		_, w := utf8.DecodeRuneInString(s[i:])
		i += w
		seen++
	}
	return s[:i] + "…", true, chars
}

// get_canvas - Get canvas content, a page of nodes at a time
func registerGetCanvas(s *server.MCPServer, v *vault.Vault) {
	newReadTool("get_canvas",
		"Read a .canvas file, a page of nodes at a time. Returns at most 100 nodes by default and 300 at most (limit), in the order of the file. "+
			"The response has nodes (id, type, position and size, and text, file, url or label as the node has them), edges, count (nodes returned), total (nodes in the canvas), edge_count and edges_total, truncated and notes. "+
			"The text of a node is cut at 500 characters; a cut node has text_truncated true and text_chars (its full length). Open the file with get_note to read the rest when the canvas is stored as a note. "+
			"edges lists the edges that start (fromNode) at a node of this page; each edge appears on exactly one page, and its toNode may be a node of another page. edge_count is the number listed here and edges_total all edges of the canvas. "+
			"Paging: when next_cursor is present, call again with the same arguments and cursor set to next_cursor, unchanged. next_cursor is present only when more nodes exist. "+
			"Get the path from list_canvases. Only .canvas files are read.",
		reqStrParam("path", "Vault-relative path of the .canvas file, from list_canvases."),
		intParam("limit", "Most nodes to return in this call.", canvasNodesDefault, 1, canvasNodesMax),
		cursorParam(),
	).add(s, func(ctx context.Context, a *args) *mcp.CallToolResult {
		cur, err := a.Cursor() // checked first: a cursor for other arguments is refused before anything is read
		if err != nil {
			return errorResult(err.Error())
		}
		canvas, err := v.ReadCanvas(a.Str("path"))
		if err != nil {
			return toolError(v, fmt.Errorf("failed to read canvas: %w", err))
		}
		n := a.Notes()
		total := len(canvas.Nodes)
		start := min(max(cur.Off, 0), total)
		end := min(total, start+a.Int("limit"))
		var tc textClip
		var c clipper
		textCut := 0
		nodes := make([]canvasNodeOut, 0, end-start)
		for _, nd := range canvas.Nodes[start:end] {
			out := canvasNodeOut{
				ID: tc.bytes(nd.ID, maxCanvasIDBytes), Type: tc.bytes(nd.Type, maxCanvasShortBytes),
				X: nd.X, Y: nd.Y, Width: nd.Width, Height: nd.Height, Color: tc.bytes(nd.Color, maxCanvasShortBytes),
				File: tc.bytes(nd.File, maxPathBytes), URL: tc.bytes(nd.URL, maxCanvasURLBytes), Label: tc.bytes(nd.Label, maxCanvasLabelBytes),
			}
			if nd.Text != "" {
				txt, cut, chars := clipRunes(nd.Text, canvasTextRunes)
				out.Text = txt
				if cut {
					out.TextTruncated, out.TextChars = true, chars
					textCut++
				}
			}
			nodes = append(nodes, out)
		}
		nodes, dropped := fitItems(nodes, canvasNodeBudget, func(o canvasNodeOut) canvasNodeOut {
			o.Text, o.TextTruncated = "", true
			return o
		})
		end = start + len(nodes)
		// An edge is listed once, on the page of its fromNode (its toNode may
		// be on another page). A node left out by the size budget is not on
		// this page, so its edges come with the page that returns it. When
		// ids repeat, the first node with the id owns the edges.
		firstAt := make(map[string]int, len(canvas.Nodes))
		for i, nd := range canvas.Nodes {
			if _, seen := firstAt[nd.ID]; !seen {
				firstAt[nd.ID] = i
			}
		}
		var edges []canvasEdgeOut
		orphanEdges := 0
		for _, e := range canvas.Edges {
			at, known := firstAt[e.FromNode]
			if !known {
				orphanEdges++
				if start > 0 { // listed on the first page only
					continue
				}
			} else if at < start || at >= end {
				continue
			}
			edges = append(edges, canvasEdgeOut{
				ID: tc.bytes(e.ID, maxCanvasIDBytes), FromNode: tc.bytes(e.FromNode, maxCanvasIDBytes), ToNode: tc.bytes(e.ToNode, maxCanvasIDBytes),
				FromSide: tc.bytes(e.FromSide, maxCanvasShortBytes), ToSide: tc.bytes(e.ToSide, maxCanvasShortBytes),
				Color: tc.bytes(e.Color, maxCanvasShortBytes), Label: tc.bytes(e.Label, maxCanvasLabelBytes),
			})
		}
		edgesInPage := len(edges)
		edges, edgesDropped := fitItems(edges, canvasEdgeBudget, nil)
		if edges == nil {
			edges = []canvasEdgeOut{}
		}
		more := end < total
		if dropped > 0 {
			n.Addf("%d nodes were left out to keep the response under the size limit. The next page starts with them.", dropped)
		}
		if textCut > 0 {
			n.Addf("%d node texts were longer than %d characters and are shown cut, ending in …. text_chars gives the full length.", textCut, canvasTextRunes)
		}
		if tc.cut > 0 {
			n.Addf("%d values (ids, files, urls, labels) were longer than their limit and are shown cut, ending in ….", tc.cut)
		}
		if edgesDropped > 0 {
			n.Addf("%d of the %d edges that start at these nodes are not listed, to keep the response under the size limit. Use a smaller limit to see the edges of fewer nodes.", edgesDropped, edgesInPage)
		}
		if start == 0 && orphanEdges > 0 {
			n.Addf("%d edges start at a node id that is not in the canvas. They are listed on this first page only.", orphanEdges)
		}
		c.addNotes(&n)
		if cur.Set && cur.Total != total {
			n.Addf("The canvas changed since the previous page: it had %d nodes then and has %d now. Repeat the first call without cursor for a consistent view.", cur.Total, total)
		}
		if total == 0 {
			n.Add("The canvas has no nodes.")
		} else if start >= total {
			n.Add("The cursor points past the last node, so this page is empty.")
		}
		next := ""
		if more {
			next = a.NextCursor(&n, cursor{Off: end, Total: total})
			if next != "" {
				n.Add("Pass next_cursor as cursor, with the same other arguments, to get the next nodes.")
			}
		}
		cp, _ := c.path(a.Str("path"))
		return jsonResult(getCanvasResult{
			Path: cp, Nodes: nodes, Edges: edges, Count: len(nodes), Total: total,
			EdgeCount: len(edges), EdgesTotal: len(canvas.Edges),
			EdgesTruncated: edgesDropped > 0, Truncated: more, NextCursor: next, Notes: n,
		})
	})
}
