package index

import (
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/search"
)

// Search result orders.
const (
	OrderRelevance = "relevance"
	OrderDate      = "date"
)

// Bounds of one Search call, so a caller that forgets to clamp cannot ask for
// an unbounded heap or page. The tools use smaller caps.
const (
	defaultSearchLimit = 10
	maxSearchLimit     = 1000
	// MaxSearchDepth is how deep a search can be paged: only the first 1,000
	// results of a query are reachable. Results past it exist when
	// SearchResult.PagingLimited is set; the caller should narrow the query.
	MaxSearchDepth = 1000
)

// SearchOptions is one search. An empty Query (no word of it survives
// tokenizing) with a non-zero Scope lists the scoped notes by date, newest
// first. An empty Query and a zero Scope find nothing.
type SearchOptions struct {
	Query string
	All   bool // every term must match; otherwise any term
	Scope Scope
	// Limit is the page size: 0 or less means 10, and at most 1,000. Offset is
	// the number of results to skip. An Offset at or past Total returns no
	// hits; so does one at or past MaxSearchDepth (see PagingLimited). (ListNotes
	// differs: a limit of 0 or less asks for the total only.)
	Limit, Offset int
}

// SearchHit is one result.
type SearchHit struct {
	Path   string
	Score  float64  // BM25; 0 in date order
	Fields []string // fields the query terms were found in: title, tags, headings, body
	Meta   Meta
	Date   time.Time // frontmatter updated, else the file modification time
}

// SearchResult is one page of results. Total counts every note that matched
// and passed the filter, not only this page.
type SearchResult struct {
	Hits  []SearchHit
	Total int
	// Terms are the folded query terms that were used.
	Terms []string
	// DroppedTerms counts the distinct query terms past search.MaxQueryTerms;
	// QueryTruncated is true when the query was longer than search.MaxQueryBytes.
	DroppedTerms   int
	QueryTruncated bool
	Order          string // OrderRelevance or OrderDate
	// PagingLimited is true when more than MaxSearchDepth notes matched and this
	// page reached the depth limit, so the results after it cannot be paged
	// to: narrow the query or the filter.
	PagingLimited bool
}

// Search ranks the notes that match the query with BM25 and applies the
// scope. It does not refresh: refresh first. The hits of a page are the ranks
// Offset to Offset+Limit, cut at MaxSearchDepth. The result is a snapshot;
// every Meta in it has its own Tags slice.
func (ix *Index) Search(o SearchOptions) SearchResult {
	limit, offset := o.Limit, max(0, o.Offset)
	if limit <= 0 {
		limit = defaultSearchLimit
	}
	limit = min(limit, maxSearchLimit)

	q, info := search.ParseQuery(o.Query, o.All)
	res := SearchResult{Order: OrderRelevance, DroppedTerms: info.Dropped, QueryTruncated: info.Truncated}
	for _, t := range q.Terms {
		res.Terms = append(res.Terms, strings.Clone(t))
	}
	m := newMatcher(o.Scope)
	// end is the rank after the last one this page may hold.
	end := offset + limit
	if end > MaxSearchDepth || end < offset {
		end = MaxSearchDepth
	}
	limited := func(total int) bool { return total > MaxSearchDepth && offset+limit >= MaxSearchDepth }

	ix.mu.RLock()
	defer ix.mu.RUnlock()
	if len(q.Terms) == 0 {
		if m.all {
			return res // nothing to rank by and nothing to filter by
		}
		res.Order = OrderDate
		list := ix.sortedByDateLocked(m)
		res.Total = len(list)
		res.PagingLimited = limited(res.Total)
		if offset < end {
			for _, e := range pageOf(list, offset, end-offset) {
				res.Hits = append(res.Hits, hitOf(e, 0, nil))
			}
		}
		return res
	}
	accept := func(key string) bool {
		e := ix.notes[key]
		return e != nil && m.match(e)
	}
	hits, total := ix.corpus.Search(q, accept, min(end, MaxSearchDepth))
	res.Total = total
	res.PagingLimited = limited(total)
	if offset < len(hits) && offset < MaxSearchDepth {
		for _, h := range hits[offset:] {
			e := ix.notes[h.Key]
			if e == nil {
				continue // cannot happen: the corpus and the notes change together
			}
			res.Hits = append(res.Hits, hitOf(e, h.Score, search.FieldNames(h.Fields)))
		}
	}
	return res
}

func hitOf(e *entry, score float64, fields []string) SearchHit {
	return SearchHit{Path: e.Path, Score: score, Fields: fields, Meta: e.copyMeta(), Date: e.date()}
}

// copyMeta returns the note's Meta with a Tags slice of its own, so a caller
// that sorts or edits it cannot change what the index serves next.
func (e *entry) copyMeta() Meta {
	m := e.meta
	m.Tags = slices.Clone(m.Tags)
	return m
}

func pageOf(list []*entry, offset, limit int) []*entry {
	if offset >= len(list) {
		return nil
	}
	return list[offset:min(len(list), offset+limit)]
}

// sortedByDateLocked returns the notes m accepts, newest first, ties by path.
// A note with no date sorts last.
func (ix *Index) sortedByDateLocked(m *matcher) []*entry {
	var list []*entry
	for _, e := range ix.notes {
		if m.match(e) {
			list = append(list, e)
		}
	}
	sort.Slice(list, func(i, j int) bool {
		di, dj := list[i].date(), list[j].date()
		if !di.Equal(dj) {
			return di.After(dj)
		}
		return list[i].Path < list[j].Path
	})
	return list
}

// ListNotes returns one page of the notes in scope and how many are in
// scope. With newestFirst the order is by date, newest first (a note with no
// date last), ties by path; otherwise it is by path. An offset at or past the
// total returns no paths. Unlike Search, limit <= 0 returns no paths and only
// the total, and there is no depth cap. It does not refresh.
func (ix *Index) ListNotes(s Scope, newestFirst bool, offset, limit int) (paths []string, total int) {
	m := newMatcher(s)
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	var list []*entry
	if newestFirst {
		list = ix.sortedByDateLocked(m)
	} else {
		for _, e := range ix.notes {
			if m.match(e) {
				list = append(list, e)
			}
		}
		sort.Slice(list, func(i, j int) bool { return list[i].Path < list[j].Path })
	}
	total = len(list)
	if limit <= 0 {
		return nil, total
	}
	for _, e := range pageOf(list, max(0, offset), limit) {
		paths = append(paths, e.Path)
	}
	return paths, total
}

// NoteMeta returns a note's metadata (with its own Tags slice) and its date:
// the frontmatter "updated" value, else the file modification time seen when
// the note was last read. path is matched like Canonical. It does not refresh.
func (ix *Index) NoteMeta(path string) (Meta, time.Time, bool) {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	e, err := ix.noteLocked(path)
	if err != nil {
		return Meta{}, time.Time{}, false
	}
	return e.copyMeta(), e.date(), true
}

// TagCount is a tag and the number of notes that hold it.
type TagCount struct {
	Tag   string
	Count int
}

// MaxTagCountsPage is the most tags one TagCounts call returns.
const MaxTagCountsPage = 1000

// TagCounts returns one page of the tags held by the notes in scope, sorted by
// tag, each with how many such notes hold it, and the number of distinct tags
// in scope. A tag is exact (its case counts, "a" and "a/b" are two tags), as
// in rename_tag. limit <= 0 returns only the total; limit is at most
// MaxTagCountsPage. An offset at or past the total returns none. There are at
// most MaxIndexedTags tags. It does not refresh.
func (ix *Index) TagCounts(s Scope, offset, limit int) (counts []TagCount, total int) {
	m := newMatcher(s)
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	var all []TagCount
	if m.all {
		all = make([]TagCount, 0, len(ix.tagIdx))
		for t, ts := range ix.tagIdx {
			all = append(all, TagCount{t, len(ts.paths)})
		}
	} else {
		byTag := map[string]int{}
		for _, e := range ix.notes {
			if !m.match(e) {
				continue
			}
			for _, t := range e.meta.Tags {
				byTag[t]++
			}
		}
		all = make([]TagCount, 0, len(byTag))
		for t, n := range byTag {
			all = append(all, TagCount{t, n})
		}
	}
	total = len(all)
	if limit <= 0 || offset >= total {
		return nil, total
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Tag < all[j].Tag })
	offset = max(0, offset)
	return all[offset:min(total, offset+min(limit, MaxTagCountsPage))], total
}

// NotesByTag returns, sorted, the notes that hold tag or a child tag ("a"
// finds "a" and "a/b"), exactly as written: case matters, as in rename_tag.
// A leading "#" and a trailing "/" are ignored. It is the set of notes
// rename_tag would change when it renames tag. It does not refresh.
func (ix *Index) NotesByTag(tag string) []string {
	tag = strings.TrimRight(strings.TrimPrefix(strings.TrimSpace(tag), "#"), "/")
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	out := []string{}
	if tag == "" {
		return out
	}
	set := map[string]struct{}{}
	collect := func(ts *tagSet) {
		for p := range ts.paths {
			set[p] = struct{}{}
		}
	}
	if ts := ix.tagIdx[tag]; ts != nil {
		collect(ts)
	}
	prefix := tag + "/"
	for t, ts := range ix.tagIdx {
		if strings.HasPrefix(t, prefix) {
			collect(ts)
		}
	}
	for p := range set {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// SearchStats returns the size of the search corpus: PartialDocs is the number
// of notes indexed in part. It does not refresh.
func (ix *Index) SearchStats() search.Stats {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	return ix.corpus.Stats()
}
