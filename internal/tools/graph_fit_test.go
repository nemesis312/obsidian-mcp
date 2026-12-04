package tools_test

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
)

// Edges from the same note that differ only by relation are split across pages
// without losing or repeating one.
func TestBacklinksChainSplitsEdgesOfOneNote(t *testing.T) {
	e := newEnv(t)
	e.write("T.md", "target\n")
	e.write("a.md", "[[T]]\n")
	e.write("rel.md", "---\nrelations:\n  supersedes: \"[[T]]\"\n  extends: \"[[T]]\"\n---\nbody [[T]]\n")
	e.write("z.md", "[[T]]\n")
	v := oracleVault(t, e)
	_, edges, _ := v.NoteBacklinks("T.md")
	if len(edges) != 5 {
		t.Fatalf("oracle: %d edges", len(edges))
	}
	var want []string
	for _, ed := range edges {
		want = append(want, ed.From+"|"+ed.Rel)
	}
	for _, limit := range []int{1, 2, 4} {
		pages := e.chain("get_backlinks", map[string]any{"path": "T", "limit": limit}, 20)
		var got []string
		for _, p := range pages {
			for _, it := range p.items(t, "backlinks") {
				rel, _ := it["relation"].(string)
				got = append(got, it["from"].(string)+"|"+rel)
			}
		}
		sameList(t, fmt.Sprintf("limit %d", limit), got, want)
	}
}

// Every list is cut to the size limit on an item boundary and the cursor goes on
// from the last item shown, so a long-path vault is read to the end.
func TestListToolsFitLongPathsWithoutLosingItems(t *testing.T) {
	e := newEnv(t)
	dir := strings.Repeat("d", 220) + "/" + strings.Repeat("e", 220)
	e.write("T.md", "target\n")
	var sources []string
	for i := 0; i < 220; i++ {
		p := fmt.Sprintf("%s/s%03d.md", dir, i)
		sources = append(sources, p)
		e.write(p, "[[T]]\n")
	}
	var fan strings.Builder
	for _, s := range sources {
		fmt.Fprintf(&fan, "[[%s]] ", strings.TrimSuffix(s, ".md"))
	}
	e.write("fan.md", fan.String())
	for i := 0; i < 5; i++ {
		var sb strings.Builder
		for g := 0; g < 120; g++ {
			fmt.Fprintf(&sb, "[[ghost %03d]] ", g)
		}
		e.write(fmt.Sprintf("%s/g%d.md", dir, i), sb.String())
	}
	for i := 0; i < 220; i++ {
		e.write(fmt.Sprintf("%s/lonely%03d.md", dir, i), "alone\n")
	}
	sort.Strings(sources)

	check := func(tool string, args map[string]any, key, member string, want int) []gpage {
		t.Helper()
		pages := e.chain(tool, args, 50)
		if len(pages) < 2 {
			t.Fatalf("%s: %d page; the long paths must force a cut", tool, len(pages))
		}
		got := collect(t, pages, key, member)
		noRepeats(t, tool, got)
		if len(got) != want {
			t.Fatalf("%s: %d items over %d pages, want %d", tool, len(got), len(pages), want)
		}
		if !pages[0].hasNote("left out") {
			t.Errorf("%s: the first page was cut and says nothing: %v", tool, pages[0].notes())
		}
		return pages
	}
	back := check("get_backlinks", map[string]any{"path": "T", "limit": 500}, "backlinks", "from", 220)
	sameList(t, "backlinks", collect(t, back, "backlinks", "from"), sources)
	out := check("get_outgoing_links", map[string]any{"path": "fan", "limit": 500}, "links", "to", 220)
	sameList(t, "links", collect(t, out, "links", "to"), sources)
	check("list_unresolved_links", map[string]any{"limit": 100}, "unresolved", "target", 120)

	orph := e.chain("get_orphaned_notes", map[string]any{"limit": 500}, 50)
	if len(orph) < 2 || !orph[0].hasNote("left out") {
		t.Fatalf("orphans: %d pages, notes %v", len(orph), orph[0].notes())
	}
	got := strList(t, orph, "orphans")
	noRepeats(t, "orphans", got)
	v := oracleVault(t, e)
	want, _ := v.OrphansIn(index.Filter{})
	sameList(t, "orphans", got, want)
}

// Past 1,000 ranked candidates a name cannot be paged: the last page says so
// (paging_limited) instead of ending as if the list were complete.
func TestLinkedMentionsSaysWhenCandidatesCannotBeReached(t *testing.T) {
	e := newEnv(t)
	e.write("Zebra Quokka.md", "the note\n")
	for i := 0; i < 1100; i++ {
		e.write(fmt.Sprintf("m/z%04d.md", i), "a zebra quokka walks by\n")
	}
	pages := e.chain("get_linked_mentions", map[string]any{"path": "Zebra Quokka", "limit": 100}, 30)
	got := collect(t, pages, "mentions", "path")
	noRepeats(t, "mentions", got)
	last := pages[len(pages)-1]
	if len(got) != 999 || last.num("candidates") != 1101 { // 1,000 ranks are examined, one of them the note itself
		t.Errorf("%d mentions, candidates %d", len(got), last.num("candidates"))
	}
	if !last.flag("paging_limited") || !last.flag("truncated") || last.flag("has_more") || last.str("next_cursor") != "" || last.str("stopped") != "depth" {
		t.Errorf("last page = paging_limited %v truncated %v has_more %v stopped %q cursor %q",
			last.flag("paging_limited"), last.flag("truncated"), last.flag("has_more"), last.str("stopped"), last.str("next_cursor"))
	}
	if !last.hasNote("1,000") {
		t.Errorf("notes = %v", last.notes())
	}
}

// One call reads at most 400 notes. A page that read them all and found no
// mention still says so and hands out a cursor.
func TestLinkedMentionsReadLimitHasCursor(t *testing.T) {
	e := newEnv(t)
	e.write("Zebra Quokka.md", "the note\n")
	for i := 0; i < 600; i++ {
		e.write(fmt.Sprintf("m/z%04d.md", i), "a zebra-quokka walks by\n") // hyphenated: not the name
	}
	first := e.page("get_linked_mentions", map[string]any{"path": "Zebra Quokka"})
	if first.num("count") != 0 || first.num("scanned") != 400 || !first.flag("scan_capped") || !first.flag("has_more") ||
		first.str("stopped") != "read_cap" || first.str("next_cursor") == "" || !first.hasNote("read") {
		t.Fatalf("first page = scanned %d scan_capped %v has_more %v stopped %q notes %v",
			first.num("scanned"), first.flag("scan_capped"), first.flag("has_more"), first.str("stopped"), first.notes())
	}
	second := e.page("get_linked_mentions", map[string]any{"path": "Zebra Quokka", "cursor": first.str("next_cursor")})
	if second.num("scanned") != 200 || second.flag("has_more") || second.str("stopped") != "end" || second.str("next_cursor") != "" {
		t.Errorf("second page = scanned %d has_more %v stopped %q", second.num("scanned"), second.flag("has_more"), second.str("stopped"))
	}
}
