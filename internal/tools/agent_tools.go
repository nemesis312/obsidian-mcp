package tools

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

func init() { register(registerSearchNotes, registerVaultOverview) }

// Limits of search_notes and get_vault_overview. They are the same numbers the
// schema shows (the parameter declarations below use them).
const (
	searchDefaultLimit = 10
	searchMaxLimit     = 50
	overviewDefaultTop = 10
	overviewMaxTop     = 25
	// searchBodyBudget is how many bytes of results search_notes may put in one
	// response; the rest of HardCapBytes is left for the envelope and notes.
	searchBodyBudget = HardCapBytes - 12*1024
	// maxResultTags is how many tags one search result shows.
	maxResultTags = 10
	// maxEchoQueryBytes bounds the query text a response repeats.
	maxEchoQueryBytes = 512
	// overviewListBudget is the wire bytes each list of the overview may take.
	overviewListBudget = 12 * 1024
)

type searchHit struct {
	Path          string   `json:"path"`
	PathTooLong   bool     `json:"path_too_long,omitempty"`
	Title         string   `json:"title"`
	Score         float64  `json:"score"`
	MatchedIn     []string `json:"matched_in"`
	Snippet       string   `json:"snippet"`
	SnippetFrom   string   `json:"snippet_from"`
	SnippetReason string   `json:"snippet_reason,omitempty"`
	Tags          []string `json:"tags"`
	TagsTruncated bool     `json:"tags_truncated,omitempty"`
	Project       string   `json:"project,omitempty"`
	Type          string   `json:"type,omitempty"`
	Status        string   `json:"status,omitempty"`
	Updated       string   `json:"updated,omitempty"`
	Partial       bool     `json:"partial,omitempty"`
}

type searchResponse struct {
	Query      string      `json:"query"`
	Terms      []string    `json:"terms"`
	Order      string      `json:"order"`
	Total      int         `json:"total"`
	Count      int         `json:"count"`
	Limit      int         `json:"limit"`
	Results    []searchHit `json:"results"`
	Truncated  bool        `json:"truncated"`
	NextCursor string      `json:"next_cursor,omitempty"`
	Notes      Notes       `json:"notes"`
}

// snippetReasons turns the vault's reason codes into plain words.
var snippetReasons = map[string]string{
	vault.ReasonMetadataOnly: "the words matched the title, tags or headings, not the text; this is the start of the note",
	vault.ReasonBeyondWindow: "the match is past the first 256 KiB of a very large note; this is the start of the note",
	vault.ReasonNoTextMatch:  "the words were not found in the note text (the note changed, or the match is in the frontmatter); this is the start of the note",
	vault.ReasonUnreadable:   "the note could not be read; this is the start of the note",
	vault.ReasonReadBudget:   "the limit on how much text one call reads was reached; this is the start of the note",
	vault.ReasonDateOrder:    "no query words, so there is no passage to show; this is the start of the note",
}

// searchParams are the parameters of search_notes and search_memory.
func searchParams() []param {
	params := []param{
		strParam("query", "Words to search for. Up to 16 distinct words and 512 bytes are used. Punctuation separates words; there are no operators, quotes or wildcards. Leave empty to list the notes that pass the filters, newest first."),
		enumParam("match", "any ranks notes that contain at least one word; all keeps only notes that contain every word.", "any", "any", "all"),
	}
	params = append(params, filterParams("folder", "project", "type", "status", "tags", "since", "until")...)
	return append(params, limitParam(searchDefaultLimit, searchMaxLimit), cursorParam())
}

func registerSearchNotes(s *server.MCPServer, v *vault.Vault) {
	newReadTool("search_notes",
		"Search notes by keywords and return the best matches first, each with a short snippet. "+
			"Returns at most 10 results by default and 50 at most (limit). "+
			"Words are matched whole, ignoring case and accents (apagon finds apagón), and there is no stemming, so try other word forms or fewer words when nothing is found. "+
			"A word is a run of letters or digits of at least 2 characters; punctuation, symbols and one-letter words are ignored, so C++ is not searchable. Each Chinese or Japanese character (Han, Hiragana, Katakana) counts as a word by itself. "+
			"By default a note needs at least one of the words; with match=all a note must contain every word. "+
			"A match in the title or aliases counts most, then tags, headings and text. "+
			"Filters, all optional and combined with AND: folder, project, type, status, tags, since, until. "+
			"Leave query empty and give a filter to list the filtered notes, newest first. "+
			"Each result has path (pass it to get_note), title, score, matched_in (the fields where the words were found), snippet (matches are wrapped in ** **), snippet_from (body, or summary when the words matched only metadata), tags, project, type, status and updated. "+
			"The response has query (the text searched), terms (the words it was split into), order (relevance, or date when there is no query), total (all matches), count (results in this response), limit, results, truncated and notes. "+
			"Paging: when next_cursor is present, call again with the same arguments and cursor set to next_cursor, unchanged. next_cursor is present only when more results exist, and at most the first 1,000 matches can be paged to; narrow the query or the filters beyond that. "+
			"notes lists in plain words anything that was cut, ignored or may be out of date. "+
			"To list files by folder, use list_vault_files. To get the notes around a question, the matches and the notes they link to, in one answer that fits a token budget, use query_graph.",
		searchParams()...,
	).add(s, v, searchHandler(v, false))
}

// searchHandler is the handler of search_notes (memory false) and of
// search_memory (memory true: the tool's filter holds only memory notes, and
// no query and no filter lists the newest memories).
func searchHandler(v *vault.Vault, memory bool) func(ctx context.Context, a *args) *mcp.CallToolResult {
	return func(ctx context.Context, a *args) *mcp.CallToolResult {
		cur, err := a.Cursor()
		if err != nil {
			return errorResult(err.Error())
		}
		if cur.Off > index.MaxSearchDepth {
			return errorResult(fmt.Sprintf("cursor points past the first %d matches, which is as far as results can be paged. Narrow the query or add filters, then call again without cursor.", index.MaxSearchDepth))
		}
		f := a.Filter()
		query := a.Str("query")
		if !memory && query == "" && filterEmpty(f) {
			return errorResult("Give query (words to search for) or at least one filter: folder, project, type, status, tags, since or until.")
		}
		search := v.Search
		if memory {
			search = v.SearchMemory
		}
		page, err := search(ctx, vault.SearchRequest{
			Query: query, All: a.Enum("match") == "all", Filter: f,
			Limit: a.Int("limit"), Offset: cur.Off,
		})
		if err != nil {
			return toolError(v, err)
		}

		n := a.Notes()
		var c clipper
		hits := make([]searchHit, 0, len(page.Hits))
		partial := 0
		for _, h := range page.Hits {
			hits = append(hits, formatHit(&c, h))
			if h.Meta.Partial {
				partial++
			}
		}
		c.addNotes(&n)
		hits, dropped := fitItems(hits, searchBodyBudget, shrinkHit)
		if len(hits) == 0 && len(page.Hits) > 0 {
			return errorResult("The search could not build a result. Try again with a smaller limit.") // unreachable: fitItems keeps one
		}
		next, hasMore := page.NextOffset, page.HasMore
		if dropped > 0 {
			next, hasMore = page.Offset+len(hits), true
			n.Addf("%d results were left out to keep the response under the size limit. The next page starts with them.", dropped)
		}
		if hasMore && next <= cur.Off {
			return errorResult("The search could not continue from here. Narrow the query or add filters.") // a cursor must always advance
		}

		if cur.changed(page.Total, page.Generation) {
			n.noteIfChanged(cur, page.Total, page.Generation)
			if cur.After != "" {
				if v.HasNote(cur.After) {
					n.Add("The last note of the previous page still exists, but notes before it may have changed rank.")
				} else {
					n.Add("The last note of the previous page no longer exists, so this page may start at a different place than the previous one ended.")
				}
			}
		}
		if page.Order == index.OrderDate {
			n.Add("No query words were given, so these are the notes that pass the filters, newest first.")
		}
		if page.DroppedTerms > 0 {
			n.Addf("The query has %d more distinct words than the 16 that are used. The extra words were ignored. Use fewer, more specific words.", page.DroppedTerms)
		}
		if page.QueryTruncated {
			n.Add("The query is longer than 512 bytes, so its end was ignored. Shorten it.")
		}
		if page.Total == 0 {
			n.Add("No note matched. Try other word forms (there is no stemming), fewer words, match=any, or fewer filters.")
		}
		if page.PagingLimited {
			n.Addf("More than %d notes match, and only the first %d can be paged to. Narrow the query or add filters such as folder, project, tags or since.", index.MaxSearchDepth, index.MaxSearchDepth)
		}
		if page.SnippetsCapped {
			n.Add("Some snippets show the start of the note because the limit on text read in one call was reached. Lower limit to get full snippets.")
		}
		if partial > 0 {
			n.Addf("%d results are very large notes that are only partly searched; words later in them are not found.", partial)
		} else if page.PartialDocs > 0 {
			n.Addf("%d notes in the vault are very large and only partly searched, so a search can miss words in them.", page.PartialDocs)
		}

		next0 := ""
		if hasMore {
			last := ""
			if len(hits) > 0 {
				last = hits[len(hits)-1].Path
			}
			next0 = a.NextCursor(&n, cursor{Off: next, After: last, Total: page.Total, Gen: page.Generation})
		}
		if next0 != "" {
			n.Add("Pass next_cursor as cursor, with the same other arguments, to get the next results.")
		}
		terms := page.Terms
		if terms == nil {
			terms = []string{}
		}
		return jsonResult(searchResponse{
			Query: cleanText(query, maxEchoQueryBytes), Terms: terms, Order: page.Order,
			Total: page.Total, Count: len(hits), Limit: page.Limit, Results: hits,
			Truncated: hasMore || page.PagingLimited, NextCursor: next0, Notes: n,
		})
	}
}

func filterEmpty(f index.Filter) bool { return f.IsZero() }

func formatHit(c *clipper, h vault.SearchHitOut) searchHit {
	path, tooLong := c.path(h.Path)
	out := searchHit{
		Path: path, PathTooLong: tooLong, Title: c.title(h.Meta.Title), Score: math.Round(h.Score*100) / 100,
		MatchedIn: append([]string{}, h.Fields...), Snippet: h.Snippet, SnippetFrom: h.SnippetFrom,
		Tags: []string{}, Project: c.name(h.Meta.Project), Type: c.name(h.Meta.Type), Status: c.name(h.Meta.Status),
		Partial: h.Meta.Partial,
	}
	if h.SnippetFrom == vault.SnippetFromSummary && h.SnippetReason != vault.ReasonDisabled {
		out.SnippetReason = snippetReasons[h.SnippetReason]
	}
	tags := h.Meta.Tags
	if len(tags) > maxResultTags {
		tags, out.TagsTruncated = tags[:maxResultTags], true
	}
	for _, t := range tags {
		out.Tags = append(out.Tags, c.tag(t))
	}
	if !h.Date.IsZero() {
		out.Updated = h.Date.UTC().Format(time.RFC3339)
	}
	return out
}

// shrinkHit drops the optional parts of a result that alone is too big.
func shrinkHit(h searchHit) searchHit {
	h.Snippet, h.Tags, h.TagsTruncated = "", []string{}, true
	return h
}

type hubJSON struct {
	Path        string `json:"path"`
	PathTooLong bool   `json:"path_too_long,omitempty"`
	Degree      int    `json:"degree"`
	In          int    `json:"in"`
	Out         int    `json:"out"`
	Attachments int    `json:"attachments"`
}

type tagCountJSON struct {
	Tag   string `json:"tag"`
	Count int    `json:"count"`
}

type nameCountJSON struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type overviewResponse struct {
	NoteCount             int             `json:"note_count"`
	AttachmentCount       int             `json:"attachment_count"`
	LinkCount             int             `json:"link_count"`
	TypedLinkCount        int             `json:"typed_link_count"`
	AttachmentLinkCount   int             `json:"attachment_link_count"`
	UnresolvedLinkCount   int             `json:"unresolved_link_count"`
	UnresolvedTargetCount int             `json:"unresolved_target_count"`
	OrphanCount           int             `json:"orphan_count"`
	PartialNoteCount      int             `json:"partial_note_count"`
	Top                   int             `json:"top"`
	Hubs                  []hubJSON       `json:"hubs"`
	TopTags               []tagCountJSON  `json:"top_tags"`
	Relations             []nameCountJSON `json:"relations"`
	Projects              []nameCountJSON `json:"projects"`
	Types                 []nameCountJSON `json:"types"`
	// ReadOnlyFolders are the vault-relative folders no write tool changes,
	// as the server was set up with (--readonly-folders).
	ReadOnlyFolders []string `json:"read_only_folders"`
	// Memory counts the memory notes (a note with a project and a type) of the
	// whole vault, and Conventions says where the agent guide is.
	Memory      overviewMemory      `json:"memory"`
	Conventions overviewConventions `json:"conventions"`
	Hints       []string            `json:"hints"`
	Notes       Notes               `json:"notes"`
}

type overviewMemory struct {
	Notes    int `json:"notes"`
	Projects int `json:"projects"`
}

type overviewConventions struct {
	AgentsMDInVault bool   `json:"agents_md_in_vault"`
	GuideTool       string `json:"guide_tool"`
	ReadWith        string `json:"read_with"`
}

func registerVaultOverview(s *server.MCPServer, v *vault.Vault) {
	params := append(filterParams("folder", "project"),
		intParam("top", "How many entries each list (hubs, top_tags, relations, projects, types) holds.", overviewDefaultTop, 1, overviewMaxTop))

	newReadTool("get_vault_overview",
		"Summarize the vault in one small response (under 60 KB whatever the vault holds, usually 2 to 6 KB): counts in note_count, attachment_count, link_count, typed_link_count (frontmatter relations), attachment_link_count, unresolved_link_count and unresolved_target_count (names that are linked but have no note), orphan_count (notes with no links in or out) and partial_note_count (notes too large to read whole), "+
			"plus the lists hubs (the notes with the most distinct neighbors), top_tags, relations, projects and types. "+
			"Each list holds 10 entries by default and 25 at most (top). "+
			"folder and project limit the note counts and the lists to those notes; hub degrees are always measured on the whole vault. "+
			"read_only_folders lists the folders the write tools refuse to change (empty when none are set). "+
			"memory counts the memory notes (notes with a project and a type) and their projects over the whole vault. "+
			"conventions says whether the vault holds an AGENTS.md at its root (agents_md_in_vault) and how to read the agent guide: with get_note when the vault has the file, else with get_agent_guide. "+
			"Call it first to learn what a vault holds and where to look. "+
			"The response has hints that name the next tool to call, and notes with anything to know about the numbers. "+
			"It reads no note files.",
		params...,
	).add(s, v, func(ctx context.Context, a *args) *mcp.CallToolResult {
		f := a.Filter()
		ov, extras, err := v.OverviewWithExtras(f, a.Int("top"))
		if err != nil {
			return toolError(v, err)
		}
		n := a.Notes()
		scoped := !filterEmpty(f)
		if scoped {
			n.Add("Note counts and lists cover only the notes that pass the filter. Hub degrees and the attachment count are for the whole vault.")
		}
		if ov.Partial > 0 {
			n.Addf("%d notes are very large and only partly indexed, so counts that depend on their text may be low.", ov.Partial)
		}
		var c clipper
		resp := overviewResponse{
			NoteCount: ov.Notes, AttachmentCount: ov.Attachments, LinkCount: ov.NoteLinks,
			TypedLinkCount: ov.TypedLinks, AttachmentLinkCount: ov.AttachmentLinks,
			UnresolvedLinkCount: ov.UnresolvedLinks, UnresolvedTargetCount: ov.UnresolvedTargets,
			OrphanCount: ov.Orphans, PartialNoteCount: ov.Partial, Top: a.Int("top"),
		}
		for _, h := range ov.Hubs {
			p, long := c.path(h.Path)
			resp.Hubs = append(resp.Hubs, hubJSON{Path: p, PathTooLong: long, Degree: h.Degree, In: h.In, Out: h.Out, Attachments: h.Attachments})
		}
		for _, t := range ov.TopTags {
			resp.TopTags = append(resp.TopTags, tagCountJSON{c.tag(t.Tag), t.Count})
		}
		names := func(in []index.NameCount) []nameCountJSON {
			var out []nameCountJSON
			for _, x := range in {
				out = append(out, nameCountJSON{c.name(x.Name), x.Count})
			}
			return out
		}
		resp.Memory = overviewMemory{Notes: extras.MemoryNotes, Projects: extras.MemoryProjects}
		resp.Conventions = overviewConventions{AgentsMDInVault: extras.AgentsMD, GuideTool: "get_agent_guide", ReadWith: "get_agent_guide"}
		if extras.AgentsMD {
			resp.Conventions.ReadWith = "get_note"
		}
		resp.Relations, resp.Projects, resp.Types = names(ov.Relations), names(ov.Projects), names(ov.Types)
		// Folder names are paths (set at startup, up to 512 bytes each): they
		// are kept whole up to maxPathBytes, within a budget.
		var rc clipper
		roAll, roLong := pathStrings(&rc, v.ReadOnlyFolders())
		var roDropped int
		resp.ReadOnlyFolders, roDropped = fitItems(roAll, overviewListBudget, nil)
		if resp.ReadOnlyFolders == nil {
			resp.ReadOnlyFolders = []string{}
		}
		if roDropped > 0 {
			n.Addf("%d read-only folders are not listed in read_only_folders, to keep the response small.", roDropped)
		}
		if roLong > 0 {
			n.Addf("%d read-only folder names are longer than %d bytes and are shown cut, ending in ….", roLong, maxPathBytes)
		}
		c.oddPath += rc.oddPath
		c.addNotes(&n)
		// Each list gets its own share of the budget, so the whole response
		// stays far under the cap whatever the vault holds.
		var cutLists []string
		trim := func(name string, kept, dropped int) {
			if dropped > 0 {
				cutLists = append(cutLists, name)
			}
			_ = kept
		}
		var d int
		resp.Hubs, d = fitItems(resp.Hubs, overviewListBudget, nil)
		trim("hubs", len(resp.Hubs), d)
		resp.TopTags, d = fitItems(resp.TopTags, overviewListBudget, nil)
		trim("top_tags", len(resp.TopTags), d)
		resp.Relations, d = fitItems(resp.Relations, overviewListBudget, nil)
		trim("relations", len(resp.Relations), d)
		resp.Projects, d = fitItems(resp.Projects, overviewListBudget, nil)
		trim("projects", len(resp.Projects), d)
		resp.Types, d = fitItems(resp.Types, overviewListBudget, nil)
		trim("types", len(resp.Types), d)
		if len(cutLists) > 0 {
			n.Addf("These lists were shortened to keep the response small: %s. Lower top or add filters to see the rest.", strings.Join(cutLists, ", "))
		}
		if resp.Hubs == nil {
			resp.Hubs = []hubJSON{}
		}
		if resp.TopTags == nil {
			resp.TopTags = []tagCountJSON{}
		}
		for _, l := range []*[]nameCountJSON{&resp.Relations, &resp.Projects, &resp.Types} {
			if *l == nil {
				*l = []nameCountJSON{}
			}
		}
		firstHub := ""
		if len(ov.Hubs) > 0 {
			firstHub = ov.Hubs[0].Path
		}
		resp.Hints = overviewHints(ov, firstHub, func(tool string) bool { return s.GetTool(tool) != nil })
		resp.Notes = n
		return jsonResult(resp)
	})
}

// overviewHints names the next tool to call, in plain sentences, from what the
// overview found. A hint that names a tool appears only when that tool is
// registered (has). hubPath is written into a sentence, so it is made safe.
func overviewHints(ov index.Overview, hubPath string, has func(tool string) bool) []string {
	if ov.Notes == 0 {
		return []string{"No notes match. Check the filter, or call list_vault_files to see what the vault holds."}
	}
	var h []string
	add := func(tool, text string) {
		if has(tool) {
			h = append(h, text)
		}
	}
	add("search_notes", "Call search_notes with a few keywords to find notes.")
	add("query_graph", "Call query_graph with a keyword query to get a connected answer.")
	if hubPath != "" {
		add("get_neighbors", fmt.Sprintf("Call get_neighbors with a hub path such as %s to see what it links to and what links to it.", display(hubPath)))
	}
	if ov.Orphans > 0 {
		add("get_orphaned_notes", fmt.Sprintf("%d notes have no links in or out. Call get_orphaned_notes to list them.", ov.Orphans))
	}
	if ov.UnresolvedTargets > 0 {
		add("list_unresolved_links", fmt.Sprintf("%d link targets have no note. Call list_unresolved_links to see which names are linked but missing.", ov.UnresolvedTargets))
	}
	if len(ov.TopTags) > 0 {
		add("list_vault_files", "Call list_vault_files with tags set to a tag from top_tags to list its notes.")
	}
	if h == nil {
		h = []string{}
	}
	return h
}
