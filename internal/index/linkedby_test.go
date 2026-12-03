package index

import (
	"fmt"
	"testing"
)

// An Update or a Remove must not pay for the linked-by lookup: it is built by
// the first LinkedFromOutside after the index changed, and not before.
func TestLinkedByIsBuiltOnDemand(t *testing.T) {
	src := newDiffSource()
	src.att("raw/a.pdf", 1)
	src.set("wiki/a.md", "![[a.pdf]]\n")
	src.set("wiki/b.md", "plain\n")
	ix, err := Build(src)
	if err != nil {
		t.Fatal(err)
	}
	built := func() bool { ix.inAttMu.Lock(); defer ix.inAttMu.Unlock(); return ix.inAttOK }
	if built() {
		t.Fatal("Build built the linked-by lookup")
	}
	if !ix.LinkedFromOutside("raw/a.pdf", []string{"raw"}) || !built() {
		t.Fatal("the first LinkedFromOutside did not build the lookup, or got the answer wrong")
	}
	src.set("wiki/b.md", "![[a.pdf]] changed\n")
	if err := ix.Update("wiki/b.md"); err != nil {
		t.Fatal(err)
	}
	if built() {
		t.Error("Update rebuilt the linked-by lookup")
	}
	ix.LinkedFromOutside("raw/a.pdf", nil)
	src.del("wiki/b.md")
	ix.Remove("wiki/b.md")
	if built() {
		t.Error("Remove rebuilt the linked-by lookup")
	}
	if !ix.LinkedFromOutside("raw/a.pdf", []string{"raw"}) {
		t.Error("wiki/a.md still links raw/a.pdf")
	}
	src.set("wiki/a.md", "no link now\n")
	if err := ix.Update("wiki/a.md"); err != nil {
		t.Fatal(err)
	}
	if ix.LinkedFromOutside("raw/a.pdf", []string{"raw"}) {
		t.Error("the lookup is stale after Update")
	}
}

// One ambiguous link records at most maxAmbCandidates candidates, in tie-break
// order, so a hostile vault cannot make the lookup grow with the number of
// folders that hold a basename.
func TestAmbiguousCandidatesAreCapped(t *testing.T) {
	src := newDiffSource()
	n := maxAmbCandidates + 40
	for i := 0; i < n; i++ {
		src.att(fmt.Sprintf("d%03d/x.pdf", i), 1)
	}
	src.set("wiki/n.md", "![[x.pdf]]\n")
	ix, err := Build(src)
	if err != nil {
		t.Fatal(err)
	}
	linked := 0
	for i := 0; i < n; i++ {
		if ix.LinkedFromOutside(fmt.Sprintf("d%03d/x.pdf", i), []string{"raw"}) {
			linked++
		}
	}
	if linked != maxAmbCandidates {
		t.Errorf("%d candidates counted as linked, want the cap %d", linked, maxAmbCandidates)
	}
}
