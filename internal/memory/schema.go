// Package memory holds the pure rules of memory notes: the schema, identity
// and slug rules, the file layout, the additive merge, the "## Updates"
// entries and the generated lessons block. It does no file I/O and imports
// neither the index nor the vault, so every rule is testable on strings.
package memory

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
)

// Statuses written by the server. The status set is open: any other value a
// caller sends is kept as given.
const (
	StatusActive     = "active"
	StatusOpen       = "open"
	StatusResolved   = "resolved"
	StatusSuperseded = "superseded"
)

// Outcomes the lessons rule understands.
const (
	OutcomeUseful    = "useful"
	OutcomeCorrected = "corrected"
	OutcomeDeadEnd   = "dead_end"
)

// Bounds on one save. They keep a memory short and a hostile call cheap.
const (
	MaxContentBytes = 64 << 10 // content of one save
	MaxTitleBytes   = 300
	MaxFieldBytes   = 200 // project, type, status, outcome
	MaxCorrection   = 2000
	MaxTags         = 20
	MaxTagBytes     = 100
	MaxLinks        = 50 // related, supersedes, derived_from each
	MaxTargetBytes  = 500
	MaxIDBytes      = 128
)

// TimeLayout is the layout of every timestamp the server writes (UTC).
const TimeLayout = "2006-01-02T15:04:05Z"

// DefaultStatus is the status of a new memory of type typ: a bug is open,
// everything else is active.
func DefaultStatus(typ string) string {
	if markdown.Key(strings.TrimSpace(typ)) == "bug" {
		return StatusOpen
	}
	return StatusActive
}

// IsWikiType reports whether t is one of the LLM wiki page types. Their files
// carry no date in the name.
func IsWikiType(t string) bool {
	switch markdown.Key(strings.TrimSpace(t)) {
	case "source", "entity", "concept", "synthesis":
		return true
	}
	return false
}

// Save is one save_memory call, after the tool layer decoded it. Root is the
// configured memory root (empty means DefaultRoot); the rest is caller input
// and is cleaned before use.
type Save struct {
	Root                                                           string
	Project, Title, Type, ID, Status, Outcome, Correction, Content string
	Tags, Related, Supersedes, DerivedFrom                         []string
	ReplaceBody                                                    bool
}

// Plan is what PlanUpdate decided. Frontmatter holds only the keys to write
// (always with "updated" when anything changes) and is nil when Unchanged.
// When HasBody is set, NewBody replaces everything after the frontmatter
// block; BodyAdd is the dated entry that an additive update appended.
type Plan struct {
	Create      bool
	Frontmatter map[string]any
	BodyAdd     string
	NewBody     string
	HasBody     bool
	Unchanged   bool
}

// KnownOutcome reports whether outcome (cleaned and folded like a save does)
// is one of the outcomes the lessons rule understands. An empty outcome is
// not known. Any other outcome is kept as sent but never becomes a lesson, so
// the tool layer can add a note for it.
func KnownOutcome(outcome string) bool {
	switch markdown.Key(cleanLine(outcome, MaxFieldBytes)) {
	case OutcomeUseful, OutcomeCorrected, OutcomeDeadEnd:
		return true
	}
	return false
}

// ValidID checks an identity chosen by the caller: 1 to 128 bytes of valid
// UTF-8 with no control, format (bidi, zero-width) or line-break character,
// no U+FFFD, no "/" or "\", no leading or trailing space and no run of two
// spaces. Such an id is its own cleaned form, so the index (which cleans the
// id of a note like a title) and ResolveID always agree on it.
func ValidID(id string) error {
	switch {
	case id == "":
		return fmt.Errorf("id is empty")
	case len(id) > MaxIDBytes:
		return fmt.Errorf("id is longer than %d bytes", MaxIDBytes)
	case !utf8.ValidString(id):
		return fmt.Errorf("id is not valid UTF-8")
	case strings.TrimSpace(id) != id:
		return fmt.Errorf("id has leading or trailing space")
	case strings.Contains(id, "  "):
		return fmt.Errorf("id must not contain a run of spaces")
	}
	for _, r := range id {
		switch {
		case r == '/' || r == '\\':
			return fmt.Errorf("id must not contain %q", string(r))
		case r == utf8.RuneError || dropRune(r) || (unicode.IsSpace(r) && r != ' '):
			return fmt.Errorf("id must not contain control, bidi or line-break characters")
		}
	}
	return nil
}

// DeriveID is the identity of a memory saved without an id:
// "<project-slug>-<title-slug>". The type is not part of it, so the identity
// survives a type change made with update_frontmatter. Both texts are
// cleaned like a save cleans them.
//
// Two rules keep distinct memories from sharing a derived id. When either
// slug lost information (see SlugLossy: a cut title, "C++" against "C", año
// against ano, x² against x2) or the project slug contains "-" (project "a"
// with title "b-c" would equal project "a-b" with title "c"), "-" and 4 hex
// digits are added. The digits are the hash of the folded project and the
// folded title together, so the two projects of the example differ too. A
// slug that round-trips without loss stays readable.
//
// The hash is only 16 bits, so a derived id is not proof of identity: a
// caller that finds a note by a derived id alone must compare the titles with
// SameTitle and treat a mismatch as a clash.
func DeriveID(project, title string) string {
	// NFC first, so the cut of a long text does not depend on the form.
	p, t := cleanLine(norm.NFC.String(project), MaxFieldBytes), cleanLine(norm.NFC.String(title), MaxTitleBytes)
	ps, pLossy := slugInfo(p)
	ts, tLossy := slugInfo(t)
	id := ps + "-" + ts
	if pLossy || tLossy || strings.Contains(ps, "-") {
		sum := sha256.Sum256([]byte(markdown.Key(p) + "\x00" + markdown.Key(t)))
		id += "-" + hex.EncodeToString(sum[:2])
	}
	return id
}

// SameTitle reports whether two titles are the same title: cleaned like a
// title, cut to 256 bytes (what the index keeps) and compared with
// markdown.Key. An empty title is the same as nothing. The lookup by a
// derived id uses it: a note found only by DeriveID whose title is not
// SameTitle as the saved one is another memory, not a match.
func SameTitle(a, b string) bool {
	const indexed = 256 // the index keeps 256 bytes of a title
	ka, kb := markdown.Key(cleanLine(a, indexed)), markdown.Key(cleanLine(b, indexed))
	return ka != "" && ka == kb
}

// ResolveID returns the identity of s: the caller's id when it is valid, else
// the derived one, which needs project and title.
func ResolveID(s Save) (string, error) {
	if id := strings.TrimSpace(s.ID); id != "" {
		return id, ValidID(id)
	}
	p, t := cleanLine(s.Project, MaxFieldBytes), cleanLine(s.Title, MaxTitleBytes)
	if p == "" || t == "" {
		return "", fmt.Errorf("an id, or both project and title, is required")
	}
	return DeriveID(p, t), nil
}

// dropRune reports whether r is a control, zero-width or bidi character that
// never belongs in a one-line field.
func dropRune(r rune) bool {
	return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == 0x061C || r == 0x180E
}

// cleanLine returns s as one line: invalid UTF-8, control and format
// characters dropped, runs of whitespace collapsed to one space, trimmed and
// cut at max bytes on a rune boundary.
// TitleOverCap reports the length in bytes of title after the same cleaning a
// stored title gets (NFC, control and invisible runes dropped, whitespace
// collapsed) and whether that is more than MaxTitleBytes. Write tools use it
// to refuse a title instead of cutting it.
func TitleOverCap(title string) (int, bool) {
	t := norm.NFC.String(title)
	n := len(cleanLine(t, len(t)+1))
	return n, n > MaxTitleBytes
}

func cleanLine(s string, max int) string {
	var b strings.Builder
	pending := false
	for _, r := range s {
		switch {
		case r == utf8.RuneError:
			continue
		case unicode.IsSpace(r):
			pending = b.Len() > 0
			continue
		case dropRune(r):
			continue
		}
		need := utf8.RuneLen(r)
		if pending {
			need++
		}
		if b.Len()+need > max {
			break
		}
		if pending {
			b.WriteByte(' ')
			pending = false
		}
		b.WriteRune(r)
	}
	return b.String()
}

// loneCRToLF turns every carriage return that is not part of "\r\n" into
// "\n": a lone CR is a line break to CommonMark but not to a scanner that
// splits on "\n".
func loneCRToLF(s string) string {
	if !strings.Contains(s, "\r") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\r' && (i+1 >= len(s) || s[i+1] != '\n') {
			b.WriteByte('\n')
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// cleanContent returns caller text with its line structure kept: invalid
// UTF-8, NUL and other control characters (but not tab or line breaks) and
// the bidi override and isolate characters dropped. A lone CR becomes "\n".
func cleanContent(s string) string {
	return loneCRToLF(strings.Map(func(r rune) rune {
		switch {
		case r == utf8.RuneError:
			return -1
		case r == '\t' || r == '\n' || r == '\r':
			return r
		case unicode.IsControl(r):
			return -1
		case r >= 0x202A && r <= 0x202E, r >= 0x2066 && r <= 0x2069, r == 0x061C:
			return -1
		}
		return r
	}, s))
}

// cleanTarget cleans a link target: one line, no brackets, pipes or
// backticks, so the link the server writes can neither break out of its
// brackets nor end up inside code, and no comment marker. The markers are
// neutralized after cleanLine has dropped zero-width characters, so a marker
// split by one cannot be rebuilt.
func cleanTarget(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "[[")
	s = strings.TrimSuffix(s, "]]")
	s = strings.Map(func(r rune) rune {
		switch r {
		case '[', ']', '|', '`':
			return ' '
		}
		return r
	}, s)
	s = cleanLine(s, MaxTargetBytes)
	s = strings.NewReplacer("<!--", "< !--", "-->", "-- >").Replace(s) // no comment markers
	return cleanLine(s, MaxTargetBytes)
}

// cleanList cleans each entry with f, drops empties and exact repeats and
// refuses an entry with no usable text and more than max entries.
func cleanList(name string, in []string, max int, f func(string) string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, v := range in {
		c := f(v)
		if c == "" {
			if strings.TrimSpace(v) != "" {
				return nil, fmt.Errorf("%s: %q has no usable text", name, truncate(v))
			}
			continue
		}
		if !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	if len(out) > max {
		return nil, fmt.Errorf("%s: %d entries, at most %d are allowed", name, len(out), max)
	}
	return out, nil
}

func truncate(s string) string {
	if len(s) > 40 {
		return cutBytes(s, 40) + "..."
	}
	return s
}

func cleanTag(s string) string {
	return cleanLine(strings.TrimPrefix(strings.TrimSpace(s), "#"), MaxTagBytes)
}

// clean validates and normalizes a save. With create set, project, type and a
// title are required; otherwise any field may be empty (an update addresses
// the note by id).
func (s Save) clean(create bool) (Save, error) {
	var err error
	s.Project = cleanLine(s.Project, MaxFieldBytes)
	s.Title = cleanLine(s.Title, MaxTitleBytes)
	s.Type = markdown.Key(cleanLine(s.Type, MaxFieldBytes))
	s.Status = cleanLine(s.Status, MaxFieldBytes)
	s.Outcome = markdown.Key(cleanLine(s.Outcome, MaxFieldBytes))
	s.Correction = cleanLine(s.Correction, MaxCorrection)
	s.ID = strings.TrimSpace(s.ID)
	if s.ID != "" {
		if err := ValidID(s.ID); err != nil {
			return s, err
		}
	}
	if len(s.Content) > MaxContentBytes {
		return s, fmt.Errorf("content is %d bytes, at most %d are allowed", len(s.Content), MaxContentBytes)
	}
	s.Content = cleanContent(s.Content)
	if create {
		switch {
		case s.Project == "":
			return s, fmt.Errorf("project is required")
		case s.Type == "":
			return s, fmt.Errorf("type is required")
		case s.Title == "":
			return s, fmt.Errorf("title is required")
		}
	}
	if s.Tags, err = cleanList("tags", s.Tags, MaxTags, cleanTag); err != nil {
		return s, err
	}
	for _, f := range []struct {
		name string
		v    *[]string
	}{{"related", &s.Related}, {"supersedes", &s.Supersedes}, {"derived_from", &s.DerivedFrom}} {
		if *f.v, err = cleanList(f.name, *f.v, MaxLinks, cleanTarget); err != nil {
			return s, err
		}
	}
	return s, nil
}

// stamp formats t as the server writes timestamps.
func stamp(t time.Time) string { return t.UTC().Format(TimeLayout) }
