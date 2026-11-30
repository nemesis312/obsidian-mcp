package index

import "sort"

// Overview bounds: Top defaults to 10 and is at most 25.
const (
	defaultOverviewTop = 10
	maxOverviewTop     = 25
)

// OverviewOptions configures Overview. The scope limits the note counts and
// the lists; degrees are always measured on the whole graph.
type OverviewOptions struct {
	Scope Scope
	Top   int
}

// Hub is a note with many neighbors.
type Hub struct {
	Path string
	// Degree is the number of distinct other notes the note links or that link
	// it; In and Out count the two sides (a note on both sides is in both and
	// once in Degree). Attachments and ghosts are not neighbors: Attachments is
	// the number of distinct attachments the note links, apart.
	Degree, In, Out, Attachments int
}

// NameCount is a name and how many times it is used.
type NameCount struct {
	Name  string
	Count int
}

// Overview summarizes the vault. Every count except Attachments is over the
// notes that pass the scope, as sources of links.
type Overview struct {
	Notes int
	// Attachments is the number of attachment files in the whole vault.
	Attachments int
	// NoteLinks counts the distinct (source note, target note) pairs: a plain
	// and a typed link to the same note count once, a self-link not at all.
	// AttachmentLinks counts the distinct (source, attachment) pairs and
	// UnresolvedLinks the distinct (source, unresolved target) pairs.
	NoteLinks, AttachmentLinks, UnresolvedLinks int
	// TypedLinks counts the edges that carry a relation, whatever they point
	// to, one per (source, target, relation).
	TypedLinks int
	// UnresolvedTargets is the number of distinct unresolved targets those
	// notes link. Orphans is len(OrphansIn(scope)). Partial counts the notes
	// indexed in part.
	UnresolvedTargets, Orphans, Partial int
	// The lists hold at most Top entries, most used first, ties by name. Hubs
	// are ranked by Degree, ties by path.
	Hubs      []Hub
	TopTags   []TagCount
	Relations []NameCount // typed edges per relation name
	Projects  []NameCount
	Types     []NameCount
}

// Overview counts the vault in one pass over its notes and edges under one
// read lock. It does not refresh.
func (ix *Index) Overview(o OverviewOptions) Overview {
	top := clampOpt(o.Top, defaultOverviewTop, maxOverviewTop)
	m := newMatcher(o.Scope)

	ix.mu.RLock()
	defer ix.mu.RUnlock()
	ov := Overview{Attachments: len(ix.atts)}
	ghosts := map[string]struct{}{}
	rels := map[string]int{}
	projects := map[string]int{}
	types := map[string]int{}
	tags := map[string]int{}
	stampOut := map[nodeKey]int{} // far end -> last note number whose links reached it
	stampAny := map[string]int{}  // note -> last note number it counted as a neighbor of
	var hubs []Hub
	n := 0
	for p, e := range ix.notes {
		if !m.match(e) {
			continue
		}
		n++
		ov.Notes++
		if e.meta.Partial {
			ov.Partial++
		}
		if len(e.Out) == 0 && len(ix.in[p]) == 0 {
			ov.Orphans++
		}
		if e.meta.Project != "" {
			projects[e.meta.Project]++
		}
		if e.meta.Type != "" {
			types[e.meta.Type]++
		}
		for _, t := range e.meta.Tags {
			tags[t]++
		}
		h := Hub{Path: p}
		for i := range e.Out {
			ed := &e.Out[i]
			if ed.Rel != "" {
				ov.TypedLinks++
				rels[ed.Rel]++
			}
			if ed.ToKind == NodeNote && ed.To == p {
				continue
			}
			k := nodeKey{ed.ToKind, ed.To}
			if stampOut[k] == n {
				continue
			}
			stampOut[k] = n
			switch ed.ToKind {
			case NodeGhost:
				ghosts[ed.To] = struct{}{}
				ov.UnresolvedLinks++
			case NodeAttachment:
				ov.AttachmentLinks++
				h.Attachments++
			default:
				ov.NoteLinks++
				h.Out++
				if stampAny[ed.To] != n {
					stampAny[ed.To] = n
					h.Degree++
				}
			}
		}
		in := ix.in[p]
		for i := range in {
			if in[i].From == p || (i > 0 && in[i-1].From == in[i].From) {
				continue // a self-link, or another edge of the same source (sorted by From)
			}
			h.In++
			if stampAny[in[i].From] != n {
				stampAny[in[i].From] = n
				h.Degree++
			}
		}
		if h.Degree > 0 {
			hubs = append(hubs, h)
		}
	}
	ov.UnresolvedTargets = len(ghosts)
	sort.Slice(hubs, func(i, j int) bool {
		if hubs[i].Degree != hubs[j].Degree {
			return hubs[i].Degree > hubs[j].Degree
		}
		return hubs[i].Path < hubs[j].Path
	})
	ov.Hubs = hubs[:min(top, len(hubs))]
	for _, c := range topCounts(tags, top) {
		ov.TopTags = append(ov.TopTags, TagCount{Tag: c.Name, Count: c.Count})
	}
	ov.Relations = topCounts(rels, top)
	ov.Projects = topCounts(projects, top)
	ov.Types = topCounts(types, top)
	return ov
}

// topCounts returns the n most used names, ties by name.
func topCounts(m map[string]int, n int) []NameCount {
	if len(m) == 0 {
		return nil
	}
	out := make([]NameCount, 0, len(m))
	for k, v := range m {
		out = append(out, NameCount{k, v})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Name < out[j].Name
	})
	return out[:min(n, len(out))]
}
