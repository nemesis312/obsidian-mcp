package vault

import (
	"context"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
)

// linkIndex returns the vault's link index, building it on first use. A
// failed Build is not remembered: the next call tries again.
func (v *Vault) linkIndex() (*index.Index, error) {
	if ix := v.idx.Load(); ix != nil {
		return ix, nil
	}
	v.idxMu.Lock()
	defer v.idxMu.Unlock()
	if ix := v.idx.Load(); ix != nil {
		return ix, nil
	}
	ix, err := index.Build(v)
	if err != nil {
		return nil, err
	}
	v.idx.Store(ix)
	return ix, nil
}

// freshIndex returns the link index brought up to date with the disk: one
// stat walk per call. The first call builds the index, which is itself a full
// walk, so it does not refresh again. Every query method starts here and then
// uses refresh-free index queries and addressNote(arg, false), so a tool call
// never walks twice (TestOneStatWalkPerCall).
func (v *Vault) freshIndex() (*index.Index, error) {
	if ix := v.idx.Load(); ix != nil {
		return ix, ix.Refresh()
	}
	v.idxMu.Lock()
	if ix := v.idx.Load(); ix != nil {
		v.idxMu.Unlock()
		return ix, ix.Refresh()
	}
	ix, err := index.Build(v)
	if err == nil {
		v.idx.Store(ix)
	}
	v.idxMu.Unlock()
	return ix, err
}

// graphErr maps an index query error for rel, the addressed path of arg,
// to the public error: "note not found: <arg>" when rel is not an indexed
// note (an addressed note in a hidden folder), otherwise the index error (a
// refresh failure, which carries vault-relative paths only).
func graphErr(ix *index.Index, arg, rel string, err error) error {
	if _, ok := ix.Canonical(rel); !ok {
		return &notFoundError{arg: arg}
	}
	return err
}

// GetBacklinks returns the edges from other notes to the note arg
// addresses (see AddressNote), sorted by source note.
func (v *Vault) GetBacklinks(arg string) ([]index.Edge, error) {
	_, edges, err := v.NoteBacklinks(arg)
	return edges, err
}

// NoteBacklinks is GetBacklinks that also returns the path arg addressed,
// the note the edges belong to, for labelling the result. One stat walk.
func (v *Vault) NoteBacklinks(arg string) (string, []index.Edge, error) {
	if _, err := v.relArg(arg); err != nil {
		return "", nil, err
	}
	ix, err := v.freshIndex()
	if err != nil {
		return "", nil, err
	}
	rel, err := v.addressNote(arg, false)
	if err != nil {
		return "", nil, err
	}
	edges, err := ix.BacklinksNoRefresh(rel)
	if err != nil {
		return "", nil, graphErr(ix, arg, rel, err)
	}
	return rel, edges, nil
}

// GetOutgoingLinks returns the deduped links of the note arg addresses (see
// AddressNote), in source order. Unresolved targets are ghost edges.
func (v *Vault) GetOutgoingLinks(arg string) ([]index.Edge, error) {
	_, edges, err := v.NoteOutgoingLinks(arg)
	return edges, err
}

// NoteOutgoingLinks is GetOutgoingLinks that also returns the path arg
// addressed, the note the edges belong to, for labelling the result. One stat
// walk.
func (v *Vault) NoteOutgoingLinks(arg string) (string, []index.Edge, error) {
	if _, err := v.relArg(arg); err != nil {
		return "", nil, err
	}
	ix, err := v.freshIndex()
	if err != nil {
		return "", nil, err
	}
	rel, err := v.addressNote(arg, false)
	if err != nil {
		return "", nil, err
	}
	edges, err := ix.OutgoingNoRefresh(rel)
	if err != nil {
		return "", nil, graphErr(ix, arg, rel, err)
	}
	return rel, edges, nil
}

// GetOrphanedNotes returns the sorted notes with no outgoing links and no
// links from other notes. One stat walk.
func (v *Vault) GetOrphanedNotes() ([]string, error) {
	ix, err := v.freshIndex()
	if err != nil {
		return nil, err
	}
	return ix.OrphansIn(index.Scope{}), nil
}

// BuildLinkGraph returns every note, linked attachment and ghost target, and
// every edge between them. One stat walk. It is unbounded: the bounded form
// is GraphPage.
func (v *Vault) BuildLinkGraph() ([]index.GraphNode, []index.Edge, error) {
	ix, err := v.freshIndex()
	if err != nil {
		return nil, nil, err
	}
	nodes, edges := ix.GraphNoRefresh()
	return nodes, edges, nil
}

// MaxLinkedMentions is how many mentions GetLinkedMentions returns: the first
// page of Mentions at its largest limit.
const MaxLinkedMentions = MaxMentionsLimit

// NoteLinkedMentionsPage returns the first page (MaxLinkedMentions) of
// Mentions for the note arg addresses, with everything that says it is
// incomplete: HasMore, ScanCapped, PagingLimited, Stopped, Candidates. A tool
// that keeps the old one-shot shape uses this one and reports those fields.
func (v *Vault) NoteLinkedMentionsPage(arg string) (MentionsPage, error) {
	return v.Mentions(context.Background(), arg, 0, MaxLinkedMentions)
}

// GetLinkedMentions returns the notes that mention the name of the note arg
// addresses without linking it (see Mentions), best first, at most
// MaxLinkedMentions. It cannot say the list is incomplete: use
// NoteLinkedMentionsPage or Mentions.
func (v *Vault) GetLinkedMentions(arg string) ([]string, error) {
	_, mentions, err := v.NoteLinkedMentions(arg)
	return mentions, err
}

// NoteLinkedMentions is GetLinkedMentions that also returns the path arg
// addressed, for labelling the result.
func (v *Vault) NoteLinkedMentions(arg string) (string, []string, error) {
	page, err := v.NoteLinkedMentionsPage(arg)
	if err != nil {
		return "", nil, err
	}
	paths := make([]string, 0, len(page.Items))
	for _, m := range page.Items {
		paths = append(paths, m.Path)
	}
	return page.Self, paths, nil
}
