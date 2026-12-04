package vault

import (
	"context"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
	"github.com/nemesis312/obsidian-mcp/v2/internal/search"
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
	// MaxMentionBytes is how many bytes one call reads in all (the target's
	// own head, read for its aliases, included). A read is cut to what is left.
	MaxMentionBytes = 16 << 20
	// MaxMentionAliases is how many aliases of the target are searched too.
	MaxMentionAliases = 5

	mentionBatch  = 50
	maxNameWords  = 32
	maxRawWordLen = 256
	maxAliasBytes = 128
	// maxCodeRun is the longest backtick run that opens inline code.
	maxCodeRun = 8
)

// Stopped values of MentionsPage: why the scan ended.
const (
	StoppedEnd     = "end"      // every candidate was examined
	StoppedLimit   = "limit"    // the page is full
	StoppedReadCap = "read_cap" // MaxMentionReads notes were read
	StoppedByteCap = "byte_cap" // MaxMentionBytes bytes were read
	StoppedDepth   = "depth"    // the ranked candidates go past index.MaxSearchDepth and the scan reached it
)

// Mention is a note that says the target's name (or one of its aliases) in
// running text and does not link to the target. Matched is the name that was
// found, as written in the file name or the alias. Snippet is the passage (the
// note's summary when the passage cannot be cut). HeadOnly is true when the
// note is longer than what was read: only its start was checked.
type Mention struct {
	Path     string `json:"path"`
	Matched  string `json:"matched"`
	Snippet  string `json:"snippet"`
	HeadOnly bool   `json:"head_only,omitempty"`
}

// MentionsPage is one page of unlinked mentions.
type MentionsPage struct {
	// Self is the note whose name was searched, as the index spells it. Names
	// are the names searched: its file name first, then its aliases.
	Self  string    `json:"self"`
	Names []string  `json:"names"`
	Items []Mention `json:"items"`
	// NextOffset is the offset that continues the scan and HasMore says there
	// is something to continue with. Offsets count the ranked candidates of
	// all the names in turn (the file name first, then each alias), not
	// mentions. A note found under two names can be listed twice across pages.
	NextOffset int  `json:"next_offset,omitempty"`
	HasMore    bool `json:"has_more,omitempty"`
	// Candidates is how many notes hold every word of a name, summed over the
	// names, the note itself and the notes that link it included.
	Candidates int `json:"candidates"`
	// Scanned is the notes read, BytesRead the bytes (the target's head
	// included), PartialReads the notes cut at the read size and Unreadable the
	// ones that could not be read.
	Scanned      int `json:"scanned"`
	BytesRead    int `json:"bytes_read"`
	PartialReads int `json:"partial_reads,omitempty"`
	Unreadable   int `json:"unreadable,omitempty"`
	// ScanCapped is true when MaxMentionReads or MaxMentionBytes stopped the
	// scan before the page was full: continue from NextOffset.
	ScanCapped bool `json:"scan_capped,omitempty"`
	// PagingLimited is true when a name has more candidates than
	// index.MaxSearchDepth and the scan reached (or started past) that depth:
	// the candidates beyond it were never examined and cannot be paged to.
	// Narrow the name's words or use search_notes.
	PagingLimited bool `json:"paging_limited,omitempty"`
	// Stopped says why the scan ended (the Stopped* constants).
	Stopped string `json:"stopped"`
	// Limit is the page size used; LimitClamped says it was lowered.
	Limit        int  `json:"limit"`
	LimitClamped bool `json:"limit_clamped,omitempty"`
}

// mentionName is a name to look for: its words, folded.
type mentionName struct {
	text  string
	words []string
	total int // candidates (all words present), capped by the ranked depth below
	eff   int
	start int // global rank of its first candidate
}

// Mentions finds the notes that say the name of the note arg addresses, or one
// of its frontmatter aliases, as whole words, in any case and with or without
// accents, and that do not link to it (any link of any kind counts: a note
// that links the target is not an unlinked mention).
//
// What counts as saying the name: its words, in order, separated only by
// white space. "auth-design", "auth_design", "auth, design" and
// "Auth/Design" do not match "Auth Design". Text that is not prose is
// skipped: the frontmatter, fenced and inline code, HTML comments, $$ math
// blocks, wikilinks and embeds, markdown links and images (text and target),
// and any run of characters without spaces that holds a "/" (URLs and
// paths). The check is linear and reads only the first MentionHeadBytes of
// each candidate.
//
// Candidates come from the search corpus (the notes holding every word of a
// name, most relevant first). The note itself and its linkers are skipped
// without reading them. Each other candidate is read (at most MaxMentionReads
// notes and MaxMentionBytes bytes per call, each read cut to the bytes left)
// and checked. One stat walk; no index lock is held while a file is read; ctx
// is checked between reads. The target's own head is read once for its
// aliases.
func (v *Vault) Mentions(ctx context.Context, arg string, offset, limit int) (MentionsPage, error) {
	return v.MentionsFit(ctx, arg, offset, limit, nil)
}

// MentionsFit is Mentions with a size guard for the caller's response. When fit
// is not nil it is asked about each mention found (kept is how many the page
// holds before it); when it returns false the mention is not added, the page
// ends there with Stopped "limit", and NextOffset points at that mention, so
// the next page starts with it. The first mention of a page is always kept
// whatever fit says, so a page is never empty for want of room. The whole page
// is built in one stat walk and one pass over the notes.
func (v *Vault) MentionsFit(ctx context.Context, arg string, offset, limit int, fit func(m Mention, kept int) bool) (MentionsPage, error) {
	if err := ctx.Err(); err != nil {
		return MentionsPage{}, err
	}
	if err := nonNegative("offset", offset); err != nil {
		return MentionsPage{}, err
	}
	if err := nonNegative("limit", limit); err != nil {
		return MentionsPage{}, err
	}
	if _, err := v.relArg(arg); err != nil {
		return MentionsPage{}, err
	}
	page := MentionsPage{Limit: limit, Items: []Mention{}, Stopped: StoppedEnd}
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
	primary, ok := newMentionName(name)
	if !ok {
		return MentionsPage{}, argErrorf("the note name %s has no searchable words (letters or digits, at least 2 characters, at most %d words)", quoted(name), maxNameWords)
	}
	names := []*mentionName{primary}
	aliases, aliasBytes := v.targetAliases(self)
	page.BytesRead += aliasBytes
	for _, a := range aliases {
		n, ok := newMentionName(a)
		if !ok {
			continue
		}
		dup := false
		for _, o := range names {
			if strings.Join(o.words, " ") == strings.Join(n.words, " ") {
				dup = true
			}
		}
		if !dup && len(names) <= MaxMentionAliases {
			names = append(names, n)
		}
	}
	for _, n := range names {
		page.Names = append(page.Names, n.text)
	}

	edges, err := ix.BacklinksNoRefresh(self)
	if err != nil {
		return MentionsPage{}, graphErr(ix, arg, self, err)
	}
	linkers := make(map[string]struct{}, len(edges))
	for _, e := range edges {
		linkers[e.From] = struct{}{}
	}

	// The ranked candidates of every name, one list after the other.
	start := 0
	for _, n := range names {
		res := ix.Search(index.SearchOptions{Query: n.text, All: true, Limit: 1})
		n.total = res.Total
		n.eff = min(res.Total, index.MaxSearchDepth)
		n.start = start
		start += n.eff
		page.Candidates += res.Total
	}
	totalRanks := start

	rank := offset
	done := false
	for _, n := range names {
		if done {
			break
		}
		if rank >= n.start+n.eff {
			continue // past this name's candidates
		}
		local := rank - n.start
		for !done && local < n.eff {
			if len(page.Items) >= page.Limit {
				page.Stopped, done = StoppedLimit, true
				break
			}
			res := ix.Search(index.SearchOptions{Query: n.text, All: true, Limit: mentionBatch, Offset: local})
			if len(res.Hits) == 0 {
				break
			}
			for _, h := range res.Hits {
				if _, linked := linkers[h.Path]; linked || h.Path == self {
					local++
					rank++
					continue
				}
				if page.Scanned >= MaxMentionReads {
					page.ScanCapped, page.Stopped, done = true, StoppedReadCap, true
					break
				}
				if page.BytesRead >= MaxMentionBytes {
					page.ScanCapped, page.Stopped, done = true, StoppedByteCap, true
					break
				}
				if err := ctx.Err(); err != nil {
					return MentionsPage{}, err
				}
				head, partial, rerr := v.ReadNoteHead(h.Path, min(MentionHeadBytes, MaxMentionBytes-page.BytesRead))
				local++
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
				if !hasWords(search.StripFrontmatter(head), n.words) {
					continue
				}
				text, _ := search.Snippet(head, n.words, SnippetRunes)
				if text = cleanSnippet(text); text == "" {
					text = h.Meta.Summary
				}
				m := Mention{Path: h.Path, Matched: n.text, Snippet: text, HeadOnly: partial}
				if fit != nil && !fit(m, len(page.Items)) && len(page.Items) > 0 {
					// No room: the next page starts with this note again.
					local--
					rank--
					page.Stopped, done = StoppedLimit, true
					break
				}
				page.Items = append(page.Items, m)
				if len(page.Items) == page.Limit {
					page.Stopped, done = StoppedLimit, true
					break
				}
			}
			if len(res.Hits) < mentionBatch {
				break
			}
		}
		if !done {
			rank = max(rank, n.start+n.eff) // this name is finished
		}
	}
	page.NextOffset = rank
	page.HasMore = rank < totalRanks
	if page.Stopped == StoppedLimit && !page.HasMore {
		page.Stopped = StoppedEnd
	}
	// A name with candidates beyond the ranked depth: those were never
	// examined, whether the scan stopped at the depth or started past it.
	for _, n := range names {
		if n.total > index.MaxSearchDepth && rank >= n.start+n.eff {
			page.PagingLimited = true
		}
	}
	if page.PagingLimited && !page.HasMore {
		page.Stopped = StoppedDepth
	}
	return page, nil
}

// newMentionName prepares a name to look for. It fails for a name with no
// word the corpus can find, or with more than maxNameWords words.
func newMentionName(text string) (*mentionName, bool) {
	words := wordsOf(text)
	if q, _ := search.ParseQuery(text, true); len(q.Terms) == 0 || len(words) == 0 || len(words) > maxNameWords {
		return nil, false
	}
	return &mentionName{text: text, words: words}, true
}

// targetAliases returns the frontmatter aliases of the note (at most
// MaxMentionAliases) and the bytes read to find them. An unreadable note or a
// frontmatter the guarded parser refuses has none.
func (v *Vault) targetAliases(self string) ([]string, int) {
	head, _, err := v.ReadNoteHead(self, MentionHeadBytes)
	if err != nil {
		return nil, 0
	}
	fm, _, err := markdown.ParseFrontmatter(head)
	if err != nil || fm == nil {
		return nil, len(head)
	}
	var out []string
	add := func(x any) {
		if s, ok := x.(string); ok {
			s = strings.TrimSpace(s)
			if s != "" && len(s) <= maxAliasBytes && len(out) < MaxMentionAliases+1 {
				out = append(out, s)
			}
		}
	}
	for _, key := range []string{"aliases", "alias"} {
		switch x := fm.Data[key].(type) {
		case string:
			add(x)
		case []any:
			for _, e := range x {
				add(e)
			}
		}
	}
	return out, len(head)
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

// hasWords reports whether the words of name occur in order in the prose of
// text, separated only by white space (see Mentions). It is a linear KMP.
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
	scanProse(text, func(w string, joined bool) bool {
		if !joined {
			k = 0
		}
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

// proseScanner walks text once, line by line, and yields its words with a flag
// that says whether only white space lies between the word and the previous
// one. Code, comments, math, links and URLs yield nothing and break the
// sequence. Every search for a closing delimiter that fails is remembered for
// the rest of the line, so the cost is linear in len(text).
type proseScanner struct {
	emit    func(w string, joined bool) bool
	canJoin bool
	stopped bool

	inFence  bool
	fenceCh  byte
	fenceLen int
	inComm   bool
	inMath   bool
}

func scanProse(text string, emit func(w string, joined bool) bool) {
	s := &proseScanner{emit: emit}
	for len(text) > 0 && !s.stopped {
		line := text
		if i := strings.IndexByte(text, '\n'); i >= 0 {
			line, text = text[:i], text[i+1:]
		} else {
			text = ""
		}
		s.line(line)
	}
}

func fenceOf(line string) (byte, int, bool) {
	lead := len(line) - len(strings.TrimLeft(line, " "))
	if lead > 3 || lead >= len(line) {
		return 0, 0, false
	}
	c := line[lead]
	if c != '`' && c != '~' {
		return 0, 0, false
	}
	n := 0
	for lead+n < len(line) && line[lead+n] == c {
		n++
	}
	return c, n, n >= 3
}

func (s *proseScanner) line(line string) {
	line = strings.TrimSuffix(line, "\r")
	if s.inFence {
		if c, n, ok := fenceOf(line); ok && c == s.fenceCh && n >= s.fenceLen && strings.TrimSpace(strings.TrimLeft(line, " ")[n:]) == "" {
			s.inFence = false
		}
		s.canJoin = false
		return
	}
	if !s.inComm && !s.inMath {
		if c, n, ok := fenceOf(line); ok {
			s.inFence, s.fenceCh, s.fenceLen, s.canJoin = true, c, n, false
			return
		}
	}
	var noClose [maxCodeRun + 1]bool
	noWiki, noParen := false, false
	brFrom, brPos := 0, -1 // brPos: the first ']' at or after brFrom (len(line) if none); -1 until searched
	bracketAt := func(p int) int {
		if brPos >= 0 && brFrom <= p && brPos >= p {
			return brPos
		}
		brFrom, brPos = p, len(line)
		if j := strings.IndexByte(line[p:], ']'); j >= 0 {
			brPos = p + j
		}
		return brPos
	}
	atRun := true
	for i := 0; i < len(line) && !s.stopped; {
		rest := line[i:]
		if s.inComm {
			j := strings.Index(rest, "-->")
			if j < 0 {
				return
			}
			i += j + 3
			s.inComm, s.canJoin = false, false
			continue
		}
		if s.inMath {
			j := strings.Index(rest, "$$")
			if j < 0 {
				return
			}
			i += j + 2
			s.inMath, s.canJoin = false, false
			continue
		}
		c := line[i]
		switch {
		case c == ' ' || c == '\t':
			i++
			atRun = true
			continue
		case c == '`':
			n := 0
			for i+n < len(line) && line[i+n] == '`' {
				n++
			}
			s.canJoin = false
			if n <= maxCodeRun && !noClose[n] {
				if end := closingRun(line, i+n, n); end >= 0 {
					i = end
					atRun = false
					continue
				}
				noClose[n] = true
			}
			i += n
			continue
		case strings.HasPrefix(rest, "<!--"):
			s.inComm, s.canJoin = true, false
			i += 4
			continue
		case strings.HasPrefix(rest, "$$"):
			s.inMath, s.canJoin = true, false
			i += 2
			continue
		case strings.HasPrefix(rest, "[[") || strings.HasPrefix(rest, "![["):
			open := 2
			if c == '!' {
				open = 3
			}
			s.canJoin = false
			if !noWiki {
				if j := strings.Index(line[i+open:], "]]"); j >= 0 {
					i += open + j + 2
					atRun = false
					continue
				}
				noWiki = true
			}
			i += open
			continue
		case c == '[' || strings.HasPrefix(rest, "!["):
			open := 1
			if c == '!' {
				open = 2
			}
			s.canJoin = false
			if br := bracketAt(i + open); br+1 < len(line) && line[br+1] == '(' && !noParen {
				if j := strings.IndexByte(line[br+2:], ')'); j >= 0 {
					i = br + 2 + j + 1
					atRun = false
					continue
				}
				noParen = true
			}
			i += open
			continue
		}
		if atRun && c != '!' && c != '<' && c != '$' {
			// A run of characters without spaces that holds a "/" is a URL
			// or a path, not prose.
			end := i
			for end < len(line) && line[end] != ' ' && line[end] != '\t' {
				end++
			}
			if strings.IndexByte(line[i:end], '/') >= 0 {
				s.canJoin = false
				i = end
				continue
			}
		}
		atRun = false
		r, w := rune(c), 1
		if c >= utf8.RuneSelf {
			r, w = utf8.DecodeRuneInString(rest)
		}
		switch {
		case isCJKRune(r):
			s.word(string(r))
			i += w
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			end := i + w
			for end < len(line) {
				r2, w2 := rune(line[end]), 1
				if line[end] >= utf8.RuneSelf {
					r2, w2 = utf8.DecodeRuneInString(line[end:])
				}
				if isCJKRune(r2) || !(unicode.IsLetter(r2) || unicode.IsDigit(r2) || unicode.IsMark(r2)) {
					break
				}
				end += w2
			}
			raw := line[i:end]
			if len(raw) > maxRawWordLen {
				s.word("")
			} else {
				s.word(search.Fold(raw))
			}
			i = end
		default:
			s.canJoin = false // punctuation, a mark with no word, invalid UTF-8
			i += w
		}
	}
}

func (s *proseScanner) word(w string) {
	if !s.emit(w, s.canJoin) {
		s.stopped = true
	}
	s.canJoin = true
}

// closingRun returns the offset just after the first run of exactly n
// backticks at or after from, or -1.
func closingRun(line string, from, n int) int {
	for i := from; i < len(line); {
		j := strings.IndexByte(line[i:], '`')
		if j < 0 {
			return -1
		}
		i += j
		k := 0
		for i+k < len(line) && line[i+k] == '`' {
			k++
		}
		if k == n {
			return i + k
		}
		i += k
	}
	return -1
}
