package search_test

import (
	"fmt"
	"math/rand/v2"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/internal/search"
)

func newCorpus(docs map[string]search.Fields) *search.Corpus {
	c := search.NewCorpus(search.Limits{})
	keys := make([]string, 0, len(docs))
	for k := range docs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		c.Put(k, search.Analyze(docs[k]))
	}
	return c
}

func terms(ts ...string) search.Query { return search.Query{Terms: ts} }

func order(hits []search.Hit) []string {
	var out []string
	for _, h := range hits {
		out = append(out, h.Key)
	}
	return out
}

func TestBM25(t *testing.T) {
	t.Run("title beats body", func(t *testing.T) {
		c := newCorpus(map[string]search.Fields{
			"a": {Title: "zebra", Body: "alpha beta gamma"},
			"b": {Title: "alpha", Body: "zebra beta gamma"},
		})
		hits, total := c.Search(terms("zebra"), nil, 10)
		if total != 2 || !reflect.DeepEqual(order(hits), []string{"a", "b"}) || hits[0].Score <= hits[1].Score {
			t.Errorf("hits = %+v", hits)
		}
	})
	t.Run("tags beat headings beat body", func(t *testing.T) {
		c := newCorpus(map[string]search.Fields{
			"body":     {Body: "zebra filler"},
			"headings": {Headings: []string{"zebra"}, Body: "filler"},
			"tags":     {Tags: []string{"zebra"}, Body: "filler"},
		})
		hits, _ := c.Search(terms("zebra"), nil, 10)
		if !reflect.DeepEqual(order(hits), []string{"tags", "headings", "body"}) {
			t.Fatalf("order = %v", order(hits))
		}
		wantMask := []uint8{uint8(search.FieldTags), uint8(search.FieldHeadings), uint8(search.FieldBody)}
		for i, h := range hits {
			if h.Fields != wantMask[i] {
				t.Errorf("%s: mask %04b, want %04b", h.Key, h.Fields, wantMask[i])
			}
		}
	})
	t.Run("aliases weigh like the title", func(t *testing.T) {
		c := newCorpus(map[string]search.Fields{
			"alias": {Title: "other", Aliases: []string{"zebra"}, Body: "filler"},
			"body":  {Title: "other", Body: "zebra filler"},
		})
		hits, _ := c.Search(terms("zebra"), nil, 10)
		if order(hits)[0] != "alias" || hits[0].Fields != uint8(search.FieldTitle) {
			t.Errorf("hits = %+v", hits)
		}
	})
	t.Run("rarer term outweighs a common one", func(t *testing.T) {
		docs := map[string]search.Fields{"d0": {Body: "rare common"}}
		for i := 1; i < 20; i++ {
			docs[fmt.Sprintf("d%d", i)] = search.Fields{Body: "common filler"}
		}
		c := newCorpus(docs)
		rare, _ := c.Search(terms("rare"), nil, 1)
		common, _ := c.Search(terms("common"), func(k string) bool { return k == "d0" }, 1)
		if len(rare) != 1 || len(common) != 1 {
			t.Fatal("missing hits")
		}
		if common[0].Score <= 0 || common[0].Score >= rare[0].Score {
			t.Errorf("common %.4f, rare %.4f: want 0 < common < rare", common[0].Score, rare[0].Score)
		}
	})
	t.Run("a term in every note still scores", func(t *testing.T) {
		c := newCorpus(map[string]search.Fields{"a": {Body: "everywhere"}, "b": {Body: "everywhere"}})
		hits, _ := c.Search(terms("everywhere"), nil, 10)
		if len(hits) != 2 || hits[0].Score <= 0 {
			t.Errorf("hits = %+v", hits)
		}
	})
	t.Run("shorter beats longer", func(t *testing.T) {
		c := newCorpus(map[string]search.Fields{
			"long":  {Body: "zebra " + strings.Repeat("filler ", 40)},
			"short": {Body: "zebra filler"},
		})
		hits, _ := c.Search(terms("zebra"), nil, 10)
		if order(hits)[0] != "short" {
			t.Errorf("order = %v", order(hits))
		}
	})
	t.Run("ties resolve by key", func(t *testing.T) {
		c := newCorpus(map[string]search.Fields{"b": {Body: "zebra"}, "c": {Body: "zebra"}, "a": {Body: "zebra"}})
		for top := 1; top <= 3; top++ {
			hits, total := c.Search(terms("zebra"), nil, top)
			want := []string{"a", "b", "c"}[:top]
			if total != 3 || !reflect.DeepEqual(order(hits), want) {
				t.Errorf("top %d: %v total %d", top, order(hits), total)
			}
		}
	})
	t.Run("accept filters hits and total", func(t *testing.T) {
		c := newCorpus(map[string]search.Fields{"a": {Body: "zebra"}, "b": {Body: "zebra"}})
		hits, total := c.Search(terms("zebra"), func(k string) bool { return k == "b" }, 10)
		if total != 1 || len(hits) != 1 || hits[0].Key != "b" {
			t.Errorf("hits = %+v total %d", hits, total)
		}
	})
	t.Run("top zero still counts", func(t *testing.T) {
		c := newCorpus(map[string]search.Fields{"a": {Body: "zebra"}})
		hits, total := c.Search(terms("zebra"), nil, 0)
		if len(hits) != 0 || total != 1 {
			t.Errorf("hits %v total %d", hits, total)
		}
	})
}

func TestSearchAnyAll(t *testing.T) {
	c := newCorpus(map[string]search.Fields{
		"d1": {Body: "alpha beta"},
		"d2": {Body: "alpha"},
		"d3": {Body: "beta gamma"},
	})
	hits, total := c.Search(search.Query{Terms: []string{"alpha", "beta"}, All: true}, nil, 10)
	if total != 1 || !reflect.DeepEqual(order(hits), []string{"d1"}) {
		t.Errorf("all: %v total %d", order(hits), total)
	}
	hits, total = c.Search(search.Query{Terms: []string{"alpha", "beta"}}, nil, 10)
	if total != 3 || order(hits)[0] != "d1" {
		t.Errorf("any: %v total %d", order(hits), total)
	}
	hits, total = c.Search(search.Query{Terms: []string{"alpha", "nosuch"}, All: true}, nil, 10)
	if total != 0 || len(hits) != 0 {
		t.Errorf("all with unknown term: %v total %d", order(hits), total)
	}
	hits, total = c.Search(search.Query{Terms: []string{"alpha", "nosuch"}}, nil, 10)
	if total != 2 {
		t.Errorf("any with unknown term: %v total %d", order(hits), total)
	}
	if hits, total := c.Search(search.Query{}, nil, 10); len(hits) != 0 || total != 0 {
		t.Error("empty query matched")
	}
}

var vocab = func() []string {
	w := make([]string, 40)
	for i := range w {
		w[i] = "term" + string(rune('a'+i%26)) + string(rune('a'+i/26))
	}
	return w
}()

func randomFields(r *rand.Rand) search.Fields {
	pick := func(n int) string {
		var b []string
		for i := 0; i < n; i++ {
			b = append(b, vocab[r.IntN(len(vocab))])
		}
		return strings.Join(b, " ")
	}
	f := search.Fields{Body: pick(r.IntN(30))}
	if r.IntN(2) == 0 {
		f.Title = pick(1 + r.IntN(3))
	}
	if r.IntN(3) == 0 {
		f.Tags = []string{pick(1)}
	}
	if r.IntN(3) == 0 {
		f.Headings = []string{pick(2)}
	}
	return f
}

func TestCorpusIncrementalEqualsRebuild(t *testing.T) {
	for seq := 0; seq < 200; seq++ {
		r := rand.New(rand.NewPCG(uint64(seq), 7))
		c := search.NewCorpus(search.Limits{})
		final := map[string]search.Fields{}
		for op := 0; op < 120; op++ {
			key := fmt.Sprintf("doc%02d", r.IntN(50))
			switch r.IntN(3) {
			case 0:
				c.Delete(key)
				delete(final, key)
			default: // Put, and re-Put of an existing key
				f := randomFields(r)
				c.Put(key, search.Analyze(f))
				final[key] = f
			}
		}
		fresh := newCorpus(final)
		if got, want := c.Stats(), fresh.Stats(); got != want {
			t.Fatalf("seq %d: stats %+v, fresh %+v", seq, got, want)
		}
		for qn := 0; qn < 20; qn++ {
			q := search.Query{All: r.IntN(2) == 0}
			for i, n := 0, 1+r.IntN(3); i < n; i++ {
				q.Terms = append(q.Terms, vocab[r.IntN(len(vocab))])
			}
			h1, t1 := c.Search(q, nil, 1000)
			h2, t2 := fresh.Search(q, nil, 1000)
			if t1 != t2 || !reflect.DeepEqual(h1, h2) {
				t.Fatalf("seq %d query %v: incremental %+v (%d) != rebuild %+v (%d)", seq, q, h1, t1, h2, t2)
			}
		}
	}
}

func TestCorpusTermCap(t *testing.T) {
	c := search.NewCorpus(search.Limits{MaxTerms: 1000})
	for d := 0; d < 30; d++ {
		var b strings.Builder
		for i := 0; i < 100; i++ {
			fmt.Fprintf(&b, "tok%dx%d ", d, i)
		}
		c.Put(fmt.Sprintf("d%d", d), search.Analyze(search.Fields{Body: b.String()}))
	}
	st := c.Stats()
	if st.Terms > 1000 || st.DroppedTerms < 2000 || st.Docs != 30 {
		t.Errorf("stats = %+v", st)
	}
	// A term already in the corpus keeps working.
	if _, total := c.Search(terms("tok0x0"), nil, 5); total != 1 {
		t.Errorf("indexed term lost: total %d", total)
	}
	// Removing documents frees terms for new ones.
	c.Delete("d0")
	c.Put("new", search.Analyze(search.Fields{Body: "freshword"}))
	if _, total := c.Search(terms("freshword"), nil, 5); total != 1 {
		t.Errorf("freed term slot not reused")
	}
}

func TestSearchCommonTermCost(t *testing.T) {
	words := make([]string, 16)
	for i := range words {
		words[i] = "common" + string(rune('a'+i))
	}
	body := strings.Join(words, " ")
	c := search.NewCorpus(search.Limits{})
	for i := 0; i < 10_000; i++ {
		c.Put(fmt.Sprintf("note%05d", i), search.Analyze(search.Fields{Body: body + fmt.Sprintf(" extra%d", i%50)}))
	}
	q := search.Query{Terms: words}
	start := time.Now()
	hits, total := c.Search(q, nil, 10)
	if d := time.Since(start); d > scaled(100*time.Millisecond) {
		t.Errorf("Search took %v", d)
	}
	if total != 10_000 || len(hits) != 10 {
		t.Errorf("total %d, hits %d", total, len(hits))
	}
	allocs := testing.AllocsPerRun(3, func() { c.Search(q, nil, 10) })
	if allocs > 60 {
		t.Errorf("%v allocations for 10,000 documents", allocs)
	}
}
