package tools_test

import (
	"fmt"
	"strings"
	"testing"
)

// A page of paths that does not fit the cap on the wire is cut by the tool,
// says so, and the cursor continues exactly after the last path returned: the
// pages together still list every note once.
func TestListVaultFilesCutsAPageThatIsTooBig(t *testing.T) {
	e := newEnv(t)
	pad := strings.Repeat("p", 150)
	const n = 1000
	for i := 0; i < n; i++ {
		e.write(fmt.Sprintf("%s%04d.md", pad, i), "x") // 160 bytes each: 160 KB for the page
	}
	seen := map[string]bool{}
	args := map[string]any{"limit": 1000}
	sawCut := false
	for pages := 0; ; pages++ {
		o := e.obj("list_vault_files", args)
		files := jstrs(t, o, "files")
		if len(files) == 0 {
			t.Fatal("a page without a path: the cursor would not advance")
		}
		if len(files) < 1000 && jstr(t, o, "next_cursor") != "" {
			sawCut = sawCut || notesHave(t, o, "left out to keep the response under the size limit")
		}
		for _, f := range files {
			if seen[f] {
				t.Fatalf("%s listed twice", f)
			}
			seen[f] = true
		}
		next := jstr(t, o, "next_cursor")
		if next == "" {
			break
		}
		if pages > 10 {
			t.Fatal("the cursor chain does not end")
		}
		args = map[string]any{"limit": 1000, "cursor": next}
	}
	if len(seen) != n || !sawCut {
		t.Errorf("%d paths listed (want %d), cut page reported: %v", len(seen), n, sawCut)
	}
}
