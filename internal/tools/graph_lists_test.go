package tools_test

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
)

// ---- get_orphaned_notes ----

func seedOrphanVault(t *testing.T, e *env) {
	t.Helper()
	for i := 0; i < 7; i++ {
		e.write(fmt.Sprintf("a/o%02d.md", i), "alone\n")
	}
	for i := 0; i < 5; i++ {
		e.write(fmt.Sprintf("b/p%02d.md", i), "alone\n")
	}
	e.write("a/linked.md", "[[b/target]]\n")
	e.write("b/target.md", "t\n")
	e.write("a/inside.md", "linked from outside the folder\n")
	e.write("c/src.md", "[[a/inside]]\n")
}

func TestOrphansToolFolderAndPages(t *testing.T) {
	e := newEnv(t)
	seedOrphanVault(t, e)
	v := oracleVault(t, e)

	for _, folder := range []string{"", "a", "b", "a/", "c", "nope"} {
		want, err := v.OrphansIn(index.Filter{Folder: folder})
		if err != nil {
			t.Fatal(err)
		}
		args := map[string]any{"limit": 3}
		if folder != "" {
			args["folder"] = folder
		}
		pages := e.chain("get_orphaned_notes", args, 20)
		got := strList(t, pages, "orphans")
		sameList(t, "orphans folder="+folder, got, want)
		for i, p := range pages {
			if p.num("total") != len(want) {
				t.Errorf("folder=%q page %d total = %d, want %d", folder, i, p.num("total"), len(want))
			}
			last := i == len(pages)-1
			if p.flag("truncated") == last {
				t.Errorf("folder=%q page %d: truncated = %v", folder, i, p.flag("truncated"))
			}
			if p.num("count") != len(p.items0("orphans")) {
				t.Errorf("count does not match the items")
			}
		}
		if folder == "a" && (len(got) != 7 || got[0] != "a/o00.md") {
			t.Errorf("folder a = %v: a note linked from outside the folder (a/inside.md) and one with a link (a/linked.md) are not orphans", got)
		}
	}

	// The same arguments as before: only the new keys are added.
	p := e.page("get_orphaned_notes", map[string]any{})
	for _, k := range []string{"orphans", "count", "total", "truncated", "notes"} {
		if _, ok := p.obj[k]; !ok {
			t.Errorf("missing key %s", k)
		}
	}
	if p.num("count") != 12 || p.num("total") != 12 || p.flag("truncated") || p.str("next_cursor") != "" {
		t.Errorf("default page = %v", p.obj)
	}
	if got := e.page("get_orphaned_notes", map[string]any{"folder": "b"}).str("folder"); got != "b" {
		t.Errorf("folder echo = %q", got)
	}
}

// items0 is the length of a plain string array member.
func (p gpage) items0(key string) []string {
	var l []string
	_ = json.Unmarshal(p.obj[key], &l)
	return l
}

func TestOrphansToolInsertBetweenPages(t *testing.T) {
	e := newEnv(t)
	seedOrphanVault(t, e)
	first := e.page("get_orphaned_notes", map[string]any{"folder": "a", "limit": 3})
	if len(first.items0("orphans")) != 3 || first.str("next_cursor") == "" {
		t.Fatalf("first page = %v", first.obj)
	}
	// One new orphan sorts before the cursor and one after it.
	e.write("a/o00-new.md", "alone\n")
	e.write("a/zz.md", "alone\n")
	rest := e.chain("get_orphaned_notes", map[string]any{"folder": "a", "limit": 3, "cursor": first.str("next_cursor")}, 20)
	got := strList(t, rest, "orphans")
	want := []string{"a/o03.md", "a/o04.md", "a/o05.md", "a/o06.md", "a/zz.md"}
	sameList(t, "after the insert", got, want)
	if !rest[0].hasNote("changed") {
		t.Errorf("the page must say the vault changed: %v", rest[0].notes())
	}
	all := append(first.items0("orphans"), got...)
	noRepeats(t, "pages", all)
}

func TestOrphansToolStillSorted(t *testing.T) {
	e := newEnv(t)
	for _, n := range []string{"b.md", "a.md", "Z/y.md", "w/a.md", "é.md", "10.md", "2.md"} {
		e.write(n, "x\n")
	}
	got := e.page("get_orphaned_notes", map[string]any{}).items0("orphans")
	if !sort.StringsAreSorted(got) || len(got) != 7 {
		t.Errorf("orphans = %v, want 7 paths in byte order", got)
	}
}

// The folder filter is search_notes's: same description, same errors.
func TestOrphansAndUnresolvedFolderIsSearchNotesFolder(t *testing.T) {
	e := newEnv(t)
	e.write("a.md", "x\n")
	desc := func(tool string) string {
		def, _ := toolSchema(e.s.GetTool(tool).Tool).Properties["folder"].(map[string]any)
		d, _ := def["description"].(string)
		return d
	}
	want := desc("search_notes")
	for _, tool := range []string{"get_orphaned_notes", "list_unresolved_links", "get_link_graph"} {
		if desc(tool) != want || want == "" {
			t.Errorf("%s: folder description differs from search_notes", tool)
		}
		for _, bad := range []string{"../x", "/abs", "C:/x", "a/../../b"} {
			got, isErr := e.call(tool, map[string]any{"folder": bad})
			ref, refErr := e.call("search_notes", map[string]any{"folder": bad})
			if !isErr || !refErr || got != ref {
				t.Errorf("%s folder=%q: %q (err %v), search_notes says %q", tool, bad, got, isErr, ref)
			}
		}
	}
}

// ---- get_neighbors depth 1: backlinks and outgoing links ----

func TestNeighborsDepth1InPaginates(t *testing.T) {
	e := newEnv(t)
	e.write("T.md", "target\n")
	var want []string
	for i := 0; i < 299; i++ {
		e.write(spoke(i), "see [[T]]\n")
		want = append(want, spoke(i))
	}
	e.write("rel.md", "---\nrelations:\n  supersedes: \"[[T]]\"\n---\nbody [[T]]\n")
	want = append(want, "rel.md")
	sort.Strings(want)

	var got []string
	args := map[string]any{"path": "T", "direction": "in", "limit": 100}
	for i, wantCount := range []int{100, 100, 100} {
		o := e.nb(args)
		if o.Returned != wantCount || o.Total != 300 || o.Path != "T.md" || o.Limit != 100 {
			t.Errorf("page %d: returned %d total %d path %q", i, o.Returned, o.Total, o.Path)
		}
		if (o.NextCursor != "") != (i < 2) || o.Truncated != (i < 2) || o.HasMore != (i < 2) {
			t.Errorf("page %d: next_cursor %q truncated %v has_more %v", i, o.NextCursor, o.Truncated, o.HasMore)
		}
		got = append(got, o.paths()...)
		args["cursor"] = o.NextCursor
	}
	// Sorted by path, once each; a source with a typed and a plain link is one
	// neighbor with both relations.
	sameList(t, "backlinks", got, want)
	typed, plain := 0, 0
	for _, p := range []string{"rel.md", spoke(0)} {
		o := e.nb(map[string]any{"path": "T", "direction": "in", "limit": 200})
		for _, it := range o.Neighbors {
			if it.Path != p {
				continue
			}
			switch strings.Join(it.Relations, ",") {
			case "links_to,supersedes":
				typed++
			case "links_to":
				plain++
			default:
				t.Errorf("%s relations = %v", p, it.Relations)
			}
		}
	}
	if typed != 1 || plain != 1 {
		t.Errorf("%d typed and %d plain, want 1 and 1", typed, plain)
	}
	// A limit above the cap is lowered, with a note, and nothing else changes.
	o := e.nb(map[string]any{"path": "T", "direction": "in", "limit": 9999})
	if o.Returned != 200 || o.Total != 300 || !containsNote(o.Notes, "above the maximum of 200") {
		t.Errorf("limit 9999: returned %d notes %v", o.Returned, o.Notes)
	}
}

func TestNeighborsDepth1InsertBetweenPages(t *testing.T) {
	e := newEnv(t)
	e.write("T.md", "target\n")
	for i := 0; i < 30; i++ {
		e.write(spoke(i), "see [[T]]\n")
	}
	first := e.nb(map[string]any{"path": "T", "direction": "in", "limit": 10})
	e.write("a-first.md", "[[T]]\n") // sorts before the cursor
	e.write("zz-last.md", "[[T]]\n") // sorts after it
	rest, _, _ := depth1All(t, e, map[string]any{"path": "T", "direction": "in", "limit": 10, "cursor": first.NextCursor})
	var got, want []string
	for _, it := range rest {
		got = append(got, it.Path)
	}
	for i := 10; i < 30; i++ {
		want = append(want, spoke(i))
	}
	want = append(want, "zz-last.md")
	sameList(t, "after the insert", got, want)
}

func TestNeighborsDepth1OutPaginates(t *testing.T) {
	e := newEnv(t)
	var sb strings.Builder
	sb.WriteString("---\nrelations:\n  extends: \"[[n150]]\"\n---\n")
	var want []string
	for i := 0; i < 299; i++ {
		fmt.Fprintf(&sb, "[[n%03d]] ", i)
		want = append(want, fmt.Sprintf("n%03d.md", i))
	}
	e.write("A.md", sb.String())
	for i := 0; i < 299; i++ {
		e.write(fmt.Sprintf("n%03d.md", i), "x\n")
	}
	var got []string
	typed := 0
	args := map[string]any{"path": "A", "direction": "out", "limit": 100}
	for i, wantCount := range []int{100, 100, 99} {
		o := e.nb(args)
		if o.Returned != wantCount || o.Total != 299 {
			t.Errorf("page %d: returned %d total %d", i, o.Returned, o.Total)
		}
		for _, it := range o.Neighbors {
			got = append(got, it.Path)
			if strings.Contains(strings.Join(it.Relations, ","), "extends") {
				typed++
			}
		}
		args["cursor"] = o.NextCursor
	}
	// Sorted by path (the removed tool kept source order, which has no key).
	sameList(t, "links by path", got, want)
	if typed != 1 {
		t.Errorf("%d neighbors with the extends relation, want 1", typed)
	}
}

func TestNeighborsKeepTheirKeys(t *testing.T) {
	e := newEnv(t)
	e.write("A.md", "[[B]]\n")
	e.write("B.md", "x\n")
	p := e.page("get_neighbors", map[string]any{"path": "A", "direction": "out"})
	var got []string
	for k := range p.obj {
		got = append(got, k)
	}
	sort.Strings(got)
	want := []string{"path", "direction", "depth", "total", "returned", "limit", "neighbors", "truncated", "has_more", "notes"}
	if strings.Join(got, ",") != strings.Join(sortedCopy(want), ",") {
		t.Errorf("keys = %v, want %v", got, want)
	}
	for _, it := range p.items(t, "neighbors") {
		for _, k := range []string{"path", "kind", "depth", "via", "relations", "forward", "link_kinds", "ambiguous"} {
			if _, ok := it[k]; !ok {
				t.Errorf("a neighbor has no %q: %v", k, it)
			}
		}
	}
}

// ---- list_unresolved_links ----

func seedUnresolvedVault(t *testing.T, e *env) {
	t.Helper()
	e.write("a/n1.md", "[[Ghost One]] [[Ghost Two]]\n")
	e.write("a/n2.md", "[[ghost one]] [[Ghost Two|alias]] [x](Ghost%20Two.md)\n")
	e.write("a/n3.md", "[[Ghost One#Heading]]\n")
	e.write("b/x.md", "[[Only B]]\n")
	e.write("c/t.md", "---\nrelations:\n  supersedes: \"[[Typed Ghost]]\"\n---\nbody\n")
	for i := 0; i < 8; i++ {
		e.write(fmt.Sprintf("p/pop%d.md", i), "[[Popular]]\n")
	}
	e.write("w/odd.md", "[[Año ✓]] [[He said \"hi\"]] [[v1.2.3]] [[dot.]] [[a.b.c.d]]\n")
}

func TestUnresolvedLinksTool(t *testing.T) {
	e := newEnv(t)
	seedUnresolvedVault(t, e)
	v := oracleVault(t, e)
	want, err := v.UnresolvedTargets(index.Filter{})
	if err != nil {
		t.Fatal(err)
	}

	full := e.page("list_unresolved_links", map[string]any{})
	items := full.items(t, "unresolved")
	if len(items) != len(want) || full.num("total") != len(want) || full.flag("truncated") {
		t.Fatalf("%d items, total %d, want %d", len(items), full.num("total"), len(want))
	}
	for i, it := range items {
		if it["target"] != want[i].Target || int(it["links"].(float64)) != want[i].Links || it["example"] != want[i].Example {
			t.Errorf("item %d = %v, want %+v", i, it, want[i])
		}
		for _, k := range []string{"target", "example", "links", "sources", "sources_total"} {
			if _, ok := it[k]; !ok {
				t.Errorf("item %d has no %s", i, k)
			}
		}
	}
	// Sorted by links (most first), then target.
	for i := 1; i < len(items); i++ {
		a, b := items[i-1], items[i]
		if a["links"].(float64) < b["links"].(float64) || a["links"] == b["links"] && a["target"].(string) >= b["target"].(string) {
			t.Errorf("not sorted at %d: %v then %v", i, a, b)
		}
	}
	byTarget := map[string]map[string]any{}
	for _, it := range items {
		byTarget[it["target"].(string)] = it
	}
	pop := byTarget["popular"]
	if pop == nil || pop["links"].(float64) != 8 || pop["sources_total"].(float64) != 8 || len(pop["sources"].([]any)) != 5 {
		t.Errorf("popular = %v, want 8 links, 8 sources_total, 5 sources", pop)
	}
	if items[0]["target"] != "popular" {
		t.Errorf("the most linked target must come first, got %v", items[0]["target"])
	}
	// One target for every spelling; the example keeps the author's spelling.
	g1 := byTarget["ghost one"]
	if g1 == nil || g1["links"].(float64) != 3 || g1["example"] != "Ghost One" {
		t.Errorf("ghost one = %v", g1)
	}
	g2 := byTarget["ghost two"]
	if g2 == nil || g2["links"].(float64) != 2 || g2["sources_total"].(float64) != 2 {
		t.Errorf("ghost two = %v", g2)
	}
	// A typed link to a missing note is listed.
	if byTarget["typed ghost"] == nil {
		t.Errorf("the typed ghost is missing: %v", byTarget)
	}
	if odd := byTarget["año ✓"]; odd == nil || odd["example"] != "Año ✓" {
		t.Errorf("the unicode target = %v", odd)
	}

	// The folder filter applies to the notes that write the links.
	b := e.page("list_unresolved_links", map[string]any{"folder": "b"})
	bi := b.items(t, "unresolved")
	if len(bi) != 1 || bi[0]["target"] != "only b" || b.num("total") != 1 || b.str("next_cursor") != "" {
		t.Errorf("folder b = %v", b.obj)
	}
	a := e.page("list_unresolved_links", map[string]any{"folder": "a"})
	if a.num("total") != 2 {
		t.Errorf("folder a total = %d, want 2 (ghost one, ghost two)", a.num("total"))
	}
	// Nothing missing in a folder: say so.
	empty := e.page("list_unresolved_links", map[string]any{"folder": "nope"})
	if empty.num("total") != 0 || len(empty.notes()) == 0 {
		t.Errorf("empty folder: %v", empty.obj)
	}
}

func TestUnresolvedLinksChainRoundTripsAnyTarget(t *testing.T) {
	e := newEnv(t)
	seedUnresolvedVault(t, e)
	long := strings.Repeat("l", 900)
	e.write("w/long.md", "[["+long+"]] [["+long+"]] [["+long+"]]\n")
	v := oracleVault(t, e)
	want, _ := v.UnresolvedTargets(index.Filter{})

	pages := e.chain("list_unresolved_links", map[string]any{"limit": 1}, 100)
	if len(pages) != len(want) {
		t.Fatalf("%d pages for %d targets", len(pages), len(want))
	}
	got := collect(t, pages, "unresolved", "target")
	if len(got) != len(want) {
		t.Fatalf("%d targets, want %d", len(got), len(want))
	}
	longSeen := false
	for i, g := range got {
		if len(want[i].Target) > 200 {
			longSeen = true
			if !strings.HasSuffix(g, "…") || len(g) > 210 {
				t.Errorf("a long target must be shown cut: %.80q (%d bytes)", g, len(g))
			}
			continue
		}
		if g != want[i].Target {
			t.Errorf("target %d = %q, want %q", i, g, want[i].Target)
		}
	}
	if !longSeen {
		t.Fatal("the long target was not listed")
	}
	// When the key of the 900-byte target fits in a cursor the chain pages by
	// key and no offset note is due; when it does not, the page after it uses an
	// offset cursor and says so. The chain checks above hold either way.
	sawOffsetNote := false
	for _, p := range pages {
		sawOffsetNote = sawOffsetNote || p.hasNote("counts items instead")
	}
	if !sawOffsetNote {
		t.Log("the long target fits in a cursor: the offset fallback was not exercised at tool level")
	}
	noRepeats(t, "targets", got)
}

func TestUnresolvedLinksInsertBetweenPages(t *testing.T) {
	e := newEnv(t)
	seedUnresolvedVault(t, e)
	first := e.page("list_unresolved_links", map[string]any{"limit": 3})
	served := collect(t, []gpage{first}, "unresolved", "target")
	// A popular target gains links (it was served: never repeated), a new one
	// appears that sorts after the cursor, one that sorts before it appears too.
	e.write("p/pop99.md", "[[Popular]] [[zzz brand new]]\n")
	e.write("p/pop98.md", "[[Popular]] [[Popular Two]] [[Popular Two]]\n")
	rest := e.chain("list_unresolved_links", map[string]any{"limit": 3, "cursor": first.str("next_cursor")}, 100)
	got := collect(t, rest, "unresolved", "target")
	noRepeats(t, "after the insert", append(append([]string(nil), served...), got...))
	has := func(s string) bool {
		for _, g := range got {
			if g == s {
				return true
			}
		}
		return false
	}
	if !has("zzz brand new") {
		t.Errorf("a target added after the cursor must appear: %v", got)
	}
	if !rest[0].hasNote("changed") {
		t.Errorf("the page must say the vault changed: %v", rest[0].notes())
	}
}

// ---- get_linked_mentions ----

func TestLinkedMentionsTool(t *testing.T) {
	e := newEnv(t)
	e.write("Auth Design.md", "---\naliases: [AD Spec]\n---\nthe note\n")
	e.write("m1.md", "We follow the auth design closely.\n")
	e.write("m2.md", "See [[Auth Design]] for the auth design.\n")
	e.write("m3.md", "auth-design is hyphenated\n")
	e.write("m4.md", "```\nauth design\n```\nand `auth design` inline\n")
	e.write("m5.md", "Read the AD Spec first.\n")
	e.write("m6.md", "<!-- auth design -->\nnothing here\n")

	p := e.page("get_linked_mentions", map[string]any{"path": "Auth Design"})
	ms := p.items(t, "mentions")
	var paths []string
	for _, m := range ms {
		paths = append(paths, m["path"].(string))
		for _, k := range []string{"path", "matched", "snippet"} {
			if s, _ := m[k].(string); s == "" {
				t.Errorf("mention %v has an empty %s", m, k)
			}
		}
	}
	sort.Strings(paths)
	if strings.Join(paths, ",") != "m1.md,m5.md" {
		t.Errorf("mentions = %v, want m1.md and m5.md (not the linked note, the hyphenated one, code or a comment)", paths)
	}
	for _, m := range ms {
		want := map[string]string{"m1.md": "Auth Design", "m5.md": "AD Spec"}[m["path"].(string)]
		snip := strings.ToLower(m["snippet"].(string))
		if m["matched"] != want || !strings.Contains(snip, "**auth**") && !strings.Contains(snip, "**ad**") {
			t.Errorf("mention %v: matched should be %q", m, want)
		}
	}
	var names []string
	_ = json.Unmarshal(p.obj["names"], &names)
	if strings.Join(names, "|") != "Auth Design|AD Spec" || p.str("path") != "Auth Design.md" {
		t.Errorf("names = %v path = %q", names, p.str("path"))
	}
	if p.num("count") != 2 || p.num("candidates") < 3 || p.num("scanned") < 2 || p.flag("has_more") || p.flag("truncated") ||
		p.flag("scan_capped") || p.flag("paging_limited") || p.str("stopped") != "end" || p.str("next_cursor") != "" {
		t.Errorf("flags = %v", p.obj)
	}
	for _, k := range []string{"unreadable", "has_more", "scan_capped", "paging_limited", "stopped", "candidates", "scanned"} {
		if _, ok := p.obj[k]; !ok {
			t.Errorf("missing key %s", k)
		}
	}
}

// v1 matched any substring of the name, wikilinks included: it listed "author"
// for a note named Auth. It no longer does.
func TestLinkedMentionsIsWholeWordAndSkipsLinkers(t *testing.T) {
	e := newEnv(t)
	e.write("Auth.md", "the note\n")
	e.write("author.md", "The author wrote the book.\n")
	e.write("said.md", "Auth is great.\n")
	e.write("linker.md", "Auth is great and also [[Auth]].\n")
	p := e.page("get_linked_mentions", map[string]any{"path": "Auth"})
	got := collect(t, []gpage{p}, "mentions", "path")
	sameList(t, "mentions", got, []string{"said.md"})
}

func TestLinkedMentionsPaginates(t *testing.T) {
	e := newEnv(t)
	e.write("Widget Gadget.md", "the note\n")
	for i := 0; i < 25; i++ {
		e.write(fmt.Sprintf("m%02d.md", i), fmt.Sprintf("note %d says widget gadget in text\n", i))
	}
	e.write("linked.md", "widget gadget and [[Widget Gadget]]\n")
	pages := e.chain("get_linked_mentions", map[string]any{"path": "Widget Gadget", "limit": 10}, 10)
	if len(pages) != 3 {
		t.Fatalf("%d pages, want 3", len(pages))
	}
	got := collect(t, pages, "mentions", "path")
	if len(got) != 25 {
		t.Fatalf("%d mentions over the pages, want 25", len(got))
	}
	noRepeats(t, "mentions", got)
	for i, p := range pages {
		last := i == len(pages)-1
		if p.flag("has_more") == last || p.flag("truncated") == last {
			t.Errorf("page %d: has_more %v truncated %v", i, p.flag("has_more"), p.flag("truncated"))
		}
		if p.num("candidates") != 27 {
			t.Errorf("page %d: candidates = %d, want 27 (25 mentions, the note itself and the linker)", i, p.num("candidates"))
		}
	}
	if pages[0].str("stopped") != "limit" || pages[2].str("stopped") != "end" {
		t.Errorf("stopped = %q then %q", pages[0].str("stopped"), pages[2].str("stopped"))
	}
}

func TestLinkedMentionsLongNotesAreHeadOnly(t *testing.T) {
	e := newEnv(t)
	e.write("Marker Name.md", "x\n")
	e.write("big.md", "the marker name is here. "+strings.Repeat("filler words ", 30000)+"\n")
	p := e.page("get_linked_mentions", map[string]any{"path": "Marker Name"})
	ms := p.items(t, "mentions")
	if len(ms) != 1 || ms[0]["head_only"] != true || !p.hasNote("head_only") {
		t.Errorf("mentions = %v notes = %v", ms, p.notes())
	}
}

// A page that cannot hold what the scan found is cut on a mention and the
// cursor resumes exactly after the last one shown: nothing is lost.
func TestLinkedMentionsTrimsAnOversizePage(t *testing.T) {
	e := newEnv(t)
	dir := strings.Repeat("d", 230) + "/" + strings.Repeat("e", 230) + "/" + strings.Repeat("f", 230)
	e.write("Widget Gadget.md", "x\n")
	var want []string
	for i := 0; i < 100; i++ {
		p := fmt.Sprintf("%s/m%03d.md", dir, i)
		want = append(want, p)
		e.write(p, fmt.Sprintf("note %d says widget gadget %s\n", i, strings.Repeat("and then some more words follow ", 10)))
	}
	sort.Strings(want)
	v := oracleVault(t, e)
	_ = v
	args := map[string]any{"path": "Widget Gadget", "limit": 100}
	walks := countWalks(func() { e.call("get_linked_mentions", map[string]any{"path": "Widget Gadget", "limit": 5}) })
	if walks != 1 {
		t.Errorf("a normal call made %d stat walks, want 1", walks)
	}
	var pages []gpage
	walks = countWalks(func() { pages = e.chain("get_linked_mentions", args, 10) })
	if len(pages) < 2 {
		t.Fatalf("%d page: the first page must have been cut to fit the size limit", len(pages))
	}
	if !pages[0].hasNote("left out") && pages[0].num("count") >= 100 {
		t.Errorf("the first page holds %d mentions and says nothing", pages[0].num("count"))
	}
	got := collect(t, pages, "mentions", "path")
	noRepeats(t, "mentions", got)
	if len(got) != 100 {
		t.Fatalf("%d mentions over %d pages, want 100", len(got), len(pages))
	}
	if walks != len(pages) {
		t.Errorf("%d walks for %d pages: each call must walk the vault once", walks, len(pages))
	}
	gotSorted := sortedCopy(got)
	sameList(t, "the set of mentions", gotSorted, want)
}

// A page cut for size is built in the one walk of the call, is not empty, says
// it was shortened, and its cursor continues with the mention that did not fit.
func TestLinkedMentionsOversizePageIsOneWalk(t *testing.T) {
	e := newEnv(t)
	dir := strings.Repeat("d", 190) + "/" + strings.Repeat("e", 190) + "/" + strings.Repeat("f", 190) + "/" + strings.Repeat("g", 190)
	e.write("Widget Gadget.md", "x\n")
	var want []string
	for i := 0; i < 150; i++ {
		p := fmt.Sprintf("%s/m%03d.md", dir, i)
		if len(p) < 700 || len(p) > 1024 {
			t.Fatalf("path is %d bytes", len(p))
		}
		want = append(want, p)
		e.write(p, fmt.Sprintf("note %d says widget gadget %s\n", i, strings.Repeat("and then some more words follow ", 5)))
	}
	sort.Strings(want)
	e.call("get_linked_mentions", map[string]any{"path": "Widget Gadget", "limit": 1}) // build the index

	args := map[string]any{"path": "Widget Gadget", "limit": 100}
	var first gpage
	if n := countWalks(func() { first = e.page("get_linked_mentions", args) }); n != 1 {
		t.Fatalf("the oversize call made %d stat walks, want 1", n)
	}
	if first.num("count") == 0 || first.num("count") >= 100 {
		t.Fatalf("count = %d: the page must be non-empty and shortened", first.num("count"))
	}
	if !first.flag("has_more") || first.str("next_cursor") == "" || !first.hasNote("shortened") {
		t.Errorf("has_more %v cursor %q notes %v", first.flag("has_more"), first.str("next_cursor"), first.notes())
	}
	var pages []gpage
	walks := countWalks(func() { pages = e.chain("get_linked_mentions", args, 20) })
	if walks != len(pages) {
		t.Errorf("%d walks for %d pages", walks, len(pages))
	}
	got := collect(t, pages, "mentions", "path")
	noRepeats(t, "mentions", got)
	sameList(t, "the set of mentions", sortedCopy(got), want)
}

// ---- common ----

func TestGraphToolsOneStatWalkPerCall(t *testing.T) {
	e := newEnv(t)
	seedUnresolvedVault(t, e)
	e.write("T.md", "x\n")
	e.write("A.md", "[[T]]\n")
	e.write("Lonely Note.md", "x\n")
	e.write("S.md", "we mention lonely note here\n")
	for _, tool := range []string{"get_orphaned_notes", "get_link_graph", "list_unresolved_links"} {
		e.call(tool, map[string]any{}) // build the index
	}
	cases := []struct {
		tool string
		args map[string]any
	}{
		{"get_orphaned_notes", map[string]any{}},
		{"get_orphaned_notes", map[string]any{"folder": "a", "limit": 1}},
		{"get_neighbors", map[string]any{"path": "T", "direction": "in"}},
		{"get_neighbors", map[string]any{"path": "A", "direction": "out", "limit": 1}},
		{"get_link_graph", map[string]any{}},
		{"get_link_graph", map[string]any{"folder": "a", "limit": 1}},
		{"get_linked_mentions", map[string]any{"path": "Lonely Note"}},
		{"list_unresolved_links", map[string]any{}},
		{"list_unresolved_links", map[string]any{"folder": "b", "limit": 1}},
	}
	for _, c := range cases {
		if n := countWalks(func() { e.call(c.tool, c.args) }); n != 1 {
			t.Errorf("%s(%v) made %d stat walks, want exactly 1", c.tool, c.args, n)
		}
	}
	// A refused call walks nothing.
	for _, c := range cases[:2] {
		bad := map[string]any{"limit": "many"}
		if n := countWalks(func() { e.call(c.tool, bad) }); n != 0 {
			t.Errorf("a refused %s call made %d stat walks", c.tool, n)
		}
	}
}

func TestGraphToolsArgumentErrors(t *testing.T) {
	e := newEnv(t)
	e.write("A.md", "x\n")
	for _, tool := range []string{"get_neighbors", "get_linked_mentions"} {
		text, isErr := e.call(tool, map[string]any{})
		if !isErr || !strings.HasPrefix(text, "path is required.") {
			t.Errorf("%s with no path: %q", tool, text)
		}
	}
	for _, tool := range []string{"get_neighbors", "get_linked_mentions", "get_orphaned_notes", "get_link_graph", "list_unresolved_links"} {
		args := map[string]any{"path": "A"}
		text, isErr := e.call(tool, map[string]any{"path": "A", "limit": "many"})
		if !isErr || !strings.Contains(text, "limit: must be a whole number") {
			t.Errorf("%s limit=many: %v %q", tool, isErr, text)
		}
		text, isErr = e.call(tool, map[string]any{"path": "A", "cursor": "not a cursor"})
		if !isErr || !strings.Contains(text, "cursor is not valid") {
			t.Errorf("%s with a made-up cursor: %v %q", tool, isErr, text)
		}
		_ = args
	}
	// A cursor from another tool says so.
	first := e.page("get_orphaned_notes", map[string]any{"limit": 1})
	e.write("B.md", "y\n")
	e.write("C.md", "y\n")
	first = e.page("get_orphaned_notes", map[string]any{"limit": 1})
	text, isErr := e.call("list_unresolved_links", map[string]any{"cursor": first.str("next_cursor")})
	if !isErr || !strings.Contains(text, "issued by another tool") {
		t.Errorf("a cursor of another tool: %v %q", isErr, text)
	}
}

func TestGraphToolsDescriptions(t *testing.T) {
	e := newEnv(t)
	d := func(n string) string { return e.s.GetTool(n).Tool.Description }
	for _, want := range []string{
		"without linking to it", "frontmatter aliases", "in order", "separated by spaces", "auth-design does not match \"Auth Design\"",
		"code, comments, math, links and URLs is ignored", "first 1,000 ranked candidates per name", "20 mentions by default and 100 at most",
	} {
		if !strings.Contains(d("get_linked_mentions"), want) {
			t.Errorf("get_linked_mentions description lacks %q", want)
		}
	}
	for tool, want := range map[string][]string{
		"get_orphaned_notes":    {"100 paths by default and 500 at most", "next_cursor", "folder"},
		"get_neighbors":         {"backlinks", "outgoing links", "direction in", "direction out", "link_kinds", "ambiguous", "50 neighbors per call by default and 200 at most", "next_cursor", "relation", "exact"},
		"get_link_graph":        {"obsidian-mcp-graph/1", "100 source notes by default and 500 at most", "edges_truncated", "out_total", "48 KB"},
		"list_unresolved_links": {"50 targets by default and 100 at most", "mentioned but have no page", "sources_total", "example"},
	} {
		for _, w := range want {
			if !strings.Contains(d(tool), w) && !(tool == "list_unresolved_links" && w == "mentioned but have no page") {
				t.Errorf("%s description lacks %q: %s", tool, w, d(tool))
			}
		}
	}
	if desc := d("list_unresolved_links"); !strings.Contains(desc, "concepts that are mentioned but have no page") {
		t.Errorf("list_unresolved_links must say it lists concepts that notes mention but that have no page: %s", desc)
	}
	// The caps in the schema and the description are one number.
	for tool, caps := range map[string][2]int{"get_orphaned_notes": {100, 500}, "get_neighbors": {50, 200},
		"get_link_graph": {100, 500}, "get_linked_mentions": {20, 100}, "list_unresolved_links": {50, 100}} {
		def := toolSchema(e.s.GetTool(tool).Tool).Properties["limit"].(map[string]any)
		def0, _ := asInt(def["default"])
		max0, _ := asInt(def["maximum"])
		if def0 != caps[0] || max0 != caps[1] {
			t.Errorf("%s limit default/max = %d/%d, want %v", tool, def0, max0, caps)
		}
	}
}
