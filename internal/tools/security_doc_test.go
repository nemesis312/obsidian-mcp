package tools_test

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// SECURITY.md lists the write tools that only operate on .md files. The list
// must be every write tool the server registers, so a new write tool cannot
// ship without the document naming it.
func TestSecurityDocListsEveryWriteTool(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "SECURITY.md"))
	if err != nil {
		t.Fatal(err)
	}
	var line string
	for _, l := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(l, "- ") && strings.Contains(l, "write tools") && strings.Contains(l, "only operate on `.md`") {
			line = l
		}
	}
	if line == "" {
		t.Fatal("SECURITY.md has no bullet about the write tools being .md-only")
	}
	e := newROEnv(t, []string{"raw"})
	var write []string
	for name, st := range e.s.ListTools() {
		if st.Tool.Annotations.ReadOnlyHint != nil && *st.Tool.Annotations.ReadOnlyHint {
			continue
		}
		write = append(write, name)
	}
	sort.Strings(write)
	if len(write) != 10 {
		t.Errorf("%d write tools are registered, SECURITY.md was reviewed for 10: %v", len(write), write)
	}
	for _, name := range write {
		if !strings.Contains(line, "`"+name+"`") {
			t.Errorf("SECURITY.md's write tool list does not name %s: %s", name, line)
		}
	}
}
