package vault

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
	"github.com/nemesis312/obsidian-mcp/v2/internal/search"
)

// The query methods of this file and of graphquery.go and mentions.go share
// one rule: a call refreshes the index once (freshIndex: one stat walk), then
// addresses its note arguments with addressNote(arg, false) and uses only the
// refresh-free index queries. No index lock is held across a file read.

// Bounds of Search. The tools clamp tighter (plan: 50 by default, 200 at
// most); these are the vault's own ceilings.
const (
	// DefaultSearchLimit is the page size of a Search with no Limit.
	DefaultSearchLimit = 10
	// MaxSearchPage is the largest page of one Search call; it is also how
	// many note heads one call may read for snippets.
	MaxSearchPage = 200
	// MaxSearchVaultResults is how many paths SearchVault returns.
	MaxSearchVaultResults = 200
	// SnippetHeadBytes is how much of a note a snippet read takes.
	SnippetHeadBytes = 256 << 10
	// SnippetRunes is the length of a snippet.
	SnippetRunes = 200
	// MaxSnippetBytes is how many bytes of note heads one Search call reads in
	// all. Past it the remaining hits get their summary.
	MaxSnippetBytes = 16 << 20
)

// SnippetFrom values.
const (
	SnippetFromBody    = "body"
	SnippetFromSummary = "summary"
)

// SnippetReason values: why a hit's snippet is its summary and not text found
// in the body.
const (
	// ReasonMetadataOnly: the query terms matched the title, tags or headings
	// and not the body.
	ReasonMetadataOnly = "metadata_only"
	// ReasonBeyondWindow: the note is longer than SnippetHeadBytes and no term
	// occurs in its first SnippetHeadBytes.
	ReasonBeyondWindow = "beyond_read_window"
	// ReasonNoTextMatch: the body matched in the index but the head holds no
	// term (the note changed since it was indexed, or the match is in
	// frontmatter).
	ReasonNoTextMatch = "no_text_match"
	// ReasonUnreadable: the note could not be read.
	ReasonUnreadable = "unreadable"
	// ReasonReadBudget: MaxSnippetBytes was reached before this hit.
	ReasonReadBudget = "read_budget"
	// ReasonDateOrder: the search had no terms, so there is nothing to find.
	ReasonDateOrder = "date_order"
	// ReasonDisabled: SearchRequest.NoSnippets.
	ReasonDisabled = "disabled"
)

// SearchRequest is one ranked search. An empty Query with a non-zero Filter
// lists the filtered notes by date, newest first. Limit 0 means
// DefaultSearchLimit; Limit and Offset must not be negative.
type SearchRequest struct {
	Query         string
	All           bool
	Filter        index.Filter
	Limit, Offset int
	// NoSnippets skips every file read: each hit carries its summary.
	NoSnippets bool
}

// SearchHitOut is a hit with its snippet. Snippet marks the matches with
// "**…**" when SnippetFrom is "body"; when it is "summary" the snippet is the
// note's summary and SnippetReason says why. It encodes to JSON with
// snake_case keys (see MarshalJSON).
type SearchHitOut struct {
	index.SearchHit
	Snippet       string
	SnippetFrom   string
	SnippetReason string
}

// MarshalJSON encodes the hit with snake_case keys: path, score, fields,
// title, summary, project, type, status, tags, updated, date, partial,
// snippet, snippet_from and snippet_reason.
func (h SearchHitOut) MarshalJSON() ([]byte, error) {
	type wire struct {
		Path          string    `json:"path"`
		Score         float64   `json:"score"`
		Fields        []string  `json:"fields,omitempty"`
		Title         string    `json:"title"`
		Summary       string    `json:"summary,omitempty"`
		Project       string    `json:"project,omitempty"`
		Type          string    `json:"type,omitempty"`
		Status        string    `json:"status,omitempty"`
		Tags          []string  `json:"tags,omitempty"`
		Updated       time.Time `json:"updated,omitzero"`
		Date          time.Time `json:"date,omitzero"`
		Partial       bool      `json:"partial,omitempty"`
		Snippet       string    `json:"snippet"`
		SnippetFrom   string    `json:"snippet_from"`
		SnippetReason string    `json:"snippet_reason,omitempty"`
	}
	m := h.Meta
	return json.Marshal(wire{h.Path, round2(h.Score), h.Fields, m.Title, m.Summary, m.Project, m.Type, m.Status, m.Tags,
		m.Updated, h.Date, m.Partial, h.Snippet, h.SnippetFrom, h.SnippetReason})
}

// SearchPage is one page of results with every flag that says something was
// left out.
type SearchPage struct {
	Hits  []SearchHitOut `json:"hits"`
	Total int            `json:"total"` // every note that matched and passed the filter
	// Terms are the folded terms used. DroppedTerms counts the distinct terms
	// past search.MaxQueryTerms and QueryTruncated says the query was cut at
	// search.MaxQueryBytes.
	Terms          []string `json:"terms"`
	DroppedTerms   int      `json:"dropped_terms,omitempty"`
	QueryTruncated bool     `json:"query_truncated,omitempty"`
	Order          string   `json:"order"` // index.OrderRelevance or index.OrderDate
	// PagingLimited: more than index.MaxSearchDepth notes matched and this page
	// reached that depth; narrow the query or the filter.
	PagingLimited bool `json:"paging_limited,omitempty"`
	// Offset and Limit are the ones used (Limit after clamping to
	// MaxSearchPage; LimitClamped says it was). NextOffset is where the next
	// page starts and HasMore is true when there is one.
	Offset       int  `json:"offset"`
	Limit        int  `json:"limit"`
	LimitClamped bool `json:"limit_clamped,omitempty"`
	NextOffset   int  `json:"next_offset,omitempty"`
	HasMore      bool `json:"has_more,omitempty"`
	// Generation is the index generation the results were read at (see
	// index.Generation); a caller that pages stores it to detect that the vault
	// changed between pages.
	Generation uint64 `json:"generation"`
	// SnippetReads and SnippetBytes are the note heads read for this page.
	// SnippetsCapped is true when MaxSnippetBytes cut the reads: some hits got
	// their summary (reason read_budget) or a shortened head.
	SnippetReads   int  `json:"snippet_reads"`
	SnippetBytes   int  `json:"snippet_bytes"`
	SnippetsCapped bool `json:"snippets_capped,omitempty"`
	// PartialDocs counts the notes of the whole vault that are indexed in part
	// (a size or term cap cut them): a search can miss text in them.
	PartialDocs int `json:"partial_docs,omitempty"`
}

// ArgError is a user mistake in an argument (a filter, a relation, a seed
// list): its message is meant to be shown as is and never holds an absolute
// path.
type ArgError struct{ Msg string }

func (e *ArgError) Error() string { return e.Msg }

func argErrorf(format string, a ...any) error { return &ArgError{Msg: fmt.Sprintf(format, a...)} }

// UnknownRelationError says a well-formed relation name is used by no link.
// Known are the relations the vault does use, most used first.
type UnknownRelationError struct {
	Name  string
	Known []string
}

func (e *UnknownRelationError) Error() string {
	if len(e.Known) == 0 {
		return fmt.Sprintf("no such relation %s; this vault has no links yet", quoted(e.Name))
	}
	return fmt.Sprintf("no such relation %s; this vault uses: %s", quoted(e.Name), strings.Join(errTexts(e.Known), ", "))
}

// scopeOf validates a filter. The error is the user-facing message.
func scopeOf(f index.Filter) (index.Scope, error) {
	s, err := f.Normalize()
	if err != nil {
		return index.Scope{}, &ArgError{Msg: "invalid filter: " + err.Error()}
	}
	return s, nil
}

// relationOf parses a relation name. The zero Relation means every link.
func relationOf(name string) (index.Relation, error) {
	r, err := index.ParseRelation(name)
	if err != nil {
		return index.Relation{}, &ArgError{Msg: err.Error()}
	}
	return r, nil
}

// checkRelation answers "no such relation; this vault uses: …" for a relation
// no link carries, so a typo is not an empty result.
func checkRelation(ix *index.Index, r index.Relation) error {
	if r.String() == "" || ix.HasRelation(r) {
		return nil
	}
	var known []string
	if plain, err := index.ParseRelation(index.RelLinksTo); err == nil && ix.HasRelation(plain) {
		known = append(known, index.RelLinksTo)
	}
	for _, nc := range ix.RelationNames(10) {
		known = append(known, nc.Name)
	}
	return &UnknownRelationError{Name: r.String(), Known: known}
}

func nonNegative(name string, n int) error {
	if n < 0 {
		return argErrorf("%s must not be negative", name)
	}
	return nil
}

// Search ranks the notes that match the query (BM25 on the index's corpus)
// and returns a page with a snippet per hit. It refreshes once, reads at most
// Limit note heads (SnippetHeadBytes each, MaxSnippetBytes in all) after the
// index lock is released, and checks ctx between reads. A symlink to a file
// outside the vault is never indexed with text and never read.
func (v *Vault) Search(ctx context.Context, r SearchRequest) (SearchPage, error) {
	if err := ctx.Err(); err != nil {
		return SearchPage{}, err
	}
	if err := nonNegative("limit", r.Limit); err != nil {
		return SearchPage{}, err
	}
	if err := nonNegative("offset", r.Offset); err != nil {
		return SearchPage{}, err
	}
	scope, err := scopeOf(r.Filter)
	if err != nil {
		return SearchPage{}, err
	}
	q, _ := search.ParseQuery(r.Query, r.All)
	if len(q.Terms) == 0 {
		if strings.TrimSpace(r.Query) != "" {
			return SearchPage{}, argErrorf("the query has no searchable words: use letters or digits, at least 2 characters (1 for CJK)")
		}
		if scope.IsZero() {
			return SearchPage{}, argErrorf("give a query or a filter")
		}
	}
	limit, clamped := r.Limit, false
	switch {
	case limit == 0:
		limit = DefaultSearchLimit
	case limit > MaxSearchPage:
		limit, clamped = MaxSearchPage, true
	}

	ix, err := v.freshIndex()
	if err != nil {
		return SearchPage{}, err
	}
	res := ix.Search(index.SearchOptions{Query: r.Query, All: r.All, Scope: scope, Limit: limit, Offset: r.Offset})
	page := SearchPage{
		Total: res.Total, Terms: res.Terms, DroppedTerms: res.DroppedTerms, QueryTruncated: res.QueryTruncated,
		Order: res.Order, PagingLimited: res.PagingLimited, Offset: r.Offset, Limit: limit, LimitClamped: clamped,
		PartialDocs: ix.SearchStats().PartialDocs, Generation: ix.Generation(),
	}
	if end := r.Offset + len(res.Hits); end < min(res.Total, index.MaxSearchDepth) {
		page.NextOffset, page.HasMore = end, true
	}
	page.Hits = make([]SearchHitOut, 0, len(res.Hits))
	for _, h := range res.Hits {
		out := SearchHitOut{SearchHit: h, Snippet: h.Meta.Summary, SnippetFrom: SnippetFromSummary}
		switch {
		case r.NoSnippets:
			out.SnippetReason = ReasonDisabled
		case res.Order == index.OrderDate:
			out.SnippetReason = ReasonDateOrder
		case !hasField(h.Fields, "body"):
			out.SnippetReason = ReasonMetadataOnly
		case page.SnippetBytes >= MaxSnippetBytes:
			out.SnippetReason = ReasonReadBudget
			page.SnippetsCapped = true
		default:
			if err := ctx.Err(); err != nil {
				return SearchPage{}, err
			}
			room := min(SnippetHeadBytes, MaxSnippetBytes-page.SnippetBytes)
			head, partial, err := v.ReadNoteHead(h.Path, room)
			page.SnippetReads++
			page.SnippetBytes += len(head)
			if err != nil {
				out.SnippetReason = ReasonUnreadable
				break
			}
			if text, ok := search.Snippet(head, res.Terms, SnippetRunes); ok {
				if text = cleanSnippet(text); text != "" {
					out.Snippet, out.SnippetFrom = text, SnippetFromBody
					break
				}
			}
			out.SnippetReason = ReasonNoTextMatch
			if partial {
				out.SnippetReason = ReasonBeyondWindow
				if room < SnippetHeadBytes {
					out.SnippetReason = ReasonReadBudget // the head was cut short by the call's byte budget
					page.SnippetsCapped = true
				}
			}
		}
		page.Hits = append(page.Hits, out)
	}
	return page, nil
}

func hasField(fields []string, f string) bool {
	for _, x := range fields {
		if x == f {
			return true
		}
	}
	return false
}

// cleanSnippet removes from text taken from a note what must not reach a
// result: control characters (so the ESC of a terminal sequence), format
// characters (bidi overrides, zero-width and tag characters), and invalid
// UTF-8. The "**" markers and ordinary text are kept.
func cleanSnippet(s string) string {
	s = strings.ToValidUTF8(s, "")
	clean := true
	for _, r := range s {
		if dropSnippetRune(r) {
			clean = false
			break
		}
	}
	if clean {
		return s
	}
	return strings.Map(func(r rune) rune {
		if dropSnippetRune(r) {
			return -1
		}
		return r
	}, s)
}

func dropSnippetRune(r rune) bool {
	if unicode.IsSpace(r) {
		return false
	}
	return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == 0x061C || r == 0x180E
}

// kindName is the wire name of a graph node kind.
func kindName(k index.NodeKind) string {
	switch k {
	case index.NodeAttachment:
		return "attachment"
	case index.NodeGhost:
		return "unresolved"
	}
	return "note"
}

// NeighborsPage is the answer of Neighbors. It encodes to JSON with snake_case
// keys (path, items, visit_capped, scan_capped, scanned; an item has path,
// kind, depth, via, relations, forward).
type NeighborsPage struct {
	// Path is the note the walk started from, as the index spells it.
	Path  string
	Items []index.Neighbor
	// VisitCapped: the visit limit stopped the walk, more nodes exist.
	// ScanCapped: the edge-scan budget ran out; the list may miss nodes and
	// the relations of the last ones may be incomplete.
	VisitCapped, ScanCapped bool
	Scanned                 int
}

// MarshalJSON encodes the page with snake_case keys.
func (p NeighborsPage) MarshalJSON() ([]byte, error) {
	type item struct {
		Path      string   `json:"path"`
		Kind      string   `json:"kind"`
		Depth     int      `json:"depth"`
		Via       string   `json:"via"`
		Relations []string `json:"relations"`
		Forward   bool     `json:"forward"`
	}
	items := make([]item, len(p.Items))
	for i, n := range p.Items {
		items[i] = item{n.Path, kindName(n.Kind), n.Depth, n.Via, n.Relations, n.Forward}
	}
	return json.Marshal(struct {
		Path        string `json:"path"`
		Items       []item `json:"items"`
		VisitCapped bool   `json:"visit_capped,omitempty"`
		ScanCapped  bool   `json:"scan_capped,omitempty"`
		Scanned     int    `json:"scanned"`
	}{p.Path, items, p.VisitCapped, p.ScanCapped, p.Scanned})
}

// Truncated reports whether a limit made the result incomplete.
func (p NeighborsPage) Truncated() bool { return p.VisitCapped || p.ScanCapped }

// addressEndpoint addresses arg as a note without refreshing. A name that is
// not a note but is an unresolved link target or an attachment gets an error
// that says so, not "not found"; an ambiguous name lists its candidates (that
// is addressNote's own error).
func (v *Vault) addressEndpoint(ix *index.Index, arg string) (string, error) {
	rel, err := v.addressNote(arg, false)
	if err == nil {
		if c, ok := ix.Canonical(rel); ok {
			return c, nil
		}
		return "", &notFoundError{arg: arg} // a file in a folder the index skips
	}
	var nf *notFoundError
	if !errors.As(err, &nf) {
		return "", err
	}
	// The path search classifies an unknown endpoint, with no extra index API.
	switch ix.ShortestPath(arg, arg, index.PathOptions{MaxDepth: 1}).FromKind {
	case index.EndpointGhost:
		return "", fmt.Errorf("%s is an unresolved link target (no note has that name), not a note: create the note or pick another", shorten(arg))
	case index.EndpointAttachment:
		return "", fmt.Errorf("%s is an attachment, not a note", shorten(arg))
	}
	return "", err
}

// shorten quotes a caller's text for an error message.
func shorten(s string) string { return quoted(s) }

func isRuneStart(b byte) bool { return utf8.RuneStart(b) }

// Neighbors walks the links around the note arg addresses (name or path).
// An unknown relation is an error that lists the vault's relations; a name
// that is a ghost or an attachment says so. One stat walk.
func (v *Vault) Neighbors(arg string, o index.NeighborOptions) (NeighborsPage, error) {
	if _, err := v.relArg(arg); err != nil {
		return NeighborsPage{}, err
	}
	ix, err := v.freshIndex()
	if err != nil {
		return NeighborsPage{}, err
	}
	if err := checkRelation(ix, o.Relation); err != nil {
		return NeighborsPage{}, err
	}
	rel, err := v.addressEndpoint(ix, arg)
	if err != nil {
		return NeighborsPage{}, err
	}
	res := ix.Neighbors(rel, o)
	return NeighborsPage{Path: rel, Items: res.Items, VisitCapped: res.VisitCapped, ScanCapped: res.ScanCapped, Scanned: res.Scanned}, nil
}

// Depth1Page is the answer of NeighborsDepth1.
type Depth1Page struct {
	// Path is the note the list belongs to, as the index spells it.
	Path string
	index.Depth1Result
}

// NeighborsDepth1 lists the direct neighbors of the note arg addresses, one
// page at a time, in key order (path, then kind), with an exact total and no
// visit limit (see index.Index.NeighborsDepth1). The addressing, relation and
// error rules are those of Neighbors. One stat walk.
func (v *Vault) NeighborsDepth1(arg string, o index.Depth1Options) (Depth1Page, error) {
	if _, err := v.relArg(arg); err != nil {
		return Depth1Page{}, err
	}
	ix, err := v.freshIndex()
	if err != nil {
		return Depth1Page{}, err
	}
	if err := checkRelation(ix, o.Relation); err != nil {
		return Depth1Page{}, err
	}
	rel, err := v.addressEndpoint(ix, arg)
	if err != nil {
		return Depth1Page{}, err
	}
	return Depth1Page{Path: rel, Depth1Result: ix.NeighborsDepth1(rel, o)}, nil
}

// PathPage is the answer of ShortestPath: the canonical endpoints and the
// index's result. When Found is false, Reason says why (index.Reason*).
type PathPage struct {
	From, To string
	index.PathResult
}

// MarshalJSON encodes the page with snake_case keys: from, to, found, steps
// (from, to, relation, forward), reason, visited, scanned.
func (p PathPage) MarshalJSON() ([]byte, error) {
	type step struct {
		From     string `json:"from"`
		To       string `json:"to"`
		Relation string `json:"relation"`
		Forward  bool   `json:"forward"`
	}
	steps := make([]step, len(p.Steps))
	for i, st := range p.Steps {
		steps[i] = step{st.From, st.To, st.Relation, st.Forward}
	}
	return json.Marshal(struct {
		From    string `json:"from"`
		To      string `json:"to"`
		Found   bool   `json:"found"`
		Steps   []step `json:"steps"`
		Reason  string `json:"reason,omitempty"`
		Visited int    `json:"visited"`
		Scanned int    `json:"scanned"`
	}{p.From, p.To, p.Found, steps, p.Reason, p.Visited, p.Scanned})
}

// ShortestPath finds a shortest path between two notes (names or paths). An
// endpoint that is a ghost or an attachment, or unknown, is an error that
// says which (a missing note suggests close names, an ambiguous one lists its
// candidates), so "unknown_note" never reaches the caller. One stat walk.
func (v *Vault) ShortestPath(from, to string, o index.PathOptions) (PathPage, error) {
	if _, err := v.relArg(from); err != nil {
		return PathPage{}, fmt.Errorf("from: %w", err)
	}
	if _, err := v.relArg(to); err != nil {
		return PathPage{}, fmt.Errorf("to: %w", err)
	}
	ix, err := v.freshIndex()
	if err != nil {
		return PathPage{}, err
	}
	if err := checkRelation(ix, o.Relation); err != nil {
		return PathPage{}, err
	}
	a, err := v.addressEndpoint(ix, from)
	if err != nil {
		return PathPage{}, fmt.Errorf("from: %w", err)
	}
	b, err := v.addressEndpoint(ix, to)
	if err != nil {
		return PathPage{}, fmt.Errorf("to: %w", err)
	}
	return PathPage{From: a, To: b, PathResult: ix.ShortestPath(a, b, o)}, nil
}

// Overview summarizes the vault (see index.Overview) for the notes in f; top
// is the length of each list (default 10, at most 25). It reads no note. One
// stat walk.
func (v *Vault) Overview(f index.Filter, top int) (index.Overview, error) {
	scope, err := scopeOf(f)
	if err != nil {
		return index.Overview{}, err
	}
	ix, err := v.freshIndex()
	if err != nil {
		return index.Overview{}, err
	}
	return ix.Overview(index.OverviewOptions{Scope: scope, Top: top}), nil
}

// OrphansIn returns the sorted orphan notes that pass f (see
// index.OrphansIn). One stat walk.
func (v *Vault) OrphansIn(f index.Filter) ([]string, error) {
	scope, err := scopeOf(f)
	if err != nil {
		return nil, err
	}
	ix, err := v.freshIndex()
	if err != nil {
		return nil, err
	}
	return ix.OrphansIn(scope), nil
}

// UnresolvedTargets groups the unresolved links of the notes that pass f by
// target, most linked first (see index.UnresolvedTargets). One stat walk.
func (v *Vault) UnresolvedTargets(f index.Filter) ([]index.Unresolved, error) {
	scope, err := scopeOf(f)
	if err != nil {
		return nil, err
	}
	ix, err := v.freshIndex()
	if err != nil {
		return nil, err
	}
	return ix.UnresolvedTargets(scope), nil
}

// MaxListPage is the most entries one list page of this file holds.
const MaxListPage = 1000

func listLimit(limit int) (int, error) {
	if limit < 0 {
		return 0, argErrorf("limit must not be negative")
	}
	if limit == 0 {
		return 100, nil
	}
	return min(limit, MaxListPage), nil
}

// OrphansPage is one page of the orphan list. After is a keyset: the notes
// that sort after that path, so a note added or removed between two pages
// neither repeats nor skips another. Next is the After of the next page, empty
// on the last one. Total counts every orphan in scope.
type OrphansPage struct {
	Paths []string `json:"paths"`
	Total int      `json:"total"`
	Next  string   `json:"next,omitempty"`
}

// OrphansPage returns up to limit orphan notes (default 100, at most
// MaxListPage) that pass f and sort after `after`. One stat walk.
func (v *Vault) OrphansPage(f index.Filter, after string, limit int) (OrphansPage, error) {
	limit, err := listLimit(limit)
	if err != nil {
		return OrphansPage{}, err
	}
	all, err := v.OrphansIn(f)
	if err != nil {
		return OrphansPage{}, err
	}
	page := OrphansPage{Total: len(all)}
	rest := all[sort.Search(len(all), func(i int) bool { return all[i] > after }):]
	if len(rest) > limit {
		rest = rest[:limit]
		page.Next = rest[len(rest)-1]
	}
	page.Paths = rest
	return page, nil
}

// UnresolvedCursor is the keyset of UnresolvedPage: the last entry of the
// previous page. The zero value starts at the first entry.
type UnresolvedCursor struct {
	Links  int    `json:"links"`
	Target string `json:"target"`
	Set    bool   `json:"set"`
}

// UnresolvedPage is one page of the unresolved-target list, in the order
// index.UnresolvedTargets gives (most links first, then target). Next is the
// cursor of the next page; HasMore is false on the last one.
type UnresolvedPage struct {
	Items   []index.Unresolved
	Total   int
	Next    UnresolvedCursor
	HasMore bool
}

// MarshalJSON encodes the page with snake_case keys; an item has target,
// example, raw, links, sources and sources_total.
func (p UnresolvedPage) MarshalJSON() ([]byte, error) {
	type item struct {
		Target       string   `json:"target"`
		Example      string   `json:"example"`
		Raw          string   `json:"raw"`
		Links        int      `json:"links"`
		Sources      []string `json:"sources"`
		SourcesTotal int      `json:"sources_total"`
	}
	items := make([]item, len(p.Items))
	for i, u := range p.Items {
		items[i] = item{u.Target, cleanSnippet(u.Example), cleanSnippet(u.Raw), u.Links, u.Sources, u.SourcesTotal}
	}
	return json.Marshal(struct {
		Items   []item           `json:"items"`
		Total   int              `json:"total"`
		Next    UnresolvedCursor `json:"next"`
		HasMore bool             `json:"has_more"`
	}{items, p.Total, p.Next, p.HasMore})
}

// UnresolvedPage returns up to limit entries (default 100, at most
// MaxListPage) after the cursor. The keyset is (Links, Target), so a link
// added between two calls moves an entry but never repeats one that was
// already served unless its count changed. One stat walk.
func (v *Vault) UnresolvedPage(f index.Filter, after UnresolvedCursor, limit int) (UnresolvedPage, error) {
	limit, err := listLimit(limit)
	if err != nil {
		return UnresolvedPage{}, err
	}
	all, err := v.UnresolvedTargets(f)
	if err != nil {
		return UnresolvedPage{}, err
	}
	start := 0
	if after.Set {
		start = sort.Search(len(all), func(i int) bool {
			u := all[i]
			return u.Links < after.Links || u.Links == after.Links && u.Target > after.Target
		})
	}
	rest := all[start:]
	page := UnresolvedPage{Total: len(all)}
	if len(rest) > limit {
		rest = rest[:limit]
		last := rest[len(rest)-1]
		page.Next, page.HasMore = UnresolvedCursor{Links: last.Links, Target: last.Target, Set: true}, true
	}
	page.Items = rest
	return page, nil
}

// GraphPage returns one page of the vault graph for the notes in f, paged by
// source note (see index.GraphPage for the limits: limit notes, per-note and
// total edge budgets, and EdgesTruncated). One stat walk.
func (v *Vault) GraphPage(f index.Filter, after string, limit, maxEdgesPerNote, maxEdges int) (index.GraphPage, error) {
	return v.GraphPageFrom(f, after, 0, limit, maxEdgesPerNote, maxEdges)
}

// GraphPageFrom is GraphPage that can start at the in-scope note with ordinal
// skip (when skip is above 0; after is then ignored) instead of after a path,
// for a path too long to be a cursor key. See index.GraphPageFrom.
func (v *Vault) GraphPageFrom(f index.Filter, after string, skip, limit, maxEdgesPerNote, maxEdges int) (index.GraphPage, error) {
	for _, a := range []struct {
		name string
		n    int
	}{{"skip", skip}, {"limit", limit}, {"max_edges_per_note", maxEdgesPerNote}, {"max_edges", maxEdges}} {
		if err := nonNegative(a.name, a.n); err != nil {
			return index.GraphPage{}, err
		}
	}
	scope, err := scopeOf(f)
	if err != nil {
		return index.GraphPage{}, err
	}
	ix, err := v.freshIndex()
	if err != nil {
		return index.GraphPage{}, err
	}
	return ix.GraphPageFrom(scope, after, skip, limit, maxEdgesPerNote, maxEdges), nil
}

// ListNotesPage returns up to limit note paths in byte order that pass f and
// sort after `after`, the number of notes in scope, and the After of the next
// page (empty on the last). limit defaults to 100 and is at most MaxListPage.
// One stat walk.
func (v *Vault) ListNotesPage(f index.Filter, after string, limit int) (paths []string, total int, next string, err error) {
	limit, err = listLimit(limit)
	if err != nil {
		return nil, 0, "", err
	}
	scope, err := scopeOf(f)
	if err != nil {
		return nil, 0, "", err
	}
	ix, err := v.freshIndex()
	if err != nil {
		return nil, 0, "", err
	}
	all, total := ix.ListNotes(scope, false, 0, 1<<30)
	rest := all[sort.Search(len(all), func(i int) bool { return all[i] > after }):]
	if len(rest) > limit {
		rest = rest[:limit]
		next = rest[len(rest)-1]
	}
	return rest, total, next, nil
}

// IndexGeneration is the current index generation (see index.Generation)
// without refreshing: 0 when no query has built the index yet. A tool that
// pages a list should prefer the Generation its query returned.
func (v *Vault) IndexGeneration() uint64 {
	if ix := v.idx.Load(); ix != nil {
		return ix.Generation()
	}
	return 0
}

// HasNote reports whether path is a note of the index as it is now, without
// refreshing (call it right after a query, which refreshed). It is how a paged
// tool says whether the last note it returned still exists.
func (v *Vault) HasNote(path string) bool {
	ix := v.idx.Load()
	if ix == nil {
		return false
	}
	_, ok := ix.Canonical(path)
	return ok
}

// OverviewExtras are the counts of get_vault_overview that the generic index
// overview does not hold: the memory notes (a note with a project and a type),
// and whether an AGENTS.md note sits at the vault root.
type OverviewExtras struct {
	MemoryNotes, MemoryProjects int
	AgentsMD                    bool
}

// OverviewWithExtras is Overview plus OverviewExtras, from ONE stat walk.
// The extras cover the whole vault, whatever f is.
func (v *Vault) OverviewWithExtras(f index.Filter, top int) (index.Overview, OverviewExtras, error) {
	scope, err := scopeOf(f)
	if err != nil {
		return index.Overview{}, OverviewExtras{}, err
	}
	mem, err := scopeOf(index.Filter{Memory: true})
	if err != nil {
		return index.Overview{}, OverviewExtras{}, err
	}
	ix, err := v.freshIndex()
	if err != nil {
		return index.Overview{}, OverviewExtras{}, err
	}
	ov := ix.Overview(index.OverviewOptions{Scope: scope, Top: top})
	paths, total := ix.ListNotes(mem, false, 0, 1<<30)
	ex := OverviewExtras{MemoryNotes: total}
	projects := map[string]struct{}{}
	for _, p := range paths {
		if m, _, ok := ix.NoteMeta(p); ok {
			projects[markdown.Key(index.CleanProject(m.Project))] = struct{}{}
		}
	}
	ex.MemoryProjects = len(projects)
	ex.AgentsMD = v.agentsMDPath(ix) != ""
	return ov, ex, nil
}

// agentsMDPath returns the vault path of the AGENTS.md note at the vault root
// (as the file system spells it: a lowercase agents.md is found too), or ""
// when there is none that get_note can read. Not readable: a file that is not
// a regular file inside the vault (a symlink to a file outside it), and one
// over MaxNoteBytes.
func (v *Vault) agentsMDPath(ix *index.Index) string {
	canon, ok := ix.Canonical("AGENTS.md")
	if !ok || strings.Contains(canon, "/") {
		return ""
	}
	if _, _, err := v.ReadNoteHead(canon, 1); err != nil {
		return ""
	}
	safe, err := v.security.ValidatePath(canon)
	if err != nil {
		return ""
	}
	if info, err := os.Stat(safe); err != nil || info.Size() > MaxNoteBytes {
		return ""
	}
	return canon
}

// AgentsMDAtRoot returns the path of the AGENTS.md note at the vault root that
// get_note can read, or "" when there is none. get_agent_guide and
// get_vault_overview both use it, so they always agree on how to read the
// guide.
func (v *Vault) AgentsMDAtRoot() (string, error) {
	ix, err := v.freshIndex()
	if err != nil {
		return "", err
	}
	return v.agentsMDPath(ix), nil
}
