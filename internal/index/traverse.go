package index

import (
	"container/heap"
	"sort"
	"strings"

	"github.com/nemesis312/obsidian-mcp/internal/markdown"
)

// RelLinksTo is the relation name that selects plain links (an Edge with an
// empty Rel). Neighbor.Relations spells a plain link this way; every other
// relation field (PathStep.Relation, Reached.Relation, Edge.Rel) leaves a
// plain link empty.
const RelLinksTo = "links_to"

// Path search results' Reason values.
const (
	ReasonNoPathWithinDepth = "no_path_within_depth"
	ReasonDisconnected      = "disconnected"
	ReasonSearchLimit       = "search_limit_reached"
	ReasonUnknownNote       = "unknown_note" // an endpoint is not an indexed note
)

// Defaults and ceilings of the traversals. A zero or negative option takes
// the default; a larger one is clamped to the ceiling, so a caller that
// forgets to bound a request cannot make the index walk the whole vault.
const (
	defaultNeighborDepth = 1
	maxNeighborDepth     = 10
	defaultNeighborVisit = 10_000
	defaultPathDepth     = 6
	defaultPathVisit     = 20_000
	defaultExpandDepth   = 2
	maxExpandDepth       = 10
	defaultExpandFanOut  = 20
	maxExpandFanOut      = 1000
	defaultExpandVisit   = 2_000
	maxVisitCeiling      = 100_000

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

// relFilter selects edges by relation. The zero value selects every edge.
type relFilter struct {
	set   bool
	plain bool
	name  string
	bad   bool // a name that no relation can have: selects nothing
}

func newRelFilter(s string) relFilter {
	s = strings.TrimSpace(s)
	if s == "" {
		return relFilter{}
	}
	if strings.EqualFold(s, RelLinksTo) {
		return relFilter{set: true, plain: true}
	}
	n, ok := markdown.NormalizeRelationName(s)
	if !ok {
		return relFilter{set: true, bad: true}
	}
	return relFilter{set: true, name: n}
}

func (r relFilter) ok(rel string) bool {
	switch {
	case !r.set:
		return true
	case r.bad:
		return false
	case r.plain:
		return rel == ""
	}
	return rel == r.name
}

// scanLocked calls fn for every edge that touches note p and that dir and rf
// allow, once per edge, in a fixed order: links out in source order, then
// links in sorted by source. other is the note, attachment or ghost at the
// far end; forward is true for a link out of p. Self-links are skipped, and so
// are attachments and ghosts unless leaves is set. ix.mu must be held.
func (ix *Index) scanLocked(p string, dir Direction, rf relFilter, leaves bool, fn func(other string, kind NodeKind, rel string, forward bool)) {
	if dir != DirIn {
		if e := ix.notes[p]; e != nil {
			for i := range e.Out {
				ed := &e.Out[i]
				if ed.ToKind != NodeNote {
					if !leaves || !rf.ok(ed.Rel) {
						continue
					}
				} else if ed.To == p || !rf.ok(ed.Rel) {
					continue
				}
				fn(ed.To, ed.ToKind, ed.Rel, true)
			}
		}
	}
	if dir != DirOut {
		in := ix.in[p]
		for i := range in {
			ed := &in[i]
			if ed.From == p || !rf.ok(ed.Rel) {
				continue
			}
			fn(ed.From, NodeNote, ed.Rel, false)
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

type nodeKey struct {
	kind NodeKind
	path string
}

// NeighborOptions configures Neighbors. Depth defaults to 1 (at most 10) and
// MaxVisit to 10,000 (at most 100,000). Relation selects edges: "" every edge,
// "links_to" plain links, otherwise a relation name (normalized like the
// frontmatter's).
type NeighborOptions struct {
	Direction Direction
	Depth     int
	Relation  string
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
	// the direction and relation filter allow, sorted and without repeats. A
	// plain link is RelLinksTo.
	Relations []string
	// Forward is true when Via links to this node (a link out of Via).
	Forward bool
}

// Neighbors walks the links around a note, breadth first and iteratively. The
// result is ordered by depth, then path. Notes are expanded; attachments and
// ghosts appear at depth 1 only, as leaves. A note is listed once, never the
// start note, however many edges reach it. At most MaxVisit nodes are listed;
// when more exist visitCapped is true, the kept ones are the first found in a
// fixed order, and no further level is walked. A hub costs O(MaxVisit) to
// find and O(its degree) to describe. It does not refresh; an unknown note
// gives nil.
func (ix *Index) Neighbors(path string, o NeighborOptions) (items []Neighbor, visitCapped bool) {
	depth := clampOpt(o.Depth, defaultNeighborDepth, maxNeighborDepth)
	maxVisit := clampOpt(o.MaxVisit, defaultNeighborVisit, maxVisitCeiling)
	rf := newRelFilter(o.Relation)

	ix.mu.RLock()
	defer ix.mu.RUnlock()
	start, err := ix.noteLocked(path)
	if err != nil {
		return nil, false
	}
	seen := map[nodeKey]struct{}{{NodeNote, start.Path}: {}}
	frontier := []string{start.Path}
	for d := 1; d <= depth && len(frontier) > 0 && !visitCapped; d++ {
		level := map[nodeKey]*Neighbor{}
		var order []*Neighbor
		for _, p := range frontier {
			ix.scanLocked(p, o.Direction, rf, d == 1, func(other string, kind NodeKind, rel string, forward bool) {
				k := nodeKey{kind, other}
				if _, ok := seen[k]; ok {
					return
				}
				name := rel
				if name == "" {
					name = RelLinksTo
				}
				if n, ok := level[k]; ok {
					if n.Via == p { // another edge to the same node from the same parent
						n.Relations = appendUnique(n.Relations, name)
						n.Forward = n.Forward || forward
					}
					return
				}
				if len(items)+len(order) >= maxVisit {
					visitCapped = true
					return
				}
				n := &Neighbor{Path: other, Kind: kind, Depth: d, Via: p, Relations: []string{name}, Forward: forward}
				level[k] = n
				order = append(order, n)
			})
			if visitCapped {
				break // the rest of this parent was scanned only to complete the relations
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
			items = append(items, *n)
			if n.Kind == NodeNote {
				frontier = append(frontier, n.Path)
			}
		}
	}
	return items, visitCapped
}

func appendUnique(list []string, s string) []string {
	for _, x := range list {
		if x == s {
			return list
		}
	}
	return append(list, s)
}

func clampOpt(v, def, ceiling int) int {
	if v <= 0 {
		return def
	}
	return min(v, ceiling)
}

// PathOptions configures ShortestPath. Directed follows links forward only.
// MaxDepth defaults to 6 and MaxVisit to 20,000 (at most 100,000); MaxDepth
// has no other ceiling because MaxVisit bounds the work. Relation is as in
// NeighborOptions.
type PathOptions struct {
	Directed           bool
	Relation           string
	MaxDepth, MaxVisit int
}

// PathStep is one hop of a path: the link between From and To. Forward is
// true when From links to To, false when the link goes the other way (an
// undirected search). Relation is empty for a plain link.
type PathStep struct {
	From, To, Relation string
	Forward            bool
}

// PathResult is the answer of ShortestPath. When Found is false, Reason is one
// of the Reason* constants. Visited counts the notes the search reached.
type PathResult struct {
	Found   bool
	Steps   []PathStep
	Reason  string
	Visited int
}

// ShortestPath finds a path of fewest hops between two notes, iteratively. It
// is deterministic: among the notes one hop closer it takes the smallest by
// path as predecessor, and between two notes it describes the link as
// link.better does. from == to is found with no steps. An endpoint that is
// not an indexed note (a ghost, an attachment, a missing name) gives
// ReasonUnknownNote. When the depth limit stops a search that still had notes
// to expand, the Reason is ReasonNoPathWithinDepth, even if those notes lead
// nowhere. It does not refresh.
func (ix *Index) ShortestPath(from, to string, o PathOptions) PathResult {
	maxDepth := o.MaxDepth
	if maxDepth <= 0 {
		maxDepth = defaultPathDepth
	}
	maxVisit := clampOpt(o.MaxVisit, defaultPathVisit, maxVisitCeiling)
	dir := DirBoth
	if o.Directed {
		dir = DirOut
	}
	rf := newRelFilter(o.Relation)

	ix.mu.RLock()
	defer ix.mu.RUnlock()
	a, errA := ix.noteLocked(from)
	b, errB := ix.noteLocked(to)
	if errA != nil || errB != nil {
		return PathResult{Reason: ReasonUnknownNote}
	}
	if a.Path == b.Path {
		return PathResult{Found: true, Visited: 1}
	}
	pred := map[string]string{a.Path: ""}
	frontier := []string{a.Path}
	for d := 0; ; d++ {
		if len(frontier) == 0 {
			return PathResult{Reason: ReasonDisconnected, Visited: len(pred)}
		}
		if d >= maxDepth {
			return PathResult{Reason: ReasonNoPathWithinDepth, Visited: len(pred)}
		}
		var next []string
		found, limited := false, false
		for _, p := range frontier {
			ix.scanLocked(p, dir, rf, false, func(other string, _ NodeKind, _ string, _ bool) {
				if found || limited {
					return
				}
				if _, ok := pred[other]; ok {
					return
				}
				if len(pred) >= maxVisit {
					limited = true
					return
				}
				pred[other] = p
				if other == b.Path {
					found = true
					return
				}
				next = append(next, other)
			})
			if found {
				return PathResult{Found: true, Steps: ix.stepsLocked(pred, a.Path, b.Path, dir, rf), Visited: len(pred)}
			}
			if limited {
				return PathResult{Reason: ReasonSearchLimit, Visited: len(pred)}
			}
		}
		sort.Strings(next)
		frontier = next
	}
}

// stepsLocked rebuilds the path from the predecessor map, start to end.
func (ix *Index) stepsLocked(pred map[string]string, start, end string, dir Direction, rf relFilter) []PathStep {
	var rev []string
	for p := end; p != start; p = pred[p] {
		rev = append(rev, p)
	}
	rev = append(rev, start)
	steps := make([]PathStep, 0, len(rev)-1)
	for i := len(rev) - 1; i > 0; i-- {
		u, v := rev[i], rev[i-1]
		var best link
		ix.scanLocked(u, dir, rf, false, func(other string, _ NodeKind, rel string, forward bool) {
			if other == v {
				best.offer(rel, forward)
			}
		})
		steps = append(steps, PathStep{From: u, To: v, Relation: best.rel, Forward: best.forward})
	}
	return steps
}

// Seed is a note an expansion starts from, with its relevance score.
type Seed struct {
	Path  string
	Score float64
}

// ExpandOptions configures Expand. Depth defaults to 2 (at most 10), FanOut
// to 20 (at most 1,000) and MaxVisit to 2,000 (at most 100,000). Score ranks
// the neighbors of a node (higher first; nil scores every note 0); it runs
// under the index lock and must not call the Index.
type ExpandOptions struct {
	Direction               Direction
	Depth, FanOut, MaxVisit int
	Relation                string
	IncludeTags             bool
	Score                   func(path string) float64
}

// Reached is a note an expansion reached.
type Reached struct {
	Path  string
	Depth int // 0 for a seed
	// Score is the seed's score, times TypedHopFactor, PlainHopFactor or
	// TagHopFactor for each hop.
	Score float64
	// Via is the note it was reached from (empty for a seed). Relation is the
	// relation of the link between them, empty for a plain link; for a tag hop
	// it is the shared tag. Forward is true when Via links to this note.
	Via, Relation string
	Forward       bool
	// ViaTag is true when the note was reached by a shared tag, not a link.
	ViaTag bool
	// More counts the neighbors of this note that FanOut left out. It is set
	// only on notes that were expanded; a note at the last depth has 0.
	More int
}

// Expand grows the seeds into a connected set, breadth first and iteratively,
// the way query_graph needs. Each note at a depth below Depth is expanded: its
// distinct neighbor notes (whatever the number of edges between them) are
// ranked by Score, then by number of incoming edges, then by path, and only
// the best FanOut are followed; the rest is counted in More. A followed note
// that was already reached adds an edge and no node. At most MaxVisit notes
// are reached (seeds included, seeds first). With IncludeTags a note also
// reaches up to TagHopMaxNotes notes that share a tag held by at most
// TagHopMaxHolders notes, without an edge.
//
// nodes are ordered by depth (seeds first), then Score descending, then path.
// edges are the links used (every link between an expanded note and a followed
// one, so at most FanOut neighbors per expanded note), sorted as Graph sorts
// them; the caller keeps those between the notes it returns. visited is
// len(nodes). A hub costs O(degree log FanOut). It does not refresh.
func (ix *Index) Expand(seeds []Seed, o ExpandOptions) (nodes []Reached, edges []Edge, visited int) {
	depth := clampOpt(o.Depth, defaultExpandDepth, maxExpandDepth)
	fanOut := clampOpt(o.FanOut, defaultExpandFanOut, maxExpandFanOut)
	maxVisit := clampOpt(o.MaxVisit, defaultExpandVisit, maxVisitCeiling)
	rf := newRelFilter(o.Relation)
	score := o.Score
	if score == nil {
		score = func(string) float64 { return 0 }
	}

	ix.mu.RLock()
	defer ix.mu.RUnlock()

	idx := map[string]int{}
	for _, s := range seeds {
		e, err := ix.noteLocked(s.Path)
		if err != nil {
			continue
		}
		if _, dup := idx[e.Path]; dup {
			continue
		}
		idx[e.Path] = len(nodes)
		nodes = append(nodes, Reached{Path: e.Path, Score: s.Score})
	}
	sortReached(nodes)
	if len(nodes) > maxVisit {
		for _, n := range nodes[maxVisit:] {
			delete(idx, n.Path)
		}
		nodes = nodes[:maxVisit]
	}
	for i := range nodes {
		idx[nodes[i].Path] = i
	}

	seenEdge := map[Edge]struct{}{}
	level := make([]int, len(nodes))
	for i := range level {
		level[i] = i
	}
	for d := 0; d < depth && len(level) > 0; d++ {
		var next []int
		for _, ni := range level {
			p := nodes[ni].Path
			picked, total := ix.pickLocked(p, o.Direction, rf, fanOut, score)
			nodes[ni].More = total - len(picked)
			base := nodes[ni].Score
			pickedSet := make(map[string]struct{}, len(picked))
			for _, c := range picked {
				pickedSet[c.path] = struct{}{}
				factor := PlainHopFactor
				if c.best.rel != "" {
					factor = TypedHopFactor
				}
				ix.reach(&nodes, idx, &next, maxVisit, d+1, Reached{
					Path: c.path, Depth: d + 1, Score: base * factor,
					Via: p, Relation: c.best.rel, Forward: c.best.forward,
				})
			}
			ix.edgesLocked(p, o.Direction, rf, pickedSet, seenEdge, &edges)
			if o.IncludeTags {
				for _, c := range ix.tagHopsLocked(p, idx, score) {
					ix.reach(&nodes, idx, &next, maxVisit, d+1, Reached{
						Path: c.path, Depth: d + 1, Score: base * TagHopFactor,
						Via: p, Relation: c.tag, ViaTag: true,
					})
				}
			}
		}
		sort.Slice(next, func(i, j int) bool { return reachedLess(&nodes[next[i]], &nodes[next[j]]) })
		level = next
	}
	sortReached(nodes)
	sortEdges(edges)
	return nodes, edges, len(nodes)
}

// reach adds r to nodes, or improves the entry of a note already reached at
// the same depth when r scores higher. A note reached at a lower depth, or
// beyond maxVisit, is left alone.
func (ix *Index) reach(nodes *[]Reached, idx map[string]int, next *[]int, maxVisit, depth int, r Reached) {
	if i, ok := idx[r.Path]; ok {
		n := &(*nodes)[i]
		if n.Depth == depth && r.Score > n.Score {
			more := n.More
			*n = r
			n.More = more
		}
		return
	}
	if len(*nodes) >= maxVisit {
		return
	}
	idx[r.Path] = len(*nodes)
	*next = append(*next, len(*nodes))
	*nodes = append(*nodes, r)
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

// cand is a neighbor note being ranked.
type cand struct {
	path  string
	q     float64
	indeg int
	best  link
	tag   string
}

// rankedBefore reports whether a ranks ahead of b: score, then in-degree (the
// number of incoming edges), then path.
func rankedBefore(a, b *cand) bool {
	if a.q != b.q {
		return a.q > b.q
	}
	if a.indeg != b.indeg {
		return a.indeg > b.indeg
	}
	return a.path < b.path
}

// worstFirst is a heap whose root is the lowest ranked candidate.
type worstFirst []*cand

func (h worstFirst) Len() int           { return len(h) }
func (h worstFirst) Less(i, j int) bool { return rankedBefore(h[j], h[i]) }
func (h worstFirst) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *worstFirst) Push(x any)        { *h = append(*h, x.(*cand)) }
func (h *worstFirst) Pop() any {
	old := *h
	x := old[len(old)-1]
	*h = old[:len(old)-1]
	return x
}

// selector keeps the best k candidates offered, in O(log k) each.
type selector struct {
	k int
	h worstFirst
}

func (s *selector) offer(c *cand) {
	if len(s.h) < s.k {
		heap.Push(&s.h, c)
		return
	}
	if rankedBefore(c, s.h[0]) {
		s.h[0] = c
		heap.Fix(&s.h, 0)
	}
}

// best returns the kept candidates, best first.
func (s *selector) best() []*cand {
	out := append([]*cand(nil), s.h...)
	sort.Slice(out, func(i, j int) bool { return rankedBefore(out[i], out[j]) })
	return out
}

// pickLocked ranks the distinct neighbor notes of p and returns the best k and
// how many there are. ix.mu must be held.
func (ix *Index) pickLocked(p string, dir Direction, rf relFilter, k int, score func(string) float64) (picked []*cand, total int) {
	cands := map[string]*cand{}
	ix.scanLocked(p, dir, rf, false, func(other string, _ NodeKind, rel string, forward bool) {
		c := cands[other]
		if c == nil {
			c = &cand{path: other, q: score(other), indeg: len(ix.in[other])}
			cands[other] = c
		}
		c.best.offer(rel, forward)
	})
	sel := selector{k: k}
	for _, c := range cands {
		sel.offer(c)
	}
	return sel.best(), len(cands)
}

// edgesLocked appends, once each, the edges between p and the notes in set
// that dir and rf allow. ix.mu must be held.
func (ix *Index) edgesLocked(p string, dir Direction, rf relFilter, set map[string]struct{}, seen map[Edge]struct{}, out *[]Edge) {
	add := func(e Edge) {
		if _, ok := seen[e]; ok {
			return
		}
		seen[e] = struct{}{}
		*out = append(*out, e)
	}
	if dir != DirIn {
		if e := ix.notes[p]; e != nil {
			for _, ed := range e.Out {
				if ed.ToKind != NodeNote || ed.To == p || !rf.ok(ed.Rel) {
					continue
				}
				if _, ok := set[ed.To]; ok {
					add(ed)
				}
			}
		}
	}
	if dir != DirOut {
		for _, ed := range ix.in[p] {
			if ed.From == p || !rf.ok(ed.Rel) {
				continue
			}
			if _, ok := set[ed.From]; ok {
				add(ed)
			}
		}
	}
}

// tagHopsLocked returns up to TagHopMaxNotes notes not yet reached that share
// with p a tag held by at most TagHopMaxHolders notes, best ranked first. A
// note found through several tags names the first in tag order. ix.mu must be
// held.
func (ix *Index) tagHopsLocked(p string, reached map[string]int, score func(string) float64) []*cand {
	e := ix.notes[p]
	if e == nil || len(e.meta.Tags) == 0 {
		return nil
	}
	tags := append([]string(nil), e.meta.Tags...)
	sort.Strings(tags)
	found := map[string]*cand{}
	for _, t := range tags {
		ts := ix.tagIdx[t]
		if ts == nil || len(ts.paths) == 0 || len(ts.paths) > TagHopMaxHolders {
			continue
		}
		for q := range ts.paths {
			if q == p {
				continue
			}
			if _, ok := reached[q]; ok {
				continue
			}
			if found[q] == nil { // tags are sorted: the first one found is the smallest
				found[q] = &cand{path: q, q: score(q), indeg: len(ix.in[q]), tag: t}
			}
		}
	}
	sel := selector{k: TagHopMaxNotes}
	for _, c := range found {
		sel.offer(c)
	}
	return sel.best()
}
