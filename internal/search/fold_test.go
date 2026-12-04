package search_test

import (
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/search"
)

func TestFold(t *testing.T) {
	cases := []struct{ in, want string }{
		{"Apagón", "apagon"},
		{"Apagón", "apagon"}, // NFD spelling
		{"ÉCOLE", "ecole"},
		{"año", "ano"},
		{"Straße", "straße"}, // does not decompose
		{"Łódź", "łodz"},     // ł does not decompose, the accents go
		{"ø æ", "ø æ"},
		{"plain", "plain"},
		{"UPPER", "upper"},
		{"", ""},
	}
	for _, c := range cases {
		if got := search.Fold(c.in); got != c.want {
			t.Errorf("Fold(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	// An ASCII term is returned unchanged (same string).
	if got := search.Fold("already"); got != "already" {
		t.Errorf("Fold ascii = %q", got)
	}
}

// The table path must agree with the reference for every Latin rune and for
// mixed strings.
func TestFoldTableMatchesReference(t *testing.T) {
	for r := rune(0); r < 0x300; r++ {
		s := "x" + string(r) + "Y" + string(r)
		if got, want := search.Fold(s), search.FoldSlow(s); got != want {
			t.Errorf("U+%04X: Fold = %q, reference %q", r, got, want)
		}
	}
	for _, s := range []string{"Apagón Decisión ÑANDÚ", "Ça va, İstanbul, Łódź, Ǆ ǅ", "e\u0301 a\u0300", "ab\xffcd", "日本語 Éa"} {
		if got, want := search.Fold(s), search.FoldSlow(s); got != want {
			t.Errorf("%q: Fold = %q, reference %q", s, got, want)
		}
	}
}
