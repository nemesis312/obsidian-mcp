// Package index keeps an in-memory index of a vault's notes and the links
// between them. It serves backlinks, outgoing links, orphans and the graph,
// and refreshes itself with a stat walk that re-reads only changed notes.
// The markdown files stay the source of truth: the index can always be
// rebuilt from them.
package index

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/links"
	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
	"github.com/nemesis312/obsidian-mcp/v2/internal/search"
)

// FileStat is the stat data the index compares to detect changes.
// Path is vault-relative and uses "/".
type FileStat struct {
	Path    string
	Size    int64
	ModTime time.Time
}

// Source is the vault the index reads from. The index calls it while
// holding its own locks (Refresh holds refreshMu), so implementations must
// not call back into the Index.
type Source interface {
	StatNotes() ([]FileStat, error)       // all .md notes
	StatAttachments() ([]FileStat, error) // all non-.md, non-.canvas files outside protected/hidden dirs
	ReadNote(path string) (string, error)
}

// NoteStatter is a Source that can stat one note. Update uses it, when the
// source has it, so a note written by this server has its modification time
// (its date) right away, without waiting for the next stat walk.
type NoteStatter interface {
	StatNote(path string) (FileStat, error)
}

// NodeKind is the kind of a graph node or edge target.
type NodeKind int

const (
	NodeNote NodeKind = iota
	NodeAttachment
	NodeGhost
)

// Edge is a resolved link from a note.
type Edge struct {
	From   string // note path
	To     string // path for note/attachment; links.GhostKey(target) for ghost
	ToKind NodeKind
	Kind   links.Kind // syntax of the first link of the pair
	// Kinds holds the syntax of every link that this edge stands for, and
	// Ambiguous is true when any of them was resolved by tie-break.
	Kinds     KindSet
	Ambiguous bool
	Raw       string // first occurrence's Raw
	// Rel is the relation name of a typed edge declared under the
	// frontmatter's relations: key, normalized. It is empty for a plain link.
	Rel string
}

// Note is one indexed note. Out is deduped by (ToKind, To, Rel).
type Note struct {
	Path        string
	Frontmatter map[string]any
	Out         []Edge
}

// GraphNode is a node of the vault graph.
type GraphNode struct {
	ID   string
	Kind NodeKind
	// Project and Type are the note's frontmatter values. Only GraphPage sets
	// them, and only on notes.
	Project, Type string
}

// ref is a link found in a note: a plain one anywhere in its content, or a
// typed one from a relations value.
type ref struct {
	links.Ref
	// rel is the relation name, empty for a plain link. A typed ref's Offset
	// is relative to its relation value, not to the note.
	rel string
	// fmOnly (plain refs) is true when every occurrence of the link lies in
	// the frontmatter block.
	fmOnly bool
}

type entry struct {
	Note
	refs []ref
	// refsCut is true when the note had more than MaxNoteRefs distinct links;
	// the rest are not indexed and the note is flagged Partial.
	refsCut bool
	// fmSrc is the parsed frontmatter, kept from parse to prepare so the
	// metadata reads scalars as written; prepare clears it.
	fmSrc *markdown.Frontmatter
	// amb holds, for every ambiguous ref of the note, the candidates of its
	// resolution (at most maxAmbCandidates, in tie-break order). See
	// LinkedFromOutside.
	amb  [][]string
	stat FileStat // zero when the note was unreadable, or after an Update with no NoteStatter: the next stat walk re-reads it
	// mtime is the file modification time seen when the note was read, even for
	// an unreadable note. It is the note's date when its frontmatter has none.
	mtime time.Time
	meta  Meta
	keys  metaKeys
	// prep is the analyzed search document. prepare fills it outside the
	// lock; setLocked hands it to the corpus and clears it.
	prep search.Prepared
}

// Index is safe for concurrent use.
type Index struct {
	src Source

	// refreshMu serializes Refresh. refreshReq counts Refresh calls and
	// refreshCovered is the last call number a finished walk is fresh for, so
	// callers that queued behind a walk that started after them return at once.
	refreshMu      sync.Mutex
	refreshReq     atomic.Uint64
	refreshCovered uint64

	mu       sync.RWMutex
	notes    map[string]*entry
	atts     map[string]attInfo
	resolver *links.Resolver
	in       map[string][]Edge // note path -> edges pointing to it, self-links included
	// inAtt maps a file path (an attachment, or a note reached only through
	// an ambiguous link) to the notes that link it, so "is this file linked
	// from outside a folder" is a lookup. It is built on first use after the
	// index changes (see linkedBy), not by every Update, so a write costs
	// nothing for it. inAttMu guards inAtt and inAttOK, which readers
	// holding only ix.mu.RLock may fill.
	inAttMu sync.Mutex
	inAtt   map[string][]string
	inAttOK bool
	// byID maps a folded Meta.ID to the sorted paths of the notes that carry
	// it; byTriple maps a tripleKey to the sorted paths of the memories with
	// no id and that project, type and title. Both change only under ix.mu,
	// in setLocked and dropLocked, so they always describe ix.notes.
	byID, byTriple map[string][]string
	// sorted holds every note path in byte order. It changes with the set of
	// paths, in reindex, so a page of notes is a binary search, not a sort.
	sorted []string
	// epoch is bumped by every Update and Remove; written records the epoch
	// of the last Update/Remove per path. A Refresh snapshots epoch before
	// its stat walk and leaves alone any path written after that snapshot,
	// because its walk and reads may be older than that write.
	epoch   uint64
	written map[string]uint64
	// gen identifies the state of the index: it changes whenever the set of
	// notes or attachments, or the content of any note, changes (a refresh that
	// finds nothing new leaves it alone). It starts at a time-based value, so
	// two processes never share one by accident. See Generation.
	gen uint64

	// corpus holds the search document of every note, keyed by path. It and
	// tagIdx change only under ix.mu, in setLocked and dropLocked, so they
	// always describe exactly the notes in ix.notes.
	corpus *search.Corpus
	tagIdx map[string]*tagSet // exact tag -> note paths
}

// MaxIndexedTags is the most distinct tags the index keeps vault-wide. Once
// the tag index holds that many, a tag it does not know yet is dropped from the
// note that brought it and the note is flagged Partial (the overview counts
// it), as the corpus does for terms past its cap. A tag dropped stays dropped
// for that note until the note is read again. Real vaults have hundreds of
// tags; 20,000 is far above that and bounds the tag index to a few MB.
const MaxIndexedTags = 20_000

// MaxNoteRefs caps the distinct links (by kind, target and relation) kept per
// note. A note past it is flagged Partial and its later distinct links are
// not indexed. Real notes have dozens; this bounds a hostile one to a few MB
// and the vault-wide re-resolve to a fixed cost per note.
const MaxNoteRefs = 10_000

// attInfo is what the index keeps of an attachment: the size and modification
// time the stat walk saw, so FilesIn can show them and a changed file is
// noticed without another walk.
type attInfo struct {
	size int64
	mod  time.Time
}

// tagSet is the notes that hold one tag. name is the one string the index
// shares among every note's Meta.Tags.
type tagSet struct {
	name  string
	paths map[string]struct{}
}

// Build stats and reads the whole vault. It fails only when the stat walk
// fails; an unreadable note is indexed as an empty note.
func Build(src Source) (*Index, error) {
	ix := &Index{
		src:      src,
		notes:    map[string]*entry{},
		atts:     map[string]attInfo{},
		resolver: links.NewResolver(nil, nil),
		in:       map[string][]Edge{},
		byID:     map[string][]string{},
		byTriple: map[string][]string{},
		written:  map[string]uint64{},
		gen:      uint64(time.Now().UnixNano()),
		corpus:   search.NewCorpus(search.Limits{}),
		tagIdx:   map[string]*tagSet{},
	}
	if err := ix.Refresh(); err != nil {
		return nil, err
	}
	return ix, nil
}

type readResult struct {
	path  string
	stat  FileStat
	entry *entry // prepared outside the lock; nil when err is set
	err   error
}

// readPrepared reads a note, at most MaxReadBytes of it when the source can
// bound a read, and prepares it. A read error gives an empty note, so an
// unreadable note is still found by its name; the error is returned too.
func (ix *Index) readPrepared(p string) (*entry, error) {
	var content string
	var partial bool
	var err error
	if b, ok := ix.src.(BoundedSource); ok {
		content, partial, err = b.ReadNoteHead(p, MaxReadBytes)
	} else {
		content, err = ix.src.ReadNote(p)
	}
	if err != nil {
		content, partial = "", false
	}
	return prepare(p, content, partial), err
}

// Refresh stats the vault, re-reads only new or changed notes, drops deleted
// ones and re-resolves every edge when the set of paths changed. When nothing
// changed it costs one stat walk and no reads. It returns an error only when
// the stat walk fails. A note that cannot be read (other than not existing)
// is indexed as an empty note with a zero stat, so every Refresh retries it
// until a read succeeds.
//
// Concurrent calls coalesce: a call that queued behind a walk which started
// after it returns without walking again. A path written by Update after a
// walk's snapshot is left to that Update, so when Update races an external
// edit of the same note the index may serve the content Update read, which
// can predate that edit, until the next Refresh sees the new stat.
func (ix *Index) Refresh() error {
	ticket := ix.refreshReq.Add(1)
	ix.refreshMu.Lock()
	defer ix.refreshMu.Unlock()
	if ix.refreshCovered >= ticket {
		return nil // a walk that started after this call already finished
	}
	covered := ix.refreshReq.Load()

	ix.mu.RLock()
	snap := ix.epoch
	ix.mu.RUnlock()

	noteStats, err := ix.src.StatNotes()
	if err != nil {
		return fmt.Errorf("index: stat notes: %w", err)
	}
	attStats, err := ix.src.StatAttachments()
	if err != nil {
		return fmt.Errorf("index: stat attachments: %w", err)
	}
	walked := make(map[string]FileStat, len(noteStats))
	for _, s := range noteStats {
		walked[s.Path] = s
	}

	// Diff against the current state under the read lock.
	var toRead []readResult
	var deleted []string
	ix.mu.RLock()
	for p, s := range walked {
		if ix.written[p] > snap {
			continue
		}
		e, ok := ix.notes[p]
		if !ok || e.stat.Size != s.Size || !e.stat.ModTime.Equal(s.ModTime) {
			toRead = append(toRead, readResult{path: p, stat: s})
		}
	}
	for p := range ix.notes {
		if _, ok := walked[p]; !ok && ix.written[p] <= snap {
			deleted = append(deleted, p)
		}
	}
	// attsSetChanged: an attachment appeared or went. attsChanged: that, or
	// one's size or time moved (the paths are the same, so the links need no
	// new resolving, but FilesIn serves the new numbers).
	attsSetChanged := len(attStats) != len(ix.atts)
	attsChanged := attsSetChanged
	for _, s := range attStats {
		old, ok := ix.atts[s.Path]
		if !ok {
			attsSetChanged, attsChanged = true, true
			break
		}
		if old.size != s.Size || !old.mod.Equal(s.ModTime) {
			attsChanged = true
		}
	}
	ix.mu.RUnlock()

	if len(toRead) > 0 || len(deleted) > 0 || attsChanged {
		for i := range toRead {
			toRead[i].entry, toRead[i].err = ix.readPrepared(toRead[i].path)
		}
		ix.apply(snap, toRead, deleted, attsChanged, attsSetChanged, attStats)
	}

	ix.mu.Lock()
	// Refresh calls are serialized, so no later Refresh can hold a snapshot
	// older than this one: entries at or below it are no longer needed.
	for p, w := range ix.written {
		if w <= snap {
			delete(ix.written, p)
		}
	}
	ix.mu.Unlock()
	ix.refreshCovered = covered
	return nil
}

func (ix *Index) apply(snap uint64, toRead []readResult, deleted []string, attsChanged, attsSetChanged bool, attStats []FileStat) {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	pathsChanged := false
	var changed []*entry
	// Deletions first: they free tag slots the new notes may need.
	for _, p := range deleted {
		if ix.written[p] > snap {
			continue
		}
		if _, ok := ix.notes[p]; ok {
			ix.dropLocked(p)
			ix.gen++
			pathsChanged = true
		}
	}
	for _, r := range toRead {
		if ix.written[r.path] > snap {
			continue // Update or Remove ran meanwhile; it wins
		}
		_, existed := ix.notes[r.path]
		if errors.Is(r.err, fs.ErrNotExist) {
			if existed {
				ix.dropLocked(r.path)
				ix.gen++
				pathsChanged = true
			}
			continue
		}
		e, stat := r.entry, r.stat
		if r.err != nil {
			// Unreadable: an existing note with no content. A zero stat
			// makes the next Refresh retry it, so transient locks heal.
			stat = FileStat{}
		}
		if r.err == nil || !existed {
			ix.gen++ // an unreadable note that stays unreadable is not a change
		}
		e.stat = stat
		e.mtime = r.stat.ModTime
		ix.setLocked(r.path, e)
		changed = append(changed, e)
		if !existed {
			pathsChanged = true
		}
	}
	if attsChanged {
		ix.atts = make(map[string]attInfo, len(attStats))
		for _, s := range attStats {
			ix.atts[s.Path] = attInfo{size: s.Size, mod: s.ModTime}
		}
		if attsSetChanged {
			pathsChanged = true
		}
		ix.gen++
	}
	ix.reindex(pathsChanged, changed)
}

// Generation returns a number that changes whenever the indexed notes or
// attachments change in any way a query could show: a note added, removed,
// edited or moved, by this server or by anything else (once a Refresh has seen
// it). It is the same on every call while nothing changes, and it is not kept
// across restarts: a new process starts at another value. A caller that pages
// through a ranked list stores it and compares it on the next page.
func (ix *Index) Generation() uint64 {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	return ix.gen
}

// markWrittenLocked records an Update or Remove of path. ix.mu must be held
// for writing.
func (ix *Index) markWrittenLocked(path string) {
	ix.gen++
	ix.epoch++
	ix.written[path] = ix.epoch
}

// Update re-reads one note now. It is used after the server writes a note.
// If the note does not exist it is removed from the index. If it exists but
// cannot be read it is indexed as an empty note. In both cases the read
// error is returned.
func (ix *Index) Update(path string) error {
	path = slash(path)
	ix.mu.RLock()
	_, known := ix.notes[path]
	if !known {
		if c, ok := ix.canonicalLocked(path); ok {
			path, known = c, true
		}
	}
	ix.mu.RUnlock()
	if !known && !cleanNotePath(path) {
		return errors.New("index: update: not a clean vault-relative note path")
	}

	// The stat comes before the read: if the file changes in between, the
	// stat is older than the content and the next walk re-reads the note.
	var st FileStat
	var haveStat bool
	if ss, ok := ix.src.(NoteStatter); ok {
		if s, serr := ss.StatNote(path); serr == nil {
			st, haveStat = s, true
		}
	}
	e, err := ix.readPrepared(path)

	ix.mu.Lock()
	defer ix.mu.Unlock()
	ix.markWrittenLocked(path)
	_, existed := ix.notes[path]
	if errors.Is(err, fs.ErrNotExist) {
		if existed {
			ix.dropLocked(path)
			ix.reindex(true, nil)
		}
		return fmt.Errorf("index: update %s: %w", path, err)
	}
	if haveStat {
		e.mtime = st.ModTime
		if err == nil {
			e.stat = st
		}
	}
	ix.setLocked(path, e)
	ix.reindex(!existed, []*entry{e})
	if err != nil {
		return fmt.Errorf("index: update %s: %w", path, err)
	}
	return nil
}

// Remove drops a note from the index.
func (ix *Index) Remove(path string) {
	path = slash(path)
	ix.mu.Lock()
	defer ix.mu.Unlock()
	if _, ok := ix.notes[path]; !ok {
		c, ok := ix.canonicalLocked(path)
		if !ok {
			return
		}
		path = c
	}
	ix.markWrittenLocked(path)
	ix.dropLocked(path)
	ix.reindex(true, nil)
}

// setLocked stores e as the note at p, replacing any earlier entry, and keeps
// the tag index and the search corpus in step. A tag the vault-wide cap has no
// room for is dropped from e. ix.mu must be held for writing.
func (ix *Index) setLocked(p string, e *entry) {
	if old, ok := ix.notes[p]; ok {
		ix.untagLocked(p, old)
		ix.unidentifyLocked(p, old)
	}
	ix.notes[p] = e
	ix.identifyLocked(p, e)
	kept := e.meta.Tags[:0]
	for _, t := range e.meta.Tags {
		ts := ix.tagIdx[t]
		if ts == nil {
			if len(ix.tagIdx) >= MaxIndexedTags {
				e.meta.Partial, e.prep.Partial = true, true
				continue
			}
			ts = &tagSet{name: t, paths: map[string]struct{}{}}
			ix.tagIdx[t] = ts
		}
		ts.paths[p] = struct{}{}
		kept = append(kept, ts.name)
	}
	e.meta.Tags = kept
	ix.corpus.Put(p, e.prep)
	e.prep = search.Prepared{}
}

// dropLocked removes the note at p from the notes, the tag index and the
// corpus. ix.mu must be held for writing.
func (ix *Index) dropLocked(p string) {
	if old, ok := ix.notes[p]; ok {
		ix.untagLocked(p, old)
		ix.unidentifyLocked(p, old)
	}
	delete(ix.notes, p)
	ix.corpus.Delete(p)
}

// identifyLocked adds the note at p to the identity maps. ix.mu must be held
// for writing.
func (ix *Index) identifyLocked(p string, e *entry) {
	if e.keys.id != "" {
		ix.byID[e.keys.id] = insertSorted(ix.byID[e.keys.id], p)
	}
	if e.keys.triple != "" {
		ix.byTriple[e.keys.triple] = insertSorted(ix.byTriple[e.keys.triple], p)
	}
}

// unidentifyLocked is the inverse of identifyLocked for the entry old.
func (ix *Index) unidentifyLocked(p string, old *entry) {
	removeKeyed(ix.byID, old.keys.id, p)
	removeKeyed(ix.byTriple, old.keys.triple, p)
}

// insertSorted returns list, sorted, with p in it once.
func insertSorted(list []string, p string) []string {
	i, found := slices.BinarySearch(list, p)
	if found {
		return list
	}
	return slices.Insert(list, i, p)
}

// removeKeyed removes p from m[key], and the key when it empties.
func removeKeyed(m map[string][]string, key, p string) {
	if key == "" {
		return
	}
	list := m[key]
	if i, found := slices.BinarySearch(list, p); found {
		list = slices.Delete(list, i, i+1)
	}
	if len(list) == 0 {
		delete(m, key)
		return
	}
	m[key] = list
}

func (ix *Index) untagLocked(p string, old *entry) {
	for _, t := range old.meta.Tags {
		if ts := ix.tagIdx[t]; ts != nil {
			delete(ts.paths, p)
			if len(ts.paths) == 0 {
				delete(ix.tagIdx, t)
			}
		}
	}
}

// cleanNotePath reports whether p is a vault-relative note path the vault
// could list: "/" separated, no empty, "." or ".." segment, no hidden segment,
// not absolute or a drive form, a ".md" extension of any case.
func cleanNotePath(p string) bool {
	if p == "" || strings.HasPrefix(p, "/") || isDriveForm(p) || strings.ContainsRune(p, 0) || !hasMDExt(p) {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg[0] == '.' {
			return false
		}
	}
	return true
}

func hasMDExt(p string) bool { return len(p) > 3 && strings.EqualFold(p[len(p)-3:], ".md") }

// Canonical returns the indexed note path matching path, ignoring case, NFC
// form and an optional ".md". It accepts "\" or "/" and never returns
// attachments. A path that is exactly an indexed note is returned as it is: on
// a case-sensitive file system "notes/a.md" and "Notes/A.md" are two notes, and
// folding the first into the second would label the wrong note.
func (ix *Index) Canonical(path string) (string, bool) {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	p := slash(path)
	if _, ok := ix.notes[p]; ok {
		return p, true
	}
	return ix.canonicalLocked(p)
}

func (ix *Index) canonicalLocked(path string) (string, bool) {
	c, ok := ix.resolver.Lookup(path)
	if !ok {
		return "", false
	}
	if _, isNote := ix.notes[c]; !isNote {
		return "", false
	}
	return c, true
}

// Outgoing returns the deduped links of a note, in source order.
func (ix *Index) Outgoing(path string) ([]Edge, error) {
	if err := ix.Refresh(); err != nil {
		return nil, err
	}
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	return ix.outgoingLocked(path)
}

// OutgoingNoRefresh is Outgoing without the refresh: the caller refreshed
// already, once for its whole call. It is a snapshot taken under the read lock.
func (ix *Index) OutgoingNoRefresh(path string) ([]Edge, error) {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	return ix.outgoingLocked(path)
}

// outgoingLocked is Outgoing without the refresh. ix.mu must be held.
func (ix *Index) outgoingLocked(path string) ([]Edge, error) {
	e, err := ix.noteLocked(path)
	if err != nil {
		return nil, err
	}
	return append([]Edge{}, e.Out...), nil
}

// Backlinks returns the edges from other notes to path, sorted by From.
func (ix *Index) Backlinks(path string) ([]Edge, error) {
	if err := ix.Refresh(); err != nil {
		return nil, err
	}
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	return ix.backlinksLocked(path)
}

// BacklinksNoRefresh is Backlinks without the refresh: the caller refreshed
// already, once for its whole call.
func (ix *Index) BacklinksNoRefresh(path string) ([]Edge, error) {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	return ix.backlinksLocked(path)
}

// backlinksLocked is Backlinks without the refresh. ix.mu must be held.
func (ix *Index) backlinksLocked(path string) ([]Edge, error) {
	e, err := ix.noteLocked(path)
	if err != nil {
		return nil, err
	}
	out := []Edge{}
	for _, edge := range ix.in[e.Path] {
		if edge.From != e.Path {
			out = append(out, edge)
		}
	}
	return out, nil
}

// Orphans returns the sorted notes with no outgoing edges and no incoming
// edges from other notes. A refresh error is ignored: it serves the last
// good state.
func (ix *Index) Orphans() []string {
	_ = ix.Refresh()
	return ix.OrphansIn(Scope{})
}

// Graph returns every note, every ghost target and every linked attachment,
// sorted by (Kind, ID), and every edge sorted by (From, ToKind, To). A
// refresh error is ignored: it serves the last good state.
func (ix *Index) Graph() ([]GraphNode, []Edge) {
	_ = ix.Refresh()
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	return ix.graphLocked()
}

// GraphNoRefresh is Graph without the refresh: the caller refreshed already,
// once for its whole call.
func (ix *Index) GraphNoRefresh() ([]GraphNode, []Edge) {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	return ix.graphLocked()
}

// graphLocked is Graph without the refresh. ix.mu must be held.
func (ix *Index) graphLocked() ([]GraphNode, []Edge) {
	nodes := make([]GraphNode, 0, len(ix.notes))
	seen := map[GraphNode]bool{}
	edges := []Edge{}
	for p, e := range ix.notes {
		nodes = append(nodes, GraphNode{ID: p, Kind: NodeNote})
		for _, edge := range e.Out {
			edges = append(edges, edge)
			if edge.ToKind == NodeNote {
				continue
			}
			n := GraphNode{ID: edge.To, Kind: edge.ToKind}
			if !seen[n] {
				seen[n] = true
				nodes = append(nodes, n)
			}
		}
	}
	sort.Slice(nodes, func(i, j int) bool {
		if nodes[i].Kind != nodes[j].Kind {
			return nodes[i].Kind < nodes[j].Kind
		}
		return nodes[i].ID < nodes[j].ID
	})
	sortEdges(edges)
	return nodes, edges
}

func (ix *Index) noteLocked(path string) (*entry, error) {
	p := slash(path)
	if e, ok := ix.notes[p]; ok {
		return e, nil
	}
	if c, ok := ix.canonicalLocked(p); ok {
		return ix.notes[c], nil
	}
	return nil, fmt.Errorf("index: note not found: %s", path)
}

// reindex re-resolves edges and rebuilds the in map. When the path set
// changed it rebuilds the resolver and re-resolves every note's stored refs
// (no I/O); otherwise only the changed notes.
func (ix *Index) reindex(pathsChanged bool, changed []*entry) {
	if pathsChanged {
		notes := make([]string, 0, len(ix.notes))
		for p := range ix.notes {
			notes = append(notes, p)
		}
		atts := make([]string, 0, len(ix.atts))
		for p := range ix.atts {
			atts = append(atts, p)
		}
		sort.Strings(notes)
		ix.sorted = notes
		ix.resolver = links.NewResolver(notes, atts)
		memo := resolveMemo{}
		for _, e := range ix.notes {
			e.Out = ix.resolve(e, memo)
		}
	} else {
		memo := resolveMemo{}
		for _, e := range changed {
			e.Out = ix.resolve(e, memo)
		}
	}
	in := make(map[string][]Edge)
	for _, e := range ix.notes {
		for _, edge := range e.Out {
			if edge.ToKind == NodeNote {
				in[edge.To] = append(in[edge.To], edge)
			}
		}
	}
	for _, list := range in {
		sortEdges(list)
	}
	ix.in = in
	ix.inAttMu.Lock()
	ix.inAtt, ix.inAttOK = nil, false
	ix.inAttMu.Unlock()
}

// maxAmbCandidates is the most candidates kept of one ambiguous link. Real
// ambiguities have two or three; the cap bounds a hostile vault (one basename
// in thousands of folders) to a fixed cost per link.
const maxAmbCandidates = 64

// linkedBy returns inAtt, building it first when the index changed since it
// was last built. The caller holds ix.mu (read or write), so ix.notes does not
// change while it is built. For every note and every edge to an attachment it
// lists the note; for every ambiguous link it lists the note under every
// candidate, not only the tie-break winner the edge points to: a file that an
// ambiguous embed may mean counts as linked, because calling a linked file
// un-ingested is worse than missing an un-ingested one. The ambiguous
// candidates of notes are only here, not in ix.in, so Backlinks and the graph
// still show the edges Outgoing shows. The result must not be changed.
func (ix *Index) linkedBy() map[string][]string {
	ix.inAttMu.Lock()
	defer ix.inAttMu.Unlock()
	if ix.inAttOK {
		return ix.inAtt
	}
	m := make(map[string][]string)
	for _, e := range ix.notes {
		for _, edge := range e.Out {
			if edge.ToKind == NodeAttachment {
				m[edge.To] = append(m[edge.To], e.Path)
			}
		}
		for _, cands := range e.amb {
			for _, c := range cands {
				m[c] = append(m[c], e.Path)
			}
		}
	}
	ix.inAtt, ix.inAttOK = m, true
	return m
}

type edgeKey struct {
	kind NodeKind
	to   string
	rel  string
}

// target is what a ref's resolution depends on besides the source folder:
// the target as links.NormalizeTarget keys it (relative "./" targets keep
// their prefix) and whether it is rooted. Every kind resolves alike, so the
// kind is not part of it. Spellings Resolve treats alike share a target.
type target struct {
	key    string
	rooted bool
}

func targetOf(r links.Ref) target {
	key, rooted := links.NormalizeTarget(r.Target)
	return target{key: key, rooted: rooted}
}

// memoKey is what a resolution depends on: the source note's folder (for
// the same-folder tie-break and "./" targets) and the normalized target, so
// a memo hit is always exact.
type memoKey struct {
	dir string
	t   target
}

type memoVal struct {
	toKind    NodeKind
	to        string
	ambiguous bool
	// cands are the candidates of an ambiguous resolution, at most
	// maxAmbCandidates. Shared by every ref that hits the memo; never changed.
	cands []string
}

// resolveMemo caches resolutions for one resolver, so a target shared by many
// notes in a folder is resolved once, however many candidates it has.
type resolveMemo map[memoKey]memoVal

func (ix *Index) resolveRef(from string, ref links.Ref, memo resolveMemo) memoVal {
	// An empty target is the source note itself: not shared across notes.
	k := memoKey{path.Dir(from), targetOf(ref)}
	if ref.Target != "" {
		if v, ok := memo[k]; ok {
			return v
		}
	}
	res := ix.resolver.Resolve(from, ref)
	var v memoVal
	switch {
	case res.Status == links.Unresolved:
		v.toKind, v.to = NodeGhost, links.GhostKey(ref.Target)
	case res.Attachment:
		v.toKind, v.to = NodeAttachment, res.Path
	default:
		v.toKind, v.to = NodeNote, res.Path
	}
	v.ambiguous = res.Status == links.Ambiguous
	if v.ambiguous {
		v.cands = res.Candidates[:min(len(res.Candidates), maxAmbCandidates)]
	}
	if ref.Target != "" {
		memo[k] = v
	}
	return v
}

// resolve turns a note's refs into edges, deduped by (ToKind, To, Rel). A
// plain link that appears only inside the frontmatter, to a note the same
// note also reaches through a relation, is dropped: the typed edge replaces
// it, so the set of (From, To) pairs is the one plain links alone give.
func (ix *Index) resolve(e *entry, memo resolveMemo) []Edge {
	out := []Edge{}
	e.amb = nil
	seen := map[edgeKey]int{}
	var typed map[edgeKey]bool
	for _, r := range e.refs {
		if r.rel == "" {
			continue
		}
		v := ix.resolveRef(e.Path, r.Ref, memo)
		if v.toKind == NodeGhost && v.to == "" {
			continue
		}
		if typed == nil {
			typed = map[edgeKey]bool{}
		}
		typed[edgeKey{v.toKind, v.to, ""}] = true
	}
	for _, r := range e.refs {
		v := ix.resolveRef(e.Path, r.Ref, memo)
		if v.toKind == NodeGhost && v.to == "" {
			continue // "[[/]]", "[[./]]": names no file
		}
		if v.ambiguous {
			e.amb = append(e.amb, v.cands)
		}
		if r.rel == "" && r.fmOnly && typed[edgeKey{v.toKind, v.to, ""}] {
			continue
		}
		edge := Edge{From: e.Path, To: v.to, ToKind: v.toKind, Kind: r.Kind, Kinds: kindSet(r.Kind), Ambiguous: v.ambiguous, Raw: r.Raw, Rel: r.rel}
		k := edgeKey{edge.ToKind, edge.To, edge.Rel}
		if i, ok := seen[k]; ok {
			// Another link to the same target: the kept edge also stands for
			// its syntax and its ambiguity.
			out[i].Kinds.add(edge.Kind)
			out[i].Ambiguous = out[i].Ambiguous || edge.Ambiguous
			continue
		}
		seen[k] = len(out)
		out = append(out, edge)
	}
	return out
}

// refKey identifies refs that always resolve alike from the same note. An
// empty Target (the note itself) and "./" share a normalized target but not
// a resolution, so self tells them apart.
type refKey struct {
	kind links.Kind
	t    target
	self bool
}

// parse extracts a note's refs: the plain links of the whole content first,
// then the typed ones from its relations. It keeps only the first ref per
// (Kind, normalized target, relation): repeats and equivalent spellings
// resolve to the same edge, and dropping them bounds memory and resolve work
// by distinct targets, not by link count. A frontmatter over
// markdown.MaxFrontmatterBytes is neither parsed nor read for relations.
func parse(path, content string) *entry {
	yamlStart, yamlEnd, blockEnd, hasFM := markdown.FrontmatterSpan(content)
	bigFM := hasFM && yamlEnd-yamlStart > markdown.MaxFrontmatterBytes

	var refs []ref
	plain := map[refKey]int{}
	cut := false
	links.Scan(content, func(r links.Ref) {
		k := refKey{r.Kind, targetOf(r), r.Target == ""}
		inFM := hasFM && r.Offset < blockEnd
		if i, ok := plain[k]; ok {
			if !inFM {
				refs[i].fmOnly = false
			}
			return
		}
		if len(refs) >= MaxNoteRefs {
			cut = true
			return
		}
		plain[k] = len(refs)
		refs = append(refs, ref{Ref: cloneRef(r), fmOnly: inFM})
	})
	// Scan yields wikilinks before markdown links; restore source order.
	sort.SliceStable(refs, func(i, j int) bool { return refs[i].Offset < refs[j].Offset })
	e := &entry{Note: Note{Path: path}}
	// Relations are read only from a frontmatter ParseFrontmatter accepts: one
	// that is invalid, repeats a key or is too complex gives plain links only.
	if !bigFM {
		if fm, _, err := markdown.ParseFrontmatter(content); err == nil {
			if fm != nil {
				e.Frontmatter = fm.Data
				e.fmSrc = fm
			}
			rels, _, _ := markdown.ParseRelations(content)
			typed := map[typedKey]bool{}
			for _, rel := range rels {
				links.Scan(rel.Value, func(r links.Ref) {
					k := typedKey{refKey{r.Kind, targetOf(r), r.Target == ""}, rel.Name}
					if typed[k] {
						return
					}
					if len(refs) >= MaxNoteRefs {
						cut = true
						return
					}
					typed[k] = true
					refs = append(refs, ref{Ref: cloneRef(r), rel: rel.Name})
				})
			}
		}
	}
	e.refs = refs
	e.refsCut = cut
	return e
}

// cloneRef copies the strings of r, which are sub-strings of the note's text
// (or of a masked copy of it), so a kept link does not keep the note alive.
func cloneRef(r links.Ref) links.Ref {
	r.Raw, r.Target, r.Heading, r.Block, r.Alias = strings.Clone(r.Raw), strings.Clone(r.Target), strings.Clone(r.Heading), strings.Clone(r.Block), strings.Clone(r.Alias)
	return r
}

// typedKey identifies typed refs that always resolve alike from one note.
type typedKey struct {
	refKey
	rel string
}

func sortEdges(edges []Edge) {
	sort.Slice(edges, func(i, j int) bool {
		a, b := edges[i], edges[j]
		if a.From != b.From {
			return a.From < b.From
		}
		if a.ToKind != b.ToKind {
			return a.ToKind < b.ToKind
		}
		if a.To != b.To {
			return a.To < b.To
		}
		return a.Rel < b.Rel
	})
}

func slash(p string) string { return strings.ReplaceAll(p, `\`, "/") }

// addressSource is the note a target passed to Address is resolved from:
// one at the vault root, so the same-folder rule means the root.
const addressSource = "_address.md"

// Address resolves target as a [[target]] written in a note at the vault root,
// without refreshing. An attachment-only match is returned as Unresolved.
// An Ambiguous result has no Path: addressing never applies the tie-break.
// Its Candidates are every match, sorted.
func (ix *Index) Address(target string) links.Resolution {
	if strings.TrimSpace(target) == "" {
		return links.Resolution{Status: links.Unresolved}
	}
	ix.mu.RLock()
	res := ix.resolver.Resolve(addressSource, links.Ref{Kind: links.KindWikilink, Target: target})
	ix.mu.RUnlock()
	switch {
	case res.Attachment || res.Status == links.Unresolved:
		return links.Resolution{Status: links.Unresolved}
	case res.Status == links.Ambiguous:
		cands := append([]string(nil), res.Candidates...)
		sort.Strings(cands)
		return links.Resolution{Status: links.Ambiguous, Candidates: cands}
	}
	return links.Resolution{Status: links.Resolved, Path: res.Path}
}

// AddressAny is Address that also finds a file that is not a note: a name or
// path that matches an attachment (a PDF, an image) comes back Resolved with
// Attachment true. Address reports those as unresolved because a note tool
// cannot use them; a caller that only needs to know whether a link target
// exists uses this one.
func (ix *Index) AddressAny(target string) links.Resolution {
	if strings.TrimSpace(target) == "" {
		return links.Resolution{Status: links.Unresolved}
	}
	ix.mu.RLock()
	res := ix.resolver.Resolve(addressSource, links.Ref{Kind: links.KindWikilink, Target: target})
	ix.mu.RUnlock()
	if res.Status == links.Ambiguous {
		cands := append([]string(nil), res.Candidates...)
		sort.Strings(cands)
		return links.Resolution{Status: links.Ambiguous, Candidates: cands}
	}
	return res
}

// NotePaths returns every indexed note path, sorted, without refreshing.
func (ix *Index) NotePaths() []string {
	ix.mu.RLock()
	out := make([]string, 0, len(ix.notes))
	for p := range ix.notes {
		out = append(out, p)
	}
	ix.mu.RUnlock()
	sort.Strings(out)
	return out
}

// RefSets returns, without refreshing, every indexed note path and every
// attachment path, both sorted, and each note's refs: one ref per distinct
// (kind, normalized target), the first occurrence, whether it is a plain link
// or inside a relation. A ref found only inside a relation value has its Raw
// and Offset relative to the value as YAML decoded it, not to the note; only
// its target is meaningful. Every note has an entry in refs, empty when it
// has no links. All of it is a copy.
func (ix *Index) RefSets() (notes, attachments []string, refs map[string][]links.Ref) {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	notes = make([]string, 0, len(ix.notes))
	refs = make(map[string][]links.Ref, len(ix.notes))
	for p, e := range ix.notes {
		notes = append(notes, p)
		list := make([]links.Ref, 0, len(e.refs))
		seen := make(map[refKey]bool, len(e.refs))
		for _, r := range e.refs {
			k := refKey{r.Kind, targetOf(r.Ref), r.Target == ""}
			if seen[k] {
				continue
			}
			seen[k] = true
			list = append(list, r.Ref)
		}
		refs[p] = list
	}
	attachments = make([]string, 0, len(ix.atts))
	for p := range ix.atts {
		attachments = append(attachments, p)
	}
	sort.Strings(notes)
	sort.Strings(attachments)
	return notes, attachments, refs
}
