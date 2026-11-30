package vault

import (
	"context"
	"unicode"

	"github.com/nemesis312/obsidian-mcp/internal/index"
	"github.com/nemesis312/obsidian-mcp/internal/search"
)

// Bounds of Mentions. The scan reads files, so it is bounded by work, not
// only by the number of results.
const (
	// DefaultMentionsLimit and MaxMentionsLimit are the page sizes.
	DefaultMentionsLimit = 20
	MaxMentionsLimit     = 100
	// MaxMentionReads is how many candidate notes one call reads.
	MaxMentionReads = 400
	// MentionHeadBytes is how much of a candidate is read and scanned.
	MentionHeadBytes = 256 << 10
	// MaxMentionBytes is how many bytes one call reads in all.
	MaxMentionBytes = 16 << 20

	mentionBatch  = 50
	maxNameWords  = 32
	maxRawWordLen = 256
)

// Mention is a note that says the target's name in running text and does not
// link to the target. Snippet is the passage (the note's summary when the
// passage cannot be cut). HeadOnly is true when the note is longer than
// MentionHeadBytes: only its start was checked.
type Mention struct {
	Path     string
	Snippet  string
	HeadOnly bool
}

// MentionsPage is one page of unlinked mentions.
type MentionsPage struct {
	// Self is the note whose name was searched, as the index spells it.
	Self  string
	Items []Mention
	// NextOffset is the offset that continues the scan and HasMore says there
	// is something to continue with. Offsets count candidate notes (ranked by
	// relevance), not mentions.
	NextOffset int
	HasMore    bool
	// Candidates is how many notes hold every word of the name, the note
	// itself and the notes that link it included.
	Candidates int
	// Scanned is the notes read, BytesRead the bytes, PartialReads the notes
	// cut at MentionHeadBytes and Unreadable the ones that could not be read.
	Scanned, BytesRead, PartialReads, Unreadable int
	// ScanCapped is true when MaxMentionReads or MaxMentionBytes stopped the
	// scan before the page was full: continue from NextOffset.
	ScanCapped bool
	// PagingLimited is true when the candidates go past index.MaxSearchDepth
	// and the scan reached it: the rest cannot be paged to.
	PagingLimited bool
	// Limit is the page size used; LimitClamped says it was lowered.
	Limit        int
	LimitClamped bool
}

// Mentions finds the notes that say the name of the note arg addresses as
// whole words, in any case and with or without accents, and that do not link
// to it (any link of any kind counts: a note that links the target is not an
// unlinked mention). It takes the candidates from the search corpus (the notes
// holding every word of the name, most relevant first), skips the note itself
// and its linkers without reading them, and reads each remaining candidate's
// first MentionHeadBytes to check that the words occur consecutively, outside
// the frontmatter. It stops at limit mentions, at MaxMentionReads notes read or
// at MaxMentionBytes bytes read, and says which in the page. One stat walk;
// no index lock is held while a file is read; ctx is checked between reads.
func (v *Vault) Mentions(ctx context.Context, arg string, offset, limit int) (MentionsPage, error) {
	if err := ctx.Err(); err != nil {
		return MentionsPage{}, err
	}
	if err := nonNegative("offset", offset); err != nil {
		return MentionsPage{}, err
	}
	if err := nonNegative("limit", limit); err != nil {
		return MentionsPage{}, err
	}
	page := MentionsPage{Limit: limit}
	switch {
	case limit == 0:
		page.Limit = DefaultMentionsLimit
	case limit > MaxMentionsLimit:
		page.Limit, page.LimitClamped = MaxMentionsLimit, true
	}

	ix, err := v.freshIndex()
	if err != nil {
		return MentionsPage{}, err
	}
	self, err := v.addressEndpoint(ix, arg)
	if err != nil {
		return MentionsPage{}, err
	}
	page.Self = self
	name := baseName(self)
	nameWords := wordsOf(name)
	if q, _ := search.ParseQuery(name, true); len(q.Terms) == 0 || len(nameWords) == 0 {
		return MentionsPage{}, argErrorf("the note name %s has no searchable words (letters or digits, at least 2 characters)", shorten(name))
	}
	if len(nameWords) > maxNameWords {
		return MentionsPage{}, argErrorf("the note name has more than %d words: too long to look for", maxNameWords)
	}
	edges, err := ix.BacklinksNoRefresh(self)
	if err != nil {
		return MentionsPage{}, graphErr(ix, arg, self, err)
	}
	linkers := make(map[string]struct{}, len(edges))
	for _, e := range edges {
		linkers[e.From] = struct{}{}
	}
	snipTerms := append([]string(nil), nameWords...)

	rank := offset
	done := false
	first := true
	for !done && len(page.Items) < page.Limit && rank < index.MaxSearchDepth {
		res := ix.Search(index.SearchOptions{Query: name, All: true, Limit: mentionBatch, Offset: rank})
		if first {
			page.Candidates, first = res.Total, false
		}
		if len(res.Hits) == 0 {
			break
		}
		for _, h := range res.Hits {
			if _, linked := linkers[h.Path]; linked || h.Path == self {
				rank++
				continue
			}
			if page.Scanned >= MaxMentionReads || page.BytesRead >= MaxMentionBytes {
				page.ScanCapped, done = true, true
				break
			}
			if err := ctx.Err(); err != nil {
				return MentionsPage{}, err
			}
			head, partial, rerr := v.ReadNoteHead(h.Path, MentionHeadBytes)
			rank++
			page.Scanned++
			if rerr != nil {
				page.Unreadable++
				continue
			}
			page.BytesRead += len(head)
			if partial {
				page.PartialReads++
			}
			if !hasWords(search.StripFrontmatter(head), nameWords) {
				continue
			}
			text, _ := search.Snippet(head, snipTerms, SnippetRunes)
			if text = cleanSnippet(text); text == "" {
				text = h.Meta.Summary
			}
			page.Items = append(page.Items, Mention{Path: h.Path, Snippet: text, HeadOnly: partial})
			if len(page.Items) == page.Limit {
				done = true
				break
			}
		}
		if len(res.Hits) < mentionBatch {
			break
		}
	}
	page.NextOffset = rank
	page.HasMore = rank < min(page.Candidates, index.MaxSearchDepth)
	page.PagingLimited = page.Candidates > index.MaxSearchDepth && rank >= index.MaxSearchDepth
	return page, nil
}

// wordsOf returns the words of text, folded: runs of letters and digits, with
// combining marks inside a run dropped by Fold, and each Han, Hiragana and
// Katakana letter as a word of its own. A run over maxRawWordLen bytes is one
// word that equals nothing.
func wordsOf(text string) []string {
	var out []string
	eachWord(text, func(w string) bool {
		out = append(out, w)
		return true
	})
	return out
}

func isCJKRune(r rune) bool {
	return r >= 0x2E80 && (unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r))
}

// eachWord calls emit with every word of text, folded; emit returns false to
// stop. It is linear in len(text) and keeps one word at a time.
func eachWord(text string, emit func(w string) bool) {
	start := -1
	flush := func(end int) bool {
		if start < 0 {
			return true
		}
		raw := text[start:end]
		start = -1
		if len(raw) > maxRawWordLen {
			return emit("")
		}
		return emit(search.Fold(raw))
	}
	for i, r := range text {
		switch {
		case isCJKRune(r):
			if !flush(i) {
				return
			}
			if !emit(string(r)) {
				return
			}
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			if start < 0 {
				start = i
			}
		case unicode.IsMark(r) && start >= 0:
			// continues the word
		default:
			if !flush(i) {
				return
			}
		}
	}
	flush(len(text))
}

// hasWords reports whether the words of name occur consecutively in text
// (both folded). It is a linear KMP over the words of text.
func hasWords(text string, name []string) bool {
	if len(name) == 0 {
		return false
	}
	fail := make([]int, len(name))
	for i, k := 1, 0; i < len(name); i++ {
		for k > 0 && name[i] != name[k] {
			k = fail[k-1]
		}
		if name[i] == name[k] {
			k++
		}
		fail[i] = k
	}
	found, k := false, 0
	eachWord(text, func(w string) bool {
		for k > 0 && (w != name[k] || w == "") {
			k = fail[k-1]
		}
		if w == name[k] && w != "" {
			k++
		}
		if k == len(name) {
			found = true
			return false
		}
		return true
	})
	return found
}
