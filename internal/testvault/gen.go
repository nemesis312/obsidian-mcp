// Package testvault generates deterministic synthetic vaults for tests and
// benchmarks: a large, realistic, bilingual vault (Generate) and a vault of
// hostile inputs (Adversarial). It is test support: no package outside tests
// and benchmarks imports it.
package testvault

import (
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// Options configures Generate.
type Options struct {
	// Notes is the number of notes. Folders is the number of top-level
	// folders they are spread over (at least 1). Seed makes the vault
	// reproducible: the same Options always write the same bytes.
	Notes, Folders int
	Seed           uint64
	// Linked false writes plain prose only: no links, no frontmatter, no
	// inline tags, no code fences and no attachments.
	Linked bool
}

// Stats describes what Generate wrote.
type Stats struct {
	// Notes is the number of notes written. Links counts every link
	// occurrence (body wikilinks, embeds, markdown links and links inside
	// relations; links inside code fences are not counted). Ghosts is the
	// number of distinct unresolved targets that are linked.
	Notes, Links, Ghosts int
	// Bytes is the total size of the notes (attachments excluded).
	Bytes int64
	// Hubs holds the vault-relative, slash-separated paths of the notes with
	// 500 or more distinct linking notes, most linked first.
	Hubs []string
	// Inbound[i] is the number of distinct notes that link note number i
	// (the number in its file name), not counting attachments or ghosts.
	Inbound []int

	// Counts of notes (not occurrences) with each feature, except where
	// named otherwise.
	Frontmatter     int // any frontmatter: the full and the light kind
	FullFrontmatter int // title, project, type, status, created, updated, tags
	Relations       int // typed relations (a subset of FullFrontmatter)
	Aliases         int // frontmatter aliases
	InlineTags      int // inline #tags in the body
	CodeFences      int // a fenced block holding link-like and tag-like text
	Nested          int // notes in a second-level folder (folderNN/subN/)
	Orphans         int // notes with no outgoing links that nothing links
	// Occurrences among Links.
	MarkdownLinks int // [text](note.md)
	HeadingLinks  int // [[note#Heading]]
}

// The shape (measured at 10,000 notes, 100 folders, seed 7; see
// TestGenerateShape, which asserts the ranges). It is a stress shape, not a
// model of any real vault: heavier tails and more hubs than most vaults.
//
//   - Text: about 2.8 M tokens in 19.7 MB; about 30,000 distinct words (50,000
//     distinct tokens once note names and numbers count). The top term is
//     8.4% of all tokens and the top ten 26.5% (stopwords of both languages
//     lead). The head vocabulary (about 380
//     English and Spanish words) is 70% of draws, a mid band of 2,000
//     generated terms is 22% (about 300 occurrences each) and the other
//     8% is a long tail of rare terms.
//   - Frontmatter: 12% of notes have full frontmatter, as the plan says, and
//     a further 28% have a light one (project, type, status), so 40% carry a
//     project and a type: about 200 notes per project. A full one adds
//     title, created and updated (created never after updated, over two
//     years), 1-4 tags, aliases (about 5% of all notes) and, for a quarter
//     of them, typed relations (3% of all notes).
//   - Links: 3-10 per note. 2% go to one of 300 missing names, 1% to one of
//     50 attachments. Of the rest, 5% are markdown links, 5% have a
//     #heading and 12% an alias (3,100 markdown and 3,200 heading links in
//     64,000). Targets: 5% to 8 hubs (over 500 backlinks
//     for the first two: 947 and 521), 15% to N/50 mid hubs (about 70 notes
//     with 50-499 backlinks, the 100th note has 42), 25% to a
//     note of the same folder, 10% to a note of the same project, 30% by
//     preferential attachment and 15% uniform. Folder and project
//     locality give a folder-scoped graph local edges. About 2% of the notes
//     are isolated: they have no links and nothing links them (orphans).
//   - Measured counts at 10,000 notes: 4,020 with frontmatter, 1,180 full,
//     280 with relations, 470 with aliases, 2,000 with inline tags, 480 with
//     a fence, 2,500 nested, 201 orphans.
//   - Inline tags in 20% of notes, drawn from the same Zipf pool of 200 tags
//     as the frontmatter, some nested (area01/topic010) and some accented;
//     a fenced code block in 5% of notes; folders f with f%4 == 0 hold
//     their notes in three sub-folders.
const (
	hubBacklinks    = 500
	ghostPool       = 300
	attachmentCount = 50
	distinctTerms   = 30000
	midTerms        = 2000
	projectCount    = 20
	tagCount        = 200
	hubCount        = 8
	fullFMRate      = 0.12
	lightFMRate     = 0.28
	relRate         = 0.25 // of the full frontmatter notes
	aliasRate       = 0.40 // of the full frontmatter notes
	inlineTagRate   = 0.20
	fenceRate       = 0.05
	isolatedRate    = 0.02
	headWordPct     = 70 // percent of word draws from the head vocabulary
	midWordPct      = 22 // percent from the mid band; the rest is rare
)

var (
	projectNames = [projectCount]string{
		"atlas", "boreal", "cobalt", "delta", "ember", "fjord", "granite", "harbor", "iris", "juniper",
		"kestrel", "lumen", "meridian", "nimbus", "orchid", "prisma", "quartz", "raven", "solstice", "tundra",
	}
	typeNames   = [...]string{"decision", "meeting", "reference", "project", "journal", "idea"}
	statusNames = [...]string{"draft", "active", "done", "archived"}
	relNames    = [...]string{"supersedes", "depends_on", "related", "derived_from"}
	syllables   = [...]string{
		"ba", "ko", "ri", "tu", "ne", "so", "la", "mi", "ve", "do", "pa", "gi", "xe", "zu", "fo", "hy",
		"qua", "bre", "tro", "sli", "cra", "plo", "gru", "sne",
	}
)

// Generate writes a deterministic vault under root and returns what it
// wrote. Notes are named note00000.md... and live in folder00... (some in
// folderNN/subN). The shape is described above. Seeds 1 (benchmarks) and
// 7 (shape test) are the ones measured.
func Generate(tb testing.TB, root string, o Options) Stats {
	tb.Helper()
	if o.Folders < 1 {
		o.Folders = 1
	}
	n := o.Notes
	rng := rand.New(rand.NewPCG(o.Seed, 0x9e3779b97f4a7c15))
	vocab := newVocab()
	words := newZipf(len(vocab), 0.95)
	tags := newZipf(tagCount, 1.1)
	rareN := max(1, distinctTerms-len(vocab)-midTerms)

	// word draws one term of the three-band distribution.
	word := func() string {
		switch r := rng.IntN(100); {
		case r < headWordPct:
			return vocab[words.draw(rng)]
		case r < headWordPct+midWordPct:
			return rareTerm(rng.IntN(midTerms))
		default:
			u := rng.Float64()
			return rareTerm(midTerms + int(float64(rareN)*u*u))
		}
	}
	headWord := func() string { return vocab[words.draw(rng)] }

	st := Stats{Inbound: make([]int, n)}
	if o.Linked && n > 0 {
		dir := filepath.Join(root, "attachments")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			tb.Fatal(err)
		}
		for a := 0; a < attachmentCount; a++ {
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("img%03d.png", a)), []byte{0x89, 'P', 'N', 'G', byte(a)}, 0o644); err != nil {
				tb.Fatal(err)
			}
		}
	}
	made := map[string]bool{}
	mkdir := func(rel string) {
		if made[rel] {
			return
		}
		made[rel] = true
		if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(rel)), 0o755); err != nil {
			tb.Fatal(err)
		}
	}

	// Per-vault structure, drawn before any note so it does not depend on
	// note content: isolated notes, the project of each note, and the hub
	// and mid-hub sets.
	iso := make([]bool, n)
	projOf := make([]uint8, n)
	byProject := make([][]int32, projectCount)
	for i := 0; i < n; i++ {
		iso[i] = o.Linked && rng.Float64() < isolatedRate
		if rng.Float64() < 0.6 {
			projOf[i] = uint8((i % o.Folders) % projectCount)
		} else {
			projOf[i] = uint8(rng.IntN(projectCount))
		}
		if !iso[i] {
			byProject[projOf[i]] = append(byProject[projOf[i]], int32(i))
		}
	}
	var heavy []int
	for _, i := range rng.Perm(n) {
		if !iso[i] {
			heavy = append(heavy, i)
		}
	}
	nh := min(hubCount, len(heavy))
	hubs := heavy[:nh]
	nm := min(n/50, len(heavy)-nh)
	mids := heavy[nh : nh+nm]
	hubRank := newZipf(max(nh, 1), 0.8)
	midRank := newZipf(max(nm, 1), 0.5)

	// pool holds one entry per note, then one per preferentially or
	// uniformly chosen target: drawing from it picks a note with probability
	// proportional to 1 + its in-links.
	pool := make([]int32, n, n*8)
	for i := range pool {
		pool[i] = int32(i)
	}
	lastFrom := make([]int32, n) // dedupes backlink counting per source
	for i := range lastFrom {
		lastFrom[i] = -1
	}
	ghostSeen := make(map[int]struct{})

	// pickNote returns a link target for note from, or -1 when every other
	// note is isolated.
	pickNote := func(from int) int {
		for try := 0; try < 8; try++ {
			var t int
			pooled := false
			switch r := rng.Float64(); {
			case r < 0.05 && nh > 0:
				t = hubs[hubRank.draw(rng)]
			case r < 0.20 && nm > 0:
				t = mids[midRank.draw(rng)]
			case r < 0.45:
				g := from % o.Folders
				cnt := (n - g + o.Folders - 1) / o.Folders
				t = g + o.Folders*rng.IntN(cnt)
				pooled = true
			case r < 0.55:
				if l := byProject[projOf[from]]; len(l) > 0 {
					t = int(l[rng.IntN(len(l))])
				} else {
					t = rng.IntN(n)
				}
				pooled = true
			case r < 0.85:
				t = int(pool[rng.IntN(len(pool))])
				pooled = true
			default:
				t = rng.IntN(n)
				pooled = true
			}
			if t != from && !iso[t] {
				if pooled {
					pool = append(pool, int32(t))
				}
				return t
			}
		}
		for k := 1; k < n; k++ {
			if t := (from + k) % n; !iso[t] {
				return t
			}
		}
		return -1
	}
	// link returns one link for note from, in a random syntax.
	link := func(from int) string {
		r := rng.Float64()
		st.Links++
		switch {
		case r < 0.02:
			g := rng.IntN(ghostPool)
			ghostSeen[g] = struct{}{}
			return fmt.Sprintf("[[ghost%03d]]", g)
		case r < 0.03:
			return fmt.Sprintf("![[img%03d.png]]", rng.IntN(attachmentCount))
		}
		t := pickNote(from)
		if t < 0 {
			st.Links--
			return ""
		}
		if lastFrom[t] != int32(from) {
			lastFrom[t] = int32(from)
			st.Inbound[t]++
		}
		switch f := rng.IntN(100); {
		case f < 5:
			st.MarkdownLinks++
			target := noteName(t) + ".md"
			if f%2 == 1 {
				target = relPath(t, o.Folders)
			}
			return fmt.Sprintf("[%s](%s)", headWord(), target)
		case f < 10:
			st.HeadingLinks++
			return fmt.Sprintf("[[%s#%s]]", noteName(t), capitalize(headWord()))
		case f < 22:
			return fmt.Sprintf("[[%s|%s]]", noteName(t), headWord())
		}
		return "[[" + noteName(t) + "]]"
	}

	var sb strings.Builder
	for i := 0; i < n; i++ {
		sb.Reset()
		kind := 0 // 0 none, 1 light, 2 full
		if o.Linked {
			switch r := rng.Float64(); {
			case r < fullFMRate:
				kind = 2
			case r < fullFMRate+lightFMRate:
				kind = 1
			}
		}
		if kind > 0 {
			st.Frontmatter++
			rel := kind == 2 && !iso[i] && rng.Float64() < relRate
			alias := kind == 2 && rng.Float64() < aliasRate
			if kind == 2 {
				st.FullFrontmatter++
			}
			if rel {
				st.Relations++
			}
			if alias {
				st.Aliases++
			}
			writeFrontmatter(&sb, rng, headWord, tags, i, projOf[i], kind == 2, alias, rel, link)
		}
		fmt.Fprintf(&sb, "# Note %d %s\n\n", i, headWord())
		size := 500 + rng.IntN(2501)
		linkCount := 0
		if o.Linked && !iso[i] {
			linkCount = 3 + rng.IntN(8)
		}
		body := genBody(rng, word, headWord, size-sb.Len())
		writeWithLinks(&sb, rng, body, linkCount, func() string { return link(i) })
		if o.Linked && rng.Float64() < inlineTagRate {
			st.InlineTags++
			sb.WriteString("\n")
			for k := 1 + rng.IntN(3); k > 0; k-- {
				sb.WriteString("#" + tagName(tags.draw(rng)) + " ")
			}
			sb.WriteString("\n")
		}
		if o.Linked && rng.Float64() < fenceRate {
			st.CodeFences++
			sb.WriteString("\n```text\nexample: [[fenced-example]] #fenced-tag [x](fenced-example.md)\n```\n")
		}

		rel := relPath(i, o.Folders)
		if strings.Count(rel, "/") == 2 {
			st.Nested++
		}
		mkdir(path.Dir(rel))
		content := sb.String()
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(rel)), []byte(content), 0o644); err != nil {
			tb.Fatal(err)
		}
		st.Notes++
		st.Bytes += int64(len(content))
	}
	st.Ghosts = len(ghostSeen)
	for i, c := range st.Inbound {
		if c >= hubBacklinks {
			st.Hubs = append(st.Hubs, relPath(i, o.Folders))
		}
	}
	sort.SliceStable(st.Hubs, func(a, b int) bool {
		na, nb := st.Inbound[noteIndex(st.Hubs[a])], st.Inbound[noteIndex(st.Hubs[b])]
		if na != nb {
			return na > nb
		}
		return st.Hubs[a] < st.Hubs[b]
	})
	if o.Linked {
		for i := range iso {
			if iso[i] {
				st.Orphans++
			}
		}
	}
	return st
}

func folderName(f int) string { return fmt.Sprintf("folder%02d", f) }
func noteName(i int) string   { return fmt.Sprintf("note%05d", i) }

// relPath is the vault-relative path of note i. Folders whose number is a
// multiple of 4 spread their notes over three sub-folders.
func relPath(i, folders int) string {
	f := i % folders
	if f%4 == 0 {
		return path.Join(folderName(f), fmt.Sprintf("sub%d", (i/folders)%3), noteName(i)+".md")
	}
	return path.Join(folderName(f), noteName(i)+".md")
}

// noteIndex parses the note number back out of a path made by relPath.
func noteIndex(p string) int {
	var n int
	base := strings.TrimSuffix(path.Base(p), ".md")
	if _, err := fmt.Sscanf(strings.TrimPrefix(base, "note"), "%d", &n); err != nil {
		return 0
	}
	return n
}

// tagName spells tag number t of the pool: one in ten is nested
// (area03/topic030), one in ten has accents (an o-acute, like acci\u00f3n031), the rest are plain
// (topic032). The same pool serves frontmatter and inline tags.
func tagName(t int) string {
	switch t % 10 {
	case 0:
		return fmt.Sprintf("area%02d/topic%03d", t/10, t)
	case 1:
		return fmt.Sprintf("acci\u00f3n%03d", t)
	}
	return fmt.Sprintf("topic%03d", t)
}

func writeFrontmatter(sb *strings.Builder, rng *rand.Rand, headWord func() string, tags *zipf, i int, proj uint8, full, alias, rel bool, link func(int) string) {
	sb.WriteString("---\n")
	if full {
		fmt.Fprintf(sb, "title: %s %s %d\n", capitalize(headWord()), headWord(), i)
		if alias {
			fmt.Fprintf(sb, "aliases: [Aka %s %d]\n", capitalize(headWord()), i)
		}
	}
	fmt.Fprintf(sb, "project: %s\n", projectNames[proj])
	fmt.Fprintf(sb, "type: %s\n", typeNames[rng.IntN(len(typeNames))])
	fmt.Fprintf(sb, "status: %s\n", statusNames[rng.IntN(len(statusNames))])
	if full {
		// updated spreads over two years from 2024-12-01; created is on
		// or before it, up to a year earlier (never before 2024-12-01).
		day := rng.IntN(730)
		cday := day - min(day, rng.IntN(365))
		y, m, d := civil(cday)
		fmt.Fprintf(sb, "created: %04d-%02d-%02d\n", y, m, d)
		y, m, d = civil(day)
		fmt.Fprintf(sb, "updated: %04d-%02d-%02d\n", y, m, d)
		k := 1 + rng.IntN(4)
		seen := make(map[int]struct{}, k)
		var tl []string
		for len(tl) < k {
			t := tags.draw(rng)
			if _, dup := seen[t]; dup {
				continue
			}
			seen[t] = struct{}{}
			tl = append(tl, tagName(t))
		}
		fmt.Fprintf(sb, "tags: [%s]\n", strings.Join(tl, ", "))
	}
	if rel {
		sb.WriteString("relations:\n")
		a := relNames[rng.IntN(len(relNames))]
		fmt.Fprintf(sb, "  %s: \"%s\"\n", a, link(i))
		b := relNames[rng.IntN(len(relNames))]
		for b == a {
			b = relNames[rng.IntN(len(relNames))]
		}
		fmt.Fprintf(sb, "  %s:\n    - \"%s\"\n    - \"%s\"\n", b, link(i), link(i))
	}
	sb.WriteString("---\n\n")
}

// civil converts a day offset from 2024-12-01 into a year, month and day.
func civil(off int) (y, m, d int) {
	y, m, d = 2024, 12, 1
	dim := func(y, m int) int {
		switch m {
		case 2:
			if y%4 == 0 && (y%100 != 0 || y%400 == 0) {
				return 29
			}
			return 28
		case 4, 6, 9, 11:
			return 30
		}
		return 31
	}
	for ; off > 0; off-- {
		d++
		if d > dim(y, m) {
			d = 1
			m++
			if m > 12 {
				m = 1
				y++
			}
		}
	}
	return y, m, d
}

// genBody returns sentences of prose totalling about size bytes.
func genBody(rng *rand.Rand, word, headWord func() string, size int) []string {
	var out []string
	var sb strings.Builder
	total := 0
	for total < size {
		sb.Reset()
		if rng.IntN(12) == 0 {
			sb.WriteString("\n## ")
			sb.WriteString(capitalize(headWord()))
			sb.WriteByte(' ')
			sb.WriteString(headWord())
			sb.WriteString("\n\n")
		}
		k := 6 + rng.IntN(9)
		for w := 0; w < k; w++ {
			t := word()
			if w == 0 {
				t = capitalize(t)
			} else {
				sb.WriteByte(' ')
			}
			sb.WriteString(t)
		}
		sb.WriteByte('.')
		if rng.IntN(4) == 0 {
			sb.WriteString("\n\n")
		} else {
			sb.WriteByte(' ')
		}
		s := sb.String()
		out = append(out, s)
		total += len(s)
	}
	return out
}

// writeWithLinks writes sentences, inserting n link sentences at random
// positions.
func writeWithLinks(sb *strings.Builder, rng *rand.Rand, body []string, n int, link func() string) {
	at := make([]int, n)
	for k := range at {
		at[k] = rng.IntN(len(body) + 1)
	}
	sort.Ints(at)
	k := 0
	for i := 0; i <= len(body); i++ {
		for ; k < n && at[k] == i; k++ {
			l := link()
			if l == "" {
				continue
			}
			switch rng.IntN(3) {
			case 0:
				sb.WriteString("See " + l + ". ")
			case 1:
				sb.WriteString("Related: " + l + ". ")
			default:
				sb.WriteString("Ver " + l + " para m\u00e1s contexto. ")
			}
		}
		if i < len(body) {
			sb.WriteString(body[i])
		}
	}
	sb.WriteByte('\n')
}

// rareTerm returns a unique pronounceable ASCII term for id: syllables in
// base len(syllables), at least four syllables long.
func rareTerm(id int) string {
	var sb strings.Builder
	n := id + len(syllables)*len(syllables)*len(syllables)
	for n > 0 {
		sb.WriteString(syllables[n%len(syllables)])
		n /= len(syllables)
	}
	return sb.String()
}

func capitalize(s string) string {
	if s == "" || s[0] < 'a' || s[0] > 'z' {
		return s
	}
	return string(s[0]-32) + s[1:]
}

// zipf draws ranks in [0, n) with probability proportional to 1/(rank+1)^s.
type zipf struct{ cdf []float64 }

func newZipf(n int, s float64) *zipf {
	z := &zipf{cdf: make([]float64, n)}
	sum := 0.0
	for i := range z.cdf {
		sum += 1 / math.Pow(float64(i+1), s)
		z.cdf[i] = sum
	}
	for i := range z.cdf {
		z.cdf[i] /= sum
	}
	return z
}

func (z *zipf) draw(rng *rand.Rand) int {
	i := sort.SearchFloat64s(z.cdf, rng.Float64())
	if i >= len(z.cdf) {
		i = len(z.cdf) - 1
	}
	return i
}
