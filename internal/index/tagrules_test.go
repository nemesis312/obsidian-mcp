package index_test

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
)

var tagUniverse = []string{"a", "b", "a/b", "c", "B", "x", "y", "a/b/c", "t-1", "añ", "y1984", "1984_", "2024/q1", "1984", "2024"}

func randomTagNote(r *rand.Rand) string {
	tag := func() string { return tagUniverse[r.Intn(len(tagUniverse))] }
	var fm string
	switch r.Intn(14) {
	case 0: // none
	case 1:
		fm = fmt.Sprintf("---\ntags: [%s, %s]\n---\n", tag(), tag())
	case 2:
		fm = fmt.Sprintf("---\ntags: %s, #%s %s\n---\n", tag(), tag(), tag())
	case 3:
		fm = fmt.Sprintf("---\ntag: %s\ntitle: T\n---\n", tag())
	case 4:
		fm = fmt.Sprintf("---\ntags:\n  - %s\n  - \"#%s\"\n  - 12\n  - [%s]\n---\n", tag(), tag(), tag())
	case 5: // repeated key: refused
		fm = fmt.Sprintf("---\ntags: [%s, %s]\ntags: %s,,%s\n---\n", tag(), tag(), tag(), tag())
	case 6: // invalid YAML: refused
		fm = fmt.Sprintf("---\ntags: [%s\n---\n", tag())
	case 7: // never closed: not frontmatter
		fm = fmt.Sprintf("---\ntags: [%s]\n", tag())
	case 8: // too large: refused
		fm = fmt.Sprintf("---\npad: %s\ntags: [%s]\n---\n", strings.Repeat("p", markdown.MaxFrontmatterBytes), tag())
	case 9: // tokens that are not tag names
		fm = fmt.Sprintf("---\ntags: [\"%s.x\", \"%s/q.r\", \"x#y\", %s]\n---\n", tag(), tag(), tag())
	case 10:
		fm = "---\n---\n"
	case 11:
		fm = fmt.Sprintf("\uFEFF---\ntags: [%s]\n---\n", tag())
	case 12: // repeated key in another field: refused as a whole
		fm = fmt.Sprintf("---\ntags: [%s]\ntitle: a\ntitle: b\n---\n", tag())
	case 13:
		fm = fmt.Sprintf("---\ntags: %s\ntag: %s\n---\n", tag(), tag())
	}
	var b strings.Builder
	b.WriteString(fm)
	for i, n := 0, r.Intn(5); i < n; i++ {
		switch r.Intn(6) {
		case 0:
			fmt.Fprintf(&b, "text #%s here\n", tag())
		case 1:
			fmt.Fprintf(&b, "`#%s` code\n", tag())
		case 2:
			fmt.Fprintf(&b, "```\n#%s\n```\n", tag())
		case 3:
			fmt.Fprintf(&b, "http://x.y/p#%s and a#%s\n", tag(), tag())
		case 4:
			fmt.Fprintf(&b, "#%s,#%s.\n", tag(), tag())
		case 5:
			fmt.Fprintf(&b, "# Heading\n")
		}
	}
	return b.String()
}

// For every tag, the index lists a note under the tag exactly when rename_tag
// would change that note, including notes whose frontmatter the guard refuses.
func TestTagListingMatchesRenamer(t *testing.T) {
	r := rand.New(rand.NewSource(3))
	notes := map[string]string{}
	for i := 0; i < 600; i++ {
		notes[fmt.Sprintf("n%03d.md", i)] = randomTagNote(r)
	}
	ix := build(t, newFake(notes))
	listed := map[string]map[string]bool{}
	for _, tag := range tagUniverse {
		listed[tag] = map[string]bool{}
		for _, p := range ix.NotesByTag(tag) {
			listed[tag][p] = true
		}
	}
	checked, hits, skipped := 0, 0, 0
	for p, content := range notes {
		for _, tag := range tagUniverse {
			_, changed, skip, err := markdown.NewTagRenamer(tag, "zz-renamed").RenameNoteSkipping(content)
			if err != nil {
				t.Fatalf("%s: rename %q: %v", p, tag, err)
			}
			if skip != "" {
				skipped++
			}
			checked++
			if changed {
				hits++
			}
			if changed != listed[tag][p] {
				t.Fatalf("tag %q, note %s: rename_tag changes it = %v, the index lists it = %v\n%.300q", tag, p, changed, listed[tag][p], content)
			}
		}
	}
	if hits < 300 || skipped < 300 {
		t.Errorf("the differential is too weak: %d of %d pairs hit, %d refused", hits, checked, skipped)
	}
	// Filter.Tags and NotesByTag follow the same rule.
	for _, tag := range tagUniverse {
		if markdown.IsPureNumberTag(tag) {
			continue // refused by the filter, see TestTagFilterRefusesPureNumber
		}
		scope := sc(t, index.Filter{Tags: []string{tag}})
		got, total := ix.ListNotes(scope, false, 0, 10_000)
		want := ix.NotesByTag(tag)
		if fmt.Sprint(got) != fmt.Sprint(want) || total != len(want) {
			t.Errorf("Filter.Tags %q lists %d notes, NotesByTag %d", tag, total, len(want))
		}
	}
}

// A tags filter value that is only digits can never match (it is not a tag),
// so it is refused with a message, not turned into an empty answer.
func TestTagFilterRefusesPureNumber(t *testing.T) {
	for _, tag := range []string{"1984", "#2024", "12/", "\u0661\u0662"} {
		_, err := index.Filter{Tags: []string{"a", tag}}.Normalize()
		if err == nil || strings.Contains(err.Error(), tag) || !strings.Contains(err.Error(), "digit") {
			t.Errorf("tag %q: error %v", tag, err)
		}
	}
	for _, tag := range []string{"y1984", "1984_", "2024/q1", "a1"} {
		if _, err := (index.Filter{Tags: []string{tag}}).Normalize(); err != nil {
			t.Errorf("tag %q: %v", tag, err)
		}
	}
}
