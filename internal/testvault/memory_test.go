package testvault_test

import (
	"strings"
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/testvault"
)

func TestAddMemoriesIsDeterministicAndShaped(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	o := testvault.MemoryOptions{Project: "bench", N: 70, LessonEvery: 5}
	sa, sb := testvault.AddMemories(t, a, o), testvault.AddMemories(t, b, o)
	if treeHash(t, a) != treeHash(t, b) {
		t.Error("two runs wrote different bytes")
	}
	if sa.Written != 70 || sb.Written != 70 || sa.Lessons != 14 || sa.FirstID != "bench-m00000" {
		t.Errorf("stats = %+v", sa)
	}
	types := map[string]bool{}
	for _, p := range sa.Paths {
		types[strings.Split(p, "/")[2]] = true
	}
	for _, want := range []string{"decision", "bug", "entity", "concept", "source", "synthesis"} {
		if !types[want] {
			t.Errorf("no %s memory", want)
		}
	}
}
