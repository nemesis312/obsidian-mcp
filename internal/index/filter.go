package index

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/nemesis312/obsidian-mcp/internal/markdown"
)

// MaxFilterTags is the most tags a Filter may hold.
const MaxFilterTags = 10

// Filter selects notes. Every set field must match (AND); a zero Filter
// matches every note.
//
//   - Folder is a prefix of whole path segments, compared with markdown.Key
//     (case-insensitive, NFC): "Memory/API" matches "memory/api/x.md" and not
//     "memory/api2/x.md". A trailing slash is ignored.
//   - Project, Type and Status equal the note's frontmatter value, compared
//     with markdown.Key.
//   - Tags: the note has every tag, compared with markdown.Key; "a" also
//     matches "a/b".
//   - Since and Until bound the note's date (frontmatter "updated", else the
//     file modification time), both inclusive. A note with no date matches
//     neither bound. Use ParseFilterTime to read them from text.
type Filter struct {
	Folder, Project, Type, Status string
	Tags                          []string
	Since, Until                  time.Time
}

// Normalize trims every field, turns Folder into a clean "/" path without a
// leading or trailing slash, drops a leading "#" and empty entries from Tags,
// and rejects what could never match or could reach outside the vault: a ".."
// segment, a folder that looks absolute, more than MaxFilterTags tags and a
// Since after Until. The filter is only compared with index strings, never
// opened as a path.
func (f Filter) Normalize() (Filter, error) {
	out := f
	out.Project = strings.TrimSpace(f.Project)
	out.Type = strings.TrimSpace(f.Type)
	out.Status = strings.TrimSpace(f.Status)

	folder := strings.TrimSpace(strings.ReplaceAll(f.Folder, `\`, "/"))
	if strings.HasPrefix(folder, "/") || (len(folder) >= 2 && folder[1] == ':' && unicode.IsLetter(rune(folder[0]))) {
		return Filter{}, errors.New("folder must be relative to the vault")
	}
	var segs []string
	for _, s := range strings.Split(folder, "/") {
		s = strings.TrimSpace(s)
		switch s {
		case "", ".":
		case "..":
			return Filter{}, errors.New(`folder must not contain ".."`)
		default:
			segs = append(segs, s)
		}
	}
	out.Folder = strings.Join(segs, "/")

	out.Tags = nil
	for _, t := range f.Tags {
		t = strings.TrimPrefix(strings.TrimSpace(t), "#")
		if t != "" {
			out.Tags = append(out.Tags, t)
		}
	}
	if len(out.Tags) > MaxFilterTags {
		return Filter{}, fmt.Errorf("at most %d tags", MaxFilterTags)
	}
	if !f.Since.IsZero() && !f.Until.IsZero() && f.Since.After(f.Until) {
		return Filter{}, errors.New("since is after until")
	}
	return out, nil
}

// IsZero reports whether f selects every note.
func (f Filter) IsZero() bool {
	return f.Folder == "" && f.Project == "" && f.Type == "" && f.Status == "" &&
		len(f.Tags) == 0 && f.Since.IsZero() && f.Until.IsZero()
}

// ParseFilterTime reads a Since or Until bound: an RFC 3339 time, or a
// "2006-01-02" date in UTC. With end false a date is the start of its UTC day;
// with end true it is the last nanosecond of that day, so a date-only Until
// includes the whole day. An empty string is the zero time.
func ParseFilterTime(s string, end bool) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	t, err := time.Parse(dateOnly, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid date %q: use YYYY-MM-DD or RFC 3339", s)
	}
	if end {
		t = t.AddDate(0, 0, 1).Add(-time.Nanosecond)
	}
	return t, nil
}

// matcher is a Filter with its comparison keys computed once. A filter that
// fails Normalize matches nothing.
type matcher struct {
	none                 bool
	all                  bool
	folder               string // key plus "/", or ""
	project, typ, status string
	tags                 []string
	since, until         time.Time
	hasProject, hasType  bool
	hasStatus            bool
}

func newMatcher(f Filter) *matcher {
	n, err := f.Normalize()
	if err != nil {
		return &matcher{none: true}
	}
	m := &matcher{
		all:        n.IsZero(),
		project:    markdown.Key(n.Project),
		typ:        markdown.Key(n.Type),
		status:     markdown.Key(n.Status),
		hasProject: n.Project != "",
		hasType:    n.Type != "",
		hasStatus:  n.Status != "",
		since:      n.Since,
		until:      n.Until,
	}
	if n.Folder != "" {
		m.folder = markdown.Key(n.Folder) + "/"
	}
	for _, t := range n.Tags {
		m.tags = append(m.tags, markdown.Key(t))
	}
	return m
}

// match reports whether e passes the filter. ix.mu must be held.
func (m *matcher) match(e *entry) bool {
	if m.none {
		return false
	}
	if m.all {
		return true
	}
	k := &e.keys
	if m.folder != "" && !strings.HasPrefix(k.path, m.folder) {
		return false
	}
	if m.hasProject && k.project != m.project || m.hasType && k.typ != m.typ || m.hasStatus && k.status != m.status {
		return false
	}
	for _, want := range m.tags {
		if !hasTag(k.tags, want) {
			return false
		}
	}
	if !m.since.IsZero() || !m.until.IsZero() {
		d := e.date()
		if d.IsZero() || (!m.since.IsZero() && d.Before(m.since)) || (!m.until.IsZero() && d.After(m.until)) {
			return false
		}
	}
	return true
}

// hasTag reports whether keys holds want or a child "want/...".
func hasTag(keys []string, want string) bool {
	for _, k := range keys {
		if k == want || (len(k) > len(want) && k[len(want)] == '/' && strings.HasPrefix(k, want)) {
			return true
		}
	}
	return false
}

// date is the note's date: frontmatter "updated", else the modification time
// its last stat walk saw (zero right after an Update, until the next Refresh).
func (e *entry) date() time.Time {
	if !e.meta.Updated.IsZero() {
		return e.meta.Updated
	}
	return e.stat.ModTime
}
