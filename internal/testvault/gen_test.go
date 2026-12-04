package testvault_test

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"github.com/nemesis312/obsidian-mcp/v2/internal/testvault"
)

// treeHash hashes the sorted, slash-separated relative path and the content
// of every file under root.
func treeHash(t *testing.T, root string) string {
	t.Helper()
	var rels []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rels = append(rels, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(rels)
	h := sha256.New()
	for _, rel := range rels {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		h.Write([]byte(rel + "\x00"))
		h.Write(data)
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// goldenTree is the hash of Generate(300 notes, 7 folders, seed 42, linked).
// A change to the vocabulary, the layout or the draw order changes it on
// purpose: update it together with the benchmark baselines that depend on
// the generator. A platform that gives another value has a determinism bug.
const goldenTree = "b7f22c4dd36c44a17098e5d3044522101fb858b96d9f2fdf6c737a4798a37f98"

func TestGenerateDeterministic(t *testing.T) {
	o := testvault.Options{Notes: 300, Folders: 7, Seed: 42, Linked: true}
	a, b := t.TempDir(), t.TempDir()
	sa := testvault.Generate(t, a, o)
	sb := testvault.Generate(t, b, o)
	ha, hb := treeHash(t, a), treeHash(t, b)
	if ha != hb {
		t.Fatalf("same options gave different trees: %s vs %s", ha, hb)
	}
	if ha != goldenTree {
		t.Fatalf("tree hash = %s, want the golden %s", ha, goldenTree)
	}
	if sa.Notes != sb.Notes || sa.Links != sb.Links || sa.Ghosts != sb.Ghosts || sa.Bytes != sb.Bytes {
		t.Fatalf("stats differ: %+v vs %+v", sa, sb)
	}

	o.Seed = 43
	c := t.TempDir()
	testvault.Generate(t, c, o)
	if treeHash(t, a) == treeHash(t, c) {
		t.Fatal("a different seed produced the same tree")
	}
}

func TestGenerateUnlinked(t *testing.T) {
	root := t.TempDir()
	st := testvault.Generate(t, root, testvault.Options{Notes: 100, Folders: 5, Seed: 1})
	if st.Notes != 100 || st.Links != 0 || st.Ghosts != 0 || len(st.Hubs) != 0 {
		t.Fatalf("stats = %+v, want 100 notes and no links", st)
	}
	n := 0
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		n++
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		s := string(data)
		if strings.Contains(s, "[[") || strings.HasPrefix(s, "---") {
			t.Errorf("%s has a link or frontmatter", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if n != 100 {
		t.Fatalf("files = %d, want 100 (no attachments when unlinked)", n)
	}
}

func TestGenerateShape(t *testing.T) {
	if testing.Short() {
		t.Skip("generates 10,000 notes")
	}
	root := t.TempDir()
	st := testvault.Generate(t, root, testvault.Options{Notes: 10000, Folders: 100, Seed: 7, Linked: true})
	t.Logf("%+v", struct{ Notes, Links, Ghosts, Hubs, Frontmatter, Full, Relations, Aliases, InlineTags, Fences, Nested, Orphans, MD, HL int }{
		st.Notes, st.Links, st.Ghosts, len(st.Hubs), st.Frontmatter, st.FullFrontmatter, st.Relations, st.Aliases,
		st.InlineTags, st.CodeFences, st.Nested, st.Orphans, st.MarkdownLinks, st.HeadingLinks})
	if st.Notes != 10000 || len(st.Inbound) != 10000 {
		t.Fatalf("Notes = %d, Inbound = %d", st.Notes, len(st.Inbound))
	}
	if len(st.Hubs) == 0 {
		t.Fatal("no hub with 500 or more backlinks")
	}
	for _, h := range st.Hubs {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(h))); err != nil {
			t.Errorf("hub %s: %v", h, err)
		}
	}
	if st.Ghosts < 200 || st.Ghosts > 300 || st.Links < 50000 {
		t.Errorf("Links = %d, Ghosts = %d", st.Links, st.Ghosts)
	}

	var bytes int64
	var fm, full, rel, alias, inline, fence, nested, createdBad int
	perProject := map[string]int{}
	terms := map[string]int{}
	tokens := 0
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".md") {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		bytes += int64(len(data))
		s := string(data)
		if r, _ := filepath.Rel(root, p); strings.Count(filepath.ToSlash(r), "/") == 2 {
			nested++
		}
		if strings.HasPrefix(s, "---\n") {
			fm++
			end := strings.Index(s[4:], "\n---\n")
			head := s[4 : 4+end]
			if strings.HasPrefix(head, "title: ") || strings.Contains(head, "\ntitle: ") {
				full++
			}
			var created, updated string
			for _, line := range strings.Split(head, "\n") {
				if v, ok := strings.CutPrefix(line, "project: "); ok {
					perProject[v]++
				}
				if v, ok := strings.CutPrefix(line, "created: "); ok {
					created = v
				}
				if v, ok := strings.CutPrefix(line, "updated: "); ok {
					updated = v
				}
			}
			if created > updated { // ISO dates compare as strings
				createdBad++
			}
			if strings.Contains(head, "\nrelations:\n") {
				rel++
			}
			if strings.Contains(head, "\naliases: ") {
				alias++
			}
			s = s[4+end:]
		}
		if strings.Contains(s, "\n```text\n") {
			fence++
			if !strings.Contains(s, "[[fenced-example]]") {
				t.Errorf("%s: fence without its link-like text", p)
			}
		}
		if strings.Contains(s, "\n#topic") || strings.Contains(s, "\n#area") || strings.Contains(s, "\n#acci") {
			inline++
		}
		for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
			terms[w]++
			tokens++
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if bytes != st.Bytes {
		t.Errorf("Stats.Bytes = %d, files hold %d", st.Bytes, bytes)
	}
	pct := func(n int) float64 { return float64(n) / 100 } // of 10,000 notes
	between := func(name string, got, lo, hi float64) {
		t.Helper()
		if got < lo || got > hi {
			t.Errorf("%s = %.2f, want between %.1f and %.1f", name, got, lo, hi)
		}
	}
	between("full frontmatter %", pct(full), 10, 14)
	between("any frontmatter %", pct(fm), 37, 43)
	between("relations %", pct(rel), 2, 4)
	between("aliases %", pct(alias), 3.5, 6.5)
	between("inline tag notes %", pct(inline), 17, 23)
	between("fenced notes %", pct(fence), 4, 6)
	between("orphans %", pct(st.Orphans), 1, 3)
	between("markdown links % of links", 100*float64(st.MarkdownLinks)/float64(st.Links), 3.5, 6.5)
	between("heading links % of links", 100*float64(st.HeadingLinks)/float64(st.Links), 3.5, 6.5)
	if full != st.FullFrontmatter || fm != st.Frontmatter || rel != st.Relations || alias != st.Aliases || fence != st.CodeFences || nested != st.Nested {
		t.Errorf("Stats disagree with the files: files fm=%d full=%d rel=%d alias=%d fence=%d nested=%d; stats fm=%d full=%d rel=%d alias=%d fence=%d nested=%d", fm, full, rel, alias, fence, nested, st.Frontmatter, st.FullFrontmatter, st.Relations, st.Aliases, st.CodeFences, st.Nested)
	}
	if createdBad != 0 {
		t.Errorf("%d notes have created after updated", createdBad)
	}
	if nested == 0 {
		t.Error("no note in a second-level folder")
	}
	if len(perProject) < 20 {
		t.Errorf("distinct projects = %d, want 20", len(perProject))
	}
	for p, n := range perProject {
		if n < 100 {
			t.Errorf("project %s has %d notes, want at least 100", p, n)
		}
	}

	// Vocabulary: the top term must not dominate, and the long tail exists.
	top, topN := "", 0
	for w, n := range terms {
		if n > topN {
			top, topN = w, n
		}
	}
	between("top term share % ("+top+")", 100*float64(topN)/float64(tokens), 7, 9.5)
	if len(terms) < 25000 {
		t.Errorf("distinct tokens = %d, want at least 25,000", len(terms))
	}

	// Link shape: hubs, a tail of notes with 50 to 499 backlinks, and
	// nothing so dominant that most notes link it.
	tail, maxIn := 0, 0
	for _, c := range st.Inbound {
		if c >= 50 && c < hubMin {
			tail++
		}
		maxIn = max(maxIn, c)
	}
	if tail < 30 {
		t.Errorf("notes with 50-499 backlinks = %d, want at least 30", tail)
	}
	if maxIn > 2000 {
		t.Errorf("most linked note has %d backlinks, want at most 2000", maxIn)
	}
}

const hubMin = 500

func TestAdversarialWrites(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "vault")
	cases := testvault.Adversarial(t, root)
	if len(cases) < 15 {
		t.Fatalf("cases = %d, want at least 15", len(cases))
	}
	names := map[string]bool{}
	for _, c := range cases {
		if names[c.Name] || c.Name == "" || c.What == "" {
			t.Errorf("bad or duplicate case %+v", c)
		}
		names[c.Name] = true
		if filepath.IsAbs(c.Path) || strings.Contains(c.Path, `\`) || strings.Contains(c.Path, "..") {
			t.Errorf("case %s: path %q must be relative and slash-separated", c.Name, c.Path)
		}
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(c.Path))); err != nil {
			t.Errorf("case %s: %v", c.Name, err)
		}
	}

	minSize := map[string]int64{
		"big-distinct-note":         5 << 20,
		"long-token":                1 << 20,
		"combining-marks":           1_000_000,
		"many-headings":             500_000,
		"long-paragraph":            900_000,
		"alternating-headings":      500_000,
		"many-links":                1_000_000,
		"many-tags":                 200_000,
		"frontmatter-tags":          100_000,
		"frontmatter-tags-over-cap": 256 << 10,
	}
	for _, c := range cases {
		want, ok := minSize[c.Name]
		if !ok {
			continue
		}
		fi, err := os.Stat(filepath.Join(root, filepath.FromSlash(c.Path)))
		if err != nil {
			t.Fatal(err)
		}
		if fi.Size() < want {
			t.Errorf("%s is %d bytes, want at least %d", c.Name, fi.Size(), want)
		}
		delete(minSize, c.Name)
	}
	for name := range minSize {
		t.Errorf("case %s is missing", name)
	}
	if fi, err := os.Stat(filepath.Join(root, "adv-fmtags", "fmtags.md")); err != nil || fi.Size() >= 256<<10 {
		t.Errorf("frontmatter-tags must stay under 256 KiB: %v, %v", fi, err)
	}

	// The NFD names must really be NFD, and exist as written.
	entries, err := os.ReadDir(filepath.Join(root, "adv-nfd"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("adv-nfd holds %d files, want 2", len(entries))
	}
	for _, e := range entries {
		if norm.NFC.IsNormalString(e.Name()) {
			t.Errorf("file name %q is already NFC", e.Name())
		}
	}
	for _, name := range []string{"Cafe\u0301.md", "An\u0303o.md"} {
		if _, err := os.Stat(filepath.Join(root, "adv-nfd", name)); err != nil {
			t.Errorf("%q: %v", name, err)
		}
	}

	// Nothing may be written beside root, and every file under it is a
	// regular file or a symlink created on purpose.
	beside, err := os.ReadDir(base)
	if err != nil {
		t.Fatal(err)
	}
	if len(beside) != 1 || beside[0].Name() != "vault" {
		t.Errorf("entries next to root = %v, want only vault", beside)
	}
	links := 0
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			links++
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if links > 1 {
		t.Errorf("symlinks = %d, want at most the one outside-link case", links)
	}
	if links == 1 && !names["symlink-outside"] {
		t.Error("a symlink exists but its case was not reported")
	}
}
