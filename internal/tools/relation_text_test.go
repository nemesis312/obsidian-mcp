package tools_test

import (
	"strings"
	"testing"
	"unicode"
)

// oddRune reports a control or format (bidi, zero-width) character.
func oddRune(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool {
		return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == 0x2028 || r == 0x2029
	})
}

// A relation name comes from a note, so it is cleaned wherever a response
// shows it; names with accents or in other scripts are kept.
func TestRelationNamesFromNotesAreCleaned(t *testing.T) {
	e := newEnv(t)
	e.write("a.md", "---\nrelations:\n  \"sup\\u202Eers\\u200Bedes\\x1B[31m\": \"[[b]]\"\n  \"résumé_ü_日本\": \"[[c]]\"\n---\nbody\n")
	e.write("b.md", "x\n")
	e.write("c.md", "y\n")

	ov := e.overview(map[string]any{})
	names := map[string]bool{}
	for _, r := range ov.Relations {
		names[r.Name] = true
		if oddRune(r.Name) {
			t.Errorf("overview relation %q holds control or direction characters", r.Name)
		}
	}
	if !names["résumé_ü_日本"] {
		t.Errorf("an accented, non-Latin relation was changed: %v", ov.Relations)
	}

	fp := e.fp(map[string]any{"from": "a.md", "to": "b.md"})
	if len(fp.Steps) == 0 {
		t.Fatalf("no path: %+v", fp)
	}
	for _, s := range fp.Steps {
		if oddRune(s.Relation) {
			t.Errorf("find_path relation %q holds control or direction characters", s.Relation)
		}
	}

	msg := e.errOf("find_path", map[string]any{"from": "a.md", "to": "b.md", "relation": "nosuchrelation"})
	if !strings.Contains(msg, "this vault uses") {
		t.Fatalf("no relation list in %q", msg)
	}
	if oddRune(msg) || strings.Contains(msg, `\u`) || strings.Contains(msg, `\x`) {
		t.Errorf("the relation list holds control or direction characters, or their escapes: %q", msg)
	}
	if !strings.Contains(msg, "résumé_ü_日本") {
		t.Errorf("an accented, non-Latin relation is missing from %q", msg)
	}
}
