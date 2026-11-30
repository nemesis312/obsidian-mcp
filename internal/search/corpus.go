package search

import (
	"math"
	"slices"
	"sort"
)

const (
	bm25K1          = 1.2
	bm25B           = 0.75
	defaultMaxTerms = 1_000_000
)

// Limits bounds a Corpus.
type Limits struct {
	MaxTerms int // distinct terms; 0 means 1,000,000
}

type posting struct {
	doc  uint32
	tf   uint16 // weighted term frequency
	mask uint8  // fields the term was found in
}

type docInfo struct {
	key    string
	length uint32
	terms  []uint32 // ids of the terms the document holds, for removal
	// partial: the document is indexed in part, because Analyze capped it or the
	// corpus term cap dropped some of its terms.
	partial bool
}

// Corpus is an inverted index with BM25 scoring. Search and Stats only read, so
// any number of them may run together under a read lock; Put and Delete write
// and need the write lock. The Index that owns the corpus holds that lock.
//
// When the corpus holds Limits.MaxTerms terms, a term not yet in it is not
// indexed and its document counts as partial (Stats.PartialDocs); the document
// length used by BM25 still counts the dropped tokens. Deleting documents frees
// term slots, but a document already indexed keeps what it lost: a full rebuild
// (a new corpus filled again) restores it.
type Corpus struct {
	maxTerms  int
	termID    map[string]uint32
	termStr   []string
	lists     [][]posting // by term id, sorted by doc
	freeTerms []uint32
	docs      []docInfo // by doc id
	byKey     map[string]uint32
	freeDocs  []uint32
	totalLen  int64
	postings  int
	partialN  int // documents with partial true
}

// NewCorpus returns an empty corpus.
func NewCorpus(l Limits) *Corpus {
	if l.MaxTerms <= 0 {
		l.MaxTerms = defaultMaxTerms
	}
	return &Corpus{maxTerms: l.MaxTerms, termID: map[string]uint32{}, byKey: map[string]uint32{}}
}

// Put stores p under key, replacing what key held before. Document ids are
// reused. A term not yet in the corpus is not indexed once the corpus holds
// Limits.MaxTerms terms; Stats counts those.
func (c *Corpus) Put(key string, p Prepared) {
	c.Delete(key)
	var id uint32
	if n := len(c.freeDocs); n > 0 {
		id = c.freeDocs[n-1]
		c.freeDocs = c.freeDocs[:n-1]
	} else {
		id = uint32(len(c.docs))
		c.docs = append(c.docs, docInfo{})
	}
	ids := make([]uint32, 0, len(p.terms))
	partial := p.Partial
	for _, t := range p.terms {
		tid, ok := c.termID[t.term]
		if !ok {
			if len(c.termID) >= c.maxTerms {
				partial = true
				continue
			}
			tid = c.newTerm(t.term)
		}
		c.insert(tid, posting{doc: id, tf: t.tf, mask: t.mask})
		ids = append(ids, tid)
	}
	c.docs[id] = docInfo{key: key, length: p.length, terms: ids, partial: partial}
	if partial {
		c.partialN++
	}
	c.byKey[key] = id
	c.totalLen += int64(p.length)
}

// Delete removes key. An unknown key is a no-op.
func (c *Corpus) Delete(key string) {
	id, ok := c.byKey[key]
	if !ok {
		return
	}
	d := c.docs[id]
	for _, tid := range d.terms {
		list := c.lists[tid]
		i, found := slices.BinarySearchFunc(list, id, func(p posting, doc uint32) int {
			switch {
			case p.doc < doc:
				return -1
			case p.doc > doc:
				return 1
			}
			return 0
		})
		if !found {
			continue
		}
		list = slices.Delete(list, i, i+1)
		c.postings--
		if len(list) == 0 {
			delete(c.termID, c.termStr[tid])
			c.termStr[tid] = ""
			c.lists[tid] = nil
			c.freeTerms = append(c.freeTerms, tid)
		} else {
			c.lists[tid] = list
		}
	}
	c.totalLen -= int64(d.length)
	if d.partial {
		c.partialN--
	}
	c.docs[id] = docInfo{}
	delete(c.byKey, key)
	c.freeDocs = append(c.freeDocs, id)
}

func (c *Corpus) newTerm(term string) uint32 {
	var tid uint32
	if n := len(c.freeTerms); n > 0 {
		tid = c.freeTerms[n-1]
		c.freeTerms = c.freeTerms[:n-1]
		c.termStr[tid] = term
	} else {
		tid = uint32(len(c.termStr))
		c.termStr = append(c.termStr, term)
		c.lists = append(c.lists, nil)
	}
	c.termID[term] = tid
	return tid
}

func (c *Corpus) insert(tid uint32, p posting) {
	list := c.lists[tid]
	if n := len(list); n == 0 || list[n-1].doc < p.doc {
		c.lists[tid] = append(list, p)
	} else {
		i := sort.Search(n, func(i int) bool { return list[i].doc >= p.doc })
		c.lists[tid] = slices.Insert(list, i, p)
	}
	c.postings++
}

// Hit is one result of Search.
type Hit struct {
	Key    string
	Score  float64
	Fields Field // mask of the fields the query terms were found in
}

type acc struct {
	score float32
	cnt   uint16
	mask  uint8
}

// Search scores the documents that hold the terms of q with BM25 and returns
// the top hits by score (ties by key) and the exact number of accepted
// documents that matched. accept may be nil. With q.All, a document must hold
// every term. top <= 0 returns no hits but still counts.
func (c *Corpus) Search(q Query, accept func(key string) bool, top int) (hits []Hit, total int) {
	terms := distinct(q.Terms)
	if len(terms) > MaxQueryTerms {
		terms = terms[:MaxQueryTerms]
	}
	if len(terms) == 0 || len(c.byKey) == 0 {
		return nil, 0
	}
	type qt struct {
		list []posting
		idf  float64
	}
	n := float64(len(c.byKey))
	avg := float64(c.totalLen) / n
	if avg <= 0 {
		avg = 1
	}
	qts := make([]qt, 0, len(terms))
	maxList := 0
	for _, t := range terms {
		tid, ok := c.termID[t]
		if !ok {
			if q.All {
				return nil, 0
			}
			continue
		}
		list := c.lists[tid]
		df := float64(len(list))
		qts = append(qts, qt{list: list, idf: math.Log(1 + (n-df+0.5)/(df+0.5))})
		maxList = max(maxList, len(list))
	}
	if len(qts) == 0 {
		return nil, 0
	}
	accs := make([]acc, len(c.docs))
	touched := make([]uint32, 0, maxList)
	for _, t := range qts {
		for _, p := range t.list {
			a := &accs[p.doc]
			if a.cnt == 0 {
				touched = append(touched, p.doc)
			}
			f := float64(p.tf)
			dl := float64(c.docs[p.doc].length)
			a.score += float32(t.idf * f * (bm25K1 + 1) / (f + bm25K1*(1-bm25B+bm25B*dl/avg)))
			a.cnt++
			a.mask |= p.mask
		}
	}
	h := topHeap{docs: c.docs, accs: accs, max: top}
	for _, doc := range touched {
		a := accs[doc]
		if q.All && int(a.cnt) != len(qts) {
			continue
		}
		if accept != nil && !accept(c.docs[doc].key) {
			continue
		}
		total++
		h.offer(doc)
	}
	sort.Slice(h.items, func(i, j int) bool { return h.less(h.items[j], h.items[i]) })
	hits = make([]Hit, len(h.items))
	for i, doc := range h.items {
		hits[i] = Hit{Key: c.docs[doc].key, Score: float64(accs[doc].score), Fields: Field(accs[doc].mask)}
	}
	return hits, total
}

func distinct(terms []string) []string {
	if len(terms) < 2 {
		return terms
	}
	seen := make(map[string]struct{}, len(terms))
	out := make([]string, 0, len(terms))
	for _, t := range terms {
		if _, dup := seen[t]; !dup {
			seen[t] = struct{}{}
			out = append(out, t)
		}
	}
	return out
}

// topHeap keeps the best max documents: a min-heap whose root is the worst.
type topHeap struct {
	docs  []docInfo
	accs  []acc
	max   int
	items []uint32
}

// less reports whether document a ranks below document b.
func (h *topHeap) less(a, b uint32) bool {
	sa, sb := h.accs[a].score, h.accs[b].score
	if sa != sb {
		return sa < sb
	}
	return h.docs[a].key > h.docs[b].key
}

func (h *topHeap) offer(doc uint32) {
	if h.max <= 0 {
		return
	}
	if len(h.items) < h.max {
		h.items = append(h.items, doc)
		i := len(h.items) - 1
		for i > 0 {
			p := (i - 1) / 2
			if !h.less(h.items[i], h.items[p]) {
				break
			}
			h.items[i], h.items[p] = h.items[p], h.items[i]
			i = p
		}
		return
	}
	if !h.less(h.items[0], doc) {
		return
	}
	h.items[0] = doc
	i, n := 0, len(h.items)
	for {
		l, r, m := 2*i+1, 2*i+2, i
		if l < n && h.less(h.items[l], h.items[m]) {
			m = l
		}
		if r < n && h.less(h.items[r], h.items[m]) {
			m = r
		}
		if m == i {
			return
		}
		h.items[i], h.items[m] = h.items[m], h.items[i]
		i = m
	}
}

// Stats describes the size of a Corpus.
type Stats struct {
	Docs, Terms, Postings int
	// PartialDocs is the number of documents currently indexed in part: Analyze
	// capped them (Prepared.Partial) or the corpus term cap dropped terms.
	PartialDocs int
}

// Stats returns the current size of c.
func (c *Corpus) Stats() Stats {
	return Stats{Docs: len(c.byKey), Terms: len(c.termID), Postings: c.postings, PartialDocs: c.partialN}
}
