package index

import (
	"errors"
	"strings"

	"github.com/nemesis312/obsidian-mcp/v2/internal/links"
	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
)

// RelLinksTo is the relation name of a plain link (an Edge with an empty Rel).
//
// Spelling of relations: Edge.Rel keeps a plain link empty, because existing
// tool output depends on it. Every result type of the graph queries
// (Neighbor.Relations, PathStep.Relation, Reached.Relation) spells a plain link
// RelLinksTo instead, so a relation field is never empty.
const RelLinksTo = "links_to"

// Relation selects edges by relation. The zero Relation selects every edge.
// Only ParseRelation makes a non-zero one, so a name nobody checked cannot
// reach a query.
type Relation struct {
	set   bool
	plain bool
	name  string
}

// ParseRelation validates a relation name for a query. "" selects every edge,
// "links_to" (any case) the plain links, and any other name the typed links
// with that relation, normalized as the frontmatter's relation names are:
// trimmed, lowercased, spaces and "-" turned into "_". A name that no relation
// can have is an error: the rule is the frontmatter's, so a name over 64 bytes
// (once normalized) is the only way to fail. A well-formed name that no note uses is not an error here; ask
// Index.HasRelation.
func ParseRelation(s string) (Relation, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return Relation{}, nil
	}
	if strings.EqualFold(s, RelLinksTo) {
		return Relation{set: true, plain: true}, nil
	}
	n, ok := markdown.NormalizeRelationName(s)
	if !ok {
		return Relation{}, errors.New("invalid relation name: use letters, digits, spaces, \"-\" or \"_\", at most 64 bytes")
	}
	return Relation{set: true, name: n}, nil
}

// String returns the relation name: "" for the zero Relation, RelLinksTo for
// plain links, else the normalized name.
func (r Relation) String() string {
	switch {
	case !r.set:
		return ""
	case r.plain:
		return RelLinksTo
	}
	return r.name
}

// ok reports whether an edge with relation rel passes the filter.
func (r Relation) ok(rel string) bool {
	switch {
	case !r.set:
		return true
	case r.plain:
		return rel == ""
	}
	return rel == r.name
}

// HasRelation reports whether at least one edge carries r: any edge for the zero
// Relation, a plain link for "links_to", a typed link of that name otherwise. A
// caller uses it to tell a typo from a relation the vault does not use. It
// does not refresh and stops at the first match; a miss costs one pass over
// the edges.
func (ix *Index) HasRelation(r Relation) bool {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	for _, e := range ix.notes {
		for i := range e.Out {
			if r.ok(e.Out[i].Rel) {
				return true
			}
		}
	}
	return false
}

// maxRelationNames bounds the distinct relation names RelationNames collects.
const maxRelationNames = 1000

// RelationNames returns the typed relations the vault uses with the number of
// edges that carry each, most used first, ties by name, at most limit of them
// (default 25, at most 100). It does not refresh. At most 1,000 distinct names
// are counted, so a hostile vault cannot grow the result.
func (ix *Index) RelationNames(limit int) []NameCount {
	limit = clampOpt(limit, 25, 100)
	counts := map[string]int{}
	ix.mu.RLock()
	for _, e := range ix.notes {
		for i := range e.Out {
			rel := e.Out[i].Rel
			if rel == "" {
				continue
			}
			if _, ok := counts[rel]; ok || len(counts) < maxRelationNames {
				counts[rel]++
			}
		}
	}
	ix.mu.RUnlock()
	return topCounts(counts, limit)
}

// EndpointKind says what a path endpoint turned out to be.
type EndpointKind int

const (
	// EndpointNote is an indexed note (a usable endpoint).
	EndpointNote EndpointKind = iota
	// EndpointMissing names nothing the index knows.
	EndpointMissing
	// EndpointGhost is a link target no note satisfies (an unresolved link).
	EndpointGhost
	// EndpointAttachment is a non-note file.
	EndpointAttachment
)

func (k EndpointKind) String() string {
	switch k {
	case EndpointNote:
		return "note"
	case EndpointGhost:
		return "unresolved link target"
	case EndpointAttachment:
		return "attachment"
	}
	return "missing"
}

// classifyLocked says what arg names. ix.mu must be held.
func (ix *Index) classifyLocked(arg string) EndpointKind {
	if _, err := ix.noteLocked(arg); err == nil {
		return EndpointNote
	}
	if _, ok := ix.resolver.Lookup(slash(arg)); ok {
		return EndpointAttachment // Lookup finds notes first; this one is not a note
	}
	key := links.GhostKey(arg)
	if key != "" {
		for _, e := range ix.notes {
			for i := range e.Out {
				if e.Out[i].ToKind == NodeGhost && e.Out[i].To == key {
					return EndpointGhost
				}
			}
		}
	}
	return EndpointMissing
}
