package memory_test

import (
	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/memory"
)

func TestNormalizeRootRejectsDotSegments(t *testing.T) {
	for _, in := range []string{".memory", ".hidden", "x/.y", "a/.obsidian/b", "a\\.b"} {
		if got, err := memory.NormalizeRoot(in); err == nil {
			t.Errorf("NormalizeRoot(%q) = %q, want an error", in, got)
		} else if !strings.Contains(err.Error(), `"."`) && !strings.Contains(err.Error(), "start with") {
			t.Errorf("NormalizeRoot(%q): unclear error %q", in, err)
		}
	}
	if got, err := memory.NormalizeRoot("a.b/c.d"); err != nil || got != "a.b/c.d" {
		t.Errorf("a dot inside a name is fine: %q, %v", got, err)
	}
}

func TestClashIDMatchesClashPath(t *testing.T) {
	base := "memory/p/note/2026-12-01-t.md"
	seen := map[string]bool{}
	for n := 0; n < 4; n++ {
		id, path := memory.ClashID("p-foo", n), memory.ClashPathN(base, "p-foo", n)
		suffix := strings.TrimPrefix(id, "p-foo-")
		if id == "p-foo" || len(suffix) != 4 || path != strings.TrimSuffix(base, ".md")+"-"+suffix+".md" {
			t.Errorf("n=%d: id %q, path %q", n, id, path)
		}
		if seen[id] {
			t.Errorf("n=%d: id %q repeats", n, id)
		}
		seen[id] = true
	}
	if memory.ClashPath(base, "p-foo") != memory.ClashPathN(base, "p-foo", 0) {
		t.Error("ClashPath is ClashPathN with n=0")
	}
	if err := memory.ValidID(memory.ClashID(strings.Repeat("a", 120), 0)); err != nil {
		t.Logf("a clash id of a long id is cut or refused: %v", err)
	}
}

// One additive update must not mask the body over and over: the allocation of
// a big backtick body is the cost of the masking.
func TestPlanUpdateMasksOnce(t *testing.T) {
	body := "\n" + strings.Repeat("`a` ", 512<<10) + "\n" // inline code: the mask has work to do
	existing := noteHead + body
	fm := map[string]any{"id": "my-api-jwt", "project": "my-api", "type": "decision", "title": "JWT"}
	s := memory.Save{Project: "my-api", Title: "JWT", Type: "decision", Content: "one more thing"}
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	alloc := func(f func()) uint64 {
		var m0, m1 runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&m0)
		f()
		runtime.ReadMemStats(&m1)
		return m1.TotalAlloc - m0.TotalAlloc
	}
	unit := alloc(func() { _ = markdown.MaskCode(body) })
	got := alloc(func() {
		if _, err := memory.PlanUpdate(s, existing, fm, now); err != nil {
			t.Fatal(err)
		}
	})
	t.Logf("one mask allocates %d bytes, the update %d (body %d bytes)", unit, got, len(body))
	if limit := unit + unit/2 + uint64(len(body))*6; got > limit {
		t.Errorf("update allocated %d bytes, want at most %d: the body is masked more than once", got, limit)
	}
}
