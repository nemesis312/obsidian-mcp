package tools_test

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/testvault"
)

func init() {
	declareSweep("list_all_tags", sweepConfig{ChainArgs: map[string]any{"limit": 10}, ItemsKey: "tags"})
	declareSweep("list_canvases", sweepConfig{ChainArgs: map[string]any{"limit": 10}, ItemsKey: "canvases"})
	declareSweep("get_canvas", sweepConfig{
		Defaults:  map[string]any{"path": "x.canvas"},
		ChainArgs: map[string]any{"path": "big.canvas", "limit": 10}, ItemsKey: "nodes",
	})
	declareSweep("rename_tag", sweepConfig{
		Defaults: map[string]any{"old_tag": "tag", "new_tag": "tag2"}, Kind: kindDestructive,
	})
}

// hostileTagTail is added to every note of the hostile vault (pagination_test.go):
// a tag all notes share and one tag per note, so the tag tools have several pages.
func hostileTagTail(i int) string { return fmt.Sprintf("tags #all #u%03d\n", i) }

// seedHostileCanvases adds canvases to the hostile vault: 60 small ones and big.canvas, 80
// nodes with 5,000-character texts and edges between them.
func seedHostileCanvases(t *testing.T, e *env) {
	t.Helper()
	for i := 0; i < 60; i++ {
		e.write(fmt.Sprintf("cv/hc%03d.canvas", i), `{"nodes":[],"edges":[]}`)
	}
	e.write("big.canvas", bigCanvas(80, 5000, 1))
}

// bigCanvas is a canvas of n text nodes with texts of textLen characters and
// edges: a chain, plus edges from every 5th node to the node 40 places on.
func bigCanvas(n, textLen, extraEvery int) string {
	type node struct {
		ID     string  `json:"id"`
		Type   string  `json:"type"`
		X      float64 `json:"x"`
		Y      float64 `json:"y"`
		Width  float64 `json:"width"`
		Height float64 `json:"height"`
		Text   string  `json:"text"`
	}
	type edge struct {
		ID       string `json:"id"`
		FromNode string `json:"fromNode"`
		ToNode   string `json:"toNode"`
	}
	var c struct {
		Nodes []node `json:"nodes"`
		Edges []edge `json:"edges"`
	}
	for i := 0; i < n; i++ {
		c.Nodes = append(c.Nodes, node{ID: fmt.Sprintf("n%04d", i), Type: "text", X: float64(i * 10), Y: 5, Width: 250, Height: 60,
			Text: strings.Repeat(string(rune('a'+i%26)), textLen)})
		if i > 0 {
			c.Edges = append(c.Edges, edge{ID: fmt.Sprintf("e%04d", i), FromNode: fmt.Sprintf("n%04d", i-1), ToNode: fmt.Sprintf("n%04d", i)})
		}
		if extraEvery > 0 && i%extraEvery == 0 && i+40 < n {
			c.Edges = append(c.Edges, edge{ID: fmt.Sprintf("x%04d", i), FromNode: fmt.Sprintf("n%04d", i), ToNode: fmt.Sprintf("n%04d", i+40)})
		}
	}
	b, _ := json.Marshal(c)
	return string(b)
}

// ---- helpers ----

type tagEntryOut struct {
	Tag   string `json:"tag"`
	Count int    `json:"count"`
}

type tagListOut struct {
	Tags       []tagEntryOut `json:"tags"`
	Count      int           `json:"count"`
	Total      int           `json:"total"`
	Truncated  bool          `json:"truncated"`
	NextCursor string        `json:"next_cursor"`
	Notes      []string      `json:"notes"`
}

// byTagOut is the answer of list_vault_files with a tag filter: Notes are the
// paths (the tool's files) and Messages its notes.
type byTagOut struct {
	Notes      []string `json:"files"`
	Count      int      `json:"count"`
	Total      int      `json:"total"`
	Truncated  bool     `json:"truncated"`
	NextCursor string   `json:"next_cursor"`
	Messages   []string `json:"notes"`
}

// tagArgs turns the arguments of a one-tag lookup (tag) into those of
// list_vault_files (tags).
func tagArgs(args map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range args {
		if k == "tag" {
			k, v = "tags", []any{v}
		}
		out[k] = v
	}
	return out
}

func (e *env) mustCall(name string, args map[string]any) string {
	e.t.Helper()
	text, isErr := e.call(name, args)
	if isErr {
		e.t.Fatalf("%s(%s): %s", name, summarize(args), text)
	}
	if len(text) > 100*1024 {
		e.t.Fatalf("%s returned %d bytes", name, len(text))
	}
	return text
}

func (e *env) listTags(args map[string]any) tagListOut {
	e.t.Helper()
	var out tagListOut
	if err := json.Unmarshal([]byte(e.mustCall("list_all_tags", args)), &out); err != nil {
		e.t.Fatal(err)
	}
	return out
}

func (e *env) byTag(args map[string]any) byTagOut {
	e.t.Helper()
	var out byTagOut
	if err := json.Unmarshal([]byte(e.mustCall("list_vault_files", tagArgs(args))), &out); err != nil {
		e.t.Fatal(err)
	}
	return out
}

// allTags follows list_all_tags to the end with the given page size.
func (e *env) allTags(limit int) []tagEntryOut {
	e.t.Helper()
	var all []tagEntryOut
	args := map[string]any{"limit": limit}
	for pages := 0; ; pages++ {
		out := e.listTags(args)
		all = append(all, out.Tags...)
		if out.NextCursor == "" {
			if out.Truncated {
				e.t.Fatal("truncated without a cursor")
			}
			return all
		}
		if pages > 10000 || len(out.Tags) == 0 {
			e.t.Fatal("the chain does not advance")
		}
		args["cursor"] = out.NextCursor
	}
}

// allByTag follows list_vault_files with a tag filter to the end.
func (e *env) allByTag(tag string, limit int) []string {
	e.t.Helper()
	var all []string
	args := map[string]any{"tag": tag, "limit": limit}
	for pages := 0; ; pages++ {
		out := e.byTag(args)
		all = append(all, out.Notes...)
		if out.NextCursor == "" {
			return all
		}
		if pages > 10000 || len(out.Notes) == 0 {
			e.t.Fatal("the chain does not advance")
		}
		args["cursor"] = out.NextCursor
	}
}

func tagNames(in []tagEntryOut) []string {
	var out []string
	for _, t := range in {
		out = append(out, t.Tag)
	}
	return out
}

// copyVault copies the notes of src into the vault of e.
func copyVault(t *testing.T, src string, e *env) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		e.write(filepath.ToSlash(rel), string(b))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// scaled widens a time limit for the race detector and Windows.
func scaled(d time.Duration) time.Duration { return testvault.Scale(d) }

// ---- list_all_tags ----

func TestListAllTagsSortedCountedAndExact(t *testing.T) {
	e := newEnv(t)
	e.write("a.md", "---\ntags: [zeta, Alpha]\n---\nText #beta #acción #a/b\n```\n#incode\n```\n`#span`\n")
	e.write("b.md", "#beta #a #A\n")
	e.write("c.md", "---\ntag: gamma\n---\n#beta\n")
	out := e.listTags(map[string]any{})
	want := []tagEntryOut{{"A", 1}, {"Alpha", 1}, {"a", 1}, {"a/b", 1}, {"acción", 1}, {"beta", 3}, {"gamma", 1}, {"zeta", 1}}
	if out.Total != len(want) || out.Count != len(want) || out.Truncated || out.NextCursor != "" {
		t.Fatalf("counts: %+v", out)
	}
	for i, w := range want {
		if out.Tags[i] != w {
			t.Errorf("tags[%d] = %+v, want %+v (all: %v)", i, out.Tags[i], w, out.Tags)
		}
	}
	for _, tag := range out.Tags {
		if tag.Tag == "incode" || tag.Tag == "span" {
			t.Errorf("a tag inside code was listed: %v", tag)
		}
	}
	if out.Notes == nil {
		t.Error("notes must be an array")
	}
	// An empty vault.
	empty := newEnv(t).listTags(map[string]any{})
	if empty.Total != 0 || empty.Tags == nil || len(empty.Notes) == 0 {
		t.Errorf("empty vault: %+v", empty)
	}
}

// Pages concatenate to exactly the full list, in order, with no repeats, and
// the cursor stays right when tags are added or removed between pages.
func TestListAllTagsPagesConcatenate(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 450; i++ {
		e.write(fmt.Sprintf("n%03d.md", i), fmt.Sprintf("#t%04d #shared\n", i*2))
	}
	full := e.listTags(map[string]any{"limit": 1000})
	if full.Total != 451 || full.Count != 451 || full.Truncated {
		t.Fatalf("full list: total %d count %d", full.Total, full.Count)
	}
	if !sort.SliceIsSorted(full.Tags, func(i, j int) bool { return full.Tags[i].Tag < full.Tags[j].Tag }) {
		t.Error("tags are not sorted")
	}
	for _, limit := range []int{1, 7, 100, 450, 451} {
		got := e.allTags(limit)
		if fmt.Sprint(got) != fmt.Sprint(full.Tags) {
			t.Errorf("limit %d: the pages do not concatenate to the full list (%d vs %d)", limit, len(got), len(full.Tags))
		}
	}
	// Default and cap.
	if d := e.listTags(map[string]any{}); d.Count != 200 || !d.Truncated || d.NextCursor == "" {
		t.Errorf("default limit: count %d truncated %v", d.Count, d.Truncated)
	}
	over := e.listTags(map[string]any{"limit": 5000})
	if over.Count != 451 || !strings.Contains(strings.Join(over.Notes, " "), "above the maximum of 1000") {
		t.Errorf("limit above the cap: count %d notes %v", over.Count, over.Notes)
	}

	// A tag added before the cursor and one removed after it: the next page
	// continues after the last tag served, with no repeat and no skip.
	first := e.listTags(map[string]any{"limit": 100})
	last := first.Tags[len(first.Tags)-1].Tag
	e.write("early.md", "#a-added-early\n")
	e.write("n449.md", "no tags now\n")
	second := e.listTags(map[string]any{"limit": 100, "cursor": first.NextCursor})
	if second.Tags[0].Tag <= last {
		t.Errorf("the next page starts with %q, not after %q", second.Tags[0].Tag, last)
	}
	for _, tg := range second.Tags {
		if tg.Tag == "t0898" {
			t.Error("a removed tag is still listed")
		}
	}
	if !strings.Contains(strings.Join(second.Notes, " "), "changed since the previous page") {
		t.Errorf("a change between pages must be said: %v", second.Notes)
	}
}

// A very long tag cannot travel in a cursor: the cursor then pages by offset
// and still advances.
func TestListAllTagsLongTagsStillPage(t *testing.T) {
	e := newEnv(t)
	var tags []string
	for i := 0; i < 12; i++ {
		tags = append(tags, fmt.Sprintf("%02d%s", i, strings.Repeat("x", 2000)))
	}
	e.write("a.md", "---\ntags: ["+strings.Join(tags, ", ")+"]\n---\nbody\n")
	got := e.allTags(5)
	if len(got) != 12 {
		t.Fatalf("paged %d of 12 long tags", len(got))
	}
	for _, g := range got {
		if len(g.Tag) > 70 || !strings.HasSuffix(g.Tag, "…") {
			t.Errorf("a long tag must be shown cut: %q", g.Tag)
		}
	}
	out := e.listTags(map[string]any{"limit": 5})
	if !strings.Contains(strings.Join(out.Notes, " "), "longer than 64 bytes") {
		t.Errorf("the cut must be said: %v", out.Notes)
	}
}

func TestTagToolsIgnoreCodeAndFindUnicode(t *testing.T) {
	e := newEnv(t)
	e.write("n.md", "Text #acción and #ünï.\n```\n#fenced\n```\n    \n`#span`\n~~~\n#tilde\n~~~\n")
	got := tagNames(e.listTags(map[string]any{}).Tags)
	if fmt.Sprint(got) != "[acción ünï]" {
		t.Errorf("tags = %v", got)
	}
	if out := e.byTag(map[string]any{"tag": "acción"}); out.Total != 1 || out.Notes[0] != "n.md" {
		t.Errorf("#acción: %+v", out)
	}
	for _, code := range []string{"fenced", "span", "tilde"} {
		if out := e.byTag(map[string]any{"tag": code}); out.Total != 0 || len(out.Notes) != 0 {
			t.Errorf("%s in code was found: %+v", code, out)
		}
	}
}

// The tag tools read no note file: with every note unreadable, they still answer.
func TestTagToolsReadNoFiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes")
	}
	e := newEnv(t)
	e.write("a.md", "#one #two\n")
	e.write("b.md", "#one\n")
	e.listTags(map[string]any{}) // builds the index
	for _, f := range []string{"a.md", "b.md"} {
		if err := os.Chmod(filepath.Join(e.root, f), 0); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.ReadFile(filepath.Join(e.root, "a.md")); err == nil {
		t.Skip("permissions are not enforced here (running as root?)")
	}
	if got := tagNames(e.listTags(map[string]any{}).Tags); fmt.Sprint(got) != "[one two]" {
		t.Errorf("list_all_tags = %v", got)
	}
	if out := e.byTag(map[string]any{"tag": "one"}); fmt.Sprint(out.Notes) != "[a.md b.md]" {
		t.Errorf("list_vault_files tags = %+v", out)
	}
}

func TestTagToolsMakeOneStatWalk(t *testing.T) {
	e := newEnv(t)
	e.write("a.md", "#one #two\n")
	e.write("b.md", "#one\n")
	e.listTags(map[string]any{})
	first := e.listTags(map[string]any{"limit": 1})
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"list_all_tags", map[string]any{}},
		{"list_all_tags", map[string]any{"limit": 1, "cursor": first.NextCursor}},
		{"list_vault_files", map[string]any{"tags": []any{"one"}}},
		{"list_vault_files", map[string]any{"tags": []any{"nothing"}}},
	} {
		if n := countWalks(func() { e.call(c.tool, c.args) }); n != 1 {
			t.Errorf("%s(%v) made %d stat walks, want 1", c.tool, c.args, n)
		}
	}
	if n := countWalks(func() { e.call("list_vault_files", map[string]any{"tags": []any{"a b"}}) }); n != 0 {
		t.Errorf("a refused call made %d walks", n)
	}
	e2 := newEnv(t)
	e2.write("a.md", "#one\n")
	if n := countWalks(func() { e2.call("list_all_tags", map[string]any{}) }); n != 1 {
		t.Errorf("a first call made %d walks, want 1", n)
	}
}

// ---- list_vault_files with tags ----

func TestListVaultFilesByTagRules(t *testing.T) {
	e := newEnv(t)
	e.write("z.md", "#proj\n")
	e.write("a.md", "---\ntags: [proj/api]\n---\n")
	e.write("m/b.md", "text #proj/api/v2 here\n")
	e.write("c.md", "#project #Proj\n")
	e.write("d.md", "(#proj)\n")
	out := e.byTag(map[string]any{"tag": "proj"})
	if fmt.Sprint(out.Notes) != "[a.md d.md m/b.md z.md]" || out.Total != 4 || out.Count != 4 || out.Truncated {
		t.Errorf("proj (a tag covers its children, not #project or #Proj): %+v", out)
	}
	if out := e.byTag(map[string]any{"tag": "#proj/api"}); fmt.Sprint(out.Notes) != "[a.md m/b.md]" {
		t.Errorf("#proj/api: %+v", out)
	}
	if out := e.byTag(map[string]any{"tag": "Proj"}); fmt.Sprint(out.Notes) != "[c.md]" {
		t.Errorf("case matters: %+v", out)
	}
	none := e.byTag(map[string]any{"tag": "missing"})
	if none.Total != 0 || none.Notes == nil || len(none.Messages) == 0 || !strings.Contains(none.Messages[0], "Case matters") {
		t.Errorf("a tag nobody holds: %+v", none)
	}
	// An empty entry or a NUL byte in a list parameter is dropped (with a
	// note), as in every other tool; the rest of the names are refused.
	for _, bad := range []string{"a b", "a#b", "x/", "a//b", "#", strings.Repeat("x", 300), e.root} {
		text, isErr := e.call("list_vault_files", map[string]any{"tags": []any{bad}})
		if !isErr {
			t.Errorf("tag %q must be refused, got %s", bad, text)
		}
		if strings.Contains(text, e.root) {
			t.Errorf("tag error leaks the root: %s", text)
		}
	}
}

func TestListVaultFilesByTagPaginates(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 230; i++ {
		e.write(fmt.Sprintf("d%02d/n%03d.md", i%7, i), "#many\n")
	}
	want := e.allByTag("many", 500)
	if len(want) != 230 || !sort.StringsAreSorted(want) {
		t.Fatalf("full list: %d sorted=%v", len(want), sort.StringsAreSorted(want))
	}
	for _, limit := range []int{1, 9, 100, 229, 230, 500} {
		if got := e.allByTag("many", limit); fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("limit %d: pages do not concatenate to the full list", limit)
		}
	}
	if d := e.byTag(map[string]any{"tag": "many"}); d.Count != 200 || d.Total != 230 || !d.Truncated || d.NextCursor == "" {
		t.Errorf("default: %+v", d)
	}
	// A note removed and one added between pages: the next page continues
	// after the last path served.
	first := e.byTag(map[string]any{"tag": "many", "limit": 50})
	last := first.Notes[len(first.Notes)-1]
	e.write("aaa-early.md", "#many\n")
	if err := os.Remove(filepath.Join(e.root, "d3", "n220.md")); err != nil {
		t.Skip("n220 is not in d3")
	}
	second := e.byTag(map[string]any{"tag": "many", "limit": 50, "cursor": first.NextCursor})
	if second.Notes[0] <= last {
		t.Errorf("the next page starts with %q, not after %q", second.Notes[0], last)
	}
	// The cursor is for this tag only.
	if text, isErr := e.call("list_vault_files", map[string]any{"tags": []any{"other"}, "cursor": first.NextCursor}); !isErr || !strings.Contains(text, "does not match this request") {
		t.Errorf("a cursor of another tag: %v %s", isErr, text)
	}
}

// ---- the tag tools agree with rename_tag ----

// For every tag of a generated vault, list_vault_files with tags lists exactly the notes
// rename_tag changes when it renames that tag (run on a copy of the vault).
func TestTagToolsAgreeWithRenameTag(t *testing.T) {
	testvault.SkipIfShort(t, "tag tools against RenameTag on a large vault")
	src := t.TempDir()
	testvault.Generate(t, src, testvault.Options{Notes: 450, Folders: 10, Seed: 7, Linked: true})
	e := newEnv(t)
	copyVault(t, src, e)
	// Extra shapes: code, Unicode, case variants, a frontmatter that is refused.
	e.write("x1.md", "#Caso #caso #CASO\n```\n#caso\n```\n")
	e.write("x2.md", "---\ntags: [niño, 'a b', \"#ok\"]\n---\n#año/sub\n")
	e.write("x3.md", "---\ntags: [broken\n---\n#caso #area01\n")

	tags := e.allTags(1000)
	if len(tags) < 50 {
		t.Fatalf("only %d tags in the generated vault", len(tags))
	}
	sample := map[string]bool{"Caso": true, "caso": true, "CASO": true, "niño": true, "ok": true, "año": true, "año/sub": true, "area01": true, "nope": true}
	for i, tg := range tags {
		if i%7 == 0 {
			sample[tg.Tag] = true
		}
		if parent, _, ok := strings.Cut(tg.Tag, "/"); ok && len(sample) < 60 {
			sample[parent] = true // a tag that covers children
		}
	}
	var names []string
	for s := range sample {
		names = append(names, s)
	}
	sort.Strings(names)
	checked := 0
	for _, tag := range names {
		listed := e.allByTag(tag, 500)
		c := newEnv(t)
		copyVault(t, e.root, c)
		text, isErr := c.call("rename_tag", map[string]any{"old_tag": tag, "new_tag": "zz-renamed"})
		if isErr {
			t.Errorf("rename_tag(%s): %s", tag, text)
			continue
		}
		var rep struct {
			NotesUpdated int      `json:"notes_updated"`
			Renamed      []string `json:"renamed_files"`
		}
		if err := json.Unmarshal([]byte(text), &rep); err != nil {
			t.Fatal(err)
		}
		if rep.NotesUpdated != len(listed) {
			t.Errorf("tag %q: rename_tag changed %d notes, list_vault_files lists %d", tag, rep.NotesUpdated, len(listed))
		}
		head := listed
		if len(head) > 100 {
			head = head[:100]
		}
		if fmt.Sprint(rep.Renamed) != fmt.Sprint(head) {
			t.Errorf("tag %q: renamed_files %v, want the first %d listed notes %v", tag, rep.Renamed, len(head), head)
		}
		checked++
	}
	if checked < 25 {
		t.Errorf("only %d tags compared", checked)
	}
}

// ---- 10,000 notes and the adversarial vault ----

func TestTagToolsOn10kVault(t *testing.T) {
	if testing.Short() {
		t.Skip("10k vault")
	}
	e := shared10kEnv(t)
	start := time.Now()
	tags := e.allTags(1000)
	if len(tags) < 100 {
		t.Fatalf("%d tags", len(tags))
	}
	if got := e.allTags(7); fmt.Sprint(got) != fmt.Sprint(tags) {
		t.Error("pages of 7 do not concatenate to the list")
	}
	sum := 0
	for _, tg := range tags {
		sum += tg.Count
	}
	// The tag held by the most notes: its notes page completely.
	top := tags[0]
	for _, tg := range tags {
		if tg.Count > top.Count {
			top = tg
		}
	}
	var leaf = top.Tag
	for _, tg := range tags {
		if strings.HasPrefix(tg.Tag, top.Tag+"/") {
			leaf = "" // it has children: its total is larger than its count
		}
	}
	notes := e.allByTag(top.Tag, 500)
	if leaf != "" && len(notes) != top.Count {
		t.Errorf("tag %s: count %d but %d notes listed", top.Tag, top.Count, len(notes))
	}
	if len(notes) < top.Count || !sort.StringsAreSorted(notes) {
		t.Errorf("tag %s: %d notes listed, count %d, sorted %v", top.Tag, len(notes), top.Count, sort.StringsAreSorted(notes))
	}
	seen := map[string]bool{}
	for _, n := range notes {
		if seen[n] {
			t.Fatalf("%s listed twice", n)
		}
		seen[n] = true
	}
	if el := time.Since(start); el > scaled(20*time.Second) {
		t.Errorf("paging the tags of 10,000 notes took %v", el)
	}
	t.Logf("10k vault: %d tags, %d note-tag pairs, top tag %q on %d notes, %v", len(tags), sum, top.Tag, len(notes), time.Since(start))
}

func TestTagToolsOnAdversarialVault(t *testing.T) {
	e := sharedAdversarialEnv(t)
	start := time.Now()
	out := e.listTags(map[string]any{"limit": 1000})
	if out.Total == 0 || out.Total > 20000 {
		t.Fatalf("total %d", out.Total)
	}
	if !strings.Contains(strings.Join(out.Notes, " "), "partly indexed") {
		t.Errorf("notes beyond the tag caps must be flagged: %v", out.Notes)
	}
	all := e.allTags(1000)
	if len(all) != out.Total {
		t.Errorf("paged %d of %d", len(all), out.Total)
	}
	// 15,000 frontmatter tags in one note: the note keeps 128 of them, and the
	// tool lists exactly the ones the index kept.
	hit := e.byTag(map[string]any{"tag": "ft0"})
	if hit.Total != 1 || !strings.HasSuffix(hit.Notes[0], "fmtags.md") {
		t.Errorf("ft0: %+v", hit)
	}
	if hit := e.byTag(map[string]any{"tag": "ft14999"}); hit.Total != 0 || !strings.Contains(strings.Join(hit.Messages, " "), "partly indexed") {
		t.Errorf("a tag past the per-note cap: %+v", hit)
	}
	if el := time.Since(start); el > scaled(30*time.Second) {
		t.Errorf("took %v", el)
	}
}

// ---- canvases ----

func TestListCanvasesPaginates(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 450; i++ {
		e.write(fmt.Sprintf("d%d/c%03d.canvas", i%5, i), `{"nodes":[],"edges":[]}`)
	}
	e.write("note.md", "x")
	var all []string
	args := map[string]any{"limit": 100}
	for pages := 0; ; pages++ {
		text := e.mustCall("list_canvases", args)
		var out struct {
			Canvases   []string `json:"canvases"`
			Count      int      `json:"count"`
			Total      int      `json:"total"`
			Truncated  bool     `json:"truncated"`
			NextCursor string   `json:"next_cursor"`
		}
		if err := json.Unmarshal([]byte(text), &out); err != nil {
			t.Fatal(err)
		}
		if out.Total != 450 || out.Count != len(out.Canvases) || out.Count > 100 {
			t.Fatalf("page %d: %+v", pages, out)
		}
		all = append(all, out.Canvases...)
		if out.NextCursor == "" {
			if out.Truncated {
				t.Fatal("truncated without a cursor")
			}
			break
		}
		args["cursor"] = out.NextCursor
		if pages > 20 {
			t.Fatal("no end")
		}
	}
	if len(all) != 450 || !sort.StringsAreSorted(all) {
		t.Errorf("%d canvases, sorted %v", len(all), sort.StringsAreSorted(all))
	}
	var d struct {
		Count     int  `json:"count"`
		Truncated bool `json:"truncated"`
	}
	_ = json.Unmarshal([]byte(e.mustCall("list_canvases", map[string]any{})), &d)
	if d.Count != 200 || !d.Truncated {
		t.Errorf("default limit: %+v", d)
	}
}

type canvasOut struct {
	Path  string `json:"path"`
	Nodes []struct {
		ID            string `json:"id"`
		Text          string `json:"text"`
		TextTruncated bool   `json:"text_truncated"`
		TextChars     int    `json:"text_chars"`
	} `json:"nodes"`
	Edges []struct {
		ID       string `json:"id"`
		FromNode string `json:"fromNode"`
		ToNode   string `json:"toNode"`
	} `json:"edges"`
	Count          int      `json:"count"`
	Total          int      `json:"total"`
	EdgeCount      int      `json:"edge_count"`
	EdgesTotal     int      `json:"edges_total"`
	EdgesTruncated bool     `json:"edges_truncated"`
	Truncated      bool     `json:"truncated"`
	NextCursor     string   `json:"next_cursor"`
	Notes          []string `json:"notes"`
}

func (e *env) canvas(args map[string]any) (canvasOut, int) {
	e.t.Helper()
	text := e.mustCall("get_canvas", args)
	var out canvasOut
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		e.t.Fatal(err)
	}
	return out, len(text)
}

// A canvas of 1,000 nodes with 3,000-character texts stays under the cap at
// every limit, its edges refer only to nodes of the page, and the pages
// concatenate to every node once.
func TestGetCanvasBounded(t *testing.T) {
	testvault.SkipIfShort(t, "canvas size limits with large files")
	e := newEnv(t)
	e.write("huge.canvas", bigCanvas(1000, 3000, 2))
	for _, limit := range []int{0, 37, 300, 5000} {
		args := map[string]any{"path": "huge.canvas"}
		if limit > 0 {
			args["limit"] = limit
		}
		var ids []string
		pages := 0
		for {
			out, size := e.canvas(args)
			pages++
			if size > 100*1024 {
				t.Fatalf("limit %d: %d bytes", limit, size)
			}
			if out.Total != 1000 || out.Count != len(out.Nodes) || out.Count == 0 {
				t.Fatalf("limit %d: %+v", limit, out.Count)
			}
			on := map[string]bool{}
			for _, n := range out.Nodes {
				ids = append(ids, n.ID)
				on[n.ID] = true
				if len(n.Text) > 505 || !n.TextTruncated || n.TextChars != 3000 || !strings.HasSuffix(n.Text, "…") {
					t.Fatalf("a text of 3,000 characters must be cut at 500 and flagged: len %d trunc %v chars %d", len(n.Text), n.TextTruncated, n.TextChars)
				}
			}
			for _, ed := range out.Edges {
				if !on[ed.FromNode] {
					t.Fatalf("edge %s -> %s starts at a node that is not on the page", ed.FromNode, ed.ToNode)
				}
			}
			if out.EdgeCount != len(out.Edges) || out.EdgesTotal != 999+480 {
				t.Fatalf("edge counts: listed %d (edge_count %d), total %d", len(out.Edges), out.EdgeCount, out.EdgesTotal)
			}
			if out.NextCursor == "" {
				if out.Truncated {
					t.Fatal("truncated without a cursor")
				}
				break
			}
			if !out.Truncated {
				t.Fatal("a cursor without truncated")
			}
			args["cursor"] = out.NextCursor
			if pages > 1100 {
				t.Fatal("no end")
			}
		}
		if len(ids) != 1000 {
			t.Fatalf("limit %d: %d nodes in %d pages", limit, len(ids), pages)
		}
		for i, id := range ids {
			if id != fmt.Sprintf("n%04d", i) {
				t.Fatalf("limit %d: node %d is %s", limit, i, id)
			}
		}
	}
	out, _ := e.canvas(map[string]any{"path": "huge.canvas"})
	if out.Count < 90 || !out.Truncated || strings.Contains(strings.Join(out.Notes, " "), "larger limit") {
		t.Errorf("default page: count %d truncated %v notes %v", out.Count, out.Truncated, out.Notes)
	}
	over, _ := e.canvas(map[string]any{"path": "huge.canvas", "limit": 9999})
	if over.Count > 300 || !strings.Contains(strings.Join(over.Notes, " "), "above the maximum of 300") {
		t.Errorf("limit above the cap: %d %v", over.Count, over.Notes)
	}
}

// A small canvas comes back whole, with its short texts and its fields as they are.
func TestGetCanvasSmall(t *testing.T) {
	e := newEnv(t)
	e.write("s.canvas", `{"nodes":[{"id":"a","type":"text","x":1,"y":2,"width":3,"height":4,"text":"hi","color":"1"},{"id":"b","type":"file","x":0,"y":0,"width":1,"height":1,"file":"note.md"},{"id":"g","type":"group","x":0,"y":0,"width":1,"height":1,"label":"G"}],"edges":[{"id":"e1","fromNode":"a","toNode":"b","fromSide":"right","label":"x"},{"id":"e2","fromNode":"a","toNode":"missing"}]}`)
	out, _ := e.canvas(map[string]any{"path": "s.canvas"})
	if out.Total != 3 || out.Count != 3 || out.Truncated || out.NextCursor != "" || out.Nodes[0].Text != "hi" || out.Nodes[0].TextTruncated {
		t.Errorf("%+v", out)
	}
	if len(out.Edges) != 2 || out.EdgesTotal != 2 || out.EdgeCount != 2 || strings.Contains(strings.Join(out.Notes, " "), "edges join a node") {
		t.Errorf("edges: %+v", out)
	}
	text := e.mustCall("get_canvas", map[string]any{"path": "s.canvas"})
	for _, key := range []string{`"fromNode":"a"`, `"toNode":"b"`, `"fromSide":"right"`, `"file":"note.md"`, `"label":"G"`, `"color":"1"`} {
		if !strings.Contains(text, key) {
			t.Errorf("the output lost %s: %s", key, text)
		}
	}
	for _, bad := range []map[string]any{{"path": "A.md"}, {"path": "missing.canvas"}, {"path": "../x.canvas"}, {"path": e.root + "/s.canvas"}} {
		if text, isErr := e.call("get_canvas", bad); !isErr || strings.Contains(text, e.root) {
			t.Errorf("get_canvas(%v) = %v %s", bad, isErr, text)
		}
	}
	e.write("bad.canvas", "{nope")
	if text, isErr := e.call("get_canvas", map[string]any{"path": "bad.canvas"}); !isErr || !strings.Contains(text, "invalid canvas JSON") {
		t.Errorf("a malformed canvas: %v %s", isErr, text)
	}
}

// Fields a canvas file can fill with anything are bounded: one node with a
// 1.4 MB text, 100 KB id and file name, and 300 KB of url and label.
func TestGetCanvasHostileFields(t *testing.T) {
	e := newEnv(t)
	big := strings.Repeat("é<>&\"\\", 100_000)
	b, _ := json.Marshal(map[string]any{
		"nodes": []map[string]any{
			{"id": strings.Repeat("i", 100_000), "type": strings.Repeat("t", 5000), "text": big, "file": strings.Repeat("f", 100_000), "url": strings.Repeat("u", 150_000), "label": strings.Repeat("l", 150_000), "color": strings.Repeat("c", 9000)},
			{"id": "second", "type": "text", "text": "ok"},
		},
		"edges": []map[string]any{{"id": strings.Repeat("e", 70_000), "fromNode": "second", "toNode": "second", "label": strings.Repeat("x", 90_000)}},
	})
	e.write("hostile.canvas", string(b))
	out, size := e.canvas(map[string]any{"path": "hostile.canvas"})
	if size > 100*1024 || out.Count != 2 || len(out.Nodes[0].ID) > 140 {
		t.Fatalf("size %d count %d id %d", size, out.Count, len(out.Nodes[0].ID))
	}
	if !out.Nodes[0].TextTruncated || out.Nodes[0].TextChars != 600_000 {
		t.Errorf("text: %+v", out.Nodes[0].TextChars)
	}
	if !strings.Contains(strings.Join(out.Notes, " "), "longer than their limit") {
		t.Errorf("the cut must be said: %v", out.Notes)
	}
}

func TestCanvasToolsRefuseOtherArgumentsCursor(t *testing.T) {
	e := newEnv(t)
	e.write("a.canvas", bigCanvas(30, 10, 0))
	e.write("b.canvas", bigCanvas(30, 10, 0))
	first, _ := e.canvas(map[string]any{"path": "a.canvas", "limit": 5})
	text, isErr := e.call("get_canvas", map[string]any{"path": "b.canvas", "limit": 5, "cursor": first.NextCursor})
	if !isErr || !strings.Contains(text, "does not match this request") {
		t.Errorf("%v %s", isErr, text)
	}
	if text, isErr := e.call("get_canvas", map[string]any{"path": "a.canvas", "cursor": "garbage"}); !isErr || !strings.Contains(text, "cursor is not valid") {
		t.Errorf("%v %s", isErr, text)
	}
}

// Every edge is listed once, on the page of its fromNode, even when its toNode
// is on another page: the pages of a canvas, at any limit, hold every edge of
// the file exactly once.
func TestGetCanvasEdgesListedOncePerCanvas(t *testing.T) {
	e := newEnv(t)
	e.write("g.canvas", bigCanvas(400, 20, 3))
	var want []string
	for i := 1; i < 400; i++ {
		want = append(want, fmt.Sprintf("e%04d", i))
	}
	for i := 0; i < 400; i++ {
		if i%3 == 0 && i+40 < 400 {
			want = append(want, fmt.Sprintf("x%04d", i))
		}
	}
	sort.Strings(want)
	for _, limit := range []int{1, 7, 40, 100, 300} {
		args := map[string]any{"path": "g.canvas", "limit": limit}
		var got []string
		crossing, cutBySize := 0, false
		for pages := 0; ; pages++ {
			if pages > 500 {
				t.Fatal("no end")
			}
			out, _ := e.canvas(args)
			on := map[string]bool{}
			for _, n := range out.Nodes {
				on[n.ID] = true
			}
			for _, ed := range out.Edges {
				got = append(got, ed.ID)
				if !on[ed.FromNode] {
					t.Fatalf("limit %d: edge %s starts at %s, which is not on the page", limit, ed.ID, ed.FromNode)
				}
				if !on[ed.ToNode] {
					crossing++
				}
			}
			cutBySize = cutBySize || out.EdgesTruncated
			if strings.Contains(strings.Join(out.Notes, " "), "larger limit") {
				t.Errorf("limit %d: advice to use a larger limit: %v", limit, out.Notes)
			}
			if out.NextCursor == "" {
				break
			}
			args["cursor"] = out.NextCursor
		}
		sort.Strings(got)
		if cutBySize { // the size budget cut edges, and said so: only no duplicates and no strangers
			if limit <= 100 {
				t.Errorf("limit %d: edges cut by the size budget on a small page", limit)
			}
			seen := map[string]bool{}
			for _, id := range got {
				if seen[id] {
					t.Fatalf("limit %d: edge %s listed twice", limit, id)
				}
				seen[id] = true
			}
			continue
		}
		if len(got) != len(want) || fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("limit %d: %d edges listed over all pages, want %d (each once)", limit, len(got), len(want))
		}
		if limit < 300 && crossing == 0 {
			t.Errorf("limit %d: the test has no edge crossing pages", limit)
		}
	}
}
