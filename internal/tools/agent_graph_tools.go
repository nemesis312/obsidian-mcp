package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/nemesis312/obsidian-mcp/internal/index"
	"github.com/nemesis312/obsidian-mcp/internal/search"
	"github.com/nemesis312/obsidian-mcp/internal/vault"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

func init() { register(registerQueryGraph, registerGetNeighbors, registerFindPath) }

// Limits of query_graph, get_neighbors and find_path. They are the numbers the
// schema shows. The ones that the vault enforces too are taken from it, so the
// two layers cannot disagree.
const (
	neighborsDefaultLimit = 50
	neighborsMaxLimit     = 200
	neighborsDefaultDepth = 1
	neighborsMaxDepth     = 3
	pathDefaultDepth      = 6
	pathMaxDepth          = 10
	// graphBodyBudget is how many wire bytes the item list of get_neighbors may
	// take; the rest of HardCapBytes is left for the envelope and the notes.
	graphBodyBudget = HardCapBytes - 12*1024
	// maxRelationsShown is how many relations one neighbor lists.
	maxRelationsShown = 10
	// queryWireMargin is kept free below HardCapBytes.
	queryWireMargin = 256
	// maxSeedItemBytes is the longest seed: the longest path a tool returns.
	maxSeedItemBytes = maxPathBytes
)

const relationDesc = "Only follow links with this relation. Plain links are spelled links_to; a typed link uses the name from the frontmatter relations key, for example supersedes. An unknown name returns an error that lists the relations this vault uses. Leave empty to follow every link."

// ---------------------------------------------------------------------------
// query_graph

// queryFilterParams are the note filters of query_graph. They are the shared
// ones with a text that is true for this tool: with query they choose the start
// notes only; the notes reached through links are not filtered.
func queryFilterParams() []param {
	ps := filterParams("folder", "project", "type", "tags")
	for i := range ps {
		switch ps[i].name {
		case "folder":
			ps[i].desc = "With query: choose the start notes only from this vault folder, for example projects/api (includes subfolders). Notes reached through links may be outside it. Ignored when seeds is given."
		case "project":
			ps[i].desc = "With query: choose the start notes only from notes whose frontmatter project equals this value, ignoring case. Notes reached through links may have another project. Ignored when seeds is given."
		case "type":
			ps[i].desc = "With query: choose the start notes only from notes whose frontmatter type equals this value, ignoring case. Notes reached through links may have another type. Ignored when seeds is given."
		case "tags":
			ps[i].desc = "With query: choose the start notes only from notes that have every one of these tags, without the # sign (a tag also matches its child tags). Notes reached through links need not have them. Ignored when seeds is given."
		}
	}
	return ps
}

func registerQueryGraph(s *server.MCPServer, v *vault.Vault) {
	params := []param{
		strParam("query", "Words to search for. The 5 best matching notes become the start notes (seeds). Up to 16 distinct words and 512 bytes are used; punctuation separates words. Leave empty when you pass seeds."),
		listParam("seeds", "Start notes: vault paths or note names, at most 20 (a longer list is cut to its first 20 and the response says how many were not used). Each item may be up to 1,024 bytes, the longest path a tool returns. When given, seeds replace the search for choosing start notes, and the folder, project, type and tags parameters are ignored.", vault.MaxQuerySeeds).truncating(),
	}
	params = append(params, queryFilterParams()...)
	params = append(params,
		intParam("depth", "How many link hops to follow from the start notes. 1 is direct links only.", vault.DefaultQueryDepth, 1, vault.MaxQueryDepth),
		strParam("relation", relationDesc),
		boolParam("include_tags", "Also hop between notes that share a tag held by at most 25 notes. Off by default: only links are followed.", false),
		intParam("max_tokens", "Size budget of the response, in estimated tokens (about 4 ASCII bytes each). The response stays within it, except when it is too small for the notes about your arguments and the first start note (see over_budget).", vault.DefaultQueryTokens, vault.MinQueryTokens, vault.MaxQueryTokens),
		intParam("fanout", "Most neighbors followed from each note, chosen by query score, then by number of links in, then by path.", vault.DefaultQueryFanOut, 1, vault.MaxQueryFanOut),
	)

	def := newReadTool("query_graph",
		"Answer a question with a connected set of notes in one call. "+
			"It picks start notes (seeds), follows links in both directions, and returns the notes it reached, best first, trimmed to a token budget. "+
			"Give query (words to search for: the 5 best matching notes are the seeds) or seeds (note paths or names, at most 20). "+
			"When both are given, seeds are the start notes, query only ranks their neighbors and picks each seed's snippet, and the folder, project, type and tags parameters are ignored. "+
			"With query alone, folder, project, type and tags only choose the start notes: notes reached through links are returned whether or not they match them. "+
			"Only links are followed unless include_tags is true. "+
			"Limits: depth 2 by default and 3 at most; fanout (neighbors followed per note) 20 by default and 50 at most; max_tokens 2,000 by default and 8,000 at most (100 at least); at most 2,000 notes are visited. "+
			"Each node has path, title, depth (hops from a seed), score, why (one sentence that says why the note is in the answer), via (the note it was reached from), relation (links_to for a plain link), snippet, more (neighbors left out by fanout) and tags. "+
			"edges lists every link between two returned notes (relation limits which links count), unless scan_capped is true, which says the list may miss some. "+
			"seed_problems lists seeds that were not used and why: not_found, ambiguous (candidates lists the matches), unresolved_link_target, attachment, duplicate, invalid, empty or too_long (over 1,024 bytes). "+
			"estimated_tokens is the cost of the whole response, notes included, and never passes max_tokens with one exception: when max_tokens is too small for the notes about your arguments and the first start note, those are returned anyway (the note as its path alone), over_budget is true and a note says which max_tokens to send. "+
			"truncated is true when anything was left out: by the token budget, by fanout, or by a walk limit (visit_capped or scan_capped). A walk limit cannot be lifted by raising max_tokens. "+
			"notes says in plain words what was cut and what to do next. It always includes the notes about your arguments: misspelt parameters, clamped values, ignored filters and unused seeds. "+
			"There is no cursor and no next_cursor: to see more, raise max_tokens, lower depth, pass narrower seeds, or call get_neighbors on one path. "+
			"For ranked keyword results use search_notes. To list the links of one note use get_neighbors. For the route between two notes use find_path.",
		params...,
	)
	addShieldingSeeds(def, s, func(ctx context.Context, a *args) *mcp.CallToolResult {
		query, seeds := a.Str("query"), restoreSeeds(ctx, a.List("seeds"))
		if strings.TrimSpace(query) == "" && len(seeds) == 0 {
			return errorResult("Give query (words to search for) or seeds (note paths or names) to start from.")
		}
		f := a.Filter()

		// The notes about the call's arguments. The vault pays for them out of
		// the budget before any node and always returns them.
		var extras []string
		for _, n := range notesText(a.Notes()) {
			var had, used int
			if c, _ := fmt.Sscanf(n, "seeds had %d items; only the first %d were used.", &had, &used); c == 2 {
				extras = append(extras, fmt.Sprintf("%d of the %d seeds were not used: only the first %d are used in one call. Call again with the other %d seeds to cover them.", had-used, had, used, had-used))
				continue
			}
			extras = append(extras, n)
		}
		if len(seeds) > 0 {
			var ignored []string
			for _, name := range []string{"folder", "project", "type", "tags"} {
				if a.Given(name) {
					ignored = append(ignored, name)
				}
			}
			switch len(ignored) {
			case 0:
			case 1:
				extras = append(extras, fmt.Sprintf("The %s parameter was ignored: it only chooses start notes from a query, and seeds were given.", ignored[0]))
			default:
				extras = append(extras, fmt.Sprintf("The %s parameters were ignored: they only choose start notes from a query, and seeds were given.", strings.Join(ignored[:len(ignored)-1], ", ")+" and "+ignored[len(ignored)-1]))
			}
		}
		if _, qi := search.ParseQuery(query, false); qi.Dropped > 0 || qi.Truncated {
			if qi.Dropped > 0 {
				extras = append(extras, fmt.Sprintf("The query has %d more distinct words than the %d that are used. The extra words were ignored. Use fewer, more specific words.", qi.Dropped, search.MaxQueryTerms))
			}
			if qi.Truncated {
				extras = append(extras, fmt.Sprintf("The query is longer than %d bytes, so its end was ignored. Shorten it.", search.MaxQueryBytes))
			}
		}

		res, err := v.QueryGraph(ctx, vault.GraphQueryRequest{
			Query: query, Seeds: seeds, Filter: f,
			Depth: a.Int("depth"), FanOut: a.Int("fanout"), MaxTokens: a.Int("max_tokens"),
			Relation: a.Str("relation"), IncludeTags: a.Bool("include_tags"),
			ExtraNotes: extras,
			Fits: func(b []byte) bool {
				return wireSize(mcp.NewToolResultText(string(b))) <= HardCapBytes-queryWireMargin
			},
		})
		if err != nil {
			return queryGraphError(v, err)
		}
		b, err := res.CompactJSON()
		if err != nil {
			return errorResult("failed to encode result")
		}
		return mcp.NewToolResultText(string(b))
	})
}

// notesText returns the notes as plain strings.
func notesText(n Notes) []string {
	b, err := json.Marshal(n)
	if err != nil {
		return nil
	}
	var out []string
	_ = json.Unmarshal(b, &out)
	return out
}

// The shared list helper refuses a list item over 512 bytes, but a path may be
// up to 1,024 bytes and must be usable as a seed (it is for get_neighbors and
// find_path). An over-long item of seeds is therefore replaced by a placeholder
// before the arguments are read and put back before the vault sees it, so it
// becomes a too_long problem of that seed alone, never a failed call.
type seedsCtxKey struct{}

const seedPlaceholder = "\x00seed#"

// shieldLongSeeds returns req with every over-long item of seeds replaced by a
// placeholder, and the texts they stood for (cut to 1,100 bytes: past the
// limit is all the vault needs to know).
func shieldLongSeeds(req mcp.CallToolRequest) (mcp.CallToolRequest, map[string]string) {
	raw, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return req, nil
	}
	key := ""
	if _, exact := raw["seeds"]; exact {
		key = "seeds"
	} else {
		keys := make([]string, 0, len(raw))
		for k := range raw {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if looseName(k) == "seeds" {
				key = k
				break
			}
		}
	}
	if key == "" {
		return req, nil
	}
	var items []any
	switch x := raw[key].(type) {
	case []any:
		items = x
	case []string:
		for _, e := range x {
			items = append(items, e)
		}
	case string:
		if len(x) > maxListInputBytes {
			return req, nil
		}
		t := strings.TrimSpace(x)
		if strings.HasPrefix(t, "[") {
			var arr []any
			if json.Unmarshal([]byte(t), &arr) == nil {
				items = arr
				break
			}
		}
		for _, e := range strings.Split(x, ",") {
			items = append(items, e)
		}
	default:
		return req, nil
	}
	long := map[string]string{}
	byText := map[string]string{}
	out := make([]any, len(items))
	changed := false
	for i, it := range items {
		out[i] = it
		s, isStr := it.(string)
		if !isStr || len(strings.TrimSpace(s)) <= maxListItemBytes {
			continue
		}
		s = strings.TrimSpace(s)
		ph, seen := byText[s]
		if !seen {
			ph = seedPlaceholder + strconv.Itoa(len(long))
			byText[s] = ph
			text := s
			if len(text) > 1100 {
				text = strings.ToValidUTF8(text[:1100], "")
			}
			long[ph] = text
		}
		out[i] = ph
		changed = true
	}
	if !changed {
		return req, nil
	}
	args := make(map[string]any, len(raw))
	for k, v := range raw {
		args[k] = v
	}
	args[key] = out
	req.Params.Arguments = args
	return req, long
}

// restoreSeeds puts back the texts of the placeholders.
func restoreSeeds(ctx context.Context, seeds []string) []string {
	long, _ := ctx.Value(seedsCtxKey{}).(map[string]string)
	if len(long) == 0 {
		return seeds
	}
	for i, s := range seeds {
		if t, ok := long[s]; ok {
			seeds[i] = t
		}
	}
	return seeds
}

// addShieldingSeeds registers def like toolDef.add (a read tool) after
// shieldLongSeeds has been applied to the request.
func addShieldingSeeds(d *toolDef, s *server.MCPServer, h func(ctx context.Context, a *args) *mcp.CallToolResult) {
	addToolWithHint(s, d.mcpTool(), capHint{Text: d.hintText, Needs: d.hintNeeds}, func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		req, long := shieldLongSeeds(req)
		a, err := d.parse(req)
		if err != nil {
			return errorResult(withNotes(err.Error(), a)), nil
		}
		if long != nil {
			ctx = context.WithValue(ctx, seedsCtxKey{}, long)
		}
		res := h(ctx, a)
		if res == nil {
			return nil, nil
		}
		if res.IsError {
			return errorResult(withNotes(text0(res), a)), nil
		}
		return res, nil
	})
}

// queryGraphError turns a vault error into a result. A seed list that names no
// note gets one sentence per seed that says what to do.
func queryGraphError(v *vault.Vault, err error) *mcp.CallToolResult {
	var ns *vault.NoSeedsError
	if errors.As(err, &ns) {
		var parts []string
		for i, p := range ns.Problems {
			if i == 5 {
				parts = append(parts, fmt.Sprintf("(%d more seeds not shown)", len(ns.Problems)-5))
				break
			}
			parts = append(parts, seedProblemText(p))
		}
		return errorResult(scrubRoot("None of the seeds names a note. "+strings.Join(parts, " ")+" Pass note paths or exact note names, or use query instead.", v.Root()))
	}
	return toolError(v, err)
}

// quotedList writes each item in its own double quotes: "a", "b".
func quotedList(items []string) string {
	q := make([]string, len(items))
	for i, s := range items {
		q[i] = `"` + cleanText(s, vault.MaxErrText+8) + `"`
	}
	return strings.Join(q, ", ")
}

func seedProblemText(p vault.SeedProblem) string {
	who := "A seed"
	if p.Seed != "" {
		who = "Seed " + display(p.Seed)
	}
	switch p.Reason {
	case "not_found":
		return who + " matches no note. Find the note with search_notes."
	case "ambiguous":
		return who + " matches several notes: " + quotedList(p.Candidates) + ". Pass one of these paths."
	case "unresolved_link_target":
		return who + " is linked from notes but no note has that name."
	case "attachment":
		return who + " is an attachment, not a note."
	case "duplicate":
		return who + " repeats a seed that was already used."
	case "invalid":
		return who + " is not valid: " + cleanText(p.Message, 200) + "."
	case "empty":
		return "A seed was empty."
	case "too_long":
		return who + " is longer than 1,024 bytes, the longest path a tool returns."
	}
	return who + " was not used."
}

// ---------------------------------------------------------------------------
// get_neighbors

type neighborItem struct {
	Path               string   `json:"path"`
	PathTooLong        bool     `json:"path_too_long,omitempty"`
	Kind               string   `json:"kind"`
	Example            string   `json:"example,omitempty"`
	Depth              int      `json:"depth"`
	Via                string   `json:"via"`
	ViaTooLong         bool     `json:"via_too_long,omitempty"`
	Relations          []string `json:"relations"`
	RelationsTruncated bool     `json:"relations_truncated,omitempty"`
	Forward            bool     `json:"forward"`
}

type neighborsResponse struct {
	Path        string         `json:"path"`
	Direction   string         `json:"direction"`
	Depth       int            `json:"depth"`
	Relation    string         `json:"relation,omitempty"`
	Total       int            `json:"total"`
	Returned    int            `json:"returned"`
	Limit       int            `json:"limit"`
	VisitCapped bool           `json:"visit_capped,omitempty"`
	ScanCapped  bool           `json:"scan_capped,omitempty"`
	Neighbors   []neighborItem `json:"neighbors"`
	Truncated   bool           `json:"truncated"`
	HasMore     bool           `json:"has_more"`
	NextCursor  string         `json:"next_cursor,omitempty"`
	Notes       Notes          `json:"notes"`
}

// walkAdvice names the changes that make a capped walk smaller and are
// possible from the arguments of this call.
func walkAdvice(relationSet bool, dir string, depth int) string {
	var try []string
	if !relationSet {
		try = append(try, "a relation")
	}
	if dir == "both" {
		try = append(try, "direction out or in")
	}
	if depth > 1 {
		try = append(try, "a lower depth")
	}
	if len(try) == 0 {
		return "Call find_path or query_graph with narrower notes to look at a smaller part."
	}
	return "Narrow the walk with " + strings.Join(try, ", ") + "."
}

func neighborKind(k index.NodeKind) string {
	switch k {
	case index.NodeAttachment:
		return "attachment"
	case index.NodeGhost:
		return "unresolved"
	}
	return "note"
}

// neighborKey is the sort key of a neighbor: depth, then path, then kind. It is
// the order the index returns them in, so a cursor that holds the key of the
// last item served continues exactly after it.
type neighborKey struct {
	depth int
	path  string
	kind  int
}

func (k neighborKey) less(o neighborKey) bool {
	switch {
	case k.depth != o.depth:
		return k.depth < o.depth
	case k.path != o.path:
		return k.path < o.path
	}
	return k.kind < o.kind
}

// encode writes the key as "depth NUL kind NUL path". The path is last so a
// NUL inside it cannot confuse the split.
func (k neighborKey) encode() string {
	return strconv.Itoa(k.depth) + "\x00" + strconv.Itoa(k.kind) + "\x00" + k.path
}

func parseNeighborKey(s string) (neighborKey, bool) {
	parts := strings.SplitN(s, "\x00", 3)
	if len(parts) != 3 {
		return neighborKey{}, false
	}
	d, err1 := strconv.Atoi(parts[0])
	k, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || d < 0 || k < 0 {
		return neighborKey{}, false
	}
	return neighborKey{d, parts[2], k}, true
}

func registerGetNeighbors(s *server.MCPServer, v *vault.Vault) {
	newReadTool("get_neighbors",
		"List the notes that link to or from one note, nearest first. "+
			"path is the note, as a vault path or a note name. "+
			"direction is out (links the note makes), in (notes that link to it) or both (default). "+
			"depth is 1 by default (direct links) and 3 at most; depth 2 adds the neighbors of the neighbors. "+
			"relation limits the walk to links with that relation (links_to for plain links). "+
			"Returns at most 50 neighbors per call by default and 200 at most (limit), ordered by depth and then path. "+
			"Each neighbor has path, kind (note, attachment, or unresolved), depth, via (the note it was reached from), relations (every relation of the links between via and it) and forward (true when via links to it). "+
			"Attachments and unresolved targets are listed at depth 1 only. An unresolved entry is a link target that has no note yet: its path is the link name in lower case and example is the name as written; it cannot be used as path in any tool (create a note with that name first). "+
			"total counts all neighbors found; at most 10,000 are found (visit_capped says the walk stopped there; scan_capped says it stopped after examining its limit of links). "+
			"Paging: when next_cursor is present (has_more is true), call again with the same arguments and cursor set to next_cursor, unchanged. When next_cursor is absent you have every neighbor that can be reached. "+
			"truncated is true when the list is not complete for any reason: more pages exist, or visit_capped or scan_capped is true. A neighbor cut by a walk limit cannot be reached by paging: narrow the walk with relation, direction or a lower depth. "+
			"notes says in plain words anything that was cut, incomplete or may have changed between pages. "+
			"For a connected answer to a question use query_graph. For the route between two notes use find_path.",
		reqStrParam("path", "The note to start from: a vault-relative path or a note name."),
		enumParam("direction", "out follows links the note makes, in follows links to the note, both follows both.", "both", "out", "in", "both"),
		intParam("depth", "How many link hops to follow. 1 is the note's direct links.", neighborsDefaultDepth, 1, neighborsMaxDepth),
		strParam("relation", relationDesc),
		limitParam(neighborsDefaultLimit, neighborsMaxLimit),
		cursorParam(),
	).add(s, func(ctx context.Context, a *args) *mcp.CallToolResult {
		cur, err := a.Cursor()
		if err != nil {
			return errorResult(err.Error())
		}
		rel, err := index.ParseRelation(a.Str("relation"))
		if err != nil {
			return errorResult(err.Error())
		}
		dir := index.DirBoth
		switch a.Enum("direction") {
		case "out":
			dir = index.DirOut
		case "in":
			dir = index.DirIn
		}
		page, err := v.Neighbors(a.Str("path"), index.NeighborOptions{Direction: dir, Depth: a.Int("depth"), Relation: rel})
		if err != nil {
			return toolError(v, err)
		}
		gen := v.IndexGeneration()
		items := page.Items
		sort.SliceStable(items, func(i, j int) bool {
			return neighborKey{items[i].Depth, items[i].Path, int(items[i].Kind)}.less(neighborKey{items[j].Depth, items[j].Path, int(items[j].Kind)})
		})
		total := len(items)

		// Where this page starts: after the last key served, else at the
		// position the cursor holds (a key too long for a cursor).
		start := 0
		if cur.Set {
			switch {
			case cur.After != "":
				key, ok := parseNeighborKey(cur.After)
				if !ok {
					return errorResult(errCursorInvalid.Error())
				}
				start = sort.Search(total, func(i int) bool {
					return key.less(neighborKey{items[i].Depth, items[i].Path, int(items[i].Kind)})
				})
			default:
				start = min(cur.Off, total)
			}
		}
		end := min(start+a.Int("limit"), total)

		n := a.Notes()
		var c clipper
		out := make([]neighborItem, 0, end-start)
		for _, it := range items[start:end] {
			p, long := c.path(it.Path)
			via, viaLong := c.path(it.Via)
			ni := neighborItem{Path: p, PathTooLong: long, Kind: neighborKind(it.Kind), Depth: it.Depth,
				Via: via, ViaTooLong: viaLong, Forward: it.Forward, Relations: []string{}}
			rels := it.Relations
			if len(rels) > maxRelationsShown {
				rels, ni.RelationsTruncated = rels[:maxRelationsShown], true
			}
			for _, r := range rels {
				ni.Relations = append(ni.Relations, c.name(r))
			}
			out = append(out, ni)
		}
		c.addNotes(&n)
		out, dropped := fitItems(out, graphBodyBudget, func(it neighborItem) neighborItem {
			if len(it.Relations) > 1 {
				it.Relations, it.RelationsTruncated = it.Relations[:1], true
			}
			return it
		})
		end = start + len(out)
		var ghosts []vault.GhostRef
		var ghostAt []int
		for i, it := range items[start:end] {
			if it.Kind == index.NodeGhost {
				ghosts = append(ghosts, vault.GhostRef{From: it.Via, Key: it.Path})
				ghostAt = append(ghostAt, i)
			}
		}
		if len(ghosts) > 0 {
			for j, ex := range v.GhostSpellings(ghosts) {
				if ex != "" {
					out[ghostAt[j]].Example, _ = clipText(ex, maxNameBytes*2)
				}
			}
		}
		if dropped > 0 {
			n.Addf("%d neighbors were left out to keep the response under the size limit. The next page starts with them.", dropped)
		}
		more := end < total

		if cur.After == "" {
			n.noteIfChanged(cur, total, gen) // a position: entries may repeat or be skipped
		} else if cur.changed(total, gen) {
			// A key: the page continues exactly after the last neighbor served.
			n.Add("The vault changed since the previous page. This page continues after the last neighbor you received, so none repeats; a neighbor added or removed before that point is not shown. Repeat the first call without cursor for a fresh list.")
		}
		advice := walkAdvice(a.Str("relation") != "", a.Enum("direction"), a.Int("depth"))
		if page.VisitCapped {
			n.Addf("The walk stopped after %d neighbors, its limit, so the list is incomplete and total is a lower bound. The neighbors it did not reach cannot be reached by paging. %s", total, advice)
		}
		if page.ScanCapped {
			n.Addf("The walk examined its limit of links and stopped, so the list may miss neighbors and some relations, and paging cannot reach what it missed. %s", advice)
		}
		if total == 0 {
			switch {
			case a.Str("relation") != "":
				n.Addf("No neighbors found: the note has no links with relation %s in this direction. Call again without relation to see every link.", display(a.Str("relation")))
			default:
				n.Add("No neighbors found: the note has no links to or from other notes in this direction. Try direction both.")
			}
		} else if len(out) == 0 && cur.Set {
			n.Add("There are no neighbors after the cursor. The vault may have changed since the previous page; repeat the first call without cursor.")
		}

		next := ""
		if more {
			last := items[end-1]
			key := neighborKey{last.Depth, last.Path, int(last.Kind)}
			next = a.NextCursor(new(Notes), cursor{After: key.encode(), Off: end, Total: total, Gen: gen})
			if next == "" { // the key does not fit a cursor: continue by position
				next = a.NextCursor(&n, cursor{Off: end, Total: total, Gen: gen})
			}
			if next != "" {
				n.Add("Pass next_cursor as cursor, with the same other arguments, to get the next neighbors.")
			}
		}
		rname := ""
		if rel.String() != "" {
			rname = rel.String()
		}
		return jsonResult(neighborsResponse{
			Path: page.Path, Direction: a.Enum("direction"), Depth: a.Int("depth"), Relation: rname,
			Total: total, Returned: len(out), Limit: a.Int("limit"),
			VisitCapped: page.VisitCapped, ScanCapped: page.ScanCapped,
			Neighbors: out, Truncated: more || page.VisitCapped || page.ScanCapped,
			HasMore: next != "", NextCursor: next, Notes: n,
		})
	})
}

// ---------------------------------------------------------------------------
// find_path

type pathStepJSON struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Relation string `json:"relation"`
	Forward  bool   `json:"forward"`
}

type findPathResponse struct {
	From    string         `json:"from"`
	To      string         `json:"to"`
	Found   bool           `json:"found"`
	Length  int            `json:"length"`
	Path    []string       `json:"path"`
	Steps   []pathStepJSON `json:"steps"`
	Reason  string         `json:"reason,omitempty"`
	Visited int            `json:"visited"`
	Scanned int            `json:"scanned"`
	Notes   Notes          `json:"notes"`
}

func registerFindPath(s *server.MCPServer, v *vault.Vault) {
	newReadTool("find_path",
		"Find the shortest chain of links between two notes. "+
			"from and to are notes, as vault paths or note names. "+
			"direction is any (default: links are followed both ways) or out (only links from from, forwards). There is no incoming-only mode: to follow links backwards, swap from and to and use direction out. "+
			"relation limits the search to links with that relation (links_to for plain links). "+
			"max_depth is the most hops to try: 6 by default and 10 at most. "+
			"Returns found, length (hops), path (the notes in order, from first), steps (each with from, to, relation and forward: true when from links to to, false when the link was followed backwards) and visited (notes examined). "+
			"One path is returned: the first, in path order, among the shortest. "+
			"When found is false, reason is no_path_within_depth, disconnected or search_limit_reached, and notes says what it means and what to try next. "+
			"An endpoint that is unknown, ambiguous, an unresolved link target or an attachment is an error that says whether from or to is wrong. "+
			"To list all the links around one note use get_neighbors. For a connected answer to a question use query_graph.",
		reqStrParam("from", "The note to start from: a vault-relative path or a note name."),
		reqStrParam("to", "The note to reach: a vault-relative path or a note name."),
		enumParam("direction", "any follows links both ways; out follows only links from from, forwards.", "any", "any", "out"),
		strParam("relation", relationDesc),
		intParam("max_depth", "Most hops to try.", pathDefaultDepth, 1, pathMaxDepth),
	).add(s, func(ctx context.Context, a *args) *mcp.CallToolResult {
		rel, err := index.ParseRelation(a.Str("relation"))
		if err != nil {
			return errorResult(err.Error())
		}
		directed := a.Enum("direction") == "out"
		page, err := v.ShortestPath(a.Str("from"), a.Str("to"), index.PathOptions{Directed: directed, Relation: rel, MaxDepth: a.Int("max_depth")})
		if err != nil {
			return toolError(v, err)
		}
		n := a.Notes()
		var c clipper
		resp := findPathResponse{
			Found: page.Found, Reason: page.Reason, Visited: page.Visited, Scanned: page.Scanned,
			Path: []string{}, Steps: []pathStepJSON{},
		}
		resp.From, _ = c.path(page.From)
		resp.To, _ = c.path(page.To)
		if page.Found {
			resp.Path = append(resp.Path, resp.From)
			for _, st := range page.Steps {
				f, _ := c.path(st.From)
				t, _ := c.path(st.To)
				resp.Steps = append(resp.Steps, pathStepJSON{From: f, To: t, Relation: c.name(st.Relation), Forward: st.Forward})
				resp.Path = append(resp.Path, t)
			}
			resp.Length = len(resp.Steps)
			if resp.Length == 0 {
				n.Add("from and to are the same note, so the path has no steps.")
			}
		} else {
			n.Add(pathReasonNote(page.Reason, page.Visited, a.Int("max_depth"), directed, a.Str("relation") != ""))
		}
		c.addNotes(&n)
		resp.Notes = n
		return jsonResult(resp)
	})
}

// pathReasonNote says what a reason means and what to try next, and never
// suggests raising a limit that does not help or is already at its maximum.
func pathReasonNote(reason string, visited, maxDepth int, directed, hasRelation bool) string {
	var try []string
	switch reason {
	case index.ReasonNoPathWithinDepth:
		msg := fmt.Sprintf("No path of up to %d hops was found, but notes farther away were not searched, so a longer path may exist.", maxDepth)
		if maxDepth < pathMaxDepth {
			try = append(try, fmt.Sprintf("raise max_depth (at most %d)", pathMaxDepth))
		} else {
			msg = fmt.Sprintf("No path of up to %d hops, the longest allowed, was found, but notes farther away were not searched.", maxDepth)
		}
		if directed {
			try = append(try, "use direction any, which also follows links backwards")
		}
		if hasRelation {
			try = append(try, "leave relation empty")
		}
		try = append(try, "call query_graph with both notes as seeds to see what connects them")
		return msg + " Try: " + strings.Join(try, "; ") + "."
	case index.ReasonDisconnected:
		msg := "The search reached every note it could and none leads to the target, so no path exists"
		switch {
		case directed && hasRelation:
			msg += " that follows links forwards with this relation"
			try = append(try, "use direction any", "leave relation empty")
		case directed:
			msg += " that follows links forwards"
			try = append(try, "use direction any, which also follows links backwards")
		case hasRelation:
			msg += " with this relation"
			try = append(try, "leave relation empty")
		}
		msg += ". Raising max_depth will not help."
		if len(try) > 0 {
			msg += " Try: " + strings.Join(try, "; ") + "."
		} else {
			msg += " The two notes are in separate parts of the vault; link them, or check the names with search_notes."
		}
		return msg
	case index.ReasonSearchLimit:
		if !hasRelation {
			try = append(try, "set relation to follow only one kind of link")
		}
		if !directed {
			try = append(try, "use direction out")
		}
		try = append(try, "call find_path between notes that are closer to each other")
		return fmt.Sprintf("The search stopped at its limit on notes and links examined (%d notes visited) before it found a path or ran out of notes, so it is not known whether a path exists: the two notes are too far apart, or the graph around them too dense, to search. Raising or lowering max_depth will not help. Try: %s.", visited, strings.Join(try, "; "))
	}
	return "No path was found."
}
