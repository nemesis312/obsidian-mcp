package tools_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/testvault"
)

// get_neighbors at depth 1 is the one tool for the links of a note. These tests
// pin that it returns what the two tools it replaced returned (the golden file
// was generated once from those tools, before they were removed), that a hub of
// any size pages to the end, and that its cursors resist tampering.
//
// One difference from the old tools is intended: a pair of notes linked in
// several syntaxes lists all of them in link_kinds (the old tools showed the
// first link's). The digest of the 10k sample was regenerated for that; ten of
// its 6,993 rows grew a kind and nothing else changed.

// copyFixtureInto copies testdata of the index package (a fixture vault) into dir.
func copyFixtureInto(t testing.TB, name, dir string) {
	t.Helper()
	src := filepath.Join("..", "index", "testdata", name)
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dir, rel)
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
		t.Fatal(err)
	}
}

// allNotes lists every note path of the vault through list_vault_files.
func allNotes(t *testing.T, e *env) []string {
	t.Helper()
	var all []string
	args := map[string]any{"limit": 1000}
	for {
		o := e.obj("list_vault_files", args)
		all = append(all, jstrs(t, o, "files")...)
		next := jstr(t, o, "next_cursor")
		if next == "" {
			return all
		}
		args = map[string]any{"limit": 1000, "cursor": next}
	}
}

// depth1All pages get_neighbors depth 1 to the end and returns the items, the
// last response and the number of pages.
func depth1All(t testing.TB, e *env, args map[string]any) (items []nbItem, last nbOut, pages int) {
	t.Helper()
	a := map[string]any{"depth": 1, "limit": 200}
	for k, v := range args {
		a[k] = v
	}
	for {
		pages++
		if pages > 2000 {
			t.Fatalf("get_neighbors(%v): the cursor chain does not end", args)
		}
		last = e.nb(a)
		items = append(items, last.Neighbors...)
		if last.NextCursor == "" {
			return items, last, pages
		}
		a["cursor"] = last.NextCursor
	}
}

// neighborRows renders neighbors the way the golden file does: path, kind,
// link kinds, ambiguous, relations.
func neighborRows(items []nbItem) []string {
	var rows []string
	for _, n := range items {
		rows = append(rows, fmt.Sprintf("%s|%s|%s|%t|%s", n.Path, n.Kind, strings.Join(n.LinkKinds, ","), n.Ambiguous, strings.Join(n.Relations, ",")))
	}
	sort.Strings(rows)
	return rows
}

func TestNeighborsDepth1EqualsOldTools(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("testdata", "neighbors_depth1_golden.json"))
	if err != nil {
		t.Fatal(err)
	}
	var golden map[string]json.RawMessage
	if err := json.Unmarshal(b, &golden); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"linkvault", "relvault"} {
		var want map[string]map[string][]string
		if err := json.Unmarshal(golden[name], &want); err != nil {
			t.Fatal(err)
		}
		e := newEnv(t)
		copyFixtureInto(t, name, e.root)
		notes := allNotes(t, e)
		if len(notes) != len(want) {
			t.Fatalf("%s: %d notes, the golden file has %d", name, len(notes), len(want))
		}
		rows := 0
		for _, note := range notes {
			for dir, tool := range map[string]string{"in": "in", "out": "out"} {
				items, last, _ := depth1All(t, e, map[string]any{"path": note, "direction": tool})
				got := neighborRows(items)
				if last.VisitCapped || last.ScanCapped || last.Total != len(items) {
					t.Errorf("%s %s %s: capped %v/%v total %d, items %d", name, note, dir, last.VisitCapped, last.ScanCapped, last.Total, len(items))
				}
				w := want[note][dir]
				if strings.Join(got, "\n") != strings.Join(w, "\n") {
					t.Errorf("%s %s direction %s:\n got %q\nwant %q", name, note, dir, got, w)
				}
				rows += len(got)
			}
		}
		if rows < 10 {
			t.Errorf("%s: only %d rows compared", name, rows)
		}
	}

	if testing.Short() {
		return
	}
	var gen struct {
		Notes  int    `json:"notes"`
		SHA256 string `json:"sha256"`
	}
	if err := json.Unmarshal(golden["generated"], &gen); err != nil {
		t.Fatal(err)
	}
	e := shared10kEnv(t)
	all := allNotes(t, e)
	sample := map[string]bool{}
	for i := 0; i < len(all); i += 25 {
		sample[all[i]] = true
	}
	for _, h := range shared10k.stats.Hubs {
		sample[h] = true
	}
	var names []string
	for n := range sample {
		names = append(names, n)
	}
	sort.Strings(names)
	if len(names) != gen.Notes {
		t.Fatalf("sample of %d notes, the golden digest covers %d", len(names), gen.Notes)
	}
	h := sha256.New()
	for _, n := range names {
		fmt.Fprintf(h, "%s\n", n)
		for _, dir := range []string{"in", "out"} {
			items, last, _ := depth1All(t, e, map[string]any{"path": n, "direction": dir, "limit": 200})
			if last.VisitCapped || last.Total != len(items) {
				t.Fatalf("%s %s: capped %v total %d items %d", n, dir, last.VisitCapped, last.Total, len(items))
			}
			rows := neighborRows(items)
			fmt.Fprintf(h, "%s %d\n%s\n", dir, len(rows), strings.Join(rows, "\n"))
		}
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != gen.SHA256 {
		t.Errorf("the depth-1 lists of the %d sampled notes of the 10k vault differ from what the removed tools returned (digest %s, want %s)", len(names), got, gen.SHA256)
	}
}

// writeHub writes hub.md and n notes that link to it, straight to disk.
func writeHub(t testing.TB, root string, n int) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, "hub.md"), []byte("# Hub\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("s%05d.md", i)), []byte("[[hub]]\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// A hub with 20,000 backlinks is listed completely: the walk of depth 2 and 3
// stops at 10,000 neighbors, depth 1 has no such limit.
func TestNeighborsDepth1HubPagesCompletely(t *testing.T) {
	testvault.SkipIfShort(t, "pages a 10k-note hub to the end")
	const n = 20_000
	e := newEnv(t)
	writeHub(t, e.root, n)
	start := time.Now()
	items, last, pages := depth1All(t, e, map[string]any{"path": "hub", "direction": "in", "limit": 200})
	t.Logf("%d neighbors in %d pages, %v", len(items), pages, time.Since(start))
	if len(items) != n || pages != n/200 {
		t.Fatalf("%d neighbors in %d pages, want %d in %d", len(items), pages, n, n/200)
	}
	if last.Total != n || last.VisitCapped || last.ScanCapped || last.Truncated || last.HasMore {
		t.Errorf("last page: total %d capped %v/%v truncated %v has_more %v", last.Total, last.VisitCapped, last.ScanCapped, last.Truncated, last.HasMore)
	}
	for i, it := range items {
		if want := fmt.Sprintf("s%05d.md", i); it.Path != want || it.Kind != "note" || it.Depth != 1 || it.Via != "hub.md" || it.Forward {
			t.Fatalf("neighbor %d = %+v, want %s", i, it, want)
		}
	}
	// Every response of the walk is under the cap, at the largest limit too.
	text, wire, isErr := e.callWire("get_neighbors", map[string]any{"path": "hub", "direction": "in", "limit": 200})
	if isErr || wire > 100*1024 {
		t.Errorf("limit 200: error %v, %d bytes: %.100s", isErr, wire, text)
	}
}

// A note added or removed between two pages neither repeats nor skips another.
func TestNeighborsDepth1KeysetStable(t *testing.T) {
	e := newEnv(t)
	writeHub(t, e.root, 300)
	first := e.nb(map[string]any{"path": "hub", "direction": "in", "limit": 100})
	if len(first.Neighbors) != 100 || first.NextCursor == "" || first.Total != 300 {
		t.Fatalf("first page: %d items, cursor %q, total %d", len(first.Neighbors), first.NextCursor, first.Total)
	}
	// Before the cursor: one note goes away and one appears. After it: one is added.
	if err := os.Remove(filepath.Join(e.root, "s00010.md")); err != nil {
		t.Fatal(err)
	}
	e.write("a-early.md", "[[hub]]\n")
	e.write("s00150b.md", "[[hub]]\n")
	seen := map[string]int{}
	for _, it := range first.Neighbors {
		seen[it.Path]++
	}
	args := map[string]any{"path": "hub", "direction": "in", "limit": 100, "cursor": first.NextCursor}
	sawChanged := false
	for pages := 0; ; pages++ {
		o := e.nb(args)
		sawChanged = sawChanged || containsNote(o.Notes, "continues after the last neighbor")
		for _, it := range o.Neighbors {
			seen[it.Path]++
		}
		if o.NextCursor == "" {
			break
		}
		if pages > 10 {
			t.Fatal("the cursor chain does not end")
		}
		args["cursor"] = o.NextCursor
	}
	for p, c := range seen {
		if c != 1 {
			t.Errorf("%s listed %d times", p, c)
		}
	}
	// Everything that existed after the cursor, and the note added after it, is listed.
	for i := 100; i < 300; i++ {
		if p := fmt.Sprintf("s%05d.md", i); seen[p] != 1 {
			t.Errorf("%s was skipped", p)
		}
	}
	if seen["s00150b.md"] != 1 {
		t.Error("the note added after the cursor was skipped")
	}
	if seen["a-early.md"] != 0 {
		t.Error("a note added before the cursor appeared after it")
	}
	if !sawChanged {
		t.Error("the response does not say the vault changed between pages")
	}
}

func TestNeighborsDepth1CursorTamper(t *testing.T) {
	e := newEnv(t)
	writeHub(t, e.root, 30)
	e.write("other.md", "[[hub]] [[s00001]]\n")
	d1 := e.nb(map[string]any{"path": "hub", "direction": "in", "limit": 5}).NextCursor
	d2 := e.nb(map[string]any{"path": "hub", "direction": "in", "depth": 2, "limit": 5}).NextCursor
	other := e.nb(map[string]any{"path": "other", "direction": "in", "limit": 1}).NextCursor
	if d1 == "" || d2 == "" {
		t.Fatalf("no cursors: %q %q (%q)", d1, d2, other)
	}
	base := map[string]any{"path": "hub", "direction": "in", "limit": 5}
	with := func(over map[string]any) map[string]any {
		a := map[string]any{}
		for k, v := range base {
			a[k] = v
		}
		for k, v := range over {
			a[k] = v
		}
		return a
	}
	for name, args := range map[string]map[string]any{
		"a depth 2 cursor at depth 1":      with(map[string]any{"cursor": d2}),
		"a cursor of another direction":    with(map[string]any{"direction": "out", "cursor": d1}),
		"a cursor of another note":         with(map[string]any{"path": "s00001", "cursor": d1}),
		"a depth 1 cursor at depth 2":      with(map[string]any{"depth": 2, "cursor": d1}),
		"a cursor of another relation":     with(map[string]any{"relation": "links_to", "cursor": d1}),
		"a cut cursor":                     with(map[string]any{"cursor": d1[:len(d1)-3]}),
		"an edited cursor":                 with(map[string]any{"cursor": flip(d1)}),
		"a cursor of another tool":         with(map[string]any{"cursor": cursorOfOtherTool(t, e)}),
		"text that is not a cursor at all": with(map[string]any{"cursor": "s00004.md"}),
	} {
		text, isErr := e.call("get_neighbors", args)
		if !isErr || !strings.Contains(text, "cursor") {
			t.Errorf("%s: error %v: %.200s", name, isErr, text)
		}
	}
	// The cursor itself still works with its own arguments.
	if o := e.nb(with(map[string]any{"cursor": d1})); len(o.Neighbors) != 5 || o.Neighbors[0].Path != "s00004.md" {
		t.Errorf("the page after the cursor: %v", o.paths())
	}
}

func flip(s string) string {
	b := []byte(s)
	i := len(b) / 2
	if b[i] == 'A' {
		b[i] = 'B'
	} else {
		b[i] = 'A'
	}
	return string(b)
}

func cursorOfOtherTool(t *testing.T, e *env) string {
	t.Helper()
	o := e.search(map[string]any{"query": "hub", "limit": 1})
	if o.NextCursor == "" {
		t.Fatal("no search cursor")
	}
	return o.NextCursor
}

// The cost of one page does not grow with the page number: pages deep in a
// 10k vault's biggest hub take about as long as the first.
func TestNeighborsDepth1Budget(t *testing.T) {
	if testing.Short() {
		t.Skip("generates 10,000 notes")
	}
	e := shared10kEnv(t)
	hub := shared10k.stats.Hubs[0]
	e.nb(map[string]any{"path": hub, "direction": "in", "limit": 1}) // builds the index
	var slowest time.Duration
	args := map[string]any{"path": hub, "direction": "in", "limit": 200}
	for pages := 0; ; pages++ {
		start := time.Now()
		o := e.nb(args)
		if took := time.Since(start); took > slowest {
			slowest = took
		}
		if o.NextCursor == "" || pages > 100 {
			break
		}
		args["cursor"] = o.NextCursor
	}
	// A page is a stat walk of the vault (the same on every call) and one pass
	// over the hub's links; the bound allows for the walk of 10,000 files.
	testvault.CheckDuration(t, "the slowest get_neighbors depth-1 page of the biggest hub", slowest, testvault.Scale(300*time.Millisecond))
	t.Logf("slowest page of the biggest hub: %v", slowest)
}
