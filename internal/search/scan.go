package search

import (
	"unicode"
	"unicode/utf8"
)

const (
	maxRawRun    = 256 // a raw run longer than this is dropped before any folding
	maxTermBytes = 64  // a folded term longer than this is dropped
)

// piece is one candidate term found by scan. raw keeps the original spelling.
// start/end and rs/re are the byte and rune offsets of the whole word (run) the
// piece belongs to; for a camelCase part, raw is a sub-slice of that run.
type piece struct {
	raw        string
	start, end int
	rs, re     int
	cjk        bool
	compound   bool // the whole of a camelCase word: its parts follow
}

const (
	clsSep = iota
	clsLower
	clsUpper
	clsOther // digit or caseless letter
)

var asciiClass [utf8.RuneSelf]uint8

func init() {
	for c := 'a'; c <= 'z'; c++ {
		asciiClass[c] = clsLower
	}
	for c := 'A'; c <= 'Z'; c++ {
		asciiClass[c] = clsUpper
	}
	for c := '0'; c <= '9'; c++ {
		asciiClass[c] = clsOther
	}
}

func isCJK(r rune) bool {
	if r < 0x2E80 {
		return false
	}
	return unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r)
}

func runeClass(r rune) uint8 {
	switch {
	case unicode.IsUpper(r):
		return clsUpper
	case unicode.IsLower(r):
		return clsLower
	}
	return clsOther
}

// scanner walks text once, in linear time and constant extra memory, and yields
// every word and camelCase part. Marks continue a word; invalid UTF-8,
// punctuation, symbols and emoji end it. Han, Hiragana and Katakana letters
// are one piece each.
type scanner struct {
	text     string
	yield    func(piece)
	runStart int // byte offset of the open run, -1 when none
	runRune  int // rune offset of the open run
	camel    bool
	p1, p2   uint8 // classes of the last two cased letters of the run
}

func scan(text string, yield func(piece)) {
	s := scanner{text: text, yield: yield, runStart: -1}
	runes := 0
	for i := 0; i < len(text); {
		b := text[i]
		if b < utf8.RuneSelf {
			if c := asciiClass[b]; c != clsSep {
				s.letter(i, runes, c)
			} else {
				s.flush(i, runes)
			}
			i++
			runes++
			continue
		}
		r, w := utf8.DecodeRuneInString(text[i:])
		switch {
		case r == utf8.RuneError && w == 1:
			s.flush(i, runes)
		case isCJK(r):
			s.flush(i, runes)
			yield(piece{raw: text[i : i+w], start: i, end: i + w, rs: runes, re: runes + 1, cjk: true})
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			s.letter(i, runes, runeClass(r))
		case unicode.IsMark(r):
			if s.runStart < 0 {
				s.flush(i, runes)
			}
		default:
			s.flush(i, runes)
		}
		i += w
		runes++
	}
	s.flush(len(text), runes)
}

func (s *scanner) letter(i, runes int, c uint8) {
	if s.runStart < 0 {
		s.runStart, s.runRune, s.camel, s.p1, s.p2 = i, runes, false, clsSep, clsSep
	}
	if (s.p1 == clsLower || s.p1 == clsOther) && c == clsUpper {
		s.camel = true
	}
	if s.p1 == clsUpper && s.p2 == clsUpper && c == clsLower {
		s.camel = true
	}
	s.p2, s.p1 = s.p1, c
}

func (s *scanner) flush(end, runes int) {
	if s.runStart < 0 {
		return
	}
	start := s.runStart
	s.runStart = -1
	if end-start > maxRawRun {
		return
	}
	raw := s.text[start:end]
	base := piece{raw: raw, start: start, end: end, rs: s.runRune, re: runes}
	var cuts []int
	if s.camel {
		cuts = camelCuts(raw)
	}
	base.compound = len(cuts) > 0
	s.yield(base)
	prev := 0
	for _, c := range cuts {
		part := base
		part.compound = false
		part.raw = raw[prev:c]
		s.yield(part)
		prev = c
	}
	if len(cuts) > 0 {
		part := base
		part.compound = false
		part.raw = raw[prev:]
		s.yield(part)
	}
}

// camelCuts returns the byte offsets inside raw where a camelCase word splits
// into parts ("refreshToken" at 7, "HTTPServer" at 4).
func camelCuts(raw string) []int {
	var cuts []int
	cut := 0
	var p1, p2 uint8
	for i, r := range raw {
		if unicode.IsMark(r) {
			continue
		}
		c := runeClass(r)
		switch {
		case (p1 == clsLower || p1 == clsOther) && c == clsUpper:
			if i > cut {
				cuts, cut = append(cuts, i), i
			}
		case p1 == clsUpper && p2 == clsUpper && c == clsLower:
			// acronym then word: "HTTPServer" splits before the last capital
			if at := lastStart(raw, i); at > cut {
				cuts, cut = append(cuts, at), at
			}
		}
		p2, p1 = p1, c
	}
	return cuts
}

// lastStart returns the byte offset of the rune that precedes the rune at i.
func lastStart(raw string, i int) int {
	_, w := utf8.DecodeLastRuneInString(raw[:i])
	return i - w
}
