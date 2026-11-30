package vault

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/nemesis312/obsidian-mcp/internal/index"
	"github.com/nemesis312/obsidian-mcp/internal/links"
	"github.com/nemesis312/obsidian-mcp/internal/search"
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
	// maxSeedBytes bounds one caller seed.
	maxSeedBytes = 512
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
	Query       string
	Seeds       []string
	Filter      index.Filter
	Depth       int
	FanOut      int
	MaxTokens   int
	Relation    string
	IncludeTags bool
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
// score and path. Edges join returned notes that the expansion followed; a
// link between two notes of the last depth is not listed (the index does not
// examine the links of the notes at the last depth).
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
// MaxTokens, with one exception: when the first seed alone does not fit (a
// Note says so) it is returned anyway, without its snippet and tags. A tool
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

	// QueryTotal is how many notes the query matched (0 with no query).
	QueryTotal     int  `json:"query_total,omitempty"`
	DroppedTerms   int  `json:"dropped_terms,omitempty"`
	QueryTruncated bool `json:"query_truncated,omitempty"`
	PartialDocs    int  `json:"partial_docs,omitempty"`

	// Notes are sentences for the agent: clamps and hints for the next call.
	Notes []string `json:"notes,omitempty"`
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
	if len(q.Terms) == 0 && len(r.Seeds) == 0 {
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
	explicit := len(r.Seeds) > 0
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
		list := r.Seeds
		if len(list) > MaxQuerySeeds {
			res.SeedsIgnored = len(list) - MaxQuerySeeds
			list = list[:MaxQuerySeeds]
			res.Notes = append(res.Notes, fmt.Sprintf("only the first %d seeds were used; %d ignored", MaxQuerySeeds, res.SeedsIgnored))
		}
		seen := map[string]bool{}
		for _, s := range list {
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
		finishQuery(&res, nil, nil, nil)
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
	edgesAt := make([][]QueryEdge, len(ordered)) // an edge is due when its later endpoint is added
	for _, e := range ex.Edges {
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
	finishQuery(&res, included, edgeCounts, flat)
	return res, nil
}

// finishQuery puts the included nodes and their edges in res, derives the
// flags and notes from what was left out, and measures the canonical
// encoding. While it is over the budget it drops the last node and measures
// again, so EstimatedTokens <= MaxTokens holds whatever the envelope costs;
// the one exception is a lone first seed that does not fit.
func finishQuery(res *GraphQueryResult, included []QueryNode, edgeCounts []int, edges []QueryEdge) {
	baseNotes := append([]string(nil), res.Notes...)
	total := res.Visited
	k := len(included)
	for {
		nodes, nedges := included[:k], 0
		for _, c := range edgeCounts[:k] {
			nedges += c
		}
		res.Nodes = append([]QueryNode{}, nodes...)
		res.Seeds = []string{}
		for _, n := range nodes {
			if n.Depth == 0 {
				res.Seeds = append(res.Seeds, n.Path)
			}
		}
		res.Edges = append([]QueryEdge{}, edges[:nedges]...)
		res.OmittedNodes = max(0, total-k)
		fanCut := 0
		for _, n := range nodes {
			fanCut += n.More
		}
		res.Truncated = res.OmittedNodes > 0 || fanCut > 0 || res.VisitCapped || res.ScanCapped
		res.Notes = append([]string(nil), baseNotes...)
		if res.OmittedNodes > 0 {
			if res.MaxTokens < MaxQueryTokens {
				res.Notes = append(res.Notes, fmt.Sprintf("%d reached notes did not fit max_tokens %d: raise max_tokens (at most %d), lower depth, pass narrower seeds, or call get_neighbors on one path", res.OmittedNodes, res.MaxTokens, MaxQueryTokens))
			} else {
				res.Notes = append(res.Notes, fmt.Sprintf("%d reached notes did not fit max_tokens %d, its maximum: lower depth, pass narrower seeds, or call get_neighbors on one path", res.OmittedNodes, res.MaxTokens))
			}
		}
		if fanCut > 0 {
			hint := fmt.Sprintf("raise fanout (at most %d) or call get_neighbors on a path", MaxQueryFanOut)
			if res.FanOut >= MaxQueryFanOut {
				hint = "call get_neighbors on a path"
			}
			res.Notes = append(res.Notes, fmt.Sprintf("%d neighbors of the returned notes were left out by fanout %d (see more on each note): %s", fanCut, res.FanOut, hint))
		}
		if res.VisitCapped {
			res.Notes = append(res.Notes, fmt.Sprintf("the walk stopped at %d notes: pass narrower seeds, lower depth or use a relation", queryVisit))
		}
		if res.ScanCapped {
			res.Notes = append(res.Notes, "the walk examined its limit of links and stopped: the result is incomplete; use a relation, lower depth or pass narrower seeds")
		}
		if res.PartialDocs > 0 {
			res.Notes = append(res.Notes, fmt.Sprintf("%d notes in the vault are indexed in part (too large or too many terms); their text may not be searchable", res.PartialDocs))
		}
		t := measureQuery(res)
		if t <= res.MaxTokens || k <= 1 {
			if t > res.MaxTokens && k == 1 {
				// The first seed alone does not fit: send it bare, with one
				// short note instead of the hints.
				res.Nodes[0].Snippet, res.Nodes[0].Tags = "", nil
				res.Notes = append(append([]string(nil), baseNotes...), "max_tokens is too small for even the first seed; raise it")
				measureQuery(res)
			}
			return
		}
		k--
	}
}

// measureQuery sets EstimatedTokens to the cost of the canonical encoding of
// res (a fixed point: the number is part of the encoding) and returns it.
func measureQuery(res *GraphQueryResult) int {
	t := 0
	for i := 0; i < 5; i++ {
		t = tokensOf(*res)
		if res.EstimatedTokens == t {
			break
		}
		res.EstimatedTokens = t
	}
	return t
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
func whyReached(n index.Reached, searched bool, score float64, fields []string) string {
	via := errText(n.Via)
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
