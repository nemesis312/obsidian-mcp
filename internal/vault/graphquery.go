package vault

import (
	"context"
	"encoding/json"
	"fmt"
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
	// queryEnvelopeTokens is the allowance, in EstimatedTokens, for the
	// fields around the nodes and edges (flags, counts, notes).
	queryEnvelopeTokens = 40
	// maxSeedBytes bounds one caller seed.
	maxSeedBytes = 512
	// maxProblemCandidates bounds the candidates listed for an ambiguous seed.
	maxProblemCandidates = 5
	maxQueryTags         = 8
)

// GraphQueryRequest is one query_graph call. Seeds are names or paths of
// notes; with no Seeds the top QuerySearchSeeds notes of a search for Query
// are the seeds, and Filter applies to that search. With both, Seeds win and
// Query only scores the neighbors and picks the seeds' snippets. Zero Depth,
// FanOut and MaxTokens take their defaults. Relation limits the walk to one
// relation ("links_to" for plain links).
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

// SeedProblem says why a caller's seed was not used. Reason is "not_found",
// "ambiguous" (Candidates lists up to a few of its matches), "empty" or
// "too_long". There are no spelling suggestions: a list of thousands of bad
// names must not cost thousands of searches.
type SeedProblem struct {
	Seed       string   `json:"seed"`
	Reason     string   `json:"reason"`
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
		parts = append(parts, fmt.Sprintf("%q is %s", p.Seed, strings.ReplaceAll(p.Reason, "_", " ")))
	}
	return "none of the seeds names a note: " + strings.Join(parts, "; ") + "; pass note paths or exact names"
}

// QueryNode is a note of the answer. Why is one plain sentence. Depth is the
// hops from a seed (0 for a seed), Via the note it was reached from and
// Relation the relation of that link (links_to for a plain one; empty for a
// seed and for a shared-tag hop). Snippet holds text from the note: for a seed
// that was searched for, the matching passage; for others, the summary. More
// counts the neighbors left out by the fan-out cap. Partial says the note is
// indexed in part.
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

// GraphQueryResult is the answer. Nodes are ordered seeds first (by score),
// then by depth, score and path; Edges join returned nodes only.
//
// What was left out is never silent:
//   - OmittedNodes: reached notes the token budget cut (Truncated).
//   - Nodes' More: neighbors left out by FanOut (Truncated).
//   - VisitCapped / ScanCapped: the expansion hit its node or edge-scan
//     ceiling (Truncated).
//   - SeedsIgnored: caller seeds past MaxQuerySeeds.
//   - SeedProblems: seeds that named no note.
//   - DroppedTerms / QueryTruncated: the query was cut (see SearchPage).
//   - PartialDocs: notes of the vault indexed in part, and Partial on nodes.
//
// EstimatedTokens is search.EstimateTokens of the nodes' and edges' JSON plus
// a small allowance for the rest; it is at most MaxTokens, except when the
// first seed alone does not fit (a Note says so).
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
	Depth, FanOut, MaxTokens int

	VisitCapped, ScanCapped bool
	Scanned                 int
	SeedsIgnored            int

	// QueryTotal is how many notes the query matched (0 with no query).
	QueryTotal     int
	DroppedTerms   int
	QueryTruncated bool
	PartialDocs    int

	// Notes are sentences for the agent: clamps and hints for the next call.
	Notes []string `json:"notes,omitempty"`
}

// QueryGraph answers a question with a connected, budgeted set of notes: it
// seeds, expands over links both ways (and over shared tags when asked),
// and fills the token budget in order, saying why each note is there. It
// refreshes once. It reads a note head only for a seed that was searched for
// and that still fits the budget (at most MaxQuerySeeds reads of
// SnippetHeadBytes); every other note costs no read.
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
		if !explicit && len(sr.Hits) == 0 {
			res.Notes = append(res.Notes, "no note matches the query; try other word forms (there is no stemming), fewer words or another filter")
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
				res.SeedProblems = append(res.SeedProblems, SeedProblem{Seed: "", Reason: "empty"})
				continue
			case len(t) > maxSeedBytes:
				res.SeedProblems = append(res.SeedProblems, SeedProblem{Seed: clip(t), Reason: "too_long"})
				continue
			}
			ar := ix.Address(t)
			p, ok, prob := seedOf(ar, t)
			if !ok {
				res.SeedProblems = append(res.SeedProblems, prob)
				continue
			}
			if seen[p] {
				continue
			}
			seen[p] = true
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
		res.EstimatedTokens = queryEnvelopeTokens
		return res, nil
	}

	ex := ix.Expand(seeds, index.ExpandOptions{
		Direction: index.DirBoth, Depth: res.Depth, FanOut: res.FanOut, MaxVisit: queryVisit,
		Relation: rel, IncludeTags: r.IncludeTags, Scores: scores,
	})
	res.Visited, res.VisitCapped, res.ScanCapped, res.Scanned = len(ex.Nodes), ex.VisitCapped, ex.ScanCapped, ex.Scanned

	// Fill the budget in the order Expand gives: seeds, then depth, score, path.
	pos := make(map[string]int, len(ex.Nodes))
	for i, n := range ex.Nodes {
		pos[n.Path] = i
	}
	edgesAt := make([][]QueryEdge, len(ex.Nodes)) // an edge is due when its later endpoint is added
	for _, e := range ex.Edges {
		a, okA := pos[e.From]
		b, okB := pos[e.To]
		if !okA || !okB {
			continue
		}
		edgesAt[max(a, b)] = append(edgesAt[max(a, b)], QueryEdge{From: e.From, To: e.To, Relation: relationOfEdge(e.Rel)})
	}
	for _, n := range ex.Nodes {
		if n.Depth == 0 {
			res.Seeds = append(res.Seeds, n.Path)
		}
	}

	problemsJSON, _ := json.Marshal(res.SeedProblems)
	seedsJSON, _ := json.Marshal(res.Seeds)
	used := queryEnvelopeTokens + search.EstimateTokens(string(problemsJSON)) + search.EstimateTokens(string(seedsJSON))
	res.Nodes, res.Edges = []QueryNode{}, []QueryEdge{}
	reads, readBytes := 0, 0
	fanCut := 0
	for _, n := range ex.Nodes {
		fanCut += n.More
	}
	for i, n := range ex.Nodes {
		meta, _, _ := ix.NoteMeta(n.Path)
		node := QueryNode{
			Path: n.Path, Title: meta.Title, Why: whyReached(n, info[n.Path].search, info[n.Path].score, info[n.Path].fields),
			Via: n.Via, Relation: n.Relation, Snippet: meta.Summary, Depth: n.Depth, Score: n.Score, More: n.More,
			Tags: capTags(meta.Tags), Partial: meta.Partial,
		}
		cost := func(nd QueryNode) int {
			t := search.EstimateTokens(jsonString(nd)) + 1
			for _, e := range edgesAt[i] {
				t += search.EstimateTokens(jsonString(e)) + 1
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
			res.Notes = append(res.Notes, "max_tokens is too small for even the first seed; raise it")
		}
		// A seed that was searched for gets the passage that matched, if it
		// still fits: the only file reads of the call.
		if si := info[n.Path]; si.search && len(q.Terms) > 0 && n.Depth == 0 && node.Snippet != "" &&
			reads < MaxQuerySeeds && readBytes < MaxSnippetBytes && ctx.Err() == nil {
			head, _, rerr := v.ReadNoteHead(n.Path, SnippetHeadBytes)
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
		res.Nodes = append(res.Nodes, node)
		res.Edges = append(res.Edges, edgesAt[i]...)
	}
	if err := ctx.Err(); err != nil {
		return GraphQueryResult{}, err
	}
	res.EstimatedTokens = used
	res.OmittedNodes = len(ex.Nodes) - len(res.Nodes)
	res.Truncated = res.OmittedNodes > 0 || fanCut > 0 || res.VisitCapped || res.ScanCapped

	if res.OmittedNodes > 0 {
		res.Notes = append(res.Notes, fmt.Sprintf("%d reached notes did not fit max_tokens %d: raise max_tokens (at most %d), lower depth, pass narrower seeds, or call get_neighbors on one path", res.OmittedNodes, res.MaxTokens, MaxQueryTokens))
	}
	if fanCut > 0 {
		res.Notes = append(res.Notes, fmt.Sprintf("%d neighbors were left out by fanout %d (see more on each note): raise fanout (at most %d) or call get_neighbors on a path", fanCut, res.FanOut, MaxQueryFanOut))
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
	return res, nil
}

// seedOf turns the resolution of a caller's seed into a note path, or the
// problem to report. An ambiguous seed lists a few of its candidates.
func seedOf(ar links.Resolution, text string) (string, bool, SeedProblem) {
	switch ar.Status {
	case links.Resolved:
		return ar.Path, true, SeedProblem{}
	case links.Ambiguous:
		c := ar.Candidates
		if len(c) > maxProblemCandidates {
			c = c[:maxProblemCandidates]
		}
		return "", false, SeedProblem{Seed: clip(text), Reason: "ambiguous", Candidates: append([]string(nil), c...)}
	}
	return "", false, SeedProblem{Seed: clip(text), Reason: "not_found"}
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

func jsonString(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

// clip cleans and cuts a caller's text before it is echoed back.
func clip(s string) string {
	const max = 120
	s = cleanSnippet(s)
	if len(s) > max {
		n := max
		for n > 0 && !isRuneStart(s[n]) {
			n--
		}
		s = s[:n] + "…"
	}
	return s
}

// whyReached is the one-sentence reason a note is in the answer.
func whyReached(n index.Reached, searched bool, score float64, fields []string) string {
	via := clip(n.Via)
	switch {
	case n.Depth == 0 && searched:
		in := ""
		if len(fields) > 0 {
			in = ", in " + joinAnd(fields)
		}
		return fmt.Sprintf("seed: text match (score %.2f%s)", score, in)
	case n.Depth == 0:
		return "seed: given by the caller"
	case n.ViaTag != "":
		return fmt.Sprintf("shares tag #%s with %s", clip(n.ViaTag), via)
	}
	rel := strings.ReplaceAll(n.Relation, "_", " ")
	switch {
	case n.Relation == index.RelLinksTo && n.Forward:
		return "linked from " + via
	case n.Relation == index.RelLinksTo:
		return "links to " + via
	case n.Forward:
		return fmt.Sprintf("%s %s it", via, rel)
	}
	return fmt.Sprintf("%s %s", rel, via)
}

// joinAnd joins words as "a", "a and b", "a, b and c".
func joinAnd(w []string) string {
	switch len(w) {
	case 0:
		return ""
	case 1:
		return w[0]
	}
	return strings.Join(w[:len(w)-1], ", ") + " and " + w[len(w)-1]
}
