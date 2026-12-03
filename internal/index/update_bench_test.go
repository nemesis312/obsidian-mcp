package index

import (
	"fmt"
	"io/fs"
	"strings"
	"sync"
	"testing"
	"time"
)

type updBenchSource struct {
	mu    sync.Mutex
	notes map[string]string
	atts  []FileStat
}

func (f *updBenchSource) StatNotes() ([]FileStat, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var o []FileStat
	for p, c := range f.notes {
		o = append(o, FileStat{Path: p, Size: int64(len(c)), ModTime: time.Unix(1e9, 0)})
	}
	return o, nil
}
func (f *updBenchSource) StatAttachments() ([]FileStat, error) { return f.atts, nil }
func (f *updBenchSource) ReadNote(p string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.notes[p]
	if !ok {
		return "", fs.ErrNotExist
	}
	return c, nil
}

func updBenchIndex(b *testing.B, hub bool) (*Index, *updBenchSource) {
	src := &updBenchSource{notes: map[string]string{}}
	for i := 0; i < 10000; i++ {
		src.atts = append(src.atts, FileStat{Path: fmt.Sprintf("raw/f%05d.pdf", i), Size: 1, ModTime: time.Unix(1e9, 0)})
	}
	for i := 0; i < 2000; i++ {
		src.notes[fmt.Sprintf("d%d/n%d.md", i%20, i)] = fmt.Sprintf("note %d [[n%d]] ![[f%05d.pdf]]\n", i, (i+1)%2000, i)
	}
	if hub {
		var sb strings.Builder
		for i := 0; i < 10000; i++ {
			fmt.Fprintf(&sb, "![[f%05d.pdf]]\n", i)
		}
		src.notes["hub.md"] = sb.String()
	}
	ix, err := Build(src)
	if err != nil {
		b.Fatal(err)
	}
	return ix, src
}

func BenchmarkUpdateSmallNote(b *testing.B) {
	for _, hub := range []bool{false, true} {
		b.Run(fmt.Sprintf("hub=%v", hub), func(b *testing.B) {
			ix, src := updBenchIndex(b, hub)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				src.mu.Lock()
				src.notes["d1/n1.md"] = fmt.Sprintf("changed %d [[n2]] ![[f00001.pdf]]\n", i)
				src.mu.Unlock()
				_ = ix.Update("d1/n1.md")
			}
		})
	}
}

func BenchmarkUpdateHubNote(b *testing.B) {
	ix, src := updBenchIndex(b, true)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		src.mu.Lock()
		src.notes["hub.md"] += fmt.Sprintf("x%d\n", i%3)
		src.mu.Unlock()
		_ = ix.Update("hub.md")
	}
}
