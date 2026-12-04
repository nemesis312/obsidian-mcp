package index

import (
	"math/bits"
	"sort"

	"github.com/nemesis312/obsidian-mcp/v2/internal/links"
)

// Bounds of the traversals. A zero or negative option takes the default; a
// larger one is clamped to the ceiling. The ceilings are the tool caps (plan:
// neighbors depth 3 and visit 10,000; query_graph depth 3, fanout 50, 2,000
// nodes, 20 seeds) with a little headroom, so a caller that forgets to bound a
// request cannot make the index walk a dense graph.
//
// Every traversal also has an edge-scan budget: the number of edges it may
// examine in total, whatever the visit limit says. Without it a clique of
// 2,000 notes costs 4 million scans for 2,000 visited nodes. A call that runs
// out of budget stops, returns what it has and says so (ScanCapped).
const (
	defaultNeighborDepth = 1
	MaxNeighborDepth     = 4
	defaultNeighborVisit = 10_000
	MaxNeighborVisit     = 12_000
	neighborScanBudget   = 150_000

	defaultPathDepth = 6
	defaultPathVisit = 20_000
	MaxPathVisit     = 25_000
	pathScanBudget   = 300_000

	defaultExpandDepth  = 2
	MaxExpandDepth      = 4
	defaultExpandFanOut = 20
	MaxExpandFanOut     = 64
	defaultExpandVisit  = 2_000
	MaxExpandVisit      = 2_500
	// MaxExpandSeeds is the most seeds Expand starts from; the best by score
	// are kept and VisitCapped is set when it drops one.
	MaxExpandSeeds   = 25
	expandScanBudget = 100_000
	maxExpandEdges   = 10_000
	// maxTagHopTags is the most of a note's tags a tag hop considers.
	maxTagHopTags = 32

	// TagHopMaxHolders is the most notes that may hold a tag for it to link
	// notes in Expand; TagHopMaxNotes the most notes one note reaches by tags.
	TagHopMaxHolders = 25
	TagHopMaxNotes   = 3

	// Score factors per hop: a score is the parent's score times one of them.
	TypedHopFactor = 0.6
	PlainHopFactor = 0.5
	TagHopFactor   = 0.3
)

// Direction says which links a traversal follows. The zero value is DirBoth.
type Direction int

const (
	DirBoth Direction = iota // links out of a note and links into it
	DirOut                   // links out of a note
	DirIn                    // links into a note (backlinks)
)

func clampOpt(v, def, ceiling int) int {
	if v <= 0 {
		return def
	}
	return min(v, ceiling)
}

// scanner walks the edges around a note under a shared edge-scan budget.
type scanner struct {
	ix      *Index
	rf      Relation
	budget  int
	scanned int
	capped  bool
}

func (s *scanner) take() bool {
	if s.budget <= 0 {
		s.capped = true
		return false
	}
	s.budget--
	s.scanned++
	return true
}

// edges calls fn for every edge that touches note p and that dir and the
// relation filter allow, in a fixed order: links out in source order and links
// in sorted by source, taken alternately so that a cut leaves both directions
// represented. Self-links are skipped, and so are attachments and ghosts
// unless leaves is set. Every edge examined costs one unit of budget. fn
// returns false to stop; so does the end of the budget (capped is then set).
// It reports whether the walk ran to the end. ix.mu must be held.
func (s *scanner) edges(p string, dir Direction, leaves bool, fn func(ed *Edge, forward bool) bool) bool {
	var out, in []Edge
	if dir != DirIn {
		if e := s.ix.notes[p]; e != nil {
			out = e.Out
		}
	}
	if dir != DirOut {
		in = s.ix.in[p]
	}
	for i, j := 0, 0; i < len(out) || j < len(in); {
		if i < len(out) {
			ed := &out[i]
			i++
			if !s.take() {
				return false
			}
			if (ed.ToKind == NodeNote && ed.To != p || ed.ToKind != NodeNote && leaves) && s.rf.ok(ed.Rel) {
				if !fn(ed, true) {
					return false
				}
			}
		}
		if j < len(in) {
			ed := &in[j]
			j++
			if !s.take() {
				return false
			}
			if ed.From != p && s.rf.ok(ed.Rel) {
				if !fn(ed, false) {
					return false
				}
			}
		}
	}
	return true
}

// far returns the node at the other end of ed, seen from the note it was
// scanned from.
func far(ed *Edge, forward bool) (string, NodeKind) {
	if forward {
		return ed.To, ed.ToKind
	}
	return ed.From, NodeNote
}

// edgeRun returns the edges of list (sorted by From) whose From is from.
func edgeRun(list []Edge, from string) []Edge {
	i := sort.Search(len(list), func(i int) bool { return list[i].From >= from })
	j := i
	for j < len(list) && list[j].From == from {
		j++
	}
	return list[i:j]
}

// linksBetween calls fn for every edge between notes p and q that dir and rf
// allow, by binary search in the incoming lists: O(log degree), not a scan.
// forward is true for an edge from p to q. ix.mu must be held.
func (ix *Index) linksBetween(p, q string, dir Direction, rf Relation, fn func(ed *Edge, forward bool)) {
	if dir != DirIn {
		run := edgeRun(ix.in[q], p)
		for i := range run {
			if rf.ok(run[i].Rel) {
				fn(&run[i], true)
			}
		}
	}
	if dir != DirOut {
		run := edgeRun(ix.in[p], q)
		for i := range run {
			if rf.ok(run[i].Rel) {
				fn(&run[i], false)
			}
		}
	}
}

// link is the edge chosen to describe how two notes are connected.
type link struct {
	set     bool
	rel     string
	forward bool
}

// better reports whether (rel, forward) describes a connection better than l:
// a typed link beats a plain one, a link out beats a link in, then the smaller
// relation name wins.
func (l link) better(rel string, forward bool) bool {
	switch {
	case !l.set:
		return true
	case (rel != "") != (l.rel != ""):
		return rel != ""
	case forward != l.forward:
		return forward
	}
	return rel != "" && rel < l.rel
}

func (l *link) offer(rel string, forward bool) {
	if l.better(rel, forward) {
		*l = link{true, rel, forward}
	}
}

// relName is the spelling of a relation in a result: RelLinksTo for a plain
// link.
func relName(rel string) string {
	if rel == "" {
		return RelLinksTo
	}
	return rel
}

type nodeKey struct {
	kind NodeKind
	path string
}

// NeighborOptions configures Neighbors. Depth defaults to 1 (at most
// MaxNeighborDepth) and MaxVisit to 10,000 (at most MaxNeighborVisit).
type NeighborOptions struct {
	Direction Direction
	Depth     int
	Relation  Relation
	MaxVisit  int
}

// Neighbor is a note, attachment or ghost reached from the start note.
type Neighbor struct {
	Path string
	Kind NodeKind
	// Depth is the number of hops from the start note.
	Depth int
	// Via is the note this one was reached from: the first, in path order, of
	// the notes one hop closer that link to it.
	Via string
	// Relations is every relation of the links between Via and this node that
	// the direction and relation filter allow, sorted and without repeats; a
	// plain link is RelLinksTo.
	Relations []string
	// Forward is true when Via links to this node (a link out of Via).
	Forward bool
	// LinkKinds is the syntax of the links between Via and this node that the
	// direction and relation filter allow (a set: wikilink, embed, markdown).
	// Ambiguous is true when any of those links was resolved by the tie-break
	// between several notes of one name.
	LinkKinds KindSet
	Ambiguous bool
}

// NeighborResult is the answer of Neighbors.
type NeighborResult struct {
	// Items are ordered by depth, then path.
	Items []Neighbor
	// VisitCapped is true when MaxVisit stopped the walk: more nodes exist.
	// ScanCapped is true when the edge-scan budget ran out: the list may miss
	// nodes, and the relations of the last ones may be incomplete.
	VisitCapped, ScanCapped bool
	Scanned                 int
}

// Truncated reports whether a limit made the result incomplete.
func (r NeighborResult) Truncated() bool { return r.VisitCapped || r.ScanCapped }

// Neighbors walks the links around a note, breadth first and iteratively. The
// result is ordered by depth, then path. Notes are expanded; attachments and
// ghosts appear at depth 1 only, as leaves. A note is listed once, never the
// start note, however many edges reach it. At most MaxVisit nodes are listed,
// and at most 150,000 edges are examined. Past either limit the walk stops: the
// kept nodes are the first found in a fixed order, a note's links out and in
// being taken alternately so that both directions are represented. A hub costs
// O(budget). It does not refresh; an unknown note gives an empty result.
func (ix *Index) Neighbors(path string, o NeighborOptions) NeighborResult {
	depth := clampOpt(o.Depth, defaultNeighborDepth, MaxNeighborDepth)
	maxVisit := clampOpt(o.MaxVisit, defaultNeighborVisit, MaxNeighborVisit)

	ix.mu.RLock()
	defer ix.mu.RUnlock()
	var res NeighborResult
	start, err := ix.noteLocked(path)
	if err != nil {
		return res
	}
	sc := &scanner{ix: ix, rf: o.Relation, budget: neighborScanBudget}
	seen := map[nodeKey]struct{}{{NodeNote, start.Path}: {}}
	frontier := []string{start.Path}
	for d := 1; d <= depth && len(frontier) > 0 && !res.VisitCapped && !sc.capped; d++ {
		level := map[nodeKey]*Neighbor{}
		var order []*Neighbor
		for _, p := range frontier {
			sc.edges(p, o.Direction, d == 1, func(ed *Edge, forward bool) bool {
				other, kind := far(ed, forward)
				k := nodeKey{kind, other}
				if _, ok := seen[k]; ok {
					return true
				}
				name := relName(ed.Rel)
				if n, ok := level[k]; ok {
					if n.Via == p { // another edge to the same node from the same parent
						n.Relations = appendUnique(n.Relations, name)
						n.Forward = n.Forward || forward
						n.LinkKinds.add(ed.Kind)
						n.Ambiguous = n.Ambiguous || ed.Ambiguous
					}
					return true
				}
				if len(res.Items)+len(order) >= maxVisit {
					res.VisitCapped = true // keep scanning this parent only to complete the relations
					return true
				}
				n := &Neighbor{Path: other, Kind: kind, Depth: d, Via: p, Relations: []string{name}, Forward: forward,
					LinkKinds: kindSet(ed.Kind), Ambiguous: ed.Ambiguous}
				level[k] = n
				order = append(order, n)
				return true
			})
			if res.VisitCapped || sc.capped {
				break
			}
		}
		sort.Slice(order, func(i, j int) bool {
			if order[i].Path != order[j].Path {
				return order[i].Path < order[j].Path
			}
			return order[i].Kind < order[j].Kind
		})
		frontier = frontier[:0]
		for _, n := range order {
			seen[nodeKey{n.Kind, n.Path}] = struct{}{}
			sort.Strings(n.Relations)
			res.Items = append(res.Items, *n)
			if n.Kind == NodeNote {
				frontier = append(frontier, n.Path)
			}
		}
	}
	res.ScanCapped = sc.capped
	res.Scanned = sc.scanned
	return res
}

// KindSet is a set of link kinds, as bits, so a neighbor carries it without an
// allocation.
type KindSet uint8

func kindSet(k links.Kind) KindSet { return 1 << uint(k) }

func (s *KindSet) add(k links.Kind) { *s |= kindSet(k) }

// Len is how many kinds the set holds.
func (s KindSet) Len() int { return bits.OnesCount8(uint8(s)) }

// Kinds returns the kinds of the set, in value order (wikilink, embed,
// markdown).
func (s KindSet) Kinds() []links.Kind {
	var out []links.Kind
	for k := links.KindWikilink; k <= links.KindMarkdown; k++ {
		if s&kindSet(k) != 0 {
			out = append(out, k)
		}
	}
	return out
}

// NeighborKey is the sort key of a depth-1 neighbor: its path, then its kind.
type NeighborKey struct {
	Path string
	Kind NodeKind
}

// Less reports whether k sorts before o.
func (k NeighborKey) Less(o NeighborKey) bool {
	if k.Path != o.Path {
		return k.Path < o.Path
	}
	return k.Kind < o.Kind
}

// Depth1Options configures NeighborsDepth1.
type Depth1Options struct {
	Direction Direction
	Relation  Relation
	// After, when HasAfter is set, is the key of the last neighbor served: the
	// page starts with the first neighbor that sorts after it. Skip is used
	// only without After: how many neighbors, from the start, the page leaves
	// out (a position, for a cursor whose key was too long to carry).
	After    NeighborKey
	HasAfter bool
	Skip     int
	// Limit is how many neighbors the page holds (at least 1).
	Limit int
}

// Depth1Result is a page of the direct neighbors of a note.
type Depth1Result struct {
	// Items are in key order (path, then kind); Depth is 1 and Via is the note.
	Items []Neighbor
	// Total is the exact number of direct neighbors, whatever the page holds.
	Total int
	// Start is the position, in key order, of the first item (the number of
	// neighbors that sort before it).
	Start int
}

// NeighborsDepth1 lists the direct neighbors of a note in key order, one page
// at a time. Unlike Neighbors it has no visit limit and no edge-scan budget:
// the list is complete however many links the note has, and a page resumes
// from the key of the last neighbor served, so it neither repeats nor skips a
// neighbor when notes change between pages.
//
// The work of a call does not depend on the page: it merges the note's links
// out (a sorted copy, at most MaxNoteRefs) with its links in (already sorted
// by source, read in place, never copied) in one pass over both, which counts
// the total and builds only the page's items. A hub with 20,000 backlinks costs
// 20,000 key comparisons and one page of allocations. It does not refresh; an
// unknown note gives an empty result.
func (ix *Index) NeighborsDepth1(path string, o Depth1Options) Depth1Result {
	limit := max(o.Limit, 1)
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	var res Depth1Result
	start, err := ix.noteLocked(path)
	if err != nil {
		return res
	}
	p := start.Path

	var out, in []Edge
	if o.Direction != DirIn {
		for _, ed := range start.Out {
			if (ed.ToKind == NodeNote && ed.To != p || ed.ToKind != NodeNote) && o.Relation.ok(ed.Rel) {
				out = append(out, ed)
			}
		}
		sort.SliceStable(out, func(i, j int) bool {
			return NeighborKey{out[i].To, out[i].ToKind}.Less(NeighborKey{out[j].To, out[j].ToKind})
		})
	}
	if o.Direction != DirOut {
		in = ix.in[p]
	}
	i, j := 0, 0
	skipIn := func() {
		for j < len(in) && (in[j].From == p || !o.Relation.ok(in[j].Rel)) {
			j++
		}
	}
	for {
		skipIn()
		haveO, haveI := i < len(out), j < len(in)
		if !haveO && !haveI {
			break
		}
		var key NeighborKey
		switch {
		case haveO && haveI:
			ko, ki := NeighborKey{out[i].To, out[i].ToKind}, NeighborKey{in[j].From, NodeNote}
			key = ko
			if ki.Less(ko) {
				key = ki
			}
		case haveO:
			key = NeighborKey{out[i].To, out[i].ToKind}
		default:
			key = NeighborKey{in[j].From, NodeNote}
		}
		rank := res.Total
		res.Total++
		take := len(res.Items) < limit && (o.HasAfter && o.After.Less(key) || !o.HasAfter && rank >= o.Skip)
		var n *Neighbor
		if take {
			n = &Neighbor{Path: key.Path, Kind: key.Kind, Depth: 1, Via: p}
			if len(res.Items) == 0 {
				res.Start = rank
			}
		}
		add := func(ed *Edge, forward bool) {
			if n == nil {
				return
			}
			n.Relations = appendUnique(n.Relations, relName(ed.Rel))
			n.LinkKinds.add(ed.Kind)
			n.Ambiguous = n.Ambiguous || ed.Ambiguous
			n.Forward = n.Forward || forward
		}
		for i < len(out) && (NeighborKey{out[i].To, out[i].ToKind}) == key {
			add(&out[i], true)
			i++
		}
		for {
			skipIn()
			if j >= len(in) || key.Kind != NodeNote || in[j].From != key.Path {
				break
			}
			add(&in[j], false)
			j++
		}
		if n != nil {
			sort.Strings(n.Relations)
			res.Items = append(res.Items, *n)
		}
	}
	if len(res.Items) == 0 {
		res.Start = res.Total // the page starts past the end
	}
	return res
}

func appendUnique(list []string, s string) []string {
	for _, x := range list {
		if x == s {
			return list
		}
	}
	return append(list, s)
}

// Path search results' Reason values.
const (
	ReasonNoPathWithinDepth = "no_path_within_depth"
	ReasonDisconnected      = "disconnected"
	ReasonSearchLimit       = "search_limit_reached"
	ReasonUnknownNote       = "unknown_note" // an endpoint is not an indexed note: see FromKind and ToKind
)

// PathOptions configures ShortestPath. Directed follows links forward only.
// MaxDepth defaults to 6 and has no ceiling of its own, because the visit and
// scan limits bound the work; MaxVisit defaults to 20,000 (at most
// MaxPathVisit).
type PathOptions struct {
	Directed           bool
	Relation           Relation
	MaxDepth, MaxVisit int
}

// PathStep is one hop of a path: the link between From and To. Forward is
// true when From links to To, false when the link goes the other way (an
// undirected search). Relation is RelLinksTo for a plain link.
type PathStep struct {
	From, To, Relation string
	Forward            bool
}

// PathResult is the answer of ShortestPath. When Found is false, Reason is one
// of the Reason* constants. Visited counts the notes the search reached and
// Scanned the edges it examined. With ReasonUnknownNote, FromKind and ToKind
// say what each endpoint is; a note is EndpointNote.
type PathResult struct {
	Found            bool
	Steps            []PathStep
	Reason           string
	Visited, Scanned int
	FromKind, ToKind EndpointKind
}

// ShortestPath finds a path of fewest hops between two notes, iteratively. It
// is deterministic: among the notes one hop closer it takes the smallest by
// path as predecessor, and between two notes it describes the link as
// link.better does. from == to is found with no steps. An endpoint that is
// not an indexed note gives ReasonUnknownNote, with what it is. The depth
// limit gives ReasonNoPathWithinDepth only when notes beyond it exist, and
// ReasonDisconnected when the search ran out of notes first. At most MaxVisit
// notes are reached and 300,000 edges examined: past either, the search stops
// with ReasonSearchLimit, but a target that is a neighbor of the note being
// scanned is still found. It does not refresh.
func (ix *Index) ShortestPath(from, to string, o PathOptions) PathResult {
	maxDepth := o.MaxDepth
	if maxDepth <= 0 {
		maxDepth = defaultPathDepth
	}
	maxVisit := clampOpt(o.MaxVisit, defaultPathVisit, MaxPathVisit)
	dir := DirBoth
	if o.Directed {
		dir = DirOut
	}

	ix.mu.RLock()
	defer ix.mu.RUnlock()
	a, errA := ix.noteLocked(from)
	b, errB := ix.noteLocked(to)
	if errA != nil || errB != nil {
		r := PathResult{Reason: ReasonUnknownNote}
		if errA != nil {
			r.FromKind = ix.classifyLocked(from)
		}
		if errB != nil {
			r.ToKind = ix.classifyLocked(to)
		}
		return r
	}
	if a.Path == b.Path {
		return PathResult{Found: true, Visited: 1}
	}
	sc := &scanner{ix: ix, rf: o.Relation, budget: pathScanBudget}
	pred := map[string]string{a.Path: ""}
	frontier := []string{a.Path}
	result := func(r PathResult) PathResult {
		r.Visited, r.Scanned = len(pred), sc.scanned
		return r
	}
	for d := 0; ; d++ {
		if len(frontier) == 0 {
			return result(PathResult{Reason: ReasonDisconnected})
		}
		if d >= maxDepth {
			// The frontier is as far as the search may go. Notes beyond it
			// make this "too deep"; none makes it "disconnected".
			beyond := false
			for _, p := range frontier {
				sc.edges(p, dir, false, func(ed *Edge, forward bool) bool {
					other, _ := far(ed, forward)
					if _, ok := pred[other]; !ok {
						beyond = true
					}
					return !beyond
				})
				if beyond || sc.capped {
					break
				}
			}
			switch {
			case beyond:
				return result(PathResult{Reason: ReasonNoPathWithinDepth})
			case sc.capped:
				return result(PathResult{Reason: ReasonSearchLimit})
			}
			return result(PathResult{Reason: ReasonDisconnected})
		}
		var next []string
		for _, p := range frontier {
			found, limited := false, false
			sc.edges(p, dir, false, func(ed *Edge, forward bool) bool {
				other, _ := far(ed, forward)
				if _, ok := pred[other]; ok {
					return true
				}
				if other == b.Path { // the target is looked for before any limit
					pred[other] = p
					found = true
					return false
				}
				if limited || len(pred) >= maxVisit {
					limited = true // only the target is still wanted from this note
					return true
				}
				pred[other] = p
				next = append(next, other)
				return true
			})
			if found {
				return result(PathResult{Found: true, Steps: ix.stepsLocked(pred, a.Path, b.Path, dir, o.Relation)})
			}
			if limited || sc.capped {
				return result(PathResult{Reason: ReasonSearchLimit})
			}
		}
		sort.Strings(next)
		frontier = next
	}
}

// stepsLocked rebuilds the path from the predecessor map, start to end.
func (ix *Index) stepsLocked(pred map[string]string, start, end string, dir Direction, rf Relation) []PathStep {
	var rev []string
	for p := end; p != start; p = pred[p] {
		rev = append(rev, p)
	}
	rev = append(rev, start)
	steps := make([]PathStep, 0, len(rev)-1)
	for i := len(rev) - 1; i > 0; i-- {
		u, v := rev[i], rev[i-1]
		var best link
		ix.linksBetween(u, v, dir, rf, func(ed *Edge, forward bool) { best.offer(ed.Rel, forward) })
		steps = append(steps, PathStep{From: u, To: v, Relation: relName(best.rel), Forward: best.forward})
	}
	return steps
}

// Seed is a note an expansion starts from, with its relevance score.
type Seed struct {
	Path  string
	Score float64
}

// ExpandOptions configures Expand. Depth defaults to 2 (at most
// MaxExpandDepth), FanOut to 20 (at most MaxExpandFanOut) and MaxVisit to
// 2,000 (at most MaxExpandVisit).
//
// Scores ranks the neighbors of a node: the query score of a note, keyed by its
// canonical index path (as Search and Canonical return it; another spelling
// is not found). A note absent from the map scores DefaultScore. A NaN score
// counts as 0. The map is only read, and the Index is never called back.
type ExpandOptions struct {
	Direction               Direction
	Depth, FanOut, MaxVisit int
	Relation                Relation
	IncludeTags             bool
	Scores                  map[string]float64
	DefaultScore            float64
}

// Reached is a note an expansion reached.
type Reached struct {
	Path  string
	Depth int // 0 for a seed
	// Score is the seed's score, times TypedHopFactor, PlainHopFactor or
	// TagHopFactor for each hop.
	Score float64
	// Via is the note it was reached from (empty for a seed). Relation is the
	// relation of the link between them (RelLinksTo for a plain link; empty for
	// a seed and for a tag hop). Forward is true when Via links to this note.
	Via, Relation string
	Forward       bool
	// ViaTag is the shared tag when the note was reached by a tag, not a link;
	// empty otherwise.
	ViaTag string
	// More counts the neighbors of this note that were not reached: left out
	// by FanOut or by MaxVisit. Only a note that was expanded has it; a note at
	// the last depth has 0.
	More int
}

// ExpandResult is the answer of Expand.
type ExpandResult struct {
	// Nodes are ordered by depth (seeds first), then Score descending, then
	// path.
	Nodes []Reached
	// Edges are the links used to expand, between returned nodes only, sorted
	// as Graph sorts them. They are those of an expanded note: to the notes it
	// followed, and to notes already reached. A link between two notes of the
	// last depth is not listed.
	Edges []Edge
	// VisitCapped is true when MaxVisit (or MaxExpandSeeds) left out a note
	// that would have been reached. ScanCapped is true when the edge-scan
	// budget (100,000 edges) or the edge limit (10,000) stopped the expansion.
	VisitCapped, ScanCapped bool
	Scanned                 int
}

// Truncated reports whether a limit made the result incomplete.
func (r ExpandResult) Truncated() bool { return r.VisitCapped || r.ScanCapped }

// Expand grows the seeds into a connected set, breadth first and iteratively,
// the way query_graph needs. Each note at a depth below Depth is expanded: its
// distinct neighbor notes that are not reached yet (whatever the number of
// edges between them) are ranked by Scores, then by number of incoming edges,
// then by path, and the best FanOut are followed; FanOut slots are never spent
// on a note already reached. Followed notes beyond MaxVisit are left out. More
// counts the unreached neighbors that were not followed. With IncludeTags a
// note also reaches up to TagHopMaxNotes unreached notes that share a tag
// held by at most TagHopMaxHolders notes (one of its first 32 tags), without
// an edge. A note reached again at its own depth by a higher scoring parent
// takes that parent.
//
// Cost is bounded by the edge-scan budget, whatever the graph: a hub of
// 100,000 neighbors costs one pass over them and a bounded heap, not a
// candidate per neighbor. It does not refresh.
func (ix *Index) Expand(seeds []Seed, o ExpandOptions) ExpandResult {
	depth := clampOpt(o.Depth, defaultExpandDepth, MaxExpandDepth)
	fanOut := clampOpt(o.FanOut, defaultExpandFanOut, MaxExpandFanOut)
	maxVisit := clampOpt(o.MaxVisit, defaultExpandVisit, MaxExpandVisit)
	score := func(p string) float64 {
		v, ok := o.Scores[p]
		if !ok {
			v = o.DefaultScore
		}
		if v != v {
			return 0
		}
		return v
	}

	ix.mu.RLock()
	defer ix.mu.RUnlock()
	var res ExpandResult
	var nodes []Reached
	idx := map[string]int{}
	for _, s := range seeds {
		e, err := ix.noteLocked(s.Path)
		if err != nil {
			continue
		}
		if _, dup := idx[e.Path]; dup {
			continue
		}
		sc := s.Score
		if sc != sc {
			sc = 0
		}
		idx[e.Path] = len(nodes)
		nodes = append(nodes, Reached{Path: e.Path, Score: sc})
	}
	sortReached(nodes)
	if keep := min(maxVisit, MaxExpandSeeds); len(nodes) > keep {
		nodes = nodes[:keep]
		res.VisitCapped = true
	}
	clear(idx)
	for i := range nodes {
		idx[nodes[i].Path] = i
	}

	rf := o.Relation
	sc := &scanner{ix: ix, rf: rf, budget: expandScanBudget}
	seenEdge := map[Edge]struct{}{}
	var edges []Edge
	emit := func(ed Edge) {
		if _, ok := seenEdge[ed]; ok {
			return
		}
		if len(edges) >= maxExpandEdges {
			res.ScanCapped = true
			return
		}
		seenEdge[ed] = struct{}{}
		edges = append(edges, ed)
	}
	var sel selector
	typedSeen := map[string]struct{}{}
	tagFound := map[string]pick{}
	level := make([]int, len(nodes))
	for i := range level {
		level[i] = i
	}
levels:
	for d := 0; d < depth && len(level) > 0; d++ {
		var next []int
		for _, ni := range level {
			if sc.capped {
				break levels
			}
			p := nodes[ni].Path
			base := nodes[ni].Score
			sel.reset(fanOut)
			clear(typedSeen)
			distinct, lastIn := 0, ""
			sc.edges(p, o.Direction, false, func(ed *Edge, forward bool) bool {
				other, _ := far(ed, forward)
				dupIn := false
				if !forward {
					dupIn = lastIn == other
					lastIn = other
				}
				if i, ok := idx[other]; ok {
					emit(*ed)
					// A note reached at this depth by a lower scoring parent
					// takes this one when the hop scores higher.
					if r := &nodes[i]; r.Depth == d+1 && base*TypedHopFactor > r.Score && r.Via != p {
						ix.rescore(r, p, base, o.Direction, rf)
					}
					return true
				}
				// Count each unreached neighbor once, however many edges join it.
				if forward {
					if ed.Rel != "" {
						if _, dup := typedSeen[other]; dup {
							return true
						}
						typedSeen[other] = struct{}{}
						if ix.hasEdge(p, other, true, rf) {
							return true // the plain link is its edge
						}
					}
				} else if dupIn || o.Direction == DirBoth && ix.hasEdge(p, other, false, rf) {
					return true
				}
				distinct++
				sel.offer(pick{path: other, q: score(other), indeg: len(ix.in[other])})
				return true
			})
			admitted := 0
			for _, c := range sel.sorted() {
				if len(nodes) >= maxVisit {
					res.VisitCapped = true
					break
				}
				var best link
				ix.linksBetween(p, c.path, o.Direction, rf, func(ed *Edge, forward bool) {
					best.offer(ed.Rel, forward)
					emit(*ed)
				})
				factor := PlainHopFactor
				if best.rel != "" {
					factor = TypedHopFactor
				}
				idx[c.path] = len(nodes)
				next = append(next, len(nodes))
				nodes = append(nodes, Reached{Path: c.path, Depth: d + 1, Score: base * factor, Via: p, Relation: relName(best.rel), Forward: best.forward})
				admitted++
			}
			if o.IncludeTags {
				for _, c := range ix.tagHopsLocked(p, idx, score, sc, tagFound, &sel) {
					if len(nodes) >= maxVisit {
						res.VisitCapped = true
						break
					}
					idx[c.path] = len(nodes)
					next = append(next, len(nodes))
					nodes = append(nodes, Reached{Path: c.path, Depth: d + 1, Score: base * TagHopFactor, Via: p, ViaTag: c.tag})
				}
			}
			nodes[ni].More = max(0, distinct-admitted)
		}
		sort.Slice(next, func(i, j int) bool { return reachedLess(&nodes[next[i]], &nodes[next[j]]) })
		level = next
	}
	sortReached(nodes)
	res.Edges = edges
	sortEdges(res.Edges)
	res.Nodes = nodes
	res.ScanCapped = res.ScanCapped || sc.capped
	res.Scanned = sc.scanned
	return res
}

// hasEdge reports whether note from has a link to note to that rf accepts.
// plainOnly counts plain links only. It does a binary search in to's incoming list. ix.mu must be held.
func (ix *Index) hasEdge(from, to string, plainOnly bool, rf Relation) bool {
	for _, ed := range edgeRun(ix.in[to], from) {
		if (!plainOnly || ed.Rel == "") && rf.ok(ed.Rel) {
			return true
		}
	}
	return false
}

// rescore makes parent p the way an already reached note r was reached, when
// the best link from p to it scores higher than its current one. ix.mu must be
// held.
func (ix *Index) rescore(r *Reached, p string, base float64, dir Direction, rf Relation) {
	var best link
	ix.linksBetween(p, r.Path, dir, rf, func(ed *Edge, forward bool) { best.offer(ed.Rel, forward) })
	if !best.set {
		return
	}
	factor := PlainHopFactor
	if best.rel != "" {
		factor = TypedHopFactor
	}
	if s := base * factor; s > r.Score {
		r.Score, r.Via, r.Relation, r.Forward, r.ViaTag = s, p, relName(best.rel), best.forward, ""
	}
}

func reachedLess(a, b *Reached) bool {
	if a.Depth != b.Depth {
		return a.Depth < b.Depth
	}
	if a.Score != b.Score {
		return a.Score > b.Score
	}
	return a.Path < b.Path
}

func sortReached(nodes []Reached) {
	sort.Slice(nodes, func(i, j int) bool { return reachedLess(&nodes[i], &nodes[j]) })
}

// pick is a neighbor note being ranked. tag is set on tag hops.
type pick struct {
	path  string
	q     float64
	indeg int
	tag   string
}

// before reports whether a ranks ahead of b: score, then in-degree (the
// number of incoming edges), then path.
func before(a, b pick) bool {
	if a.q != b.q {
		return a.q > b.q
	}
	if a.indeg != b.indeg {
		return a.indeg > b.indeg
	}
	return a.path < b.path
}

// selector keeps the best k picks offered, in O(log k) each and without
// allocating once its buffer has grown. It is a binary heap with the lowest
// ranked pick at the root.
type selector struct {
	k int
	h []pick
}

func (s *selector) reset(k int) {
	s.k = k
	s.h = s.h[:0]
}

func (s *selector) offer(c pick) {
	if len(s.h) < s.k {
		s.h = append(s.h, c)
		for i := len(s.h) - 1; i > 0; {
			p := (i - 1) / 2
			if !before(s.h[p], s.h[i]) {
				break
			}
			s.h[p], s.h[i] = s.h[i], s.h[p]
			i = p
		}
		return
	}
	if s.k == 0 || !before(c, s.h[0]) {
		return
	}
	s.h[0] = c
	n := len(s.h)
	for i := 0; ; {
		l, r := 2*i+1, 2*i+2
		w := l
		if l >= n {
			break
		}
		if r < n && before(s.h[l], s.h[r]) {
			w = r
		}
		if !before(s.h[i], s.h[w]) {
			break
		}
		s.h[i], s.h[w] = s.h[w], s.h[i]
		i = w
	}
}

// sorted returns the kept picks, best first. It reorders the heap, so reset
// before the next use.
func (s *selector) sorted() []pick {
	sort.Slice(s.h, func(i, j int) bool { return before(s.h[i], s.h[j]) })
	return s.h
}

// tagHopsLocked returns up to TagHopMaxNotes notes not yet reached that share
// with p a tag held by at most TagHopMaxHolders notes, best ranked first. A
// note found through several tags names the first in the note's own tag
// order. Each member of a tag set costs one unit of the scan budget. The
// returned slice is only valid until the next use of sel. ix.mu must be held.
func (ix *Index) tagHopsLocked(p string, reached map[string]int, score func(string) float64, sc *scanner, found map[string]pick, sel *selector) []pick {
	e := ix.notes[p]
	if e == nil || len(e.meta.Tags) == 0 {
		return nil
	}
	clear(found)
	for i, t := range e.meta.Tags {
		if i >= maxTagHopTags {
			break
		}
		ts := ix.tagIdx[t]
		if ts == nil || len(ts.paths) == 0 || len(ts.paths) > TagHopMaxHolders {
			continue
		}
		for q := range ts.paths {
			if !sc.take() {
				break
			}
			if q == p {
				continue
			}
			if _, ok := reached[q]; ok {
				continue
			}
			if _, ok := found[q]; !ok {
				found[q] = pick{path: q, q: score(q), indeg: len(ix.in[q]), tag: t}
			}
		}
	}
	sel.reset(TagHopMaxNotes)
	for _, c := range found {
		sel.offer(c)
	}
	return sel.sorted()
}
