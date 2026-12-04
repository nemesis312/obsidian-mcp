package tools

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"sort"
	"strconv"
	"strings"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
	"github.com/nemesis312/obsidian-mcp/v2/internal/links"
	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// RegisterGraphTools registers all graph/link navigation tools
func RegisterGraphTools(s *server.MCPServer, v *vault.Vault) {
	registerGetBacklinks(s, v)
	registerGetOutgoingLinks(s, v)
	registerGetOrphanedNotes(s, v)
	registerGetLinkedMentions(s, v)
	registerGetLinkGraph(s, v)
	registerListUnresolvedLinks(s, v)
}

// Limits of the graph tools. They are the numbers the schemas show (the
// parameter declarations below use them).
const (
	graphListDefault  = 100 // orphans, backlinks, outgoing links, graph notes
	graphListMax      = 500
	unresolvedDefault = 50
	unresolvedMax     = 100
	mentionsDefault   = vault.DefaultMentionsLimit
	mentionsMax       = vault.MaxMentionsLimit

	// graphNoteEdges is the most edges one note keeps in a get_link_graph
	// page, and graphPageEdges the most edges the index puts in one page
	// before the size budget applies.
	graphNoteEdges = 100
	graphPageEdges = 1000
	// graphPageBudget is the wire size, in bytes, of the nodes and edges of one
	// get_link_graph page. The rest of HardCapBytes is left for the notes.
	graphPageBudget = 48 * 1024
	// graphFormat names the page format. A viewer concatenates pages of it.
	graphFormat = "obsidian-mcp-graph/1"
	// listBodyBudget (read_tools.go) is how many wire bytes the items of a list
	// tool may take.
	// maxFolderEcho bounds the folder text a response repeats.
	maxFolderEcho = 256
)

func nodeKindName(k index.NodeKind) string {
	switch k {
	case index.NodeAttachment:
		return "attachment"
	case index.NodeGhost:
		return "ghost"
	default:
		return "note"
	}
}

func linkKindName(k links.Kind) string {
	switch k {
	case links.KindEmbed:
		return "embed"
	case links.KindMarkdown:
		return "markdown"
	default:
		return "wikilink"
	}
}

// PathTooLong on an item says the path in it is cut (see clipper.path).
type backlinkJSON struct {
	From        string `json:"from"`
	Kind        string `json:"kind"`
	Ambiguous   bool   `json:"ambiguous"`
	Relation    string `json:"relation,omitempty"`
	PathTooLong bool   `json:"path_too_long,omitempty"`
}

type outLinkJSON struct {
	To          string `json:"to"`
	ToKind      string `json:"to_kind"`
	Kind        string `json:"kind"`
	Ambiguous   bool   `json:"ambiguous"`
	Relation    string `json:"relation,omitempty"`
	PathTooLong bool   `json:"path_too_long,omitempty"`
}

// nodeJSON is a node of a graph page. A note that lost edges says so
// (edges_truncated) and gives its real out_total.
type nodeJSON struct {
	ID             string `json:"id"`
	Kind           string `json:"kind"`
	Project        string `json:"project,omitempty"`
	Type           string `json:"type,omitempty"`
	OutTotal       int    `json:"out_total,omitempty"`
	EdgesTruncated bool   `json:"edges_truncated,omitempty"`
	PathTooLong    bool   `json:"path_too_long,omitempty"`
}

type edgeJSON struct {
	From        string `json:"from"`
	To          string `json:"to"`
	ToKind      string `json:"to_kind"`
	Kind        string `json:"kind"`
	Ambiguous   bool   `json:"ambiguous"`
	Relation    string `json:"relation,omitempty"`
	PathTooLong bool   `json:"path_too_long,omitempty"`
}

// ---- shared paging helpers ----

// wsize is the wire size of v as one item of a JSON array (see wireLen).
func wsize(v any) int {
	b, err := json.Marshal(v)
	if err != nil {
		return HardCapBytes
	}
	return wireLen(string(b)) + 1
}

// encKey makes the keyset text of a list sorted by several parts: each part in
// base64, so any bytes (a path, a link target) survive a cursor exactly.
func encKey(parts ...string) string {
	enc := make([]string, len(parts))
	for i, p := range parts {
		enc[i] = base64.RawURLEncoding.EncodeToString([]byte(p))
	}
	return strings.Join(enc, ".")
}

// decKey is the inverse of encKey for a key of n parts.
func decKey(s string, n int) ([]string, bool) {
	segs := strings.Split(s, ".")
	if len(segs) != n {
		return nil, false
	}
	out := make([]string, n)
	for i, seg := range segs {
		b, err := base64.RawURLEncoding.DecodeString(seg)
		if err != nil {
			return nil, false
		}
		out[i] = string(b)
	}
	return out, true
}

// startAt returns where the page for c starts in a list of n items sorted by a
// key. A cursor holding a key (After, made by listCursor) starts at the first
// item that sorts after it, so an item added or removed between two pages
// repeats and skips nothing. A cursor holding an offset (a key too long for a
// cursor) starts there. after builds, from the key's parts, the test "item i
// sorts after the key", which must be monotone in i.
func (c cursor) startAt(n, parts int, after func(p []string) (func(i int) bool, bool)) (int, error) {
	switch {
	case !c.Set:
		return 0, nil
	case c.After != "":
		p, ok := decKey(c.After, parts)
		if !ok {
			return 0, errCursorInvalid
		}
		pred, ok := after(p)
		if !ok {
			return 0, errCursorInvalid
		}
		return sort.Search(n, pred), nil
	default:
		return min(c.Off, n), nil
	}
}

// listCursor issues the next_cursor of a list sorted by a key. It holds the key
// when that fits a cursor and the offset of the next item (nextOff) when it
// does not, and says so. nextOff must be at least 1.
func (a *args) listCursor(n *Notes, key string, nextOff, total int, gen uint64) string {
	if key != "" {
		if s, err := encodeCursor(a.def.name, a.fingerprint(), cursor{After: key, Total: total, Gen: gen}); err == nil {
			return s
		}
		n.Add("The last item is too long to be a cursor key, so this cursor counts items instead. If notes change between two pages, an item may repeat or be skipped.")
	}
	return a.NextCursor(n, cursor{Off: nextOff, Total: total, Gen: gen})
}

// shownPaths clips the paths that are items of a plain string list, where there
// is no field to say a path is cut. A path that fits is returned byte for byte.
type shownPaths struct{ cut, odd int }

func (s *shownPaths) show(p string) string {
	if hasUnusualRune(p) {
		s.odd++
	}
	if len(p) <= maxPathBytes {
		return p
	}
	s.cut++
	out, _ := clipText(p, maxPathBytes)
	return out
}

func (s *shownPaths) addNotes(n *Notes) {
	if s.cut > 0 {
		n.Addf("%d paths are longer than %d bytes and are shown cut, ending in …. A cut path cannot be passed to another tool as shown.", s.cut, maxPathBytes)
	}
	if s.odd > 0 {
		n.Addf("%d paths contain control or direction-changing characters. They are returned exactly as the file system has them, so they can be passed back as they are; do not copy them into text.", s.odd)
	}
}

// merge adds what o cut to c.
func (c *clipper) merge(o *clipper) {
	for k, v := range o.cut {
		if c.cut == nil {
			c.cut = map[string]int{}
		}
		c.cut[k] += v
	}
	c.longPath += o.longPath
	c.oddPath += o.oddPath
}

// emptyAfterEnd says so when a cursor from the caller starts at or past the end
// of the list (the list shrank, or the cursor was made up).
func emptyAfterEnd(n *Notes, cur cursor, start, total int) {
	if cur.Set && start >= total {
		n.Add("The cursor points past the end of the list, so there are no more items.")
	}
}

// ---- get_backlinks ----

type backlinksResponse struct {
	Path        string         `json:"path"`
	PathTooLong bool           `json:"path_too_long,omitempty"`
	Backlinks   []backlinkJSON `json:"backlinks"`
	Count       int            `json:"count"`
	Total       int            `json:"total"`
	Truncated   bool           `json:"truncated"`
	NextCursor  string         `json:"next_cursor,omitempty"`
	Notes       Notes          `json:"notes"`
}

func registerGetBacklinks(s *server.MCPServer, v *vault.Vault) {
	newReadTool("get_backlinks",
		"List the notes that link to one note. "+
			"path names the note (a path or a bare note name). "+
			"Each backlink has from (the linking note, pass it to get_note), kind (wikilink, embed or markdown), "+
			"ambiguous (true when the link name matches several notes and was resolved by a tie-break) "+
			"and relation (the frontmatter relation name of a typed link; absent for a plain link). "+
			"A note that links this note both plainly and through a relation appears once per relation. "+
			"Sorted by from. "+
			"Returns 100 backlinks by default and 500 at most (limit). "+
			"The response has path (the note that was addressed), count (returned), total (all backlinks), truncated and notes. "+
			"Paging: when next_cursor is present, call again with the same path and cursor set to next_cursor, unchanged. "+
			"To see what a note links to, use get_outgoing_links. To find notes by words, use search_notes.",
		reqStrParam("path", notePathDesc),
		intParam("limit", "Most backlinks to return in this call.", graphListDefault, 1, graphListMax),
		cursorParam(),
	).add(s, func(ctx context.Context, a *args) *mcp.CallToolResult {
		cur, err := a.Cursor()
		if err != nil {
			return errorResult(err.Error())
		}
		note, edges, err := v.NoteBacklinks(a.Str("path"))
		if err != nil {
			return toolError(v, err)
		}
		gen := v.IndexGeneration()
		sort.SliceStable(edges, func(i, j int) bool {
			if edges[i].From != edges[j].From {
				return edges[i].From < edges[j].From
			}
			return edges[i].Rel < edges[j].Rel
		})
		start, err := cur.startAt(len(edges), 2, func(p []string) (func(int) bool, bool) {
			return func(i int) bool {
				return edges[i].From > p[0] || edges[i].From == p[0] && edges[i].Rel > p[1]
			}, true
		})
		if err != nil {
			return errorResult(err.Error())
		}
		page := edges[start:min(start+a.Int("limit"), len(edges))]

		n := a.Notes()
		var c clipper
		items := make([]backlinkJSON, 0, len(page))
		for _, e := range page {
			from, long := c.path(e.From)
			items = append(items, backlinkJSON{From: from, Kind: linkKindName(e.Kind), Ambiguous: e.Ambiguous, Relation: c.name(e.Rel), PathTooLong: long})
		}
		shownNote, noteLong := c.path(note)
		c.addNotes(&n)
		items, dropped := fitItems(items, listBodyBudget, nil)
		if dropped > 0 {
			n.Addf("%d backlinks were left out to keep the response under the size limit. The next page starts with them.", dropped)
		}
		end := start + len(items)
		hasMore := end < len(edges)
		n.noteIfChanged(cur, len(edges), gen)
		emptyAfterEnd(&n, cur, start, len(edges))
		next := ""
		if hasMore {
			last := edges[end-1]
			next = a.listCursor(&n, encKey(last.From, last.Rel), end, len(edges), gen)
		}
		return jsonResult(backlinksResponse{
			Path: shownNote, PathTooLong: noteLong, Backlinks: items, Count: len(items), Total: len(edges),
			Truncated: hasMore, NextCursor: next, Notes: n,
		})
	})
}

// ---- get_outgoing_links ----

type outgoingResponse struct {
	Path        string        `json:"path"`
	PathTooLong bool          `json:"path_too_long,omitempty"`
	Links       []outLinkJSON `json:"links"`
	Count       int           `json:"count"`
	Total       int           `json:"total"`
	Truncated   bool          `json:"truncated"`
	NextCursor  string        `json:"next_cursor,omitempty"`
	Notes       Notes         `json:"notes"`
}

func registerGetOutgoingLinks(s *server.MCPServer, v *vault.Vault) {
	newReadTool("get_outgoing_links",
		"List the links of one note (wikilinks, embeds, markdown links and frontmatter relations), "+
			"resolved to notes, attachments or missing notes, in the order they first appear. "+
			"path names the note (a path or a bare note name). "+
			"Each link has to (the target: a note path, an attachment path, or for a missing note its normalized name), "+
			"to_kind (note, attachment or ghost; ghost means no such note exists), kind (wikilink, embed or markdown), "+
			"ambiguous (true when the link name matches several notes and was resolved by a tie-break) "+
			"and relation (the frontmatter relation name of a typed link; absent for a plain link). "+
			"The same target and relation is listed once. "+
			"Returns 100 links by default and 500 at most (limit). "+
			"The response has path (the note that was addressed), count (returned), total (all links), truncated and notes. "+
			"Paging: when next_cursor is present, call again with the same path and cursor set to next_cursor, unchanged. "+
			"To see which notes link to this one, use get_backlinks. To list every missing note, use list_unresolved_links.",
		reqStrParam("path", notePathDesc),
		intParam("limit", "Most links to return in this call.", graphListDefault, 1, graphListMax),
		cursorParam(),
	).add(s, func(ctx context.Context, a *args) *mcp.CallToolResult {
		cur, err := a.Cursor()
		if err != nil {
			return errorResult(err.Error())
		}
		if cur.After != "" {
			return errorResult(errCursorInvalid.Error())
		}
		note, edges, err := v.NoteOutgoingLinks(a.Str("path"))
		if err != nil {
			return toolError(v, err)
		}
		gen := v.IndexGeneration()
		// The links are in source order, which has no key to resume from, so
		// this list pages by offset (and says so when the note changed).
		start := min(cur.Off, len(edges))
		page := edges[start:min(start+a.Int("limit"), len(edges))]

		n := a.Notes()
		var c clipper
		items := make([]outLinkJSON, 0, len(page))
		for _, e := range page {
			to, long := c.path(e.To)
			items = append(items, outLinkJSON{To: to, ToKind: nodeKindName(e.ToKind), Kind: linkKindName(e.Kind), Ambiguous: e.Ambiguous, Relation: c.name(e.Rel), PathTooLong: long})
		}
		shownNote, noteLong := c.path(note)
		c.addNotes(&n)
		items, dropped := fitItems(items, listBodyBudget, nil)
		if dropped > 0 {
			n.Addf("%d links were left out to keep the response under the size limit. The next page starts with them.", dropped)
		}
		end := start + len(items)
		hasMore := end < len(edges)
		n.noteIfChanged(cur, len(edges), gen)
		emptyAfterEnd(&n, cur, start, len(edges))
		next := ""
		if hasMore {
			next = a.NextCursor(&n, cursor{Off: end, Total: len(edges), Gen: gen})
		}
		return jsonResult(outgoingResponse{
			Path: shownNote, PathTooLong: noteLong, Links: items, Count: len(items), Total: len(edges),
			Truncated: hasMore, NextCursor: next, Notes: n,
		})
	})
}

// ---- get_orphaned_notes ----

type orphansResponse struct {
	Orphans    []string `json:"orphans"`
	Count      int      `json:"count"`
	Total      int      `json:"total"`
	Folder     string   `json:"folder,omitempty"`
	Truncated  bool     `json:"truncated"`
	NextCursor string   `json:"next_cursor,omitempty"`
	Notes      Notes    `json:"notes"`
}

func registerGetOrphanedNotes(s *server.MCPServer, v *vault.Vault) {
	params := append(filterParams("folder"),
		intParam("limit", "Most orphan notes to return in this call.", graphListDefault, 1, graphListMax),
		cursorParam())
	newReadTool("get_orphaned_notes",
		"List the notes that have no outgoing links and that no other note links to, sorted by path. "+
			"Use it to find notes to connect or clean up. "+
			"folder limits the list to one vault folder, as in search_notes: only the listing is limited, "+
			"so a note in the folder that is linked from outside it is not an orphan. "+
			"Returns 100 paths by default and 500 at most (limit). "+
			"The response has orphans (paths, pass one to get_note), count (returned), total (all orphans in scope), folder, truncated and notes. "+
			"Paging: when next_cursor is present, call again with the same folder and cursor set to next_cursor, unchanged. "+
			"For the number of orphans without the list, use get_vault_overview. To see the links of one note, use get_backlinks and get_outgoing_links.",
		params...,
	).add(s, func(ctx context.Context, a *args) *mcp.CallToolResult {
		cur, err := a.Cursor()
		if err != nil {
			return errorResult(err.Error())
		}
		all, err := v.OrphansIn(a.Filter())
		if err != nil {
			return toolError(v, err)
		}
		gen := v.IndexGeneration()
		start, err := cur.startAt(len(all), 1, func(p []string) (func(int) bool, bool) {
			return func(i int) bool { return all[i] > p[0] }, true
		})
		if err != nil {
			return errorResult(err.Error())
		}
		page := all[start:min(start+a.Int("limit"), len(all))]

		n := a.Notes()
		var sp shownPaths
		items := make([]string, 0, len(page))
		for _, p := range page {
			items = append(items, sp.show(p))
		}
		sp.addNotes(&n)
		items, dropped := fitItems(items, listBodyBudget, nil)
		if dropped > 0 {
			n.Addf("%d paths were left out to keep the response under the size limit. The next page starts with them.", dropped)
		}
		end := start + len(items)
		hasMore := end < len(all)
		n.noteIfChanged(cur, len(all), gen)
		emptyAfterEnd(&n, cur, start, len(all))
		if len(all) == 0 {
			if a.Given("folder") {
				n.Add("No note in this folder is an orphan. A note counts as linked when another note links to it, even from outside the folder. Check the folder name with list_vault_files.")
			} else {
				n.Add("No note is an orphan: every note has a link in or out.")
			}
		}
		next := ""
		if hasMore {
			next = a.listCursor(&n, encKey(page[len(items)-1]), end, len(all), gen)
		}
		return jsonResult(orphansResponse{
			Orphans: items, Count: len(items), Total: len(all), Folder: cleanText(a.Str("folder"), maxFolderEcho),
			Truncated: hasMore, NextCursor: next, Notes: n,
		})
	})
}

// ---- get_linked_mentions ----

type mentionJSON struct {
	Path        string `json:"path"`
	Matched     string `json:"matched"`
	Snippet     string `json:"snippet"`
	HeadOnly    bool   `json:"head_only,omitempty"`
	PathTooLong bool   `json:"path_too_long,omitempty"`
}

type mentionsResponse struct {
	Path          string        `json:"path"`
	PathTooLong   bool          `json:"path_too_long,omitempty"`
	Names         []string      `json:"names"`
	Mentions      []mentionJSON `json:"mentions"`
	Count         int           `json:"count"`
	Candidates    int           `json:"candidates"`
	Scanned       int           `json:"scanned"`
	Unreadable    int           `json:"unreadable"`
	HasMore       bool          `json:"has_more"`
	ScanCapped    bool          `json:"scan_capped"`
	PagingLimited bool          `json:"paging_limited"`
	Stopped       string        `json:"stopped"`
	Truncated     bool          `json:"truncated"`
	NextCursor    string        `json:"next_cursor,omitempty"`
	Notes         Notes         `json:"notes"`
}

// mentionSnippetBytes bounds a snippet in a response (the vault cuts it to 200
// characters; this is the guard against anything longer).
const mentionSnippetBytes = 1000

func registerGetLinkedMentions(s *server.MCPServer, v *vault.Vault) {
	newReadTool("get_linked_mentions",
		"List the notes that say the name of one note, or one of its frontmatter aliases, in running text without linking to it. "+
			"Use it to find places where a link should be added. "+
			"path names the note (a path or a bare note name). "+
			"The name's words must appear in order, separated by spaces: auth-design does not match \"Auth Design\". "+
			"Case and accents are ignored. "+
			"Text in code, comments, math, links and URLs is ignored, and so is any note that already links to this one. "+
			"Only the first 1,000 ranked candidates per name are reachable. "+
			"Returns 20 mentions by default and 100 at most (limit). "+
			"Each mention has path, matched (the name that was found), snippet (the passage) and head_only (true when the note is longer than 256 KiB and only its start was checked). "+
			"The response has path (the note that was addressed), names (the names searched), count (returned), "+
			"candidates (notes that hold every word of a name), scanned (notes read, at most 400 per call), unreadable (notes that could not be read), "+
			"has_more, scan_capped (the read limit of one call was reached), paging_limited (some candidates cannot be reached), "+
			"stopped (why the scan ended: end, limit, read_cap, byte_cap or depth), truncated and notes. "+
			"Paging: when next_cursor is present, call again with the same path and cursor set to next_cursor, unchanged (has_more is then true); "+
			"a page can hold few or no mentions and still have a next_cursor when the read limit was reached. "+
			"truncated is also true, with has_more false and no next_cursor, when paging_limited is true: the unreachable candidates cannot be paged to. "+
			"A note found under two names (its file name and an alias) can be listed twice across pages. "+
			"Each page costs one walk of the vault and reads up to 400 notes, so a full export is one walk per page. "+
			"To see the notes that already link here, use get_backlinks. To find notes by keywords, use search_notes.",
		reqStrParam("path", notePathDesc),
		intParam("limit", "Most mentions to return in this call.", mentionsDefault, 1, mentionsMax),
		cursorParam(),
	).add(s, func(ctx context.Context, a *args) *mcp.CallToolResult {
		cur, err := a.Cursor()
		if err != nil {
			return errorResult(err.Error())
		}
		if cur.After != "" {
			return errorResult(errCursorInvalid.Error())
		}

		// The offset of the next page counts ranked candidates, so a mention
		// cannot be cut from the end of a page afterwards: the scan itself stops
		// before the mention that would not fit, in the one walk of the call.
		show := func(c *clipper, m vault.Mention) mentionJSON {
			p, long := c.path(m.Path)
			snip, _ := clipText(m.Snippet, mentionSnippetBytes)
			return mentionJSON{Path: p, Matched: c.title(m.Matched), Snippet: snip, HeadOnly: m.HeadOnly, PathTooLong: long}
		}
		used := 2 // [ ]
		fit := func(m vault.Mention, kept int) bool {
			var tmp clipper
			sz := wsize(show(&tmp, m))
			if used+sz > listBodyBudget && kept > 0 {
				return false
			}
			used += sz
			return true
		}
		page, err := v.MentionsFit(ctx, a.Str("path"), cur.Off, a.Int("limit"), fit)
		if err != nil {
			// v1 labelled this tool's failures.
			return errorResult("failed to get mentions: " + text0(toolError(v, err)))
		}
		var c clipper
		items := make([]mentionJSON, 0, len(page.Items))
		for _, m := range page.Items {
			items = append(items, show(&c, m))
		}
		// The first mention alone can be over the budget: drop its snippet.
		kept, dropped := fitItems(items, listBodyBudget, func(m mentionJSON) mentionJSON { m.Snippet = ""; return m })
		if dropped > 0 {
			return errorResult("The response could not be sized. Try again with a smaller limit.") // unreachable: fit already bounded the page
		}
		items = kept
		gen := v.IndexGeneration()

		n := a.Notes()
		if page.HasMore && page.Stopped == vault.StoppedLimit && len(items) < page.Limit {
			n.Addf("The page was shortened to %d mentions to keep the response under the size limit. The next page starts with the next one.", len(items))
		}
		shownNote, noteLong := c.path(page.Self)
		names := make([]string, 0, len(page.Names))
		for _, nm := range page.Names {
			names = append(names, c.title(nm))
		}
		c.addNotes(&n)
		n.noteIfChanged(cur, page.Candidates, gen)
		if page.HasMore && page.NextOffset <= cur.Off {
			return errorResult("The scan could not continue from here. Call again without cursor.") // a cursor must always advance
		}
		if page.Candidates == 0 {
			n.Add("No other note holds all the words of this note's name or aliases. Names searched are in names.")
		}
		if page.ScanCapped {
			n.Addf("The scan stopped after reading %d notes, the limit of one call. Notes after this point may hold more mentions: call again with cursor set to next_cursor.", page.Scanned)
		}
		if page.PagingLimited {
			n.Add("A name has more than 1,000 candidate notes, and only the first 1,000 ranked ones are examined. The rest cannot be reached. Use a more specific note name, or search_notes.")
		}
		if page.Unreadable > 0 {
			n.Addf("%d candidate notes could not be read and were skipped.", page.Unreadable)
		}
		for _, m := range items {
			if m.HeadOnly {
				n.Add("head_only is true on notes longer than 256 KiB: only their start was checked, so they may hold more mentions further on.")
				break
			}
		}
		next := ""
		if page.HasMore {
			next = a.NextCursor(&n, cursor{Off: page.NextOffset, Total: page.Candidates, Gen: gen})
		}
		return jsonResult(mentionsResponse{
			Path: shownNote, PathTooLong: noteLong, Names: names, Mentions: items, Count: len(items),
			Candidates: page.Candidates, Scanned: page.Scanned, Unreadable: page.Unreadable,
			HasMore: page.HasMore, ScanCapped: page.ScanCapped, PagingLimited: page.PagingLimited, Stopped: page.Stopped,
			Truncated: page.HasMore || page.PagingLimited, NextCursor: next, Notes: n,
		})
	})
}

// ---- get_link_graph ----

type graphResponse struct {
	Format     string     `json:"format"`
	Nodes      []nodeJSON `json:"nodes"`
	Edges      []edgeJSON `json:"edges"`
	NodeCount  int        `json:"node_count"`
	EdgeCount  int        `json:"edge_count"`
	TotalNotes int        `json:"total_notes"`
	Truncated  bool       `json:"truncated"`
	NextCursor string     `json:"next_cursor,omitempty"`
	Notes      Notes      `json:"notes"`
}

// graphNote is a source note of a page with its edges, as shown.
type graphNote struct {
	node  nodeJSON
	edges []edgeJSON
	c     clipper
}

func nodeRank(kind string) int {
	switch kind {
	case "note":
		return 0
	case "attachment":
		return 1
	}
	return 2
}

func nodeKey(kind, id string) string { return kind + "\x00" + id }

// size is the wire size of the note's node, its edges and the nodes its edges
// reach that are not in seen yet.
func (g *graphNote) size(seen map[string]bool) int {
	sz := wsize(g.node)
	here := map[string]bool{}
	for _, e := range g.edges {
		sz += wsize(e)
		if e.ToKind == "note" {
			continue
		}
		k := nodeKey(e.ToKind, e.To)
		if !seen[k] && !here[k] {
			here[k] = true
			sz += wsize(nodeJSON{ID: e.To, Kind: e.ToKind})
		}
	}
	return sz
}

func registerGetLinkGraph(s *server.MCPServer, v *vault.Vault) {
	params := append(filterParams("folder"),
		intParam("limit", "Most source notes in this page. The page holds fewer when it would be larger than about 48 KB.", graphListDefault, 1, graphListMax),
		cursorParam())
	newReadTool("get_link_graph",
		"Return one page of the link graph of the vault, in the format obsidian-mcp-graph/1. "+
			"The graph is paged by source note, sorted by path: a page holds some notes and all their outgoing links. "+
			"Returns 100 source notes by default and 500 at most (limit), and fewer when the page would be larger than about 48 KB. "+
			"folder limits the source notes to one vault folder, as in search_notes. "+
			"The response has format, nodes, edges, node_count and edge_count (this page), total_notes (all source notes in scope), truncated and notes. "+
			"nodes holds the page's source notes (id is the path; kind is note; project and type when the note has them) "+
			"and the attachments and missing notes that the page's links reach (kind attachment or ghost; the id of a ghost is its normalized name). "+
			"An edge can end at a note that is a source note on another page. "+
			"With folder, an edge can also end at a note outside the folder: that note gets no node, because only the notes in scope are source notes. "+
			"edges have from, to, to_kind (note, attachment or ghost), kind (wikilink, embed or markdown), ambiguous and relation (typed links only). "+
			"A note keeps at most 100 edges in a page. When it has more, its node has edges_truncated true and out_total with its real number of links; "+
			"use get_outgoing_links on that note to page through all of them. "+
			"Paging: when next_cursor is present, call again with the same folder and cursor set to next_cursor, unchanged; truncated true always comes with a next_cursor, even when the last path is too long to be a key (the cursor then counts notes). "+
			"Each page costs one walk of the vault, so the whole graph is one walk per page. "+
			"To rebuild the whole graph, join the edges of every page and merge the nodes by kind and id (a ghost can appear on several pages). "+
			"For one note use get_backlinks or get_outgoing_links; for counts and hubs use get_vault_overview.",
		params...,
	).add(s, func(ctx context.Context, a *args) *mcp.CallToolResult {
		cur, err := a.Cursor()
		if err != nil {
			return errorResult(err.Error())
		}
		after, skip := "", 0
		if cur.Set {
			if cur.After != "" {
				p, ok := decKey(cur.After, 1)
				if !ok {
					return errorResult(errCursorInvalid.Error())
				}
				after = p[0]
			} else {
				// A path too long for a cursor key: the cursor counts notes.
				if cur.Off < 1 {
					return errorResult(errCursorInvalid.Error())
				}
				skip = cur.Off
			}
		}
		gp, err := v.GraphPageFrom(a.Filter(), after, skip, a.Int("limit"), graphNoteEdges, graphPageEdges)
		if err != nil {
			return toolError(v, err)
		}
		gen := v.IndexGeneration()

		// Show every note of the index's page with its edges. Both lists are
		// sorted by path, so a note's edges are the next run of gp.Edges.
		notes := make([]graphNote, len(gp.Notes))
		ei := 0
		for i, pn := range gp.Notes {
			g := &notes[i]
			id, long := g.c.path(pn.Path)
			g.node = nodeJSON{ID: id, Kind: "note", Project: g.c.name(pn.Project), Type: g.c.name(pn.Type), PathTooLong: long}
			if pn.EdgesTruncated {
				g.node.EdgesTruncated, g.node.OutTotal = true, pn.OutTotal
			}
			for ei < len(gp.Edges) && gp.Edges[ei].From == pn.Path {
				e := gp.Edges[ei]
				ei++
				from, fromLong := g.c.path(e.From)
				to, toLong := g.c.path(e.To)
				g.edges = append(g.edges, edgeJSON{From: from, To: to, ToKind: nodeKindName(e.ToKind), Kind: linkKindName(e.Kind),
					Ambiguous: e.Ambiguous, Relation: g.c.name(e.Rel), PathTooLong: fromLong || toLong})
			}
		}
		if ei != len(gp.Edges) {
			return errorResult("The graph page was inconsistent. Try again.") // unreachable: the index sorts both lists by path
		}

		// Cut the page on a note boundary where its size passes the budget; a
		// first note that is over it alone keeps the edges that fit.
		n := a.Notes()
		seen := map[string]bool{}
		used, keep, sizeTrimmed := 0, len(notes), 0
		for i := range notes {
			g := &notes[i]
			sz := g.size(seen)
			if i == 0 && sz > graphPageBudget {
				total := len(g.edges)
				for len(g.edges) > 0 && sz > graphPageBudget {
					g.edges = g.edges[:len(g.edges)-1]
					sz = g.size(seen)
				}
				g.node.EdgesTruncated, g.node.OutTotal = true, gp.Notes[0].OutTotal
				sizeTrimmed = total - len(g.edges)
			} else if i > 0 && used+sz > graphPageBudget {
				keep = i
				break
			}
			used += sz
			for _, e := range g.edges {
				if e.ToKind != "note" {
					seen[nodeKey(e.ToKind, e.To)] = true
				}
			}
		}
		notes = notes[:keep]
		hasMore := gp.Next != "" || keep < len(gp.Notes)
		lastPath := gp.Next
		if keep < len(gp.Notes) {
			lastPath = gp.Notes[keep-1].Path
		}

		var c clipper
		nodes := make([]nodeJSON, 0, len(notes))
		edges := make([]edgeJSON, 0)
		reached := map[string]bool{}
		cutEdges := 0
		for i := range notes {
			g := &notes[i]
			c.merge(&g.c)
			nodes = append(nodes, g.node)
			if g.node.EdgesTruncated {
				cutEdges++
			}
			for _, e := range g.edges {
				edges = append(edges, e)
				if e.ToKind == "note" {
					continue
				}
				if k := nodeKey(e.ToKind, e.To); !reached[k] {
					reached[k] = true
					nodes = append(nodes, nodeJSON{ID: e.To, Kind: e.ToKind})
				}
			}
		}
		sort.SliceStable(nodes, func(i, j int) bool {
			if ri, rj := nodeRank(nodes[i].Kind), nodeRank(nodes[j].Kind); ri != rj {
				return ri < rj
			}
			return nodes[i].ID < nodes[j].ID
		})
		c.addNotes(&n)
		if cutEdges > 0 {
			n.Addf("%d notes have more outgoing links than a page keeps (edges_truncated is true on them; out_total is their real number). Use get_outgoing_links on such a note to see all of them.", cutEdges)
		}
		if sizeTrimmed > 0 {
			n.Addf("The first note of this page has links so long that %d of its edges were left out to keep the response under the size limit.", sizeTrimmed)
		}
		if keep < len(gp.Notes) {
			n.Addf("%d source notes of this page were left out to keep the response under the size limit. The next page starts with them.", len(gp.Notes)-keep)
		}
		n.noteIfChanged(cur, gp.TotalNotes, gen)
		if skip > 0 {
			emptyAfterEnd(&n, cur, gp.Start, gp.TotalNotes)
		}
		if gp.TotalNotes == 0 {
			n.Add("No note passes the filter, so the graph is empty. Check the folder name with list_vault_files.")
		}
		next := ""
		if hasMore {
			if len(notes) == 0 {
				return errorResult("The graph page could not continue from here. Call again without cursor.") // keep >= 1, so unreachable
			}
			// The key is the last path; a path too long for a cursor falls back
			// to the ordinal of the next note among the notes in scope.
			next = a.listCursor(&n, encKey(lastPath), gp.Start+len(notes), gp.TotalNotes, gen)
		}
		return jsonResult(graphResponse{
			Format: graphFormat, Nodes: nodes, Edges: edges, NodeCount: len(nodes), EdgeCount: len(edges),
			TotalNotes: gp.TotalNotes, Truncated: hasMore, NextCursor: next, Notes: n,
		})
	})
}

// ---- list_unresolved_links ----

type unresolvedJSON struct {
	Target       string   `json:"target"`
	Example      string   `json:"example"`
	Links        int      `json:"links"`
	Sources      []string `json:"sources"`
	SourcesTotal int      `json:"sources_total"`
}

type unresolvedResponse struct {
	Unresolved []unresolvedJSON `json:"unresolved"`
	Count      int              `json:"count"`
	Total      int              `json:"total"`
	Truncated  bool             `json:"truncated"`
	NextCursor string           `json:"next_cursor,omitempty"`
	Notes      Notes            `json:"notes"`
}

func registerListUnresolvedLinks(s *server.MCPServer, v *vault.Vault) {
	params := append(filterParams("folder"),
		intParam("limit", "Most targets to return in this call.", unresolvedDefault, 1, unresolvedMax),
		cursorParam())
	newReadTool("list_unresolved_links",
		"List the names that notes link to but that have no note, most linked first, then by name. "+
			"These are concepts that are mentioned but have no page: create a note for the ones worth keeping. "+
			"folder limits the list to links written in notes of one vault folder, as in search_notes. "+
			"Returns 50 targets by default and 100 at most (limit). "+
			"Each entry has target (the normalized name the links share), "+
			"example (the first spelling found, as written in the link without its syntax: the name to give the new note), "+
			"links (how many links point to it, one per linking note and relation), "+
			"sources (up to 5 notes that link it, pass one to get_note) and sources_total (how many distinct notes link it). "+
			"The response has count (returned), total (all targets in scope), truncated and notes. "+
			"Paging: when next_cursor is present, call again with the same folder and cursor set to next_cursor, unchanged. "+
			"For the number of missing targets without the list, use get_vault_overview. To see every link of one note, use get_outgoing_links.",
		params...,
	).add(s, func(ctx context.Context, a *args) *mcp.CallToolResult {
		cur, err := a.Cursor()
		if err != nil {
			return errorResult(err.Error())
		}
		all, err := v.UnresolvedTargets(a.Filter())
		if err != nil {
			return toolError(v, err)
		}
		gen := v.IndexGeneration()
		start, err := cur.startAt(len(all), 2, func(p []string) (func(int) bool, bool) {
			want, err := strconv.Atoi(p[0])
			if err != nil {
				return nil, false
			}
			return func(i int) bool {
				u := all[i]
				return u.Links < want || u.Links == want && u.Target > p[1]
			}, true
		})
		if err != nil {
			return errorResult(err.Error())
		}
		page := all[start:min(start+a.Int("limit"), len(all))]

		n := a.Notes()
		var sp shownPaths
		cutText := 0
		text := func(s string) string {
			if len(s) > maxTitleBytes {
				cutText++
			}
			return cleanText(s, maxTitleBytes)
		}
		items := make([]unresolvedJSON, 0, len(page))
		for _, u := range page {
			it := unresolvedJSON{Target: text(u.Target), Example: text(u.Example), Links: u.Links, Sources: []string{}, SourcesTotal: u.SourcesTotal}
			for _, p := range u.Sources {
				it.Sources = append(it.Sources, sp.show(p))
			}
			items = append(items, it)
		}
		sp.addNotes(&n)
		if cutText > 0 {
			n.Addf("%d link targets were longer than %d bytes and are shown cut, ending in …. Use get_outgoing_links on a source note to see the full link.", cutText, maxTitleBytes)
		}
		items, dropped := fitItems(items, listBodyBudget, func(u unresolvedJSON) unresolvedJSON { u.Sources = []string{}; return u })
		if dropped > 0 {
			n.Addf("%d targets were left out to keep the response under the size limit. The next page starts with them.", dropped)
		}
		end := start + len(items)
		hasMore := end < len(all)
		n.noteIfChanged(cur, len(all), gen)
		emptyAfterEnd(&n, cur, start, len(all))
		if len(all) == 0 {
			if a.Given("folder") {
				n.Add("No note in this folder links to a missing note. Check the folder name with list_vault_files.")
			} else {
				n.Add("Every link in the vault points to an existing note or attachment.")
			}
		}
		next := ""
		if hasMore {
			last := all[end-1]
			next = a.listCursor(&n, encKey(strconv.Itoa(last.Links), last.Target), end, len(all), gen)
		}
		return jsonResult(unresolvedResponse{
			Unresolved: items, Count: len(items), Total: len(all), Truncated: hasMore, NextCursor: next, Notes: n,
		})
	})
}
