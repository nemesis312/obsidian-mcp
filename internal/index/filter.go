package index

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nemesis312/obsidian-mcp/internal/markdown"
)

// MaxFilterTags is the most tags a Filter may hold.
const MaxFilterTags = 10

// Filter selects notes. Every set field must match (AND); a zero Filter
// matches every note. A Filter is only a request: Normalize checks it and
// returns the Scope that every query takes, so an invalid filter is an error
// at the call that builds it and never an empty result.
//
//   - Folder is a prefix of whole path segments, compared with markdown.Key
//     (case-insensitive, NFC): "Memory/API" matches "memory/api/x.md" and not
//     "memory/api2/x.md". Segments are trimmed of spaces, empty and "."
//     segments are dropped, and a trailing slash is ignored.
//   - Project, Type and Status equal the note's frontmatter value, compared
//     with markdown.Key (case-insensitive). A number or a boolean in the
//     frontmatter counts as its text.
//   - Tags: the note has every tag. A tag matches exactly, with its case, as
//     rename_tag does, and "a" also matches "a/b", as rename_tag does.
//   - Since and Until bound the note's date (frontmatter "updated", else the
//     file modification time), both inclusive. A note with no date matches
//     neither bound. Use ParseFilterTime to read them from text.
type Filter struct {
	Folder, Project, Type, Status string
	Tags                          []string
	Since, Until                  time.Time
}

// Scope is a validated Filter. The zero Scope selects every note. Only
// Filter.Normalize makes a non-zero one, so a query cannot receive a filter
// nobody checked.
type Scope struct{ f Filter }

// Normalize validates f and returns its Scope. It trims every field, turns
// Folder into a clean "/" path without a leading or trailing slash, drops a
// leading "#", a trailing "/" and empty entries from Tags, and rejects what
// could never match or could reach outside the vault: a ".." segment, a folder
// that looks absolute ("/x", "C:", "C:/x"), more than MaxFilterTags tags and a
// Since after Until. The filter is only compared with index strings, never
// opened as a path.
func (f Filter) Normalize() (Scope, error) {
	out := f
	out.Project = strings.TrimSpace(f.Project)
	out.Type = strings.TrimSpace(f.Type)
	out.Status = strings.TrimSpace(f.Status)

	folder := strings.TrimSpace(strings.ReplaceAll(f.Folder, `\`, "/"))
	if strings.HasPrefix(folder, "/") || isDriveForm(folder) {
		return Scope{}, errors.New("folder must be relative to the vault")
	}
	var segs []string
	for _, s := range strings.Split(folder, "/") {
		s = strings.TrimSpace(s)
		switch s {
		case "", ".":
		case "..":
			return Scope{}, errors.New(`folder must not contain ".."`)
		default:
			segs = append(segs, s)
		}
	}
	out.Folder = strings.Join(segs, "/")

	out.Tags = nil
	for _, t := range f.Tags {
		t = strings.TrimRight(strings.TrimPrefix(strings.TrimSpace(t), "#"), "/")
		if t != "" {
			out.Tags = append(out.Tags, t)
		}
	}
	if len(out.Tags) > MaxFilterTags {
		return Scope{}, fmt.Errorf("at most %d tags", MaxFilterTags)
	}
	if !f.Since.IsZero() && !f.Until.IsZero() && f.Since.After(f.Until) {
		return Scope{}, errors.New("since is after until")
	}
	return Scope{out}, nil
}

// isDriveForm reports whether folder starts with a Windows drive: one ASCII
// letter and ":" at the end or before a "/". "a:b" is an ordinary name.
func isDriveForm(folder string) bool {
	if len(folder) < 2 || folder[1] != ':' {
		return false
	}
	c := folder[0] | 0x20
	return c >= 'a' && c <= 'z' && (len(folder) == 2 || folder[2] == '/')
}

// IsZero reports whether s selects every note.
func (s Scope) IsZero() bool {
	f := s.f
	return f.Folder == "" && f.Project == "" && f.Type == "" && f.Status == "" &&
		len(f.Tags) == 0 && f.Since.IsZero() && f.Until.IsZero()
}

// Filter returns the normalized filter s was made from.
func (s Scope) Filter() Filter {
	f := s.f
	f.Tags = append([]string(nil), f.Tags...)
	return f
}

// ParseFilterTime reads a Since or Until bound with the rule a note's
// "updated" date follows (see Meta.Updated): an RFC 3339 time; a time without
// a zone, "2006-01-02T15:04[:05]" or "2006-01-02 15:04[:05]", taken as UTC; or
// a "2006-01-02" date in UTC. With end false a date is the start of its UTC
// day; with end true it is the last nanosecond of that day, so a date-only
// Until includes the whole day. An empty string is the zero time.
func ParseFilterTime(s string, end bool) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, nil
	}
	t := parseTime(s)
	if t.IsZero() {
		return time.Time{}, fmt.Errorf("invalid date %q: use YYYY-MM-DD or RFC 3339", s)
	}
	if end && len(s) == len(dateOnly) {
		t = t.AddDate(0, 0, 1).Add(-time.Nanosecond)
	}
	return t, nil
}

// matcher is a Scope with its comparison keys computed once.
type matcher struct {
	all                  bool
	folder               string // key plus "/", or ""
	project, typ, status string
	tags                 []string
	since, until         time.Time
	hasProject, hasType  bool
	hasStatus            bool
}

func newMatcher(s Scope) *matcher {
	n := s.f
	m := &matcher{
		all:        s.IsZero(),
		project:    markdown.Key(n.Project),
		typ:        markdown.Key(n.Type),
		status:     markdown.Key(n.Status),
		hasProject: n.Project != "",
		hasType:    n.Type != "",
		hasStatus:  n.Status != "",
		tags:       n.Tags,
		since:      n.Since,
		until:      n.Until,
	}
	if n.Folder != "" {
		m.folder = markdown.Key(n.Folder) + "/"
	}
	return m
}

// match reports whether e passes the filter. ix.mu must be held.
func (m *matcher) match(e *entry) bool {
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
		if !hasTag(e.meta.Tags, want) {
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

// hasTag reports whether tags holds want or a child "want/...", exactly as written.
func hasTag(keys []string, want string) bool {
	for _, k := range keys {
		if k == want || (len(k) > len(want) && k[len(want)] == '/' && strings.HasPrefix(k, want)) {
			return true
		}
	}
	return false
}

// date is the note's date: frontmatter "updated", else the file modification
// time its last read saw.
func (e *entry) date() time.Time {
	if !e.meta.Updated.IsZero() {
		return e.meta.Updated
	}
	return e.mtime
}
