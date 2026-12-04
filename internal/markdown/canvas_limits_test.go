package markdown_test

import (
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
)

// canvasOf is a canvas of n empty nodes or edges, 3 bytes each.
func canvasOf(key string, n int) []byte {
	var b strings.Builder
	b.Grow(n*3 + 32)
	fmt.Fprintf(&b, `{%q:[`, key)
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString("{}")
	}
	b.WriteString("]}")
	return []byte(b.String())
}

func TestParseCanvasRefusesTooManyNodesOrEdges(t *testing.T) {
	for _, tc := range []struct{ key, word string }{{"nodes", "nodes"}, {"edges", "edges"}} {
		// 4 MiB of "{}," is about 1.4 million items.
		in := canvasOf(tc.key, 4<<20/3)
		var err error
		allocs := testing.AllocsPerRun(1, func() { _, err = markdown.ParseCanvas(in) })
		if err == nil || !strings.Contains(err.Error(), "more than 20000 "+tc.word) {
			t.Fatalf("%s: err = %v, want one naming the 20000 limit", tc.key, err)
		}
		// The decoder stops at the cap: allocations stay near the cap (one per item kept)
		// not near the 1.4 million in the file.
		if allocs > 2*markdown.MaxCanvasNodes {
			t.Errorf("%s: %.0f allocations to refuse the canvas, want few", tc.key, allocs)
		}

		runtime.GC()
		var a, b runtime.MemStats
		runtime.ReadMemStats(&a)
		_, _ = markdown.ParseCanvas(in)
		runtime.ReadMemStats(&b)
		if used := b.TotalAlloc - a.TotalAlloc; used > 32<<20 {
			t.Errorf("%s: refusing a %d byte canvas allocated %d bytes", tc.key, len(in), used)
		}
	}
}

func TestParseCanvasAcceptsTheLimit(t *testing.T) {
	c, err := markdown.ParseCanvas(canvasOf("nodes", markdown.MaxCanvasNodes))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Nodes) != markdown.MaxCanvasNodes {
		t.Errorf("nodes = %d", len(c.Nodes))
	}
}

func TestParseCanvasShapes(t *testing.T) {
	good := map[string]int{
		`null`: 0, `{}`: 0, `{"nodes":null,"edges":null}`: 0,
		`{"nodes":[{"id":"a","type":"text"}],"edges":[{"id":"e","fromNode":"a","toNode":"a"}],"extra":{"x":[1,2]}}`: 1,
	}
	for in, n := range good {
		c, err := markdown.ParseCanvas([]byte(in))
		if err != nil {
			t.Errorf("%s: %v", in, err)
			continue
		}
		if len(c.Nodes) != n {
			t.Errorf("%s: %d nodes, want %d", in, len(c.Nodes), n)
		}
	}
	for _, in := range []string{`{} {}`, `{"nodes":{}}`, `{"nodes":[1]}`, `"x"`, `{"nodes":[]}x`} {
		if _, err := markdown.ParseCanvas([]byte(in)); err == nil {
			t.Errorf("%s: want an error", in)
		}
	}
}
