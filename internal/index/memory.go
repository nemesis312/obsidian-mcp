package index

import (
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
)

// MaxLessons is the most lessons one Lessons call returns.
const MaxLessons = 50

// Outcome values that make a lesson. "useful" is not a signal.
const (
	outcomeCorrected = "corrected"
	outcomeDeadEnd   = "dead_end"
	statusSuperseded = "superseded"
)

// ByIDAny returns, sorted, the paths of every note whose Meta.ID is id,
// compared with markdown.Key (case-insensitive, NFC), memory or not. A human
// note can carry an "id" of its own (a Zettelkasten "202612011200"), so a hit
// here is not proof of a memory. A caller that is about to write must use
// ByIDMemory to find the note to update, and ByIDAny to find out whether the id
// belongs to a note that is not a memory, which it must refuse and never adopt
// (identity keys are never written into a human note). The slice is the
// caller's. It does not refresh.
func (ix *Index) ByIDAny(id string) []string {
	key := markdown.Key(cleanText(id, maxIDBytes))
	if key == "" {
		return nil
	}
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	return slices.Clone(ix.byID[key])
}

// ByID is ByIDAny: every note with the id, memory or not. It is kept for
// callers that want any note; identity lookups for a save use ByIDMemory.
func (ix *Index) ByID(id string) []string { return ix.ByIDAny(id) }

// ByIDMemory returns, sorted, the paths of the memories (Meta.Memory: a
// project and a type) whose Meta.ID is id, compared like ByIDAny. One path is
// the identity; more than one means a human copied a file, and the caller
// decides. A note that has the id but is not a memory is not in the result:
// the caller learns of it with ByIDAny. The slice is the caller's. It does not
// refresh.
func (ix *Index) ByIDMemory(id string) []string {
	key := markdown.Key(cleanText(id, maxIDBytes))
	if key == "" {
		return nil
	}
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	var out []string
	for _, p := range ix.byID[key] {
		if e := ix.notes[p]; e != nil && e.meta.Memory {
			out = append(out, p)
		}
	}
	return out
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
	return ix.LessonsExcluding(project, limit, nil)
}

// CleanProject returns project the way the index stores a project name
// (Meta.Project): white space folded, control and format characters dropped,
// cut to 200 bytes. A caller that filters by a project name it was given
// cleans it with this first, so a name the index shortened still matches.
func CleanProject(project string) string { return cleanText(project, maxKeyBytes) }

// LessonsExcluding is Lessons without the notes whose type is in skipTypes
// (compared with markdown.Key). The exclusion is applied before the count and
// before the MaxLessons cap, so total is exact for the remaining set and an
// excluded note never uses a slot.
func (ix *Index) LessonsExcluding(project string, limit int, skipTypes []string) (items []Lesson, total int) {
	return ix.LessonsIn(project, limit, skipTypes, "")
}

// LessonsIn is LessonsExcluding limited to the notes under folder (whole path
// segments, compared with markdown.Key like Filter.Folder). The vault passes
// its memory root, so a note with memory frontmatter outside it (a web clip,
// a loose note) is never a lesson. An empty folder means the whole vault. An
// invalid folder selects nothing.
func (ix *Index) LessonsIn(project string, limit int, skipTypes []string, folder string) (items []Lesson, total int) {
	prefix := ""
	if folder != "" {
		n, err := normFolder(folder)
		if err != nil {
			return nil, 0
		}
		if n != "" {
			prefix = markdown.Key(n) + "/"
		}
	}
	want := markdown.Key(cleanText(project, maxKeyBytes))
	if want == "" {
		return nil, 0
	}
	skip := make([]string, len(skipTypes))
	for i, t := range skipTypes {
		skip[i] = markdown.Key(cleanText(t, maxKeyBytes))
	}
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	var list []*entry
	for _, e := range ix.notes {
		if !e.meta.Memory || e.keys.project != want || e.keys.status == statusSuperseded {
			continue
		}
		if prefix != "" && !strings.HasPrefix(e.keys.path, prefix) {
			continue
		}
		if e.keys.outcome != outcomeCorrected && e.keys.outcome != outcomeDeadEnd {
			continue
		}
		if slices.Contains(skip, e.keys.typ) {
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
