package index

import (
	"slices"
	"sort"
	"time"

	"github.com/nemesis312/obsidian-mcp/internal/markdown"
)

// MaxLessons is the most lessons one Lessons call returns.
const MaxLessons = 50

// Outcome values that make a lesson. "useful" is not a signal.
const (
	outcomeCorrected = "corrected"
	outcomeDeadEnd   = "dead_end"
	statusSuperseded = "superseded"
)

// ByID returns, sorted, the paths of the notes whose Meta.ID is id, compared
// with markdown.Key (case-insensitive, NFC). One note is the identity; more
// than one means a human copied a file, and the caller decides. The slice is
// the caller's. It does not refresh.
func (ix *Index) ByID(id string) []string {
	key := markdown.Key(cleanText(id, maxIDBytes))
	if key == "" {
		return nil
	}
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	return slices.Clone(ix.byID[key])
}

// ByTriple returns, sorted, the paths of the memories that have no id and the
// given project, type and title, each compared with markdown.Key. A note with
// an id is never in the result: its identity is the id. The title is the
// note's Meta.Title (frontmatter, else first heading, else file name). It does
// not refresh.
func (ix *Index) ByTriple(project, typ, title string) []string {
	p := markdown.Key(cleanText(project, maxKeyBytes))
	t := markdown.Key(cleanText(typ, maxKeyBytes))
	n := markdown.Key(cleanText(title, maxTitleBytes))
	if p == "" || t == "" || n == "" {
		return nil
	}
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	return slices.Clone(ix.byTriple[tripleKey(p, t, n)])
}

// Lesson is a memory that taught something: one that was corrected or ended in
// a dead end.
type Lesson struct {
	Path, Title string
	// Text is the correction of a corrected memory (its title when it has no
	// correction), and the title and the summary of a dead end, as
	// "Title: Summary".
	Text    string
	Outcome string // "corrected" or "dead_end", as written, cleaned
	Date    time.Time
}

// Lessons returns the lessons of a project and how many there are: the memories
// of the project (compared with markdown.Key) with outcome "corrected" or
// "dead_end" and a status other than "superseded", newest first by the note's
// date (a note with no date last), ties by path. At most limit items are
// returned, and never more than MaxLessons; a limit of 0 or less returns the
// total only. An empty project has no lessons. Nothing is stored: the list is
// computed from the notes. It does not refresh.
func (ix *Index) Lessons(project string, limit int) (items []Lesson, total int) {
	want := markdown.Key(cleanText(project, maxKeyBytes))
	if want == "" {
		return nil, 0
	}
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	var list []*entry
	for _, e := range ix.notes {
		if !e.meta.Memory || e.keys.project != want || e.keys.status == statusSuperseded {
			continue
		}
		if e.keys.outcome != outcomeCorrected && e.keys.outcome != outcomeDeadEnd {
			continue
		}
		list = append(list, e)
	}
	total = len(list)
	if limit <= 0 {
		return nil, total
	}
	sort.Slice(list, func(i, j int) bool {
		di, dj := list[i].date(), list[j].date()
		if !di.Equal(dj) {
			return di.After(dj)
		}
		return list[i].Path < list[j].Path
	})
	for _, e := range list[:min(len(list), limit, MaxLessons)] {
		items = append(items, lessonOf(e))
	}
	return items, total
}

func lessonOf(e *entry) Lesson {
	m := &e.meta
	l := Lesson{Path: e.Path, Title: m.Title, Outcome: m.Outcome, Date: e.date()}
	switch {
	case e.keys.outcome == outcomeCorrected && m.Correction != "":
		l.Text = m.Correction
	case e.keys.outcome == outcomeDeadEnd && m.Summary != "":
		l.Text = m.Title + ": " + m.Summary
	default:
		l.Text = m.Title
	}
	return l
}
