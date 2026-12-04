package index

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
)

// MaxFilterTags is the most tags a Filter may hold.
const MaxFilterTags = 10

// Limits of the other list fields of a Filter.
const (
	MaxFilterTypes    = 10
	MaxFilterStatuses = 10
	// MaxExcludeFolders also bounds the vault's read-only folders, which feed
	// ExcludeFolders: the vault caps its read-only folder count at this value
	// (20), so a Filter built from them always normalizes. Change the two
	// together.
	MaxExcludeFolders = 20
)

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
//   - Memory keeps the notes that have both a project and a type
//     (Meta.Memory).
//   - Types keeps the notes whose type is any one of them, compared like Type
//     (Type, when set, must match too). At most MaxFilterTypes.
//   - NotStatuses drops the notes whose status is any one of them, compared
//     like Status; a note with no status is kept. At most MaxFilterStatuses.
//   - ExcludeFolders drops the notes under any of the folders, compared like
//     Folder. At most MaxExcludeFolders. The vault sets NotStatuses and
//     ExcludeFolders itself; no tool parameter feeds them.
//
// Blank entries of Types, NotStatuses and ExcludeFolders are dropped.
//
// Memory, Types, NotStatuses and ExcludeFolders are not part of the cursor
// fingerprint of internal/tools/params.go today because no tool parameter
// feeds them. If a tool ever exposes one, add it to that fingerprint, or a
// cursor made under one filter would be accepted under another.
type Filter struct {
	Folder, Project, Type, Status string
	Tags                          []string
	Since, Until                  time.Time

	// Memory, Types, NotStatuses and ExcludeFolders: if a tool exposes any of
	// them, add them to the cursor fingerprint in internal/tools/params.go.
	Memory         bool
	Types          []string
	NotStatuses    []string
	ExcludeFolders []string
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
// Since after Until. The list fields are cleaned the same way and bounded
// (MaxFilterTypes, MaxFilterStatuses, MaxExcludeFolders); an excluded folder
// is validated like Folder. The filter is only compared with index strings,
// never opened as a path.
func (f Filter) Normalize() (Scope, error) {
	out := f
	out.Project = strings.TrimSpace(f.Project)
	out.Type = strings.TrimSpace(f.Type)
	out.Status = strings.TrimSpace(f.Status)

	folder, err := normFolder(f.Folder)
	if err != nil {
		return Scope{}, err
	}
	out.Folder = folder

	if out.Types, err = cleanList(f.Types, "types", MaxFilterTypes); err != nil {
		return Scope{}, err
	}
	if out.NotStatuses, err = cleanList(f.NotStatuses, "statuses to exclude", MaxFilterStatuses); err != nil {
		return Scope{}, err
	}
	out.ExcludeFolders = nil
	for _, x := range f.ExcludeFolders {
		n, err := normFolder(x)
		if err != nil {
			return Scope{}, fmt.Errorf("excluded folder %q: %w", x, err)
		}
		if n != "" {
			out.ExcludeFolders = append(out.ExcludeFolders, n)
		}
	}
	if len(out.ExcludeFolders) > MaxExcludeFolders {
		return Scope{}, fmt.Errorf("at most %d excluded folders", MaxExcludeFolders)
	}

	out.Tags = nil
	for _, t := range f.Tags {
		t = strings.TrimRight(strings.TrimPrefix(strings.TrimSpace(t), "#"), "/")
		if t != "" {
			if markdown.IsPureNumberTag(t) {
				return Scope{}, errors.New("a tag that is only digits is not a tag (as in Obsidian): a tag needs a character that is not a digit, for example y2024 or 2024/q1")
			}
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

// normFolder turns a folder into a clean "/" path without a leading or
// trailing slash, or "" when it names nothing (empty, ".", blanks). It
// rejects a ".." segment and a folder that looks absolute.
func normFolder(f string) (string, error) {
	folder := strings.TrimSpace(strings.ReplaceAll(f, `\`, "/"))
	if strings.HasPrefix(folder, "/") || isDriveForm(folder) {
		return "", errors.New("folder must be relative to the vault")
	}
	var segs []string
	for _, s := range strings.Split(folder, "/") {
		s = strings.TrimSpace(s)
		switch s {
		case "", ".":
		case "..":
			return "", errors.New(`folder must not contain ".."`)
		default:
			segs = append(segs, s)
		}
	}
	return strings.Join(segs, "/"), nil
}

// cleanList trims the entries of a filter list, drops the blank ones and
// refuses more than max.
func cleanList(in []string, name string, max int) ([]string, error) {
	var out []string
	for _, x := range in {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	if len(out) > max {
		return nil, fmt.Errorf("at most %d %s", max, name)
	}
	return out, nil
}

// folderKeys returns the matching keys of folders (whole segments, folded),
// skipping blank and invalid entries and the vault root, so a bad entry
// selects nothing and never everything.
func folderKeys(folders []string) []string {
	var out []string
	for _, f := range folders {
		if n, err := normFolder(f); err == nil && n != "" {
			out = append(out, markdown.Key(n))
		}
	}
	return out
}

// underAny reports whether key (a folded note or file path) is one of the
// folders (folded keys) or lies under one, on whole segments.
func underAny(key string, folders []string) bool {
	for _, f := range folders {
		if key == f || strings.HasPrefix(key, f+"/") {
			return true
		}
	}
	return false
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
func (s Scope) IsZero() bool { return s.f.IsZero() }

// IsZero reports whether f has no field set. It is the one list of the
// fields a caller needs: a new field is added here, in Normalize, in
// Scope.Filter and in newMatcher, and TestFilterNewFieldsAreWired fails when
// one is missed.
func (f Filter) IsZero() bool {
	return f.Folder == "" && f.Project == "" && f.Type == "" && f.Status == "" &&
		len(f.Tags) == 0 && f.Since.IsZero() && f.Until.IsZero() &&
		!f.Memory && len(f.Types) == 0 && len(f.NotStatuses) == 0 && len(f.ExcludeFolders) == 0
}

// Filter returns the normalized filter s was made from.
func (s Scope) Filter() Filter {
	f := s.f
	f.Tags = append([]string(nil), f.Tags...)
	f.Types = append([]string(nil), f.Types...)
	f.NotStatuses = append([]string(nil), f.NotStatuses...)
	f.ExcludeFolders = append([]string(nil), f.ExcludeFolders...)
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
	memory               bool
	types, notStatuses   []string // folded
	exclude              []string // folded folder keys, each plus "/"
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
		memory:     n.Memory,
	}
	if n.Folder != "" {
		m.folder = markdown.Key(n.Folder) + "/"
	}
	for _, t := range n.Types {
		m.types = append(m.types, markdown.Key(t))
	}
	for _, st := range n.NotStatuses {
		m.notStatuses = append(m.notStatuses, markdown.Key(st))
	}
	for _, x := range n.ExcludeFolders {
		m.exclude = append(m.exclude, markdown.Key(x)+"/")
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
	for _, x := range m.exclude {
		if strings.HasPrefix(k.path, x) {
			return false
		}
	}
	if m.hasProject && k.project != m.project || m.hasType && k.typ != m.typ || m.hasStatus && k.status != m.status {
		return false
	}
	if m.memory && !e.meta.Memory {
		return false
	}
	if len(m.types) > 0 && !slices.Contains(m.types, k.typ) {
		return false
	}
	if len(m.notStatuses) > 0 && slices.Contains(m.notStatuses, k.status) {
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
