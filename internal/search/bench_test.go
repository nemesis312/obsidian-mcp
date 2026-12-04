package search_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/search"
)

func BenchmarkSnippet20MB(b *testing.B) {
	unit := "Lorem ipsum dolor sit amet, consectetur adipiscing elit. "
	body := strings.Repeat(unit, (20<<20)/len(unit)) + " needle"
	b.SetBytes(int64(len(body)))
	for i := 0; i < b.N; i++ {
		search.Snippet(body, []string{"needle"}, 200)
	}
}

func BenchmarkAnalyze3KB(b *testing.B) {
	body := strings.Repeat("La decisión del apagón fue rápida, but the refreshToken stayed. ", 48)
	b.SetBytes(int64(len(body)))
	for i := 0; i < b.N; i++ {
		search.Analyze(search.Fields{Title: "Decisión", Body: body})
	}
}

func BenchmarkSearch10kHeadTerms(b *testing.B) {
	words := make([]string, 16)
	for i := range words {
		words[i] = "common" + string(rune('a'+i))
	}
	c := search.NewCorpus(search.Limits{})
	for i := 0; i < 10_000; i++ {
		c.Put(fmt.Sprintf("note%05d", i), search.Analyze(search.Fields{Body: strings.Join(words, " ")}))
	}
	q := search.Query{Terms: words}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c.Search(q, nil, 10)
	}
}
