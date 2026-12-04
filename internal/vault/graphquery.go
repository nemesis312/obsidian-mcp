package vault

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
	"github.com/nemesis312/obsidian-mcp/v2/internal/links"
	"github.com/nemesis312/obsidian-mcp/v2/internal/search"
)

// Bounds of QueryGraph (plan: query_graph: max_tokens 2,000 / 8,000, depth
// 2 / 3, fanout 20 / 50, seeds 20). An argument above its cap is clamped and
// the result says so in Notes; a negative one is an error.
const (
	DefaultQueryDepth  = 2
	MaxQueryDepth      = 3
	DefaultQueryFanOut = 20
	MaxQueryFanOut     = 50
	DefaultQueryTokens = 2000
	MaxQueryTokens     = 8000
	// MinQueryTokens is the smallest budget: below it a single seed rarely
	// fits and the answer would be only the always-returned first seed.
	MinQueryTokens = 100
	// MaxQuerySeeds is how many caller seeds are used; the rest are ignored
	// (QueryGraphResult.SeedsIgnored).
	MaxQuerySeeds = 20
	// QuerySearchSeeds is how many top search hits seed a query.
	QuerySearchSeeds = 5
	// queryVisit is the node cap of one expansion.
	queryVisit = 2000
	// queryScoreDepth is how many search hits score the neighbors.
	queryScoreDepth = 200
	// maxSeedBytes bounds one caller seed. It is the longest path a tool
	// returns (1,024 bytes), so every path the tools hand out can be a seed;
	// a longer seed is a too_long problem of that seed only.
	maxSeedBytes = 1024
	// queryEdgeScan is how many outgoing links the completion of the edge list
	// may examine, and queryMaxEdges the most edges a result lists.
	queryEdgeScan = 100_000
	queryMaxEdges = 10_000
	// queryWireMargin is kept free below the caller's size limit.
	queryWireMargin = 256
	// maxProblemCandidates bounds the candidates listed for an ambiguous seed.
	maxProblemCandidates = 5
	maxQueryTags         = 8
)

// GraphQueryRequest is one query_graph call. Seeds are names or paths of
// notes; with no Seeds the top QuerySearchSeeds notes of a search for Query
// are the seeds, and Filter applies to that search. With both, Seeds win:
// Query then scores the neighbors and gives each seed its matching passage as
// snippet. Zero Depth, FanOut and MaxTokens take their defaults. Relation
// limits the walk to one relation ("links_to" for plain links).
type GraphQueryRequest struct {
	Query string
	Seeds []string
	// TooLongSeeds are the positions, in the caller's seed list, of seeds the
	// caller dropped because they were longer than maxSeedBytes (the text is
	// not kept). Seeds holds the others in order, so the caller's list is Seeds
	// with a hole at each of these positions, counted from 0 and ascending.
	// Each one is a too_long problem of that seed only; the other seeds run.
	TooLongSeeds []int
	Filter       index.Filter
	Depth        int
	FanOut       int
	MaxTokens    int
	Relation     string
	IncludeTags  bool
	// ExtraNotes are notes about the call's arguments that the caller already
	// knows (unknown or misspelt parameters, clamped values, ignored filters,
	// cut seeds). They are always returned, first in Notes, and the token budget
	// pays for them before any node: when the budget cannot hold them and the
	// first seed, they still win (see GraphQueryResult.OverBudget).
	ExtraNotes []string
	// Fits, when set, is asked whether the canonical encoding of the finished
	// result is small enough for the caller's transport. While it says no the
	// last node is dropped (with its edges and its seed entry), and the notes
	// and counts are made again from what is left.
	Fits func(encoded []byte) bool
}

// SeedProblem says why a caller's seed was not used. Reason is one of
// "not_found", "unresolved_link_target" (the name is a link target no note
// satisfies), "attachment", "ambiguous" (Candidates lists up to a few of its
// matches), "duplicate" (Candidates holds the note it repeats), "empty",
// "too_long" or "invalid" (Message says why, e.g. an absolute path, which is
// not echoed). There are no spelling suggestions: a list of thousands of bad
// names must not cost thousands of searches. Seed is cut and escaped.
type SeedProblem struct {
	Seed       string   `json:"seed"`
	Reason     string   `json:"reason"`
	Message    string   `json:"message,omitempty"`
	Candidates []string `json:"candidates,omitempty"`
}

// NoSeedsError is returned when none of the caller's seeds names a note.
type NoSeedsError struct{ Problems []SeedProblem }

func (e *NoSeedsError) Error() string {
	var parts []string
	for i, p := range e.Problems {
		if i == 3 {
			parts = append(parts, fmt.Sprintf("… (%d more)", len(e.Problems)-3))
			break
		}
		parts = append(parts, fmt.Sprintf("%s is %s", quoted(p.Seed), strings.ReplaceAll(p.Reason, "_", " ")))
	}
	return "none of the seeds names a note: " + strings.Join(parts, "; ") + "; pass note paths or exact names"
}

// QueryNode is a note of the answer. Why is one plain sentence with an
// explicit subject (see whyReached). Depth is the hops from a seed (0 for a
// seed), Via the note it was reached from and Relation the relation of that
// link (links_to for a plain one; empty for a seed and for a shared-tag hop).
// Snippet holds text from the note: for a seed and a query, the matching
// passage; for others, the summary. More counts the neighbors left out by the
// fan-out cap. Partial says the note is indexed in part. Score has two
// decimals.
type QueryNode struct {
	Path     string   `json:"path"`
	Title    string   `json:"title,omitempty"`
	Why      string   `json:"why"`
	Via      string   `json:"via,omitempty"`
	Relation string   `json:"relation,omitempty"`
	Snippet  string   `json:"snippet,omitempty"`
	Depth    int      `json:"depth"`
	Score    float64  `json:"score"`
	More     int      `json:"more,omitempty"`
	Tags     []string `json:"tags,omitempty"`
	Partial  bool     `json:"partial,omitempty"`
}

// QueryEdge is a link between two returned notes.
type QueryEdge struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Relation string `json:"relation"`
}

// GraphQueryResult is the answer. Seeds are the seeds among the returned
// Nodes (a seed the budget cut counts in OmittedNodes). Nodes are ordered seeds first (the caller's
// seeds in the caller's order, or the search seeds by score), then by depth,
// score and path. Edges are every link between two returned notes (the
// relation filter applies): the links the expansion followed, plus the links
// among the returned notes that it did not examine (between two notes of the
// last depth, say), read from the index's outgoing lists. When ScanCapped is
// true the list may miss some.
//
// What was left out is never silent:
//   - OmittedNodes: reached notes the token budget cut (Truncated).
//   - Nodes' More: neighbors of returned notes left out by FanOut (Truncated).
//   - VisitCapped / ScanCapped: the expansion hit its node or edge-scan
//     ceiling (Truncated).
//   - SeedsIgnored: caller seeds past MaxQuerySeeds.
//   - SeedProblems: seeds that named no note, or repeated one.
//   - DroppedTerms / QueryTruncated: the query was cut (see SearchPage).
//   - PartialDocs: notes of the vault indexed in part, and Partial on nodes.
//
// The budget is honest. EstimatedTokens is search.EstimateTokens of
// CompactJSON(), the canonical encoding of the whole result, and it is at most
// MaxTokens, with one bounded exception: the notes about the call's arguments
// (ExtraNotes) and the path of the first seed are always returned. When the
// budget cannot hold them the first seed comes back as its path alone (a fixed
// small form), OverBudget is true and a note says what max_tokens to send. A tool
// that serialises the result with CompactJSON sends exactly what was budgeted;
// any other encoding (indented, other key names, extra fields) costs more.
// The keys of zero counts and false flags are omitted.
type GraphQueryResult struct {
	Seeds        []string      `json:"seeds"`
	SeedProblems []SeedProblem `json:"seed_problems,omitempty"`
	Nodes        []QueryNode   `json:"nodes"`
	Edges        []QueryEdge   `json:"edges"`

	Visited         int  `json:"visited"`
	EstimatedTokens int  `json:"estimated_tokens"`
	OmittedNodes    int  `json:"omitted_nodes"`
	Truncated       bool `json:"truncated"`

	// Depth, FanOut and MaxTokens are the values used after defaults and caps.
	Depth     int `json:"depth"`
	FanOut    int `json:"fanout"`
	MaxTokens int `json:"max_tokens"`

	VisitCapped  bool `json:"visit_capped,omitempty"`
	ScanCapped   bool `json:"scan_capped,omitempty"`
	Scanned      int  `json:"scanned,omitempty"`
	SeedsIgnored int  `json:"seeds_ignored,omitempty"`
	// OverBudget is true only when EstimatedTokens is above MaxTokens: the
	// notes about the arguments and the path of the first seed are always
	// returned, so a budget too small for them is passed, and a note says what
	// to send instead.
	OverBudget bool `json:"over_budget,omitempty"`

	// QueryTotal is how many notes the query matched (0 with no query).
	QueryTotal     int  `json:"query_total,omitempty"`
	DroppedTerms   int  `json:"dropped_terms,omitempty"`
	QueryTruncated bool `json:"query_truncated,omitempty"`
	PartialDocs    int  `json:"partial_docs,omitempty"`

	// Notes are sentences for the agent: clamps and hints for the next call.
	// Always sent, empty or not.
	Notes []string `json:"notes"`
}

// CompactJSON is the canonical encoding of the result: compact, with no HTML
// escaping, no trailing newline. The token budget is measured on it.
func (r GraphQueryResult) CompactJSON() ([]byte, error) { return compactJSON(r) }

func compactJSON(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(b.Bytes(), "\n"), nil
}

// tokensOf is the estimated cost of v's canonical encoding.
func tokensOf(v any) int {
	b, err := compactJSON(v)
	if err != nil {
		return 0
	}
	return search.EstimateTokens(string(b))
}

// QueryGraph answers a question with a connected, budgeted set of notes: it
// seeds, expands over links both ways (and over shared tags when asked),
// and fills the token budget in order, saying why each note is there. It
// refreshes once. It reads a note head only for a seed, when there is a query
// and the seed still fits the budget (at most MaxQuerySeeds reads of
// SnippetHeadBytes, MaxSnippetBytes in all); every other note costs no read.
// The "first seed always returned" rule means the caller's first valid seed
// (or the best search hit).
func (v *Vault) QueryGraph(ctx context.Context, r GraphQueryRequest) (GraphQueryResult, error) {
	if err := ctx.Err(); err != nil {
		return GraphQueryResult{}, err
	}
	var res GraphQueryResult
	for _, n := range r.ExtraNotes {
		if strings.TrimSpace(n) != "" {
			res.Notes = append(res.Notes, n)
		}
	}
	var err error
	if res.Depth, err = capArg("depth", r.Depth, DefaultQueryDepth, MaxQueryDepth, &res.Notes); err != nil {
		return GraphQueryResult{}, err
	}
	if res.FanOut, err = capArg("fanout", r.FanOut, DefaultQueryFanOut, MaxQueryFanOut, &res.Notes); err != nil {
		return GraphQueryResult{}, err
	}
	if res.MaxTokens, err = capArg("max_tokens", r.MaxTokens, DefaultQueryTokens, MaxQueryTokens, &res.Notes); err != nil {
		return GraphQueryResult{}, err
	}
	if res.MaxTokens < MinQueryTokens {
		res.Notes = append(res.Notes, fmt.Sprintf("max_tokens raised to %d, the smallest budget", MinQueryTokens))
		res.MaxTokens = MinQueryTokens
	}
	scope, err := scopeOf(r.Filter)
	if err != nil {
		return GraphQueryResult{}, err
	}
	rel, err := relationOf(r.Relation)
	if err != nil {
		return GraphQueryResult{}, err
	}
	q, qinfo := search.ParseQuery(r.Query, false)
	if len(q.Terms) == 0 && strings.TrimSpace(r.Query) != "" {
		return GraphQueryResult{}, argErrorf("the query has no searchable words: use letters or digits, at least 2 characters (1 for CJK)")
	}
	if len(q.Terms) == 0 && len(r.Seeds) == 0 && len(r.TooLongSeeds) == 0 {
		return GraphQueryResult{}, argErrorf("give a query or seeds")
	}

	ix, err := v.freshIndex()
	if err != nil {
		return GraphQueryResult{}, err
	}
	if err := checkRelation(ix, rel); err != nil {
		return GraphQueryResult{}, err
	}
	res.PartialDocs = ix.SearchStats().PartialDocs
	res.DroppedTerms, res.QueryTruncated = qinfo.Dropped, qinfo.Truncated

	// Seeds.
	type seedInfo struct {
		score  float64
		fields []string
		search bool
	}
	info := map[string]seedInfo{}
	var seeds []index.Seed
	var callerOrder []string
	var scores map[string]float64
	explicit := len(r.Seeds) > 0 || len(r.TooLongSeeds) > 0
	if len(q.Terms) > 0 {
		sc := scope
		if explicit {
			sc = index.Scope{} // the filter picks seeds; it does not shrink the scoring
		}
		sr := ix.Search(index.SearchOptions{Query: r.Query, Scope: sc, Limit: queryScoreDepth})
		res.QueryTotal = sr.Total
		scores = make(map[string]float64, len(sr.Hits))
		for i, h := range sr.Hits {
			scores[h.Path] = h.Score
			if !explicit && i < QuerySearchSeeds {
				seeds = append(seeds, index.Seed{Path: h.Path, Score: h.Score})
				info[h.Path] = seedInfo{score: h.Score, fields: h.Fields, search: true}
			}
		}
		switch {
		case !explicit && len(sr.Hits) == 0:
			res.Notes = append(res.Notes, "no note matches the query; try other word forms (there is no stemming), fewer words or another filter")
		case explicit && sr.Total == 0:
			res.Notes = append(res.Notes, "the query matched no note, so it scored none of the neighbors: they are ranked by links only")
		}
		if sr.PagingLimited {
			res.Notes = append(res.Notes, "the query matches more notes than can be ranked; narrow it")
		}
	}
	if explicit {
		total := len(r.Seeds) + len(r.TooLongSeeds)
		slots := total
		if slots > MaxQuerySeeds {
			res.SeedsIgnored = slots - MaxQuerySeeds
			slots = MaxQuerySeeds
			res.Notes = append(res.Notes, fmt.Sprintf("only the first %d seeds were used; %d ignored", MaxQuerySeeds, res.SeedsIgnored))
		}
		seen := map[string]bool{}
		si, li := 0, 0
		for k := 0; k < slots; k++ {
			if li < len(r.TooLongSeeds) && (r.TooLongSeeds[li] <= k || si >= len(r.Seeds)) {
				li++
				res.SeedProblems = append(res.SeedProblems, SeedProblem{Reason: "too_long"})
				continue
			}
			s := r.Seeds[si]
			si++
			t := strings.TrimSpace(s)
			switch {
			case t == "":
				res.SeedProblems = append(res.SeedProblems, SeedProblem{Reason: "empty"})
				continue
			case len(t) > maxSeedBytes:
				res.SeedProblems = append(res.SeedProblems, SeedProblem{Seed: errText(t), Reason: "too_long"})
				continue
			}
			if _, err := v.relArg(t); err != nil {
				p := SeedProblem{Seed: errText(t), Reason: "invalid", Message: err.Error()}
				if errors.Is(err, ErrAbsolutePath) {
					p.Seed = "" // never echo an absolute path
				}
				res.SeedProblems = append(res.SeedProblems, p)
				continue
			}
			p, ok, prob := seedOf(ix, ix.Address(t), t)
			if !ok {
				res.SeedProblems = append(res.SeedProblems, prob)
				continue
			}
			if seen[p] {
				res.SeedProblems = append(res.SeedProblems, SeedProblem{Seed: errText(t), Reason: "duplicate", Candidates: []string{p}})
				continue
			}
			seen[p] = true
			callerOrder = append(callerOrder, p)
			seeds = append(seeds, index.Seed{Path: p, Score: 1})
			info[p] = seedInfo{score: 1}
		}
		if len(seeds) == 0 {
			return GraphQueryResult{}, &NoSeedsError{Problems: res.SeedProblems}
		}
	}

	if len(seeds) == 0 {
		// A query that matched nothing: an empty, explained answer.
		res.Seeds, res.Nodes, res.Edges = []string{}, []QueryNode{}, []QueryEdge{}
		finishQuery(&res, nil, nil, nil, queryCtx{relation: rel.String() != "", fits: r.Fits})
		return res, nil
	}

	ex := ix.Expand(seeds, index.ExpandOptions{
		Direction: index.DirBoth, Depth: res.Depth, FanOut: res.FanOut, MaxVisit: queryVisit,
		Relation: rel, IncludeTags: r.IncludeTags, Scores: scores,
	})
	res.Visited, res.VisitCapped, res.ScanCapped, res.Scanned = len(ex.Nodes), ex.VisitCapped, ex.ScanCapped, ex.Scanned

	// Order: the seeds (the caller's order, or by score), then Expand's order.
	byPath := make(map[string]index.Reached, len(ex.Nodes))
	for _, n := range ex.Nodes {
		byPath[n.Path] = n
	}
	var ordered []index.Reached
	if explicit {
		for _, p := range callerOrder {
			if n, ok := byPath[p]; ok && n.Depth == 0 {
				ordered = append(ordered, n)
			}
		}
	} else {
		for _, n := range ex.Nodes {
			if n.Depth == 0 {
				ordered = append(ordered, n)
			}
		}
	}

	for _, n := range ex.Nodes {
		if n.Depth > 0 {
			ordered = append(ordered, n)
		}
	}
	pos := make(map[string]int, len(ordered))
	for i, n := range ordered {
		pos[n.Path] = i
	}
	allEdges, edgesCapped := completeEdges(ix, ordered, pos, ex.Edges, rel)
	if edgesCapped && !res.ScanCapped {
		res.ScanCapped = true
	}
	edgesAt := make([][]QueryEdge, len(ordered)) // an edge is due when its later endpoint is added
	for _, e := range allEdges {
		a, okA := pos[e.From]
		b, okB := pos[e.To]
		if okA && okB {
			edgesAt[max(a, b)] = append(edgesAt[max(a, b)], QueryEdge{From: e.From, To: e.To, Relation: relationOfEdge(e.Rel)})
		}
	}
	res.Nodes, res.Edges = []QueryNode{}, []QueryEdge{}

	// Fill the budget greedily with the cost of each piece in the canonical
	// encoding, leaving room for the envelope; finishQuery then measures the
	// real encoding and drops trailing nodes until it fits.
	probe := res
	probe.Notes = append([]string(nil), res.Notes...)
	used := tokensOf(probe) + 8
	var included []QueryNode
	var edgeCounts []int
	reads, readBytes := 0, 0
	for i, n := range ordered {
		meta, _, _ := ix.NoteMeta(n.Path)
		si := info[n.Path]
		node := QueryNode{
			Path: n.Path, Title: meta.Title, Why: whyReached(n, si.search, si.score, si.fields),
			Via: n.Via, Relation: n.Relation, Snippet: meta.Summary, Depth: n.Depth, Score: round2(n.Score), More: n.More,
			Tags: capTags(meta.Tags), Partial: meta.Partial,
		}
		cost := func(nd QueryNode) int {
			t := tokensOf(nd) + 1
			for _, e := range edgesAt[i] {
				t += tokensOf(e) + 1
			}
			return t
		}
		c := cost(node)
		if i > 0 && used+c > res.MaxTokens {
			break
		}
		if i == 0 && used+c > res.MaxTokens {
			node.Snippet, node.Tags = "", nil
			c = cost(node)
		}
		// A seed gets the passage that matched the query, if it still fits:
		// the only file reads of the call.
		if n.Depth == 0 && len(q.Terms) > 0 && node.Snippet != "" && reads < MaxQuerySeeds && readBytes < MaxSnippetBytes && ctx.Err() == nil {
			head, _, rerr := v.ReadNoteHead(n.Path, min(SnippetHeadBytes, MaxSnippetBytes-readBytes))
			reads++
			readBytes += len(head)
			if rerr == nil {
				if text, ok := search.Snippet(head, q.Terms, SnippetRunes); ok {
					if text = cleanSnippet(text); text != "" {
						better := node
						better.Snippet = text
						if bc := cost(better); used+bc <= res.MaxTokens {
							node, c = better, bc
						}
					}
				}
			}
		}
		used += c
		included = append(included, node)
		edgeCounts = append(edgeCounts, len(edgesAt[i]))
	}
	if err := ctx.Err(); err != nil {
		return GraphQueryResult{}, err
	}
	var flat []QueryEdge
	for i := range included {
		flat = append(flat, edgesAt[i]...)
	}
	finishQuery(&res, included, edgeCounts, flat, queryCtx{relation: rel.String() != "", fits: r.Fits})
	return res, nil
}

// queryCtx is what finishQuery needs to know about the call besides the result.
type queryCtx struct {
	relation bool              // a relation filter was given
	fits     func([]byte) bool // the caller's size check, or nil
}

// minNodeTokens is the cost of the smallest possible node, a lower bound for
// every node: it bounds how many nodes a budget can hold.
func minNodeTokens() int {
	return tokensOf(QueryNode{Path: "a.md", Why: "x"}) + 1
}

// completeEdges returns the links among the returned notes: those the
// expansion listed plus the links between returned notes that it did not
// examine (a link between two notes of the last depth, or from an expanded note
// to a note reached later). It reads the outgoing lists of the notes that can
// be returned, with no refresh and no file read, under a budget of
// queryEdgeScan links; capped says the budget or the edge limit stopped it.
func completeEdges(ix *index.Index, ordered []index.Reached, pos map[string]int, have []index.Edge, rel index.Relation) (all []index.Edge, capped bool) {
	type key struct{ from, to, rel string }
	seen := make(map[key]struct{}, len(have))
	all = append(all, have...)
	for _, e := range have {
		seen[key{e.From, e.To, e.Rel}] = struct{}{}
	}
	// A node costs at least minNodeTokens, so no more than this many can be
	// returned: the notes past it need no edges.
	limit := min(len(ordered), MaxQueryTokens/minNodeTokens()+1)
	wantRel := rel.String()
	budget := queryEdgeScan
	for i := 0; i < limit; i++ {
		if budget <= 0 || len(all) >= queryMaxEdges {
			return all, true
		}
		out, err := ix.OutgoingNoRefresh(ordered[i].Path)
		if err != nil {
			continue
		}
		budget -= len(out)
		for _, e := range out {
			if e.ToKind != index.NodeNote || e.To == e.From {
				continue
			}
			if j, ok := pos[e.To]; !ok || j >= limit {
				continue
			}
			if wantRel != "" && relationOfEdge(e.Rel) != wantRel {
				continue
			}
			k := key{e.From, e.To, e.Rel}
			if _, dup := seen[k]; dup {
				continue
			}
			if len(all) >= queryMaxEdges {
				return all, true
			}
			seen[k] = struct{}{}
			all = append(all, e)
		}
	}
	sort.SliceStable(all, func(a, b int) bool {
		if all[a].From != all[b].From {
			return all[a].From < all[b].From
		}
		if all[a].To != all[b].To {
			return all[a].To < all[b].To
		}
		return all[a].Rel < all[b].Rel
	})
	return all, budget <= 0
}

// seedReasonHelp says in a sentence what to do about each seed problem reason.
var seedReasonHelp = map[string]string{
	"not_found":              "no note has that name or path (search_notes finds notes)",
	"ambiguous":              "the name matches several notes: pass one of its candidates",
	"unresolved_link_target": "notes link to that name but no note has it",
	"attachment":             "it is an attachment, not a note",
	"duplicate":              "it repeats a seed that was already used",
	"invalid":                "it is not a valid path (see its message)",
	"empty":                  "it was empty",
	"too_long":               fmt.Sprintf("it is longer than %d bytes, the longest path a tool returns", maxSeedBytes),
}

func seedProblemsNote(problems []SeedProblem) string {
	seen := map[string]bool{}
	var parts []string
	for _, p := range problems {
		if help, ok := seedReasonHelp[p.Reason]; ok && !seen[p.Reason] {
			seen[p.Reason] = true
			parts = append(parts, p.Reason+": "+help)
		}
	}
	sort.Strings(parts)
	head := fmt.Sprintf("%d seeds were not used (see seed_problems).", len(problems))
	if len(problems) == 1 {
		head = "1 seed was not used (see seed_problems)."
	}
	return head + " " + strings.Join(parts, "; ") + "."
}

// oddText reports whether s holds a control, format or direction-changing
// character, or invalid UTF-8.
func oddText(s string) bool {
	if !utf8.ValidString(s) {
		return true
	}
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == 0x2028 || r == 0x2029 || r == 0x061C || r == 0x180E {
			return true
		}
	}
	return false
}

// tryList names the changes that can make a cut answer bigger: only the ones
// that are possible from the arguments of this call.
func tryList(res *GraphQueryResult, qc queryCtx, withTokens bool) string {
	var try []string
	if withTokens && res.MaxTokens < MaxQueryTokens {
		try = append(try, fmt.Sprintf("raise max_tokens (at most %d)", MaxQueryTokens))
	}
	if res.Depth > 1 {
		try = append(try, "lower depth")
	}
	try = append(try, "pass narrower seeds", "call get_neighbors on one path")
	return strings.Join(try, ", ")
}

// assembleQuery fills res from the first k included nodes: nodes, edges, seeds,
// flags, and every note. The notes about the arguments come first, then the
// notes about what was left out, each computed from the k nodes that remain.
// wireCut is how many of the omitted notes the size check (not the token
// budget) dropped.
func assembleQuery(res *GraphQueryResult, qc queryCtx, base []string, problems []SeedProblem, included []QueryNode, edgeCounts []int, edges []QueryEdge, total, k, wireCut int) {
	nodes, nedges := included[:k], 0
	for _, c := range edgeCounts[:k] {
		nedges += c
	}
	res.Nodes = append([]QueryNode{}, nodes...)
	res.Seeds = []string{}
	odd := 0
	for _, n := range nodes {
		if n.Depth == 0 {
			res.Seeds = append(res.Seeds, n.Path)
		}
		if oddText(n.Path) {
			odd++
		}
	}
	res.Edges = append([]QueryEdge{}, edges[:nedges]...)
	res.SeedProblems = problems
	res.OverBudget = false
	res.OmittedNodes = max(0, total-k)
	fanCut := 0
	for _, n := range nodes {
		fanCut += n.More
	}
	res.Truncated = res.OmittedNodes > 0 || fanCut > 0 || res.VisitCapped || res.ScanCapped
	res.Notes = append([]string{}, base...)
	if len(problems) > 0 {
		res.Notes = append(res.Notes, seedProblemsNote(problems))
	}
	if tokCut := res.OmittedNodes - wireCut; tokCut > 0 {
		if res.MaxTokens < MaxQueryTokens {
			res.Notes = append(res.Notes, fmt.Sprintf("%d reached notes did not fit max_tokens %d: %s", tokCut, res.MaxTokens, tryList(res, qc, true)))
		} else {
			res.Notes = append(res.Notes, fmt.Sprintf("%d reached notes did not fit max_tokens %d, its maximum: %s", tokCut, res.MaxTokens, tryList(res, qc, false)))
		}
	}
	if wireCut > 0 {
		res.Notes = append(res.Notes, fmt.Sprintf("%d more reached notes were left out to keep the response under the size limit of a tool response: %s", wireCut, tryList(res, qc, false)))
	}
	if fanCut > 0 {
		hint := fmt.Sprintf("raise fanout (at most %d) or call get_neighbors on a path", MaxQueryFanOut)
		if res.FanOut >= MaxQueryFanOut {
			hint = "call get_neighbors on a path"
		}
		res.Notes = append(res.Notes, fmt.Sprintf("%d neighbors of the returned notes were left out by fanout %d (see more on each note): %s", fanCut, res.FanOut, hint))
	}
	if res.VisitCapped {
		var try []string
		try = append(try, "pass narrower seeds")
		if res.Depth > 1 {
			try = append(try, "lower depth")
		}
		if !qc.relation {
			try = append(try, "use a relation")
		}
		res.Notes = append(res.Notes, fmt.Sprintf("the walk stopped at %d notes, so some notes it would have reached are not counted and cannot be reached by raising max_tokens: %s", queryVisit, strings.Join(try, ", ")))
	}
	if res.ScanCapped {
		var try []string
		if !qc.relation {
			try = append(try, "use a relation")
		}
		if res.Depth > 1 {
			try = append(try, "lower depth")
		}
		try = append(try, "pass narrower seeds")
		res.Notes = append(res.Notes, "the walk examined its limit of links and stopped: the notes and edges listed are incomplete, and raising max_tokens will not add more; "+strings.Join(try, ", "))
	}
	if res.PartialDocs > 0 {
		res.Notes = append(res.Notes, fmt.Sprintf("%d notes in the vault are indexed in part (too large or too many terms); their text may not be searchable", res.PartialDocs))
	}
	if odd > 0 {
		res.Notes = append(res.Notes, oddPathNote(odd))
	}
}

func oddPathNote(n int) string {
	return fmt.Sprintf("%d paths contain control or direction-changing characters. They are returned exactly as the file system has them, so they can be passed back as they are; do not copy them into text.", n)
}

// finishQuery puts the included nodes and their edges in res, derives the
// flags and notes from what was left out, and measures the canonical
// encoding. While it is over the budget (or the caller's size check says no)
// it drops the last node and makes everything again, so that every count and
// note describes the nodes that are returned and EstimatedTokens <= MaxTokens
// holds whatever the envelope costs. The notes about the arguments (the
// notes res holds on entry) are never dropped: if even one node does not fit
// with them, forceQuery returns the first seed as its path alone.
func finishQuery(res *GraphQueryResult, included []QueryNode, edgeCounts []int, edges []QueryEdge, qc queryCtx) {
	base := append([]string(nil), res.Notes...)
	problems := res.SeedProblems
	total := res.Visited
	tokFit, firstNeed := -1, 0
	for k := len(included); ; k-- {
		wireCut := 0
		if tokFit >= 0 {
			wireCut = tokFit - k
		}
		assembleQuery(res, qc, base, problems, included, edgeCounts, edges, total, k, wireCut)
		text, t := measureQuery(res)
		tokOK := t <= res.MaxTokens
		if tokOK && tokFit < 0 {
			tokFit = k
		}
		if tokOK && (qc.fits == nil || qc.fits([]byte(text))) {
			return
		}
		if k == 1 {
			firstNeed = t
		}
		if k <= 1 {
			break
		}
	}
	forceQuery(res, base, problems, included, total, firstNeed)
}

// forceQuery is the answer when the notes about the arguments and one node do
// not fit max_tokens. The first seed comes back as its path alone (the path is
// its address; its cost is bounded by the longest path), with no title, tags,
// snippet, edges, seeds list or seed problems, and a note says what max_tokens to send. If
// that is still over the budget, OverBudget says so.
func forceQuery(res *GraphQueryResult, base []string, problems []SeedProblem, included []QueryNode, total, firstNeed int) {
	res.SeedProblems = nil
	res.Edges = []QueryEdge{}
	res.Nodes = []QueryNode{}
	res.Seeds = []string{}
	res.OverBudget = false
	res.OmittedNodes = 0
	res.Truncated = true
	notes := append([]string{}, base...)
	var add string
	if len(included) > 0 {
		f := included[0]
		res.Nodes = []QueryNode{{Path: f.Path, Why: "seed", Depth: 0, Score: f.Score}}
		res.OmittedNodes = max(0, total-1)
		if oddText(f.Path) {
			notes = append(notes, oddPathNote(1))
		}
		need := (firstNeed + 10 + 9) / 10 * 10
		add = fmt.Sprintf("max_tokens %d is too small for the notes about your arguments and the first start note, so only the path of that note was returned (nodes[0], with no title, tags or snippet; seeds is left empty) and no other note.", res.MaxTokens)
		if need <= MaxQueryTokens {
			add += fmt.Sprintf(" Send max_tokens %d or more to get the first note, and %d or more to get its neighbours.", need, DefaultQueryTokens)
		} else {
			add += fmt.Sprintf(" Its answer needs more than max_tokens %d, the maximum: call get_neighbors on its path instead.", MaxQueryTokens)
		}
		if len(problems) > 0 {
			add += fmt.Sprintf(" The reasons for %d unusable seeds were left out too.", len(problems))
		}
	} else {
		add = fmt.Sprintf("max_tokens %d is too small for the notes about your arguments, which are always returned.", res.MaxTokens)
	}
	res.Notes = append(notes, add)
	_, t := measureQuery(res)
	if t > res.MaxTokens {
		res.OverBudget = true
		res.Notes = append(notes, add+" The response is over max_tokens (over_budget is true, see estimated_tokens) because the notes and that path must always be returned.")
		if len(included) == 0 {
			need := (t + 10 + 9) / 10 * 10
			res.Notes[len(res.Notes)-1] += fmt.Sprintf(" Send max_tokens %d or more.", need)
		}
		measureQuery(res)
	}
}

// measureQuery sets EstimatedTokens to the cost of the canonical encoding of
// res (a fixed point: the number is part of the encoding) and returns that
// encoding and the cost. When the number flips between two values that round
// differently it states the larger, which is then at least the real estimate.
func measureQuery(res *GraphQueryResult) (string, int) {
	encode := func() (string, int) {
		b, err := res.CompactJSON()
		if err != nil {
			return "", 0
		}
		return string(b), search.EstimateTokens(string(b))
	}
	for i := 0; i < 6; i++ {
		text, t := encode()
		if res.EstimatedTokens == t {
			return text, t
		}
		res.EstimatedTokens = t
	}
	_, t := encode()
	res.EstimatedTokens = max(res.EstimatedTokens, t)
	text, _ := encode()
	return text, res.EstimatedTokens
}

func round2(f float64) float64 { return math.Round(f*100) / 100 }

// seedOf turns the resolution of a caller's seed into a note path, or the
// problem to report. An ambiguous seed lists a few of its candidates; a name
// that is not a note is classified like every other method does (an
// unresolved link target, an attachment, or not found).
func seedOf(ix *index.Index, ar links.Resolution, text string) (string, bool, SeedProblem) {
	switch ar.Status {
	case links.Resolved:
		return ar.Path, true, SeedProblem{}
	case links.Ambiguous:
		c := ar.Candidates
		if len(c) > maxProblemCandidates {
			c = c[:maxProblemCandidates]
		}
		return "", false, SeedProblem{Seed: errText(text), Reason: "ambiguous", Candidates: errTexts(c)}
	}
	reason := "not_found"
	switch ix.ShortestPath(text, text, index.PathOptions{MaxDepth: 1}).FromKind {
	case index.EndpointGhost:
		reason = "unresolved_link_target"
	case index.EndpointAttachment:
		reason = "attachment"
	}
	return "", false, SeedProblem{Seed: errText(text), Reason: reason}
}

// capArg applies a default and a cap to a positive integer argument.
func capArg(name string, v, def, ceiling int, notes *[]string) (int, error) {
	switch {
	case v < 0:
		return 0, argErrorf("%s must not be negative", name)
	case v == 0:
		return def, nil
	case v > ceiling:
		*notes = append(*notes, fmt.Sprintf("%s lowered to %d, the most allowed", name, ceiling))
		return ceiling, nil
	}
	return v, nil
}

func relationOfEdge(rel string) string {
	if rel == "" {
		return index.RelLinksTo
	}
	return rel
}

func capTags(tags []string) []string {
	if len(tags) > maxQueryTags {
		tags = tags[:maxQueryTags]
	}
	return append([]string(nil), tags...)
}

// whyReached is the one-sentence reason a note is in the answer. Every
// sentence has an explicit subject and, for a typed link, an arrow with the
// relation name, so it reads the same for "supersedes" and for "related":
//
//	seed: matched the query in title, body (score 8.41)
//	seed: given by the caller
//	<via> links to this note              (a plain link into this note)
//	this note links to <via>              (a plain link out of this note)
//	<via> --supersedes--> this note
//	this note --supersedes--> <via>
//	shares tag #x with <via>
//
// <via> is the path itself, or "the note in via" for a path that holds a control
// or direction-changing character or is too long to quote.
func whyReached(n index.Reached, searched bool, score float64, fields []string) string {
	// The path of the note it was reached from is written in the sentence only
	// when that is exactly the text of via (no escape, no cut); otherwise the
	// sentence points at the via field.
	via := errText(n.Via)
	if via != n.Via {
		via = "the note in via"
	}
	switch {
	case n.Depth == 0 && searched:
		in := ""
		if len(fields) > 0 {
			in = " in " + strings.Join(fields, ", ")
		}
		return fmt.Sprintf("seed: matched the query%s (score %.2f)", in, score)
	case n.Depth == 0:
		return "seed: given by the caller"
	case n.ViaTag != "":
		return fmt.Sprintf("shares tag #%s with %s", errText(n.ViaTag), via)
	}
	switch {
	case n.Relation == index.RelLinksTo && n.Forward:
		return via + " links to this note"
	case n.Relation == index.RelLinksTo:
		return "this note links to " + via
	case n.Forward:
		return fmt.Sprintf("%s --%s--> this note", via, errText(n.Relation))
	}
	return fmt.Sprintf("this note --%s--> %s", errText(n.Relation), via)
}

// GhostRef names an unresolved link target seen from a note that links it.
type GhostRef struct{ From, Key string }

// GhostSpellings returns, for each ref, the target as the note From writes it
// (the text to create a note under), or "" when it is not found. It reads the
// outgoing links of the From notes in the index as it is now (no refresh, no
// file read): call it right after a query that refreshed.
func (v *Vault) GhostSpellings(refs []GhostRef) []string {
	out := make([]string, len(refs))
	ix := v.idx.Load()
	if ix == nil {
		return out
	}
	byFrom := map[string][]int{}
	for i, r := range refs {
		byFrom[r.From] = append(byFrom[r.From], i)
	}
	for from, idxs := range byFrom {
		edges, err := ix.OutgoingNoRefresh(from)
		if err != nil {
			continue
		}
		for _, e := range edges {
			if e.ToKind != index.NodeGhost {
				continue
			}
			for _, i := range idxs {
				if refs[i].Key == e.To && out[i] == "" {
					out[i] = e.To
					if rs := links.Extract(e.Raw); len(rs) > 0 && rs[0].Target != "" {
						out[i] = rs[0].Target
					}
				}
			}
		}
	}
	return out
}
