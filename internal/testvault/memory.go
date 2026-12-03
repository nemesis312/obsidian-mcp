package testvault

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// MemoryOptions configures AddMemories.
type MemoryOptions struct {
	// Project is the project of every memory; N is how many are written.
	Project string
	N       int
	// LessonEvery makes every LessonEvery-th memory a lesson (outcome
	// corrected, or dead_end on odd ones, with a correction). 0 means none.
	LessonEvery int
}

// MemoryStats describes what AddMemories wrote.
type MemoryStats struct {
	Written int
	Lessons int
	// First is the vault-relative path of memory number 0 and FirstID its id.
	First, FirstID string
	// Paths lists every written path, in order.
	Paths []string
}

// memoryTypes mixes the agent types with the wiki types.
var memoryTypes = [...]string{"decision", "bug", "note", "entity", "concept", "source", "synthesis"}

// AddMemories writes N memory notes into an existing vault under
// memory/<project>/<type>/, with the frontmatter the memory tools read (id,
// title, type, project, status, updated, outcome, correction, tags). It is
// separate from Generate on purpose: Generate draws from one random stream
// and its measured shape (TestGenerateShape, the benchmarks) must not move, so
// the memory metadata is written by a second pass with no randomness at all.
// The same options always write the same bytes.
func AddMemories(tb testing.TB, root string, o MemoryOptions) MemoryStats {
	tb.Helper()
	if o.Project == "" || o.N <= 0 {
		tb.Fatalf("AddMemories: project %q, n %d", o.Project, o.N)
	}
	var st MemoryStats
	made := map[string]bool{}
	for i := 0; i < o.N; i++ {
		typ := memoryTypes[i%len(memoryTypes)]
		lesson := o.LessonEvery > 0 && i%o.LessonEvery == 0
		if lesson {
			// Wiki pages are never lessons, so a lesson is an agent memory.
			typ = memoryTypes[(i/o.LessonEvery)%2]
		}
		status := "active"
		if i%11 == 0 {
			status = "resolved"
		}
		id := fmt.Sprintf("%s-m%05d", o.Project, i)
		var sb strings.Builder
		sb.WriteString("---\n")
		fmt.Fprintf(&sb, "id: %s\ntitle: Memory %05d token decision\ntype: %s\nproject: %s\nstatus: %s\n", id, i, typ, o.Project, status)
		fmt.Fprintf(&sb, "created: 2026-%02d-%02d\nupdated: 2026-%02d-%02d\n", 1+i%12, 1+i%28, 1+i%12, 1+i%28)
		if lesson {
			outcome := "corrected"
			if (i/o.LessonEvery)%2 == 1 {
				outcome = "dead_end"
			}
			fmt.Fprintf(&sb, "outcome: %s\ncorrection: use approach %05d instead\n", outcome, i)
			st.Lessons++
		}
		fmt.Fprintf(&sb, "tags: [mem%d, area%d]\n---\n\n", i%7, i%13)
		fmt.Fprintf(&sb, "Memory %05d records a decision about the token cache and memory index.\n", i)
		rel := fmt.Sprintf("memory/%s/%s/m%05d.md", o.Project, typ, i)
		dir := filepath.Join(root, filepath.FromSlash(filepath.Dir(rel)))
		if !made[dir] {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				tb.Fatal(err)
			}
			made[dir] = true
		}
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(rel)), []byte(sb.String()), 0o644); err != nil {
			tb.Fatal(err)
		}
		if i == 0 {
			st.First, st.FirstID = rel, id
		}
		st.Paths = append(st.Paths, rel)
		st.Written++
	}
	return st
}
