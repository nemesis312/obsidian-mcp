package memory_test

import (
	"runtime"
	"strings"
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/memory"
)

func allocOf(f func()) uint64 {
	var m0, m1 runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&m0)
	f()
	runtime.ReadMemStats(&m1)
	return m1.TotalAlloc - m0.TotalAlloc
}

// A hostile file must not make ReplaceBlock mask or copy it more than a few
// times: it runs under the write guard.
func TestReplaceBlockHostileLargeFile(t *testing.T) {
	block := memory.RenderLessons([]memory.Lesson{{Title: "T", Text: "x"}})
	hostile := strings.Repeat("`a", 4<<20) // 8 MiB, one line of unmatched backtick runs
	cases := map[string]string{
		"no markers":   hostile + "\n",
		"with a block": memory.LessonsStart + "\nold\n" + memory.LessonsEnd + "\n" + hostile + "\n",
		"marker line is huge": strings.Repeat("`a", 1<<20) + memory.LessonsStart + "\n" +
			memory.LessonsEnd + "\n",
	}
	for name, file := range cases {
		t.Run(name, func(t *testing.T) {
			got := allocOf(func() { _, _ = memory.ReplaceBlock(file, block) })
			if limit := uint64(len(file))*5 + 1<<20; got > limit {
				t.Errorf("ReplaceBlock allocated %d bytes for a %d byte file, want at most %d", got, len(file), limit)
			}
		})
	}
}

func TestReplaceBlockKeepsIndentBeforeStart(t *testing.T) {
	block := memory.RenderLessons([]memory.Lesson{{Title: "T", Text: "x"}})
	for _, indent := range []string{"  ", "\t", "   "} {
		file := "above\n" + indent + memory.LessonsStart + "\nold\n" + memory.LessonsEnd + "\nbelow\n"
		got, err := memory.ReplaceBlock(file, block)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(got, "above\n"+indent+memory.LessonsStart+"\n") || !strings.HasSuffix(got, memory.LessonsEnd+"\nbelow\n") {
			t.Errorf("indent %q lost:\n%q", indent, got)
		}
	}
}
