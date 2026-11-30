package index_test

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/internal/index"
	"github.com/nemesis312/obsidian-mcp/internal/links"
	"github.com/nemesis312/obsidian-mcp/internal/markdown"
	"github.com/nemesis312/obsidian-mcp/internal/testvault"
	"github.com/nemesis312/obsidian-mcp/internal/vault"
)

// buildRelvault copies testdata/relvault to a temp dir and builds an index
// over it.
func buildRelvault(t *testing.T) (*index.Index, string) {
	t.Helper()
	src := filepath.Join("testdata", "relvault")
	dst := t.TempDir()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
	if err != nil {
		t.Fatalf("copy relvault: %v", err)
	}
	v, err := vault.New(dst)
	if err != nil {
		t.Fatal(err)
	}
	ix, err := index.Build(v)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	return ix, dst
}

// typedOf returns "rel -> to" for every edge of path, sorted.
func edgeStrings(t *testing.T, ix *index.Index, path string) []string {
	t.Helper()
	out, err := ix.Outgoing(path)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range out {
		got = append(got, e.Rel+" -> "+e.To)
	}
	sort.Strings(got)
	return got
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestTypedEdgeResolves(t *testing.T) {
	ix, _ := buildRelvault(t)

	tests := []struct {
		note string
		want []string
	}{
		// name-only, path-qualified, aliased, markdown-link and ghost targets.
		{"Hub.md", []string{
			"blocks -> " + links.GhostKey("Missing Target"),
			"caused_by -> sub/Cause.md",
			"related_to -> Aliased.md",
			"related_to -> docs/Md Target.md",
			"supersedes -> Old decision.md",
		}},
		// Resolved from the declaring note's folder: ./ is relative to proj/.
		{"proj/Decision.md", []string{
			"extends -> proj/Peer.md",
			"informs -> Peer.md",
		}},
		// Rejected shapes give no typed edge, and the links inside them (and
		// the unquoted wikilink, a list of lists in YAML) stay plain links:
		// the set of pairs never changes.
		{"Bad.md", []string{" -> Old decision.md"}},
		{"Unquoted.md", []string{" -> Old decision.md"}},
	}
	for _, tt := range tests {
		got := edgeStrings(t, ix, tt.note)
		want := append([]string(nil), tt.want...)
		sort.Strings(want)
		if !equalStrings(got, want) {
			t.Errorf("%s edges = %q, want %q", tt.note, got, want)
		}
	}

	out, _ := ix.Outgoing("Hub.md")
	for _, e := range out {
		if e.Rel == "blocks" && e.ToKind != index.NodeGhost {
			t.Errorf("blocks edge kind = %d, want ghost", e.ToKind)
		}
		if e.Rel == "related_to" && e.To == "docs/Md Target.md" && e.Kind != links.KindMarkdown {
			t.Errorf("markdown-link relation kind = %d, want markdown", e.Kind)
		}
	}
}

func fm(lines ...string) string { return "---\n" + strings.Join(lines, "\n") + "\n---\n" }

func TestTypedAndBodyLinkCoexist(t *testing.T) {
	ix := build(t, newFake(map[string]string{
		"A.md": fm("relations:", `  supersedes: "[[X]]"`) + "See [[X]] in the text.\n",
		"X.md": "",
	}))
	got := edgeStrings(t, ix, "A.md")
	want := []string{" -> X.md", "supersedes -> X.md"}
	if !equalStrings(got, want) {
		t.Errorf("edges = %q, want %q", got, want)
	}
}

func TestTypedSubsumesFrontmatterOnlyPlainLink(t *testing.T) {
	f := newFake(map[string]string{
		"A.md": fm(`related: "[[X]]"`, "relations:", `  supersedes: "[[X]]"`) + "No links in the body.\n",
		"X.md": "",
	})
	ix := build(t, f)
	if got, want := edgeStrings(t, ix, "A.md"), []string{"supersedes -> X.md"}; !equalStrings(got, want) {
		t.Errorf("frontmatter-only: edges = %q, want %q", got, want)
	}

	f.set("A.md", fm(`related: "[[X]]"`, "relations:", `  supersedes: "[[X]]"`)+"Body link [[X]].\n")
	if err := ix.Update("A.md"); err != nil {
		t.Fatal(err)
	}
	if got, want := edgeStrings(t, ix, "A.md"), []string{" -> X.md", "supersedes -> X.md"}; !equalStrings(got, want) {
		t.Errorf("with a body link: edges = %q, want %q", got, want)
	}

	// A frontmatter property that is not typed keeps its plain edge when no
	// relation points at the same note.
	f.set("A.md", fm(`related: "[[X]]"`, "relations:", `  supersedes: "[[Y]]"`)+"Body.\n")
	f.set("Y.md", "")
	if err := ix.Refresh(); err != nil {
		t.Fatal(err)
	}
	if got, want := edgeStrings(t, ix, "A.md"), []string{" -> X.md", "supersedes -> Y.md"}; !equalStrings(got, want) {
		t.Errorf("different targets: edges = %q, want %q", got, want)
	}
}

// pairs returns the set of "from -> to" of the edges, ignoring Rel.
func pairs(edges []index.Edge) map[string]bool {
	out := map[string]bool{}
	for _, e := range edges {
		out[e.From+" -> "+e.To] = true
	}
	return out
}

func TestPairSetUnchangedByRelations(t *testing.T) {
	ix, dir := buildRelvault(t)
	_, edges := ix.Graph()
	got := pairs(edges)

	// The pre-relations rule: every link of the whole content, frontmatter
	// included, resolved with the resolver, with no notion of relations.
	var notes, atts []string
	contents := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		if strings.HasSuffix(rel, ".md") {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			notes = append(notes, rel)
			contents[rel] = string(b)
		} else {
			atts = append(atts, rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	res := links.NewResolver(notes, atts)
	want := map[string]bool{}
	for _, n := range notes {
		for _, ref := range links.Extract(contents[n]) {
			r := res.Resolve(n, ref)
			to := r.Path
			if r.Status == links.Unresolved {
				to = links.GhostKey(ref.Target)
			}
			if to == "" {
				continue
			}
			want[n+" -> "+to] = true
		}
	}
	for p := range want {
		if !got[p] {
			t.Errorf("pair lost by typed edges: %s", p)
		}
	}
	for p := range got {
		if !want[p] {
			t.Errorf("pair added by typed edges: %s", p)
		}
	}
	typed := 0
	for _, e := range edges {
		if e.Rel != "" {
			typed++
		}
	}
	if typed == 0 {
		t.Errorf("relvault produced no typed edge")
	}

	// linkvault has no relations: no edge may carry one. TestFixtureEdges pins
	// the rest of the list.
	_, lv := buildFixture(t).Graph()
	for _, e := range lv {
		if e.Rel != "" {
			t.Errorf("linkvault edge %+v has Rel %q", e, e.Rel)
		}
	}
}

func TestTypedBacklinks(t *testing.T) {
	ix, _ := buildRelvault(t)
	bl, err := ix.Backlinks("Old decision.md")
	if err != nil {
		t.Fatal(err)
	}
	rels := map[string]string{}
	for _, e := range bl {
		rels[e.From] = e.Rel
	}
	if rels["Hub.md"] != "supersedes" {
		t.Errorf("Hub backlink Rel = %q, want supersedes (backlinks %+v)", rels["Hub.md"], bl)
	}
	if r, ok := rels["Unquoted.md"]; !ok || r != "" {
		t.Errorf("Unquoted backlink = %q, %v; want a plain link", r, ok)
	}
	if r, ok := rels["Bad.md"]; !ok || r != "" {
		t.Errorf("Bad backlink = %q, %v; want a plain link (its relations are rejected)", r, ok)
	}
}

func TestTypedSelfRelation(t *testing.T) {
	ix := build(t, newFake(map[string]string{
		"A.md": fm("relations:", `  related: "[[A]]"`),
	}))
	if got, want := edgeStrings(t, ix, "A.md"), []string{"related -> A.md"}; !equalStrings(got, want) {
		t.Errorf("edges = %q, want %q", got, want)
	}
	bl, err := ix.Backlinks("A.md")
	if err != nil {
		t.Fatal(err)
	}
	if len(bl) != 0 {
		t.Errorf("self relation gave backlinks %+v", bl)
	}
}

func TestRelationNoteNotOrphan(t *testing.T) {
	ix := build(t, newFake(map[string]string{
		"A.md": fm("relations:", `  supersedes: "[[B]]"`),
		"B.md": "",
		"C.md": "",
	}))
	got := ix.Orphans()
	if len(got) != 1 || got[0] != "C.md" {
		t.Errorf("orphans = %v, want only C.md", got)
	}
}

func TestRefSetsKeepsContract(t *testing.T) {
	ix := build(t, newFake(map[string]string{
		"A.md": fm("relations:", `  supersedes: "[[X]]"`, `  blocks: "[[Y#H]] and [[Z]]"`, `  see: "[x](X.md)"`) +
			"Body [[X]] [[X#H]] [[Y]].\n",
		"B.md": "",
	}))
	_, _, refs := ix.RefSets()
	type key struct {
		kind   links.Kind
		target string
	}
	count := map[key]int{}
	for _, r := range refs["A.md"] {
		count[key{r.Kind, r.Target}]++
	}
	for k, n := range count {
		if n != 1 {
			t.Errorf("ref %+v appears %d times, want once", k, n)
		}
	}
	for _, k := range []key{
		{links.KindWikilink, "X"}, {links.KindWikilink, "Y"}, {links.KindWikilink, "Z"}, {links.KindMarkdown, "X.md"},
	} {
		if count[k] != 1 {
			t.Errorf("RefSets lacks %+v: %v", k, refs["A.md"])
		}
	}
	if len(refs["A.md"]) != 4 {
		t.Errorf("RefSets(A.md) = %d refs, want 4: %v", len(refs["A.md"]), refs["A.md"])
	}
	if r, ok := refs["B.md"]; !ok || len(r) != 0 {
		t.Errorf("RefSets(B.md) = %v, %v; want an empty entry", r, ok)
	}
}

func TestOversizedFrontmatterSkipped(t *testing.T) {
	big := fm("title: Big", "pad: "+strings.Repeat("a", markdown.MaxFrontmatterBytes), "relations:", `  supersedes: "[[X]]"`)
	ix := build(t, newFake(map[string]string{"A.md": big + "Body [[Y]].\n", "X.md": "", "Y.md": ""}))
	got := edgeStrings(t, ix, "A.md")
	want := []string{" -> X.md", " -> Y.md"}
	if !equalStrings(got, want) {
		t.Errorf("edges = %q, want plain links only: %q", got, want)
	}

	// Just under the limit it is parsed.
	small := fm("title: Small", "relations:", `  supersedes: "[[X]]"`)
	ix = build(t, newFake(map[string]string{"A.md": small, "X.md": ""}))
	if got, want := edgeStrings(t, ix, "A.md"), []string{"supersedes -> X.md"}; !equalStrings(got, want) {
		t.Errorf("small: edges = %q, want %q", got, want)
	}
}

// A frontmatter under 256 KiB may still be hostile: a repeated key or
// thousands of keys made yaml.v3 take seconds. Indexing stays fast, the note
// gets plain links only, and a legitimate large frontmatter still works.
func TestHostileFrontmatterIndexesFast(t *testing.T) {
	flow := func(entry func(i int) string, n int) string {
		var b strings.Builder
		b.WriteString("---\nx: {")
		for i := 0; i < n; i++ {
			b.WriteString(entry(i))
			b.WriteString(", ")
		}
		b.WriteString("}\nrelations:\n  supersedes: \"[[X]]\"\n---\nBody [[Y]].\n")
		return b.String()
	}
	var block strings.Builder
	block.WriteString("---\n")
	for i := 0; i < 20000; i++ {
		fmt.Fprintf(&block, "key%d: v\n", i)
	}
	block.WriteString("relations:\n  supersedes: \"[[X]]\"\n---\nBody [[Y]].\n")
	var legit strings.Builder
	legit.WriteString("---\n")
	for i := 0; i < 200; i++ {
		fmt.Fprintf(&legit, "key%d: v\n", i)
	}
	legit.WriteString("relations:\n  supersedes: \"[[X]]\"\n---\nBody [[Y]].\n")

	limit := 500 * time.Millisecond
	if testvault.RaceEnabled {
		limit *= 15
	}
	tests := []struct {
		name  string
		note  string
		typed bool
	}{
		{"20000 repeated flow keys", flow(func(int) string { return "a: 1" }, 20000), false},
		{"20000 distinct flow keys", flow(func(i int) string { return fmt.Sprintf("a%d: 1", i) }, 20000), false},
		{"20000 distinct block keys", block.String(), false},
		{"200 keys", legit.String(), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if len(tt.note) >= markdown.MaxFrontmatterBytes {
				t.Fatalf("input is %d bytes, want under the frontmatter limit", len(tt.note))
			}
			start := time.Now()
			ix := build(t, newFake(map[string]string{"A.md": tt.note, "X.md": "", "Y.md": ""}))
			if d := time.Since(start); d > limit {
				t.Errorf("Build took %v, want under %v", d, limit)
			}
			want := []string{" -> Y.md", " -> X.md"}
			if tt.typed {
				want = []string{" -> Y.md", "supersedes -> X.md"}
			}
			sort.Strings(want)
			if got := edgeStrings(t, ix, "A.md"); !equalStrings(got, want) {
				t.Errorf("edges = %q, want %q", got, want)
			}
		})
	}
}

// ParseFrontmatter and ParseRelations agree on a BOM note: both see it.
func TestBOMNoteHasTypedEdge(t *testing.T) {
	ix := build(t, newFake(map[string]string{
		"A.md": "\ufeff" + fm("relations:", `  supersedes: "[[X]]"`) + "Body.\n",
		"X.md": "",
	}))
	if got, want := edgeStrings(t, ix, "A.md"), []string{"supersedes -> X.md"}; !equalStrings(got, want) {
		t.Errorf("edges = %q, want %q", got, want)
	}
}

// A repeated top-level relations key makes the frontmatter invalid for
// ParseFrontmatter, so it gives no typed edge: only the plain links remain.
func TestDuplicateRelationsKeyGivesNoTypedEdge(t *testing.T) {
	ix := build(t, newFake(map[string]string{
		"A.md": fm("relations:", `  a: "[[X]]"`, "relations:", `  b: "[[Y]]"`),
		"X.md": "", "Y.md": "",
	}))
	if got, want := edgeStrings(t, ix, "A.md"), []string{" -> X.md", " -> Y.md"}; !equalStrings(got, want) {
		t.Errorf("edges = %q, want plain links only: %q", got, want)
	}
}
