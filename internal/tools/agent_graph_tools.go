package tools

import (
	"bytes"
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
	// queryWireMargin is kept free below HardCapBytes for the note that says
	// notes were left out to fit the size limit.
	queryWireMargin = 1024
	// minNotesBudget is the smallest max_tokens that still carries the notes
	// about the call's arguments.
	minNotesBudget = 600
)

const relationDesc = "Only follow links with this relation. Plain links are spelled links_to; a typed link uses the name from the frontmatter relations key, for example supersedes. An unknown name returns an error that lists the relations this vault uses. Leave empty to follow every link."

// ---------------------------------------------------------------------------
// query_graph

func registerQueryGraph(s *server.MCPServer, v *vault.Vault) {
	params := []param{
		strParam("query", "Words to search for. The 5 best matching notes become the start notes (seeds). Up to 16 distinct words and 512 bytes are used; punctuation separates words. Leave empty when you pass seeds."),
		listParam("seeds", "Start notes: vault paths or note names, at most 20 (the first 20 are used). When given, they replace the search for choosing start notes, and the filters below are ignored.", vault.MaxQuerySeeds).truncating(),
	}
	params = append(params, filterParams("folder", "project", "type", "tags")...)
	params = append(params,
		intParam("depth", "How many link hops to follow from the start notes. 1 is direct links only.", vault.DefaultQueryDepth, 1, vault.MaxQueryDepth),
		strParam("relation", relationDesc),
		boolParam("include_tags", "Also hop between notes that share a tag held by at most 25 notes. Off by default: only links are followed.", false),
		intParam("max_tokens", "Size budget of the response, in estimated tokens (about 4 ASCII bytes each). The response stays within it.", vault.DefaultQueryTokens, vault.MinQueryTokens, vault.MaxQueryTokens),
		intParam("fanout", "Most neighbors followed from each note, chosen by query score, then by number of links in, then by path.", vault.DefaultQueryFanOut, 1, vault.MaxQueryFanOut),
	)

	newReadTool("query_graph",
		"Answer a question with a connected set of notes in one call. "+
			"It picks start notes (seeds), follows links in both directions, and returns the notes it reached, best first, trimmed to a token budget. "+
			"Give query (words to search for: the 5 best matching notes are the seeds) or seeds (note paths or names, at most 20). "+
			"When both are given, seeds are the start notes and query only ranks their neighbors and picks each seed's snippet. "+
			"Only links are followed unless include_tags is true. "+
			"Limits: depth 2 by default and 3 at most; fanout (neighbors followed per note) 20 by default and 50 at most; max_tokens 2,000 by default and 8,000 at most (100 at least); at most 2,000 notes are visited. "+
			"Each node has path, title, depth (hops from a seed), score, why (one sentence that says why the note is in the answer), via (the note it was reached from), relation (links_to for a plain link), snippet, more (neighbors left out by fanout) and tags. "+
			"edges lists the links between returned notes. "+
			"seed_problems lists seeds that were not used and why: not_found, ambiguous (candidates lists the matches), unresolved_link_target, attachment, duplicate, invalid, empty or too_long. "+
			"estimated_tokens is the cost of the whole response and never passes max_tokens. "+
			"truncated is true when anything was left out. notes says in plain words what was cut and what to do next. "+
			"There is no cursor: to see more, raise max_tokens, lower depth, pass narrower seeds, or call get_neighbors on one path. "+
			"Under max_tokens 600, notes about your arguments (clamped values, ignored parameters) are left out to leave room for the answer. "+
			"For ranked keyword results use search_notes. To list the links of one note use get_neighbors. For the route between two notes use find_path.",
		params...,
	).add(s, func(ctx context.Context, a *args) *mcp.CallToolResult {
		query, seeds := a.Str("query"), a.List("seeds")
		if strings.TrimSpace(query) == "" && len(seeds) == 0 {
			return errorResult("Give query (words to search for) or seeds (note paths or names) to start from.")
		}
		f := a.Filter()
		budget := a.Int("max_tokens")

		// Notes the call already knows it will have, most important first.
		// They are inside the response, so the budget pays for them: the vault
		// gets the budget minus their cost.
		var extras []string
		extras = append(extras, notesText(a.Notes())...)
		if len(seeds) > 0 && !filterEmpty(f) {
			extras = append(extras, "The folder, project, type and tags filters only choose start notes from a query, so they were ignored because seeds were given.")
		}
		if _, qi := search.ParseQuery(query, false); qi.Dropped > 0 || qi.Truncated {
			if qi.Dropped > 0 {
				extras = append(extras, fmt.Sprintf("The query has %d more distinct words than the %d that are used. The extra words were ignored. Use fewer, more specific words.", qi.Dropped, search.MaxQueryTerms))
			}
			if qi.Truncated {
				extras = append(extras, fmt.Sprintf("The query is longer than %d bytes, so its end was ignored. Shorten it.", search.MaxQueryBytes))
			}
		}
		kept, reserve := reserveNotes(extras, budget)

		res, err := v.QueryGraph(ctx, vault.GraphQueryRequest{
			Query: query, Seeds: seeds, Filter: f,
			Depth: a.Int("depth"), FanOut: a.Int("fanout"), MaxTokens: budget - reserve,
			Relation: a.Str("relation"), IncludeTags: a.Bool("include_tags"),
		})
		if err != nil {
			return queryGraphError(v, err)
		}
		if reserve > 0 {
			restoreBudgetNotes(res.Notes, budget-reserve, budget)
		}
		res.MaxTokens = budget

		// The tool's notes go first, then the vault's.
		res.Notes = append(append([]string(nil), kept...), res.Notes...)
		// A note that depends on the result is added only when it fits.
		for _, late := range lateQueryNotes(res) {
			try := res
			try.Notes = append(append([]string(nil), res.Notes...), late)
			if _, est := measureQueryResult(&try); est <= budget {
				res = try
			}
		}
		// Argument notes that no longer fit are dropped, last first.
		for len(kept) > 0 {
			if _, est := measureQueryResult(&res); est <= budget {
				break
			}
			kept = kept[:len(kept)-1]
			res.Notes = append(append([]string(nil), kept...), res.Notes[len(kept)+1:]...)
		}

		text := fitQueryToWire(&res, budget)
		return mcp.NewToolResultText(text)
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

// compactString is s as compact JSON text, without HTML escaping: the form
// the vault's canonical encoding writes it in.
func compactString(s string) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return strings.TrimRight(b.String(), "\n")
}

// reserveNotes picks the notes that can be added to the response and says how
// many tokens they cost, with a little room for the digits of the numbers that
// change and for the notes key. They may take at most an eighth of the budget,
// and none are kept under minNotesBudget: a budget that small barely holds the
// first seed, and notes must never push it out.
func reserveNotes(notes []string, budget int) (kept []string, reserve int) {
	const slack = 8
	if budget < minNotesBudget {
		return nil, 0
	}
	cost := 0
	for _, n := range notes {
		c := search.EstimateTokens(compactString(n)) + 1
		if (cost+c) > budget/8 || budget-(cost+c+slack) < vault.MinQueryTokens {
			continue
		}
		kept = append(kept, n)
		cost += c
	}
	if len(kept) == 0 {
		return nil, 0
	}
	return kept, cost + slack
}

// restoreBudgetNotes puts the caller's max_tokens back into the vault's
// "did not fit" note, which was written for the smaller budget the vault was
// given. The wording is the vault's; a test pins it.
func restoreBudgetNotes(notes []string, reduced, orig int) {
	for i, n := range notes {
		var cut, at int
		if c, _ := fmt.Sscanf(n, "%d reached notes did not fit max_tokens %d", &cut, &at); c != 2 || at != reduced {
			continue
		}
		if orig < vault.MaxQueryTokens {
			notes[i] = fmt.Sprintf("%d reached notes did not fit max_tokens %d: raise max_tokens (at most %d), lower depth, pass narrower seeds, or call get_neighbors on one path", cut, orig, vault.MaxQueryTokens)
		} else {
			notes[i] = fmt.Sprintf("%d reached notes did not fit max_tokens %d, its maximum: lower depth, pass narrower seeds, or call get_neighbors on one path", cut, orig)
		}
	}
}

// measureQueryResult sets EstimatedTokens to the estimate of the canonical
// encoding (a fixed point, since the number is part of the text) and returns
// that text and the estimate.
func measureQueryResult(res *vault.GraphQueryResult) (string, int) {
	encode := func() (string, int) {
		b, err := res.CompactJSON()
		if err != nil {
			return "", 0
		}
		return string(b), search.EstimateTokens(string(b))
	}
	for i := 0; i < 8; i++ {
		text, t := encode()
		if res.EstimatedTokens == t {
			return text, t
		}
		res.EstimatedTokens = t
	}
	// The number flips between two values that round differently: state the
	// larger, which is then at least the real estimate.
	_, t := encode()
	res.EstimatedTokens = max(res.EstimatedTokens, t)
	return encode()
}

// seedReasonHelp says in a sentence what to do about each seed_problems reason.
var seedReasonHelp = map[string]string{
	"not_found":              "no note has that name or path (search_notes finds notes)",
	"ambiguous":              "the name matches several notes: pass one of its candidates",
	"unresolved_link_target": "notes link to that name but no note has it",
	"attachment":             "it is an attachment, not a note",
	"duplicate":              "it repeats a seed that was already used",
	"invalid":                "it is not a valid path (see its message)",
	"empty":                  "it was empty",
	"too_long":               "it is longer than 512 bytes",
}

// lateQueryNotes are the notes that depend on the result. Each is added only
// if it fits the budget.
func lateQueryNotes(res vault.GraphQueryResult) []string {
	var out []string
	if len(res.SeedProblems) > 0 {
		seen := map[string]bool{}
		var parts []string
		for _, p := range res.SeedProblems {
			if help, ok := seedReasonHelp[p.Reason]; ok && !seen[p.Reason] {
				seen[p.Reason] = true
				parts = append(parts, p.Reason+": "+help)
			}
		}
		sort.Strings(parts)
		out = append(out, fmt.Sprintf("%d of the seeds were not used (see seed_problems). %s.", len(res.SeedProblems), strings.Join(parts, "; ")))
	}
	if res.SeedsIgnored > 0 {
		out = append(out, fmt.Sprintf("Only the first %d seeds were used; %d were ignored. Call again with the others.", vault.MaxQuerySeeds, res.SeedsIgnored))
	}
	return out
}

// fitQueryToWire returns the canonical text of res. When that text would pass
// the size limit on the wire (a note full of characters that JSON escapes
// costs up to six bytes each), or the budget, it drops the last nodes, with
// their edges, until it fits, and says so. It always keeps the first node.
func fitQueryToWire(res *vault.GraphQueryResult, budget int) string {
	base := append([]string(nil), res.Notes...)
	dropped := 0
	for {
		res.Notes = base
		if dropped > 0 {
			res.Notes = append(append([]string(nil), base...), fmt.Sprintf("%d more notes were left out to keep the response within max_tokens and its size limit. Lower depth, pass narrower seeds, or call get_neighbors on one path.", dropped))
		}
		text, est := measureQueryResult(res)
		if (est <= budget && wireSize(mcp.NewToolResultText(text)) <= HardCapBytes-queryWireMargin) || len(res.Nodes) <= 1 {
			return text
		}
		last := res.Nodes[len(res.Nodes)-1].Path
		res.Nodes = res.Nodes[:len(res.Nodes)-1]
		in := make(map[string]bool, len(res.Nodes))
		for _, n := range res.Nodes {
			in[n.Path] = true
		}
		edges := res.Edges[:0:0]
		for _, e := range res.Edges {
			if in[e.From] && in[e.To] {
				edges = append(edges, e)
			}
		}
		res.Edges = edges
		seeds := res.Seeds[:0:0]
		for _, p := range res.Seeds {
			if p != last {
				seeds = append(seeds, p)
			}
		}
		res.Seeds = seeds
		res.OmittedNodes++
		res.Truncated = true
		dropped++
	}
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

func seedProblemText(p vault.SeedProblem) string {
	who := "A seed"
	if p.Seed != "" {
		who = "Seed " + display(p.Seed)
	}
	switch p.Reason {
	case "not_found":
		return who + " matches no note. Find the note with search_notes."
	case "ambiguous":
		return who + " matches several notes: " + display(strings.Join(p.Candidates, ", ")) + ". Pass one of these paths."
	case "unresolved_link_target":
		return who + " is linked from notes but no note has that name."
	case "attachment":
		return who + " is an attachment, not a note."
	case "duplicate":
		return who + " repeats a seed that was already used."
	case "invalid":
		return who + " is not valid: " + display(p.Message) + "."
	case "empty":
		return "A seed was empty."
	case "too_long":
		return who + " is longer than 512 bytes."
	}
	return who + " was not used."
}

// ---------------------------------------------------------------------------
// get_neighbors

type neighborItem struct {
	Path               string   `json:"path"`
	PathTooLong        bool     `json:"path_too_long,omitempty"`
	Kind               string   `json:"kind"`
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
	NextCursor  string         `json:"next_cursor,omitempty"`
	Notes       Notes          `json:"notes"`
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
			"Each neighbor has path, kind (note, attachment, or unresolved for a link target that has no note), depth, via (the note it was reached from), relations (every relation of the links between via and it) and forward (true when via links to it). "+
			"Attachments and unresolved targets are listed at depth 1 only. "+
			"total counts all neighbors found; at most 10,000 are found (visit_capped says the walk stopped there). "+
			"Paging: when truncated is true, call again with the same arguments and cursor set to next_cursor, unchanged. next_cursor is present only when more neighbors exist. "+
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
		if dropped > 0 {
			n.Addf("%d neighbors were left out to keep the response under the size limit. The next page starts with them.", dropped)
		}
		more := end < total

		n.noteIfChanged(cur, total, gen)
		if page.VisitCapped {
			n.Addf("The walk stopped after %d neighbors, its limit, so the list is incomplete and total is a lower bound. Use a relation, lower depth or direction out or in to see a smaller set.", total)
		}
		if page.ScanCapped {
			n.Add("The walk examined its limit of links and stopped, so the list may miss neighbors and some relations. Use a relation, lower depth or direction out or in to see a smaller set.")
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
			NextCursor: next, Notes: n,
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
			"direction is any (default: links are followed both ways) or out (only links from from, forwards). "+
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
		try = append(try, "set relation to follow only one kind of link")
		if !directed {
			try = append(try, "use direction out")
		}
		if maxDepth > 1 {
			try = append(try, "lower max_depth")
		}
		try = append(try, "start from a note that is less connected")
		return fmt.Sprintf("The search stopped at its limit on notes and links examined (%d notes visited) before it found a path or ran out of notes, so it is not known whether a path exists. Raising max_depth will not help. Try: %s.", visited, strings.Join(try, "; "))
	}
	return "No path was found."
}
