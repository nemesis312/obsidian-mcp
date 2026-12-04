package search_test

import (
	"strings"
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/search"
)

func TestEstimateTokens(t *testing.T) {
	if got := search.EstimateTokens(""); got != 0 {
		t.Errorf("empty = %d", got)
	}
	if got := search.EstimateTokens("abcd"); got != 1 {
		t.Errorf("4 ascii bytes = %d, want 1", got)
	}
	es := "La decisión del apagón fue rápida, ¿no?"
	if got := search.EstimateTokens(es); got < len(es)/4 || got > len(es) {
		t.Errorf("spanish estimate %d outside [%d, %d]", got, len(es)/4, len(es))
	}
	for _, s := range []string{
		strings.Repeat("a", 32000),
		strings.Repeat("ñ", 16000),
		strings.Repeat("日", 10000),
		strings.Repeat("\U0001F600", 8000),
		strings.Repeat("\xff", 9000),
		strings.Repeat("ab日\xffx", 3000),
	} {
		est := search.EstimateTokens(s)
		if len(s) > 4*est {
			t.Errorf("len %d exceeds 4*estimate %d", len(s), est)
		}
	}
	// 8,000 tokens' worth of any text is at most 32,000 bytes.
	for _, c := range []struct {
		r string
		n int // runes that cost 8,000 tokens
	}{{"a", 32000}, {"ñ", 8000}, {"日", 8000}, {"\U0001F600", 8000}, {"\xff", 8000}} {
		s := strings.Repeat(c.r, c.n)
		if est := search.EstimateTokens(s); est != 8000 || len(s) > 32000 {
			t.Errorf("%q: estimate %d, %d bytes", c.r, est, len(s))
		}
	}
}
