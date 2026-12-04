package tools

import (
	"context"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

func init() { register(registerListStaleNotes, registerListUningestedSources) }

// Limits of the two lint lists of the LLM wiki workflow. The vault allows 1,000
// items per page and 300-byte titles; the tools show fewer and cut each page by
// wire bytes (fitItems) so a page is always under HardCapBytes.
const (
	wikiListDefault = 50
	wikiListMax     = 100
	// staleDefaultDays is the age of a note, in days, that makes it stale when
	// before is not given.
	staleDefaultDays = 90
)

// staleCutoff is the default cutoff: the start of the UTC day that is
// staleDefaultDays before now. It is the same all day, so the pages of one
// chain (each a separate call) share it.
func staleCutoff(now time.Time) time.Time {
	return now.UTC().AddDate(0, 0, -staleDefaultDays).Truncate(24 * time.Hour)
}

// keyed refuses a cursor from the caller that holds no key: the keyset lists
// issue only keyed cursors, so such a cursor was made up and would restart the
// list from the first page.
func (c cursor) keyed() error {
	if c.Set && c.After == "" {
		return errCursorInvalid
	}
	return nil
}

// ---- list_stale_notes ----

type staleJSON struct {
	Path        string `json:"path"`
	PathTooLong bool   `json:"path_too_long,omitempty"`
	Title       string `json:"title"`
	Project     string `json:"project"`
	Type        string `json:"type"`
	Date        string `json:"date"`
	DateFrom    string `json:"date_from"`
}

type staleResponse struct {
	Before     string      `json:"before"`
	Items      []staleJSON `json:"items"`
	Count      int         `json:"count"`
	Total      int         `json:"total"`
	Truncated  bool        `json:"truncated"`
	NextCursor string      `json:"next_cursor,omitempty"`
	Notes      Notes       `json:"notes"`
}

func registerListStaleNotes(s *server.MCPServer, v *vault.Vault) {
	params := []param{
		dateParam("before", "List notes whose date is before this one. A date alone means the start of that day. The default is the start of the UTC day 90 days ago.", false),
	}
	params = append(params, filterParams("folder", "project", "type")...)
	params = append(params, limitParam(wikiListDefault, wikiListMax), cursorParam())

	newReadTool("list_stale_notes",
		"List the notes that were not updated for a long time, oldest first. It is one of the lint lists of a wiki: review these notes, then update or retire them. "+
			"A note is stale when its date is before the cutoff. The date is the frontmatter updated value, else the file modification time; nothing else counts (age only). "+
			"before sets the cutoff and defaults to the start of the UTC day 90 days ago, so a call with no before lists the notes not updated since then, and the cutoff stays the same all day. "+
			"Notes inside a read-only folder are left out: raw sources are not wiki pages to review. "+
			"folder, project and type limit the list. "+
			"Returns 50 items by default and 100 at most (limit). "+
			"Each item has path (pass it to get_note), title, project, type, date (UTC, RFC 3339) and date_from (updated, or modified for the file time). "+
			"The response has before (the cutoff used), count (returned), total (all stale notes in scope), truncated and notes. "+
			"Paging: when next_cursor is present, call again with the same arguments and cursor set to next_cursor, unchanged. "+
			"The other lint lists are get_orphaned_notes and list_unresolved_links (both take a folder), and list_uningested_sources for raw sources no note links to.",
		params...,
	).add(s, v, func(ctx context.Context, a *args) *mcp.CallToolResult {
		cur, err := a.Cursor()
		if err == nil {
			err = cur.keyed()
		}
		if err != nil {
			return errorResult(err.Error())
		}
		n := a.Notes()
		before := a.Time("before")
		if before.IsZero() {
			before = staleCutoff(time.Now())
			n.Addf("before was not given, so the cutoff is the start of the UTC day %d days ago (before shows it). It stays the same all day.", staleDefaultDays)
		}
		page, err := v.StaleNotes(a.Filter(), before, cur.After, a.Int("limit"))
		if err != nil {
			return toolError(v, err)
		}
		gen := v.IndexGeneration()

		var c clipper
		items := make([]staleJSON, 0, len(page.Items))
		for _, it := range page.Items {
			p, long := c.path(it.Path)
			items = append(items, staleJSON{
				Path: p, PathTooLong: long, Title: c.title(it.Title), Project: c.name(it.Project), Type: c.name(it.Type),
				Date: it.Date, DateFrom: it.Source,
			})
		}
		c.addNotes(&n)
		items, dropped := fitItems(items, listBodyBudget, func(s staleJSON) staleJSON { s.Title = ""; return s })
		next := page.Next
		if dropped > 0 {
			// Continue after the last item that was returned, not after the
			// last one the vault read.
			next = page.Items[len(items)-1].Key
			n.Addf("%d items were left out to keep the response under the size limit. The next page starts with them.", dropped)
		}
		n.noteIfChanged(cur, page.Total, gen)
		if cur.Set && len(items) == 0 {
			n.Add("The cursor points past the end of the list, so there are no more items.")
		}
		if page.Total == 0 {
			n.Add("No note is older than the cutoff. Try an earlier or later before date, or fewer filters.")
		}
		nextCursor := ""
		if next != "" {
			nextCursor = a.NextCursor(&n, cursor{After: next, Total: page.Total, Gen: gen})
		}
		return jsonResult(staleResponse{
			Before: page.Before.UTC().Format(time.RFC3339), Items: items, Count: len(items), Total: page.Total,
			Truncated: next != "", NextCursor: nextCursor, Notes: n,
		})
	})
}

// ---- list_uningested_sources ----

type sourceJSON struct {
	Path        string `json:"path"`
	PathTooLong bool   `json:"path_too_long,omitempty"`
	Kind        string `json:"kind"`
	Size        int64  `json:"size"`
}

type sourcesResponse struct {
	Folders    []string     `json:"folders"`
	Items      []sourceJSON `json:"items"`
	Count      int          `json:"count"`
	Total      int          `json:"total"`
	Truncated  bool         `json:"truncated"`
	NextCursor string       `json:"next_cursor,omitempty"`
	Notes      Notes        `json:"notes"`
}

func registerListUningestedSources(s *server.MCPServer, v *vault.Vault) {
	params := []param{
		strParam("folder", "Only files inside this read-only folder, or a folder inside one, for example raw/papers. Relative to the vault root. A folder that is not read-only is refused."),
		limitParam(wikiListDefault, wikiListMax), cursorParam(),
	}
	newReadTool("list_uningested_sources",
		"List the raw source files that no note has used yet, by path. It is one of the lint lists of a wiki: ingest these files, then link them from a page. "+
			"It looks only in the read-only folders set with --readonly-folders or OBSIDIAN_READONLY_FOLDERS. With none set, the list is empty and notes says so. "+
			"A file is un-ingested when no note outside the read-only folders links to it. A link, an embed, a markdown link or a frontmatter relation such as derived_from all count; a link from a note inside a read-only folder does not. "+
			"An ambiguous link counts for every file it may mean, so a file can be missing from the list that has not been used. "+
			"folder limits the list to one read-only folder. "+
			"Returns 50 items by default and 100 at most (limit). "+
			"Each item has path, kind (note for a markdown note, file for anything else) and size in bytes. "+
			"A note can be read with get_note; read any other file with your own file access, because this server reads only notes. "+
			"The response has folders (the read-only folders covered), count (returned), total (all un-ingested files), truncated and notes. "+
			"Paging: when next_cursor is present, call again with the same arguments and cursor set to next_cursor, unchanged. "+
			"The other lint lists are get_orphaned_notes and list_unresolved_links (both take a folder), and list_stale_notes for old notes.",
		params...,
	).add(s, v, func(ctx context.Context, a *args) *mcp.CallToolResult {
		cur, err := a.Cursor()
		if err == nil {
			err = cur.keyed()
		}
		if err != nil {
			return errorResult(err.Error())
		}
		page, err := v.UningestedSources(a.Str("folder"), cur.After, a.Int("limit"))
		if err != nil {
			return toolError(v, err)
		}
		gen := v.IndexGeneration()
		n := a.Notes()

		var c clipper
		items := make([]sourceJSON, 0, len(page.Items))
		for _, it := range page.Items {
			p, long := c.path(it.Path)
			kind := "file"
			if it.Note {
				kind = "note"
			}
			items = append(items, sourceJSON{Path: p, PathTooLong: long, Kind: kind, Size: it.Size})
		}
		items, dropped := fitItems(items, listBodyBudget, nil)
		next := page.Next
		if dropped > 0 {
			next = page.Items[len(items)-1].Path
			n.Addf("%d items were left out to keep the response under the size limit. The next page starts with them.", dropped)
		}
		var rc clipper
		folders, long := pathStrings(&rc, page.Folders)
		folders, fdropped := fitItems(folders, overviewListBudget, nil)
		if fdropped > 0 {
			n.Addf("%d read-only folders are not listed in folders, to keep the response small.", fdropped)
		}
		noteLongPaths(&n, long)
		c.oddPath += rc.oddPath
		c.addNotes(&n)
		if page.Note != "" {
			n.Add(page.Note)
		}
		n.noteIfChanged(cur, page.Total, gen)
		if cur.Set && len(items) == 0 {
			n.Add("The cursor points past the end of the list, so there are no more items.")
		}
		if page.Note == "" && page.Total == 0 {
			switch {
			case page.Files == 0 && a.Given("folder"):
				n.Add("This folder has no files.")
			case page.Files == 0:
				n.Add("The read-only folders have no files.")
			case a.Given("folder"):
				n.Add("Every file in this folder is linked from a note outside the read-only folders.")
			default:
				n.Add("Every file in the read-only folders is linked from a note outside them.")
			}
		}
		nextCursor := ""
		if next != "" {
			nextCursor = a.NextCursor(&n, cursor{After: next, Total: page.Total, Gen: gen})
		}
		return jsonResult(sourcesResponse{
			Folders: folders, Items: items, Count: len(items), Total: page.Total,
			Truncated: next != "", NextCursor: nextCursor, Notes: n,
		})
	})
}
