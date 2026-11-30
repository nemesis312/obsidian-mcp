package index

import "sort"

// Bounds of GraphPage: a zero or negative argument takes the default, a larger
// one is clamped to the maximum.
const (
	defaultGraphPageNotes = 100
	MaxGraphPageNotes     = 500
	defaultPageNoteEdges  = 100
	MaxPageNoteEdges      = 250
	defaultPageEdges      = 1_000
	MaxPageEdges          = 5_000
)

// PageNote is a source note of a graph page.
type PageNote struct {
	Path, Title, Project, Type string
	// OutTotal is the number of the note's outgoing edges; EdgesTruncated is
	// true when the page holds fewer of them.
	OutTotal       int
	EdgesTruncated bool
}

// GraphPage is one page of the vault graph, paged by source note.
type GraphPage struct {
	// Notes are the page's source notes, sorted by path.
	Notes []PageNote
	// Nodes are those notes (with Project and Type) and the ghosts and
	// attachments the page's edges reach, sorted by (Kind, ID).
	Nodes []GraphNode
	// Edges are the page's edges, sorted by (From, ToKind, To, Rel).
	Edges []Edge
	// TotalNotes counts every note that passes the scope, not only this page.
	TotalNotes int
	// Next is the value of after for the next page, the path of the page's last
	// note; empty on the last page.
	Next string
	// Start is the ordinal (from 0) of the page's first note among the notes
	// that pass the scope, in path order: the number of in-scope notes before
	// it. Start+len(Notes) is where an offset cursor for the next page points.
	Start int
}

// GraphPage returns the notes that pass s and whose path sorts after `after`
// (byte order), with their edges. Because the key is the path, a note added or
// removed between two calls neither repeats nor skips another one. The page
// ends at limit notes, or earlier, on a note boundary, when the next note's
// edges would take it past maxEdges in all; Next then names the last note
// kept. A note with more edges than maxEdgesPerNote, or than the whole budget,
// keeps its first edges in (ToKind, To, Rel) order, is flagged EdgesTruncated,
// and a note larger than the budget is returned alone. So concatenating the
// pages gives every note and, except the edges cut by those two limits, every
// edge of Graph(). limit defaults to 100 (at most MaxGraphPageNotes),
// maxEdgesPerNote to 100 (at most MaxPageNoteEdges) and maxEdges to 1,000 (at
// most MaxPageEdges). It does not refresh. Finding the page is a binary
// search; the cost is the page, plus one pass over the notes to count
// TotalNotes when s is not the zero Scope.
func (ix *Index) GraphPage(s Scope, after string, limit, maxEdgesPerNote, maxEdges int) GraphPage {
	return ix.GraphPageFrom(s, after, 0, limit, maxEdgesPerNote, maxEdges)
}

// GraphPageFrom is GraphPage with a second way to say where the page starts:
// when skip is above 0 the page starts at the in-scope note with that ordinal
// (the first skip in-scope notes are passed over) and after is ignored. It
// serves a caller whose key (a path) is too long to carry: the ordinal is the
// fallback, and it can repeat or skip notes if notes were added or removed
// since it was taken. Finding the start costs one pass over the notes before
// it when s is not the zero Scope.
func (ix *Index) GraphPageFrom(s Scope, after string, skip, limit, maxEdgesPerNote, maxEdges int) GraphPage {
	limit = clampOpt(limit, defaultGraphPageNotes, MaxGraphPageNotes)
	perNote := clampOpt(maxEdgesPerNote, defaultPageNoteEdges, MaxPageNoteEdges)
	budget := clampOpt(maxEdges, defaultPageEdges, MaxPageEdges)
	m := newMatcher(s)

	ix.mu.RLock()
	defer ix.mu.RUnlock()
	var page GraphPage
	if m.all {
		page.TotalNotes = len(ix.sorted)
	} else {
		for _, e := range ix.notes {
			if m.match(e) {
				page.TotalNotes++
			}
		}
	}
	var i int
	if skip > 0 {
		i = len(ix.sorted)
		if m.all {
			i = min(skip, len(ix.sorted))
			page.Start = i
		} else {
			count := 0
			for j, p := range ix.sorted {
				if count == skip {
					i = j
					break
				}
				if e := ix.notes[p]; e != nil && m.match(e) {
					count++
				}
			}
			page.Start = count
		}
	} else {
		i = sort.Search(len(ix.sorted), func(i int) bool { return ix.sorted[i] > after })
		if m.all {
			page.Start = i
		} else {
			for _, p := range ix.sorted[:i] {
				if e := ix.notes[p]; e != nil && m.match(e) {
					page.Start++
				}
			}
		}
	}
	seen := map[GraphNode]bool{}
	used := 0
	for ; i < len(ix.sorted); i++ {
		e := ix.notes[ix.sorted[i]]
		if e == nil || !m.match(e) {
			continue
		}
		if len(page.Notes) == limit {
			page.Next = page.Notes[len(page.Notes)-1].Path
			break
		}
		keep := min(len(e.Out), perNote)
		if len(page.Notes) > 0 && used+keep > budget {
			page.Next = page.Notes[len(page.Notes)-1].Path
			break
		}
		keep = min(keep, budget-used)
		page.Notes = append(page.Notes, PageNote{
			Path: e.Path, Title: e.meta.Title, Project: e.meta.Project, Type: e.meta.Type,
			OutTotal: len(e.Out), EdgesTruncated: len(e.Out) > keep,
		})
		page.Nodes = append(page.Nodes, GraphNode{ID: e.Path, Kind: NodeNote, Project: e.meta.Project, Type: e.meta.Type})
		out := append([]Edge(nil), e.Out...)
		sortEdges(out)
		for _, ed := range out[:keep] {
			page.Edges = append(page.Edges, ed)
			if ed.ToKind == NodeNote {
				continue
			}
			n := GraphNode{ID: ed.To, Kind: ed.ToKind}
			if !seen[n] {
				seen[n] = true
				page.Nodes = append(page.Nodes, n)
			}
		}
		used += keep
	}
	sort.Slice(page.Nodes, func(i, j int) bool {
		if page.Nodes[i].Kind != page.Nodes[j].Kind {
			return page.Nodes[i].Kind < page.Nodes[j].Kind
		}
		return page.Nodes[i].ID < page.Nodes[j].ID
	})
	return page
}
