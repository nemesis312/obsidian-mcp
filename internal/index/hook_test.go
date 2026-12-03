package index

import (
	"sync"
	"testing"
	"time"
)

type hookSource struct {
	notes map[string]string
	mods  map[string]time.Time
}

func (h *hookSource) StatNotes() ([]FileStat, error) {
	var out []FileStat
	for p, c := range h.notes {
		out = append(out, FileStat{Path: p, Size: int64(len(c)), ModTime: h.mods[p]})
	}
	return out, nil
}
func (h *hookSource) StatAttachments() ([]FileStat, error) { return nil, nil }
func (h *hookSource) ReadNote(p string) (string, error)    { return h.notes[p], nil }

// A Refresh parked inside prepare, the parse of a note, must not stop readers:
// prepare runs outside ix.mu. Putting it under the lock makes this test hang
// until its timeout.
func TestPrepareRunsOutsideIndexLock(t *testing.T) {
	src := &hookSource{notes: map[string]string{"a.md": "alpha word"}, mods: map[string]time.Time{"a.md": time.Unix(1, 0)}}
	ix, err := Build(src)
	if err != nil {
		t.Fatal(err)
	}
	src.notes["b.md"] = "beta word"
	src.mods["b.md"] = time.Unix(2, 0)

	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	prepareHook = func() {
		once.Do(func() { close(entered) })
		<-release
	}
	defer func() { prepareHook = nil }()

	done := make(chan error, 1)
	go func() { done <- ix.Refresh() }()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("Refresh never reached prepare")
	}
	answered := make(chan struct{})
	go func() {
		defer close(answered)
		if r := ix.Search(SearchOptions{Query: "word"}); r.Total != 1 {
			t.Errorf("total = %d, want 1", r.Total)
		}
		ix.NotePaths()
		ix.NoteMeta("a.md")
	}()
	select {
	case <-answered:
	case <-time.After(5 * time.Second):
		t.Fatal("readers are blocked while Refresh parses a note: prepare runs under the index lock")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if r := ix.Search(SearchOptions{Query: "word"}); r.Total != 2 {
		t.Errorf("after the refresh: total = %d, want 2", r.Total)
	}
}
