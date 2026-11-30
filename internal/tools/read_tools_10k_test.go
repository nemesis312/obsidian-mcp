package tools_test

import (
	"sort"
	"testing"

	"github.com/nemesis312/obsidian-mcp/internal/testvault"
)

// On the generated 10,000-note vault: list_vault_files pages the whole vault
// once, search_vault stays under the cap at its maximum, and get_note_metadata
// of the biggest hub is bounded. Time limits scale under the race detector.
func TestReadToolsOn10kVault(t *testing.T) {
	if testing.Short() {
		t.Skip("generates 10,000 notes")
	}
	root := t.TempDir()
	st := testvault.Generate(t, root, testvault.Options{Notes: 10000, Folders: 100, Seed: 7, Linked: true})
	e := newEnvAt(t, root)
	limit := 20.0
	if testvault.RaceEnabled {
		limit = 150
	}

	start := nowSeconds()
	var all []string
	args := map[string]any{"limit": 1000}
	for pages := 0; ; pages++ {
		o := e.obj("list_vault_files", args)
		if jint(t, o, "total") != st.Notes {
			t.Fatalf("total = %d, want %d", jint(t, o, "total"), st.Notes)
		}
		all = append(all, jstrs(t, o, "files")...)
		next := jstr(t, o, "next_cursor")
		if next == "" {
			break
		}
		if pages > 20 {
			t.Fatal("the cursor chain does not end")
		}
		args = map[string]any{"limit": 1000, "cursor": next}
	}
	if len(all) != st.Notes || !sort.StringsAreSorted(all) {
		t.Fatalf("pages hold %d paths, want %d sorted", len(all), st.Notes)
	}
	for i := 1; i < len(all); i++ {
		if all[i] == all[i-1] {
			t.Fatalf("%s listed twice", all[i])
		}
	}
	t.Logf("list_vault_files: %d paths in pages of 1000, %.2fs", len(all), nowSeconds()-start)

	o := e.obj("list_vault_files", map[string]any{"folder": "folder07"})
	if n := jint(t, o, "total"); n < 50 || n > 200 || jint(t, o, "count") != n {
		t.Errorf("folder07: total %d count %d", n, jint(t, o, "count"))
	}

	// A word that is in most notes, at the maximum limit.
	o = e.obj("search_vault", map[string]any{"query": "the", "limit": 9999})
	if jint(t, o, "count") != 200 || jint(t, o, "total") < 1000 {
		t.Errorf("search_vault the: count %d total %d", jint(t, o, "count"), jint(t, o, "total"))
	}
	text, _ := e.call("search_vault", map[string]any{"query": "the", "limit": 200})
	t.Logf("search_vault at limit 200: %d bytes on the wire", readWireBytes(t, text))

	if len(st.Hubs) == 0 {
		t.Fatal("the generated vault has no hub")
	}
	o = e.obj("get_note_metadata", map[string]any{"path": st.Hubs[0]})
	if jint(t, o, "backlinks_total") < 500 || len(jstrs(t, o, "backlinks")) != 50 || !jbool(t, o, "backlinks_truncated") {
		t.Errorf("hub: backlinks_total %d listed %d", jint(t, o, "backlinks_total"), len(jstrs(t, o, "backlinks")))
	}
	if el := nowSeconds() - start; el > limit {
		t.Errorf("took %.1fs, want under %.0fs", el, limit)
	}
}
