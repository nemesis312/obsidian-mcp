package index

import "sort"

// Bounds of GraphPage: a zero or negative argument takes the default, a larger
// one is clamped to the maximum.
const (
	defaultGraphPageNotes = 100
	maxGraphPageNotes     = 500
	defaultPageEdges      = 100
	maxPageEdges          = 1000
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
	// Edges are the page's edges, sorted by (From, ToKind, To, Rel): up to
	// maxEdgesPerNote per note, the first in that order.
	Edges []Edge
	// TotalNotes counts every note that passes the filter, not only this page.
	TotalNotes int
	// Next is the value of after for the next page, the path of the page's last
	// note; empty on the last page.
	Next string
}

// GraphPage returns up to limit notes that pass f and whose path sorts after
// `after` (byte order), with their edges. Because the key is the path, a note
// added or removed between two calls neither repeats nor skips another one.
// Concatenating the pages gives every note and, except the edges cut by
// maxEdgesPerNote, every edge of Graph(). limit defaults to 100 (at most 500)
// and maxEdgesPerNote to 100 (at most 1,000). A caller that must keep a page
// small can drop trailing notes and use the last kept path as the next
// `after`. It does not refresh.
func (ix *Index) GraphPage(f Filter, after string, limit, maxEdgesPerNote int) GraphPage {
	limit = clampOpt(limit, defaultGraphPageNotes, maxGraphPageNotes)
	maxEdges := clampOpt(maxEdgesPerNote, defaultPageEdges, maxPageEdges)
	m := newMatcher(f)

	ix.mu.RLock()
	defer ix.mu.RUnlock()
	var page GraphPage
	var rest []*entry
	for p, e := range ix.notes {
		if !m.match(e) {
			continue
		}
		page.TotalNotes++
		if p > after {
			rest = append(rest, e)
		}
	}
	sort.Slice(rest, func(i, j int) bool { return rest[i].Path < rest[j].Path })
	if len(rest) > limit {
		rest = rest[:limit]
		page.Next = rest[limit-1].Path
	}
	seen := map[GraphNode]bool{}
	for _, e := range rest {
		page.Notes = append(page.Notes, PageNote{
			Path: e.Path, Title: e.meta.Title, Project: e.meta.Project, Type: e.meta.Type,
			OutTotal: len(e.Out), EdgesTruncated: len(e.Out) > maxEdges,
		})
		page.Nodes = append(page.Nodes, GraphNode{ID: e.Path, Kind: NodeNote, Project: e.meta.Project, Type: e.meta.Type})
		out := append([]Edge(nil), e.Out...)
		sortEdges(out)
		if len(out) > maxEdges {
			out = out[:maxEdges]
		}
		for _, ed := range out {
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
	}
	sort.Slice(page.Nodes, func(i, j int) bool {
		if page.Nodes[i].Kind != page.Nodes[j].Kind {
			return page.Nodes[i].Kind < page.Nodes[j].Kind
		}
		return page.Nodes[i].ID < page.Nodes[j].ID
	})
	return page
}
