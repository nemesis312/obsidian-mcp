package tools

import (
	"strings"
	"testing"
)

// A page whose last path is too long for a cursor (longer than any path the
// tools return) gives up that path: the cursor points at the one before it, so
// the next page starts with the long path and the chain goes on. A page that
// cannot shrink says exactly how to read the rest.
func TestKeysetPageResidualLongPath(t *testing.T) {
	d := testDef(strParam("folder", "f"), cursorParam())
	a := mustParse(t, d, map[string]any{})
	huge := strings.Repeat("<", 5000)
	paths := []string{"a.md", "b.md", huge}

	var n Notes
	files, s := keysetPage(a, &n, paths, paths, huge, 9, 1)
	if len(files) != 2 || s == "" {
		t.Fatalf("files %d cursor %q", len(files), s)
	}
	cur, err := decodeCursor(s, a.def.name, a.fingerprint())
	if err != nil || cur.After != "b.md" {
		t.Errorf("the cursor must point at the path before the long one: %+v %v", cur, err)
	}
	if !noteHas(n, "too long to continue from") {
		t.Errorf("the page must say what it left out: %v", n)
	}

	// Nothing to give up: the page says what to do, and never claims a cursor.
	var n2 Notes
	files, s = keysetPage(a, &n2, []string{huge}, []string{huge}, huge, 9, 1)
	if len(files) != 1 || s != "" || !noteHas(n2, "folder") || !noteHas(n2, "rename") {
		t.Errorf("stuck page: files %d cursor %q notes %v", len(files), s, n2)
	}

	// A path that fits is left alone.
	var n3 Notes
	files, s = keysetPage(a, &n3, paths[:2], paths[:2], "b.md", 9, 1)
	if len(files) != 2 || s == "" || n3.Len() != 0 {
		t.Errorf("normal page: files %d cursor %q notes %v", len(files), s, n3)
	}
}

func noteHas(n Notes, sub string) bool {
	for _, s := range n.items {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}
