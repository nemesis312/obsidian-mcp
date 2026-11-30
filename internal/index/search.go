package index

import (
	"sort"
	"strings"
	"time"

	"github.com/nemesis312/obsidian-mcp/internal/search"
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
	maxSearchOffset    = 1000
)

// SearchOptions is one search. An empty Query (no word of it survives
// tokenizing) with a non-empty Filter lists the filtered notes by date, newest
// first. An empty Query and an empty Filter find nothing.
type SearchOptions struct {
	Query  string
	All    bool // every term must match; otherwise any term
	Filter Filter
	// Limit is the page size (0 means 10, at most 1,000) and Offset the number
	// of hits to skip (at most 1,000).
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
}

// Search ranks the notes that match the query with BM25 and applies the
// filter. It does not refresh: refresh first. A filter that fails
// Filter.Normalize matches nothing (call Normalize to get the error). The
// result is a snapshot: Meta values share their Tags slice with the index, and
// callers must not change it.
func (ix *Index) Search(o SearchOptions) SearchResult {
	limit, offset := o.Limit, o.Offset
	if limit <= 0 {
		limit = defaultSearchLimit
	}
	limit = min(limit, maxSearchLimit)
	offset = max(0, min(offset, maxSearchOffset))

	q, info := search.ParseQuery(o.Query, o.All)
	res := SearchResult{Order: OrderRelevance, DroppedTerms: info.Dropped, QueryTruncated: info.Truncated}
	for _, t := range q.Terms {
		res.Terms = append(res.Terms, strings.Clone(t))
	}
	m := newMatcher(o.Filter)

	ix.mu.RLock()
	defer ix.mu.RUnlock()
	if len(q.Terms) == 0 {
		if m.all && !m.none {
			return res // nothing to rank by and nothing to filter by
		}
		res.Order = OrderDate
		list := ix.sortedByDateLocked(m)
		res.Total = len(list)
		for _, e := range pageOf(list, offset, limit) {
			res.Hits = append(res.Hits, hitOf(e, 0, nil))
		}
		return res
	}
	accept := func(key string) bool {
		e := ix.notes[key]
		return e != nil && m.match(e)
	}
	hits, total := ix.corpus.Search(q, accept, offset+limit)
	res.Total = total
	if offset < len(hits) {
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
	return SearchHit{Path: e.Path, Score: score, Fields: fields, Meta: e.meta, Date: e.date()}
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

// ListNotes returns one page of the notes that pass f and how many pass it. With
// newestFirst the order is by date, newest first (a note with no date last),
// ties by path; otherwise it is by path. It does not refresh. limit <= 0
// returns only the total.
func (ix *Index) ListNotes(f Filter, newestFirst bool, offset, limit int) (paths []string, total int) {
	m := newMatcher(f)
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

// NoteMeta returns a note's metadata and its date: the frontmatter "updated"
// value, else the file modification time its last stat walk saw (zero right
// after an Update, until the next Refresh). path is matched like Canonical. It
// does not refresh.
func (ix *Index) NoteMeta(path string) (Meta, time.Time, bool) {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	e, err := ix.noteLocked(path)
	if err != nil {
		return Meta{}, time.Time{}, false
	}
	return e.meta, e.date(), true
}

// TagCount is a tag and the number of notes that hold it.
type TagCount struct {
	Tag   string
	Count int
}

// TagCounts returns every tag held by a note that passes f, with how many such
// notes hold it, sorted by tag. Tags are exact: "A" and "a" are two tags. It
// does not refresh.
func (ix *Index) TagCounts(f Filter) []TagCount {
	m := newMatcher(f)
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	var out []TagCount
	if m.all && !m.none {
		out = make([]TagCount, 0, len(ix.tagIdx))
		for t, set := range ix.tagIdx {
			out = append(out, TagCount{t, len(set)})
		}
	} else {
		counts := map[string]int{}
		for _, e := range ix.notes {
			if !m.match(e) {
				continue
			}
			for _, t := range e.meta.Tags {
				counts[t]++
			}
		}
		out = make([]TagCount, 0, len(counts))
		for t, n := range counts {
			out = append(out, TagCount{t, n})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Tag < out[j].Tag })
	return out
}

// NotesByTag returns, sorted, the notes that hold exactly tag (a leading "#"
// is ignored; case matters, as in rename_tag). It does not refresh.
func (ix *Index) NotesByTag(tag string) []string {
	tag = strings.TrimPrefix(strings.TrimSpace(tag), "#")
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	set := ix.tagIdx[tag]
	out := make([]string, 0, len(set))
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
