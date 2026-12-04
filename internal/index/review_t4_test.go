package index_test

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
	"github.com/nemesis312/obsidian-mcp/v2/internal/memory"
)

// A human Zettelkasten note can carry an "id" of its own. ByIDMemory never
// returns it; ByIDAny and ByID do, so a save can refuse it by name.
func TestByIDMemoryLeavesHumanNotesOut(t *testing.T) {
	ix := build(t, newFake(map[string]string{
		"zk/202612011200.md": "---\nid: 202612011200\ntitle: A thought\n---\nbody\n",
		"zk/withproj.md":     "---\nid: 202612011200\nproject: p\n---\nproject only: not a memory\n",
		"memory/p/x.md":      "---\nid: 202612011200\nproject: p\ntype: decision\n---\nmemory\n",
		"memory/p/y.md":      "---\nid: other\nproject: p\ntype: decision\n---\nmemory\n",
	}))
	any := []string{"memory/p/x.md", "zk/202612011200.md", "zk/withproj.md"}
	if got := ix.ByIDAny("202612011200"); !reflect.DeepEqual(got, any) {
		t.Errorf("ByIDAny = %v, want %v", got, any)
	}
	if got := ix.ByID("202612011200"); !reflect.DeepEqual(got, any) {
		t.Errorf("ByID = %v, want every note with the id, %v", got, any)
	}
	if got, want := ix.ByIDMemory("202612011200"), []string{"memory/p/x.md"}; !reflect.DeepEqual(got, want) {
		t.Errorf("ByIDMemory = %v, want %v", got, want)
	}
	if got := ix.ByIDMemory("OTHER"); !reflect.DeepEqual(got, []string{"memory/p/y.md"}) {
		t.Errorf("ByIDMemory is case-insensitive: got %v", got)
	}

	only := build(t, newFake(map[string]string{"zk/n.md": "---\nid: z1\n---\nbody\n"}))
	if got := only.ByIDMemory("z1"); len(got) != 0 {
		t.Errorf("ByIDMemory adopted a human note: %v", got)
	}
	if got := only.ByIDAny("z1"); !reflect.DeepEqual(got, []string{"zk/n.md"}) {
		t.Errorf("ByIDAny = %v, want the human note so the caller can refuse it", got)
	}
}

// An id, a title and the other text fields are what the YAML source writes,
// not what YAML turns an unquoted scalar into.
func TestFrontmatterScalarsAreReadAsWritten(t *testing.T) {
	cases := []struct{ raw, want string }{
		{"2026-12-01", "2026-12-01"},
		{"007", "007"},
		{"1e3", "1e3"},
		{"0x1F", "0x1F"},
		{"0o17", "0o17"},
		{"1_000", "1_000"},
		{"1.50", "1.50"},
		{".5", ".5"},
		{"12345678901234567890123", "12345678901234567890123"},
		{"202612011200", "202612011200"},
		{"2026-12-01T10:00:00Z", "2026-12-01T10:00:00Z"},
		{"2026-12-01 10:00:00", "2026-12-01 10:00:00"},
		{"yes", "yes"},
		{"true", "true"},
		{`"2026-12-01"`, "2026-12-01"},
		{`'007'`, "007"},
		{`"a  b"`, "a b"},
		{"plain text", "plain text"},
		{"*alias", ""}, // an alias to nothing is invalid YAML: no frontmatter at all
		{"~", ""},
		{"null", ""},
		{"[a, b]", ""},
		{"{a: b}", ""},
	}
	for _, c := range cases {
		for _, key := range []string{"id", "title", "project", "type", "status", "outcome"} {
			doc := "---\n" + key + ": " + c.raw + "\n---\nbody\n"
			ix := build(t, newFake(map[string]string{"n.md": doc}))
			m, _, ok := ix.NoteMeta("n.md")
			if !ok {
				t.Fatalf("%s: %q: note not indexed", key, c.raw)
			}
			got := map[string]string{"id": m.ID, "title": m.Title, "project": m.Project, "type": m.Type, "status": m.Status, "outcome": m.Outcome}[key]
			want := c.want
			if key == "title" && want == "" {
				want = "n" // the file name
			}
			if got != want {
				t.Errorf("%s: %s read as %q, want %q", key, c.raw, got, want)
			}
		}
	}
	// A lookup by the id as written finds the note.
	ix := build(t, newFake(map[string]string{"n.md": "---\nid: 2026-12-01\nproject: p\ntype: t\n---\nb\n", "m.md": "---\nid: 007\nproject: p\ntype: t\n---\nb\n"}))
	if got := ix.ByIDMemory("2026-12-01"); !reflect.DeepEqual(got, []string{"n.md"}) {
		t.Errorf("ByIDMemory(2026-12-01) = %v", got)
	}
	if got := ix.ByIDMemory("007"); !reflect.DeepEqual(got, []string{"m.md"}) {
		t.Errorf("ByIDMemory(007) = %v", got)
	}
	if got := ix.ByIDAny("7"); len(got) != 0 {
		t.Errorf("007 must not match 7: %v", got)
	}
}

// A file an ambiguous link may mean counts as linked from outside the folder.
func TestLinkedFromOutsideCountsEveryAmbiguousCandidate(t *testing.T) {
	ix := build(t, newFake(map[string]string{
		"wiki/amb.md":  "![[a.pdf]]\n",                  // a.pdf is in raw/ and img/
		"wiki/note.md": "[[dup]]\n",                     // dup.md is in raw/ and wiki2/
		"wiki/sure.md": "![[raw/only.pdf]]\n",           // not ambiguous
		"raw/dup.md":   "raw copy\n",                    // read-only folder
		"wiki2/dup.md": "other copy\n",                  //
		"raw/self.md":  "[[self]] ![[raw/inner.pdf]]\n", // links from inside only
	}, "raw/a.pdf", "img/a.pdf", "raw/only.pdf", "raw/unlinked.pdf", "raw/inner.pdf"))
	ro := []string{"raw"}
	for _, p := range []string{"raw/a.pdf", "img/a.pdf", "raw/only.pdf", "raw/dup.md", "wiki2/dup.md"} {
		if !ix.LinkedFromOutside(p, ro) {
			t.Errorf("%s: not linked from outside raw, but a note outside links it (maybe)", p)
		}
	}
	for _, p := range []string{"raw/unlinked.pdf", "raw/inner.pdf", "raw/self.md"} {
		if ix.LinkedFromOutside(p, ro) {
			t.Errorf("%s: linked from outside raw, but nothing outside links it", p)
		}
	}
	// The graph keeps its meaning: one edge, to the tie-break winner.
	edges, err := ix.Outgoing("wiki/amb.md")
	if err != nil || len(edges) != 1 || !edges[0].Ambiguous {
		t.Fatalf("Outgoing(wiki/amb.md) = %v, %v", edges, err)
	}
	loser := "raw/dup.md"
	if e, _ := ix.Outgoing("wiki/note.md"); len(e) == 1 && e[0].To == loser {
		loser = "wiki2/dup.md"
	}
	if back, _ := ix.Backlinks(loser); len(back) != 0 {
		t.Errorf("Backlinks(%s) = %v: an ambiguous candidate that lost is not a graph edge", loser, back)
	}
}

// The corrupting texts of internal/memory and of the index agree: what memory
// writes is what the index reads, and a lookup with the raw text finds it.
func TestIndexCleaningAgreesWithMemory(t *testing.T) {
	texts := map[string]string{
		"soft hyphen":   "soft\u00adhyphen",
		"zero width":    "ze\u200bro\u200dwidth",
		"word joiner":   "word\u2060joiner",
		"bom":           "\ufeffbom",
		"arabic mark":   "ara\u061cbic",
		"arabic number": "num\u0600ber",
		"mongolian":     "mon\u180egolian",
		"tag char":      "tag\U000E0041char",
		"bidi":          "bi\u202edi",
		"nbsp and runs": "  a \u00a0\t b\u2028c  ",
		"control":       "ctl\x01\x7fend",
		"title 299":     strings.Repeat("a", 299),
		"title 300":     strings.Repeat("b", 300),
		"title 301":     strings.Repeat("c", 301),
		"multibyte cut": strings.Repeat("é", 151), // 302 bytes: cut on a rune
		"project 200":   strings.Repeat("d", 200),
		"project 201":   strings.Repeat("e", 201),
		"hyphens deep":  strings.Repeat("x\u00ad", 200),
	}
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	for name, s := range texts {
		t.Run(name, func(t *testing.T) {
			save := memory.Save{Project: s + "p", Title: s + "t", Type: "decision", Outcome: "corrected", Correction: "use x", Content: "body"}
			path, content, err := memory.PlanCreate(save, now)
			if err != nil {
				t.Skipf("memory refuses it: %v", err) // nothing to agree on
			}
			fm, _, err := markdown.ParseFrontmatter(content)
			if err != nil || fm == nil {
				t.Fatalf("memory wrote bad frontmatter: %v", err)
			}
			wantProject, _ := fm.Data["project"].(string)
			wantTitle, _ := fm.Data["title"].(string)
			wantID, _ := fm.Data["id"].(string)

			ix := build(t, newFake(map[string]string{path: content}))
			m, _, ok := ix.NoteMeta(path)
			if !ok {
				t.Fatal("note not indexed")
			}
			if m.Project != wantProject || m.Title != wantTitle || m.ID != wantID {
				t.Errorf("index read project %q title %q id %q; memory wrote %q, %q, %q", m.Project, m.Title, m.ID, wantProject, wantTitle, wantID)
			}
			// The same raw text the caller sent finds it.
			id, err := memory.ResolveID(memory.Save{Project: save.Project, Title: save.Title})
			if err != nil {
				t.Fatal(err)
			}
			if got := ix.ByIDMemory(id); !reflect.DeepEqual(got, []string{path}) {
				t.Errorf("ByIDMemory(%q) = %v, want %s", id, got, path)
			}
			if _, total := ix.Lessons(save.Project, 5); total != 1 {
				t.Errorf("Lessons with the raw project text: total %d, want 1", total)
			}
		})
	}

	// Without an id the triple is the identity: memory's cleaned title and
	// project, looked up with the raw text.
	for name, s := range texts {
		_, content, err := memory.PlanCreate(memory.Save{Project: s + "p", Title: s + "t", Type: "decision"}, now)
		if err != nil {
			continue
		}
		fm, _, err := markdown.ParseFrontmatter(content)
		if err != nil || fm == nil {
			t.Fatalf("%s: bad frontmatter: %v", name, err)
		}
		cleanProject, _ := fm.Data["project"].(string)
		cleanTitle, _ := fm.Data["title"].(string)
		doc := fmt.Sprintf("---\nproject: %q\ntype: decision\ntitle: %q\n---\nb\n", cleanProject, cleanTitle)
		ix := build(t, newFake(map[string]string{"n.md": doc}))
		if got := ix.ByTriple(s+"p", "decision", s+"t"); !reflect.DeepEqual(got, []string{"n.md"}) {
			t.Errorf("%s: ByTriple with the raw text = %v", name, got)
		}
	}
}
