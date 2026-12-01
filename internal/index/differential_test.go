package index

import (
	"fmt"
	"io/fs"
	"math/rand"
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type diffSource struct {
	mu    sync.Mutex
	notes map[string]string
	mod   map[string]time.Time
	atts  map[string]FileStat
	clock time.Time
	fail  map[string]bool
}

func newDiffSource() *diffSource {
	return &diffSource{notes: map[string]string{}, mod: map[string]time.Time{}, atts: map[string]FileStat{}, clock: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), fail: map[string]bool{}}
}
func (f *diffSource) set(p, c string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clock = f.clock.Add(time.Second)
	f.notes[p] = c
	f.mod[p] = f.clock
}
func (f *diffSource) del(p string) { f.mu.Lock(); defer f.mu.Unlock(); delete(f.notes, p) }
func (f *diffSource) att(p string, sz int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clock = f.clock.Add(time.Second)
	f.atts[p] = FileStat{Path: p, Size: sz, ModTime: f.clock}
}
func (f *diffSource) StatNotes() ([]FileStat, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var o []FileStat
	for p, c := range f.notes {
		o = append(o, FileStat{Path: p, Size: int64(len(c)), ModTime: f.mod[p]})
	}
	return o, nil
}
func (f *diffSource) StatAttachments() ([]FileStat, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var o []FileStat
	for _, s := range f.atts {
		o = append(o, s)
	}
	return o, nil
}
func (f *diffSource) ReadNote(p string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail[p] {
		return "", fmt.Errorf("boom: %w", fs.ErrPermission)
	}
	c, ok := f.notes[p]
	if !ok {
		return "", fmt.Errorf("read %s: %w", p, fs.ErrNotExist)
	}
	return c, nil
}

var diffIDForms = []string{"2026-12-01", "0x1F", "12345678901234567890123", "1.50", "ID1", "id1", "Id1", "\"id1 \"", "007", "7", "1e3", "true", "[a, b]", "~", "\"a  b\"", "\"a b\"", "É1", "\"É" + "1\"", "x\u00adz", "\"\""}

func diffNote(r *rand.Rand, atts []string) string {
	var b strings.Builder
	switch r.Intn(12) {
	case 0:
		return "no fm [[a]] ![[" + atts[r.Intn(len(atts))] + "]]\n"
	case 1: // invalid: duplicate key
		return "---\nid: ID1\nid: ID2\nproject: p0\ntype: note\n---\nbody\n"
	case 2: // unterminated
		return "---\nid: ID1\nproject: p0\ntype: note\n"
	}
	b.WriteString("---\n")
	if r.Intn(2) == 0 {
		fmt.Fprintf(&b, "id: %s\n", diffIDForms[r.Intn(len(diffIDForms))])
	}
	if r.Intn(6) > 0 {
		fmt.Fprintf(&b, "project: %s\n", []string{"p0", "P0", "p1", "\"p0 \""}[r.Intn(4)])
	}
	if r.Intn(6) > 0 {
		fmt.Fprintf(&b, "type: %s\n", []string{"decision", "Bug", "note"}[r.Intn(3)])
	}
	if r.Intn(4) > 0 {
		fmt.Fprintf(&b, "title: %s\n", []string{"T0", "t0", "T 1", "\"T  1\"", "É", "\"É\""}[r.Intn(6)])
	}
	fmt.Fprintf(&b, "status: %s\n", []string{"active", "Superseded", "open"}[r.Intn(3)])
	if r.Intn(2) == 0 {
		fmt.Fprintf(&b, "outcome: %s\n", []string{"corrected", "Dead_End", "useful"}[r.Intn(3)])
	}
	if r.Intn(3) == 0 {
		fmt.Fprintf(&b, "updated: \"2026-0%d-1%d\"\n", 1+r.Intn(6), r.Intn(10))
	}
	if r.Intn(3) == 0 {
		fmt.Fprintf(&b, "relations:\n  derived_from:\n    - \"[[%s]]\"\n", atts[r.Intn(len(atts))])
	}
	b.WriteString("---\n# Head\n")
	for i, n := 0, r.Intn(4); i < n; i++ {
		a := atts[r.Intn(len(atts))]
		switch r.Intn(6) {
		case 0:
			fmt.Fprintf(&b, "![[%s|200]]\n", a)
		case 1:
			fmt.Fprintf(&b, "![](%s)\n", strings.ReplaceAll(a, " ", "%20"))
		case 2:
			fmt.Fprintf(&b, "[[%s#h]]\n", a)
		case 3:
			fmt.Fprintf(&b, "[[n%d]]\n", r.Intn(8))
		default:
			fmt.Fprintf(&b, "![[%s]]\n", a)
		}
	}
	return b.String()
}

func diffSnapshot(ix *Index) map[string]any {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	o := map[string]any{}
	norm := func(m map[string][]string) map[string][]string {
		c := map[string][]string{}
		for k, v := range m {
			v = append([]string(nil), v...)
			sort.Strings(v)
			c[k] = v
		}
		return c
	}
	o["byID"] = norm(ix.byID)
	o["byTriple"] = norm(ix.byTriple)
	o["inAtt"] = norm(ix.linkedBy())
	metas := map[string]Meta{}
	for p, e := range ix.notes {
		m := e.meta
		m.Tags = nil
		metas[p] = m
	}
	o["metas"] = metas
	o["atts"] = ix.atts
	edges := map[string][]string{}
	for p, e := range ix.notes {
		for _, ed := range e.Out {
			edges[p] = append(edges[p], fmt.Sprintf("%v|%s|%d|%v|%s", ed.Kind, ed.To, ed.ToKind, ed.Ambiguous, ed.Rel))
		}
	}
	o["edges"] = edges
	return o
}

// TestIncrementalEqualsFreshBuild applies random operations (writes, deletes,
// renames, attachment changes, failed reads, refreshes) to an index and checks
// that it ends up exactly equal to an index built fresh from the same files:
// metadata, edges, the id and triple lookups, the linked-by lookup, lessons and
// LinkedFromOutside. It runs 500 seeds; OBSIDIAN_MCP_DIFF_SEEDS raises that
// (for example 6000).
func TestIncrementalEqualsFreshBuild(t *testing.T) {
	atts := []string{"raw/a.pdf", "raw/b c.png", "img/a.pdf", "Raw/A.PDF", "x.png", "a.pdf", "b c.png"}
	seeds := 500
	if v := os.Getenv("OBSIDIAN_MCP_DIFF_SEEDS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			t.Fatalf("OBSIDIAN_MCP_DIFF_SEEDS=%q: want a positive integer", v)
		}
		seeds = n
	}
	fails := 0
	dupIDs, multiAtt, lessonSeqs := 0, 0, 0
	defer func() { t.Logf("dupIDs=%d multiAtt=%d lessonSeqs=%d", dupIDs, multiAtt, lessonSeqs) }()
	for seq := 0; seq < seeds && fails < 3; seq++ {
		r := rand.New(rand.NewSource(int64(seq)))
		src := newDiffSource()
		for _, a := range atts[:3] {
			src.att(a, 1)
		}
		names := []string{"a.md", "A.md", "d0/n0.md", "d0/n1.md", "d1/n0.md", "d1/n2.md", "raw/n3.md", "n4.md", "N4.md", "d1/n5.md"}
		for i := 0; i < 8; i++ {
			src.set(names[r.Intn(len(names))], diffNote(r, atts))
		}
		ix, err := Build(src)
		if err != nil {
			t.Fatal(err)
		}
		for op := 0; op < 40; op++ {
			p := names[r.Intn(len(names))]
			switch r.Intn(10) {
			case 0, 1, 2:
				src.set(p, diffNote(r, atts))
				_ = ix.Update(p)
			case 3:
				src.set(p, diffNote(r, atts))
			case 4:
				src.del(p)
				ix.Remove(p)
			case 5:
				src.del(p)
			case 6: // rename
				q := names[r.Intn(len(names))]
				if c, ok := src.notes[p]; ok && p != q {
					src.set(q, c)
					src.del(p)
					_ = ix.Update(q)
					ix.Remove(p)
				}
			case 7:
				src.att(atts[r.Intn(len(atts))], int64(r.Intn(3)))
			case 8:
				src.mu.Lock()
				delete(src.atts, atts[r.Intn(len(atts))])
				src.mu.Unlock()
			case 9:
				src.mu.Lock()
				src.fail[p] = true
				src.mu.Unlock()
				_ = ix.Update(p)
				src.mu.Lock()
				src.fail[p] = false
				src.mu.Unlock()
			}
			if r.Intn(3) == 0 {
				_ = ix.Refresh()
			}
		}
		_ = ix.Refresh()
		fresh, err := Build(src)
		if err != nil {
			t.Fatal(err)
		}
		a, b := diffSnapshot(ix), diffSnapshot(fresh)
		for k, v := range a["byID"].(map[string][]string) {
			if len(v) > 1 {
				dupIDs++
			}
			_ = k
		}
		for _, v := range a["inAtt"].(map[string][]string) {
			if len(v) > 1 {
				multiAtt++
			}
		}
		for _, pr := range []string{"p0", "p1"} {
			if _, n := ix.Lessons(pr, 1); n > 0 {
				lessonSeqs++
			}
		}
		for k := range a {
			if !reflect.DeepEqual(a[k], b[k]) {
				fails++
				t.Errorf("seq %d: %s differs\n inc  %v\n full %v", seq, k, a[k], b[k])
			}
		}
		for _, id := range diffIDForms {
			id = strings.Trim(id, `"`)
			if !reflect.DeepEqual(ix.ByIDMemory(id), fresh.ByIDMemory(id)) || !reflect.DeepEqual(ix.ByIDAny(id), fresh.ByIDAny(id)) {
				fails++
				t.Errorf("seq %d: ByID lookups of %q differ", seq, id)
			}
		}
		for _, p := range append(append([]string(nil), atts...), names...) {
			for _, folders := range [][]string{nil, {"raw"}, {"d0", "raw"}} {
				if ix.LinkedFromOutside(p, folders) != fresh.LinkedFromOutside(p, folders) {
					fails++
					t.Errorf("seq %d: LinkedFromOutside(%q, %v) differs", seq, p, folders)
				}
			}
		}
		for _, pr := range []string{"p0", "P1", "p1"} {
			gi, gt := ix.Lessons(pr, 50)
			wi, wt := fresh.Lessons(pr, 50)
			if gt != wt || !reflect.DeepEqual(gi, wi) {
				fails++
				t.Errorf("seq %d lessons %s differ", seq, pr)
			}
		}
	}
}
