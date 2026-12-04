package index

import (
	"sort"

	"github.com/nemesis312/obsidian-mcp/v2/internal/links"
)

// MaxUnresolvedSources is the most source notes an Unresolved entry lists.
const MaxUnresolvedSources = 5

// OrphansIn returns, sorted, the notes that pass f and have no outgoing edge
// of any kind and no edge from another note. The filter scopes only the
// listing: a note inside the folder that is linked from outside it is not an
// orphan. OrphansIn(Scope{}) is what Orphans returns. It does not refresh.
func (ix *Index) OrphansIn(s Scope) []string {
	m := newMatcher(s)
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	out := []string{}
	for p, e := range ix.notes {
		if len(e.Out) == 0 && len(ix.in[p]) == 0 && m.match(e) {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

// Unresolved is a link target that names no note or attachment, with the
// notes that link it.
type Unresolved struct {
	// Target is the normalized key of the target ("ghost" for [[Ghost]] and
	// [[ghost.md]] alike). Example is the first spelling found, in source path
	// order, as the target text a person writes ("Ghost Two.md" for
	// [x](Ghost%20Two.md)), without the link syntax, heading or alias: what
	// the agent should create. Raw is the link as written in that note.
	Target, Example, Raw string
	// Links counts the edges to the target: one per source note and relation,
	// so a note that links it plainly and through a relation counts twice.
	Links int
	// Sources holds up to MaxUnresolvedSources source notes, by path;
	// SourcesTotal is how many distinct notes link the target.
	Sources      []string
	SourcesTotal int
}

// UnresolvedTargets groups the ghost edges of the notes that pass f by target,
// typed links included. Sorted by Links, most first, then Target, so a page is
// a prefix of the list and a cursor can be (Links, Target). The filter applies
// to the source notes. It does not refresh.
func (ix *Index) UnresolvedTargets(s Scope) []Unresolved {
	m := newMatcher(s)
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	paths := make([]string, 0, len(ix.notes))
	for p, e := range ix.notes {
		if m.match(e) {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	byTarget := map[string]*Unresolved{}
	lastSource := map[string]string{}
	for _, p := range paths {
		for i := range ix.notes[p].Out {
			ed := &ix.notes[p].Out[i]
			if ed.ToKind != NodeGhost {
				continue
			}
			u := byTarget[ed.To]
			if u == nil {
				u = &Unresolved{Target: ed.To, Example: exampleOf(ed), Raw: ed.Raw}
				byTarget[ed.To] = u
			}
			u.Links++
			if lastSource[ed.To] != p {
				lastSource[ed.To] = p
				u.SourcesTotal++
				if len(u.Sources) < MaxUnresolvedSources {
					u.Sources = append(u.Sources, p)
				}
			}
		}
	}
	out := make([]Unresolved, 0, len(byTarget))
	for _, u := range byTarget {
		out = append(out, *u)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Links != out[j].Links {
			return out[i].Links > out[j].Links
		}
		return out[i].Target < out[j].Target
	})
	return out
}

// exampleOf returns the target text of a ghost edge's first link: its raw
// text read again as a link, falling back to the key.
func exampleOf(ed *Edge) string {
	if refs := links.Extract(ed.Raw); len(refs) > 0 && refs[0].Target != "" {
		return refs[0].Target
	}
	return ed.To
}
