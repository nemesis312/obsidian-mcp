package search

import "unicode/utf8"

// EstimateTokens estimates how many model tokens s costs, without a tokenizer.
// An ASCII byte counts 0.25 token and any other rune counts 1, rounded up. So
// len(s) never exceeds 4 times the estimate: a budget of N tokens is at most
// 4N bytes. It over-counts accented and CJK text on purpose.
func EstimateTokens(s string) int {
	ascii, other := 0, 0
	for i := 0; i < len(s); {
		if s[i] < utf8.RuneSelf {
			ascii++
			i++
			continue
		}
		_, w := utf8.DecodeRuneInString(s[i:])
		other++
		i += w
	}
	return (ascii+3)/4 + other
}
