package tools

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

func TestClipper(t *testing.T) {
	var c clipper
	if got := c.tag(strings.Repeat("é", 100)); len(got) > maxTagBytes+len("…") || !strings.HasSuffix(got, "…") {
		t.Errorf("tag = %d bytes", len(got))
	}
	if got := c.tag("short"); got != "short" {
		t.Errorf("a short tag must not change: %q", got)
	}
	_ = c.title(strings.Repeat("t", 5000))
	_ = c.name(strings.Repeat("n", 5000))
	// A path that fits is returned byte for byte, odd characters included.
	odd := "dir/a\nb\x1b[31m‮.md"
	if p, long := c.path(odd); p != odd || long {
		t.Errorf("a path that fits must be exact: %q %v", p, long)
	}
	p, long := c.path(strings.Repeat("p", maxPathBytes+1) + ".md")
	if !long || len(p) > maxPathBytes+len("…") {
		t.Errorf("a path over the limit is cut and flagged: %d %v", len(p), long)
	}
	var n Notes
	c.addNotes(&n)
	b, _ := json.Marshal(n)
	for _, want := range []string{"tags were longer than 64 bytes", "titles were longer than 200", "names were longer than 64", "path longer than 1024 bytes", "path_too_long", "control or direction-changing characters"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("notes %s lack %q", b, want)
		}
	}
	var none clipper
	var empty Notes
	none.addNotes(&empty)
	if empty.Len() != 0 {
		t.Error("nothing cut, nothing said")
	}
}

// One note with a huge field cannot make an item large.
func TestFormatHitBoundsEveryField(t *testing.T) {
	big := strings.Repeat("x", 20000)
	h := vault.SearchHitOut{SearchHit: index.SearchHit{
		Path: strings.Repeat("d", 5000) + ".md", Fields: []string{"body"},
		Meta: index.Meta{Title: big, Project: big, Type: big, Status: big, Tags: []string{big, big, big, big, big, big, big, big, big, big, big, big}},
	}, Snippet: "s", SnippetFrom: "body"}
	var c clipper
	it := formatHit(&c, h)
	b, _ := json.Marshal(it)
	if len(b) > 3000 {
		t.Errorf("an item built from 20 KB fields is %d bytes", len(b))
	}
	if !it.PathTooLong || !it.TagsTruncated || len(it.Tags) != maxResultTags {
		t.Errorf("flags: %+v", it)
	}
}

// A hub path is written into a sentence: it must be made safe first.
func TestOverviewHintsMakePathsSafe(t *testing.T) {
	has := func(string) bool { return true }
	ov := index.Overview{Notes: 5, Orphans: 2, UnresolvedTargets: 1, TopTags: []index.TagCount{{Tag: "a", Count: 1}}}
	hints := overviewHints(ov, "dir/hub\n\x1b[31m‮"+strings.Repeat("z", 500)+".md", has)
	joined := strings.Join(hints, " ")
	if strings.ContainsAny(joined, "\n\x1b‮") || len(joined) > 1500 {
		t.Errorf("unsafe or long hint text: %q", joined)
	}
	for _, tool := range []string{"query_graph", "get_neighbors", "list_unresolved_links", "get_orphaned_notes", "search_notes", "list_vault_files"} {
		if !strings.Contains(joined, tool) {
			t.Errorf("with every tool registered the hints must name %s: %v", tool, hints)
		}
	}
	none := overviewHints(ov, "hub.md", func(string) bool { return false })
	if len(none) != 0 {
		t.Errorf("with no tool registered there is nothing to point to: %v", none)
	}
	if got := overviewHints(index.Overview{}, "", has); len(got) != 1 || !strings.Contains(got[0], "No notes match") {
		t.Errorf("empty: %v", got)
	}
}

func TestNormalizeSchemaDropsEmptyRequired(t *testing.T) {
	plain := normalizeSchema(mcp.Tool{Name: "a", InputSchema: mcp.ToolInputSchema{Type: "object", Properties: map[string]any{"x": map[string]any{"type": "string"}}}})
	if strings.Contains(string(plain.RawInputSchema), "required") || plain.InputSchema.Type != "" {
		t.Errorf("raw = %s", plain.RawInputSchema)
	}
	req := normalizeSchema(mcp.Tool{Name: "b", InputSchema: mcp.ToolInputSchema{Type: "object", Properties: map[string]any{}, Required: []string{"x"}}})
	if !strings.Contains(string(req.RawInputSchema), `"required":["x"]`) {
		t.Errorf("raw = %s", req.RawInputSchema)
	}
	b, err := json.Marshal(plain) // the tool must still encode
	if err != nil || !strings.Contains(string(b), `"inputSchema":{"properties":{"x":{"type":"string"}},"type":"object"}`) {
		t.Errorf("tool json = %s %v", b, err)
	}
}

// A hint is shown only when every tool it names is registered.
func TestCapAdviceNamesOnlyRegisteredTools(t *testing.T) {
	s := server.NewMCPServer("t", "0")
	tool := readOnly(mcp.Tool{Name: "t1", InputSchema: mcp.ToolInputSchema{Type: "object"}})
	hint := capHint{Text: "Use zzz_tool instead.", Needs: []string{"zzz_tool"}}
	adv := narrowAdvice(s, tool, hint)()
	if strings.Contains(adv, "zzz_tool") || !strings.Contains(adv, "t1 has no parameter that limits") {
		t.Errorf("advice = %q", adv)
	}
	addTool(s, readOnly(mcp.Tool{Name: "zzz_tool", InputSchema: mcp.ToolInputSchema{Type: "object"}}), nil)
	if adv := narrowAdvice(s, tool, hint)(); !strings.Contains(adv, "Use zzz_tool instead.") {
		t.Errorf("advice = %q", adv)
	}
}

// fitItems never lets a caller issue a cursor that does not advance.
func TestFitItemsAlwaysAdvances(t *testing.T) {
	for n := 1; n < 6; n++ {
		items := make([]string, n)
		for i := range items {
			items[i] = strings.Repeat("z", 50000)
		}
		for _, budget := range []int{0, 100, 60000, 1 << 20} {
			kept, dropped := fitItems(items, budget, nil)
			if len(kept) < 1 || len(kept)+dropped != n {
				t.Errorf("n=%d budget=%d: kept %d dropped %d", n, budget, len(kept), dropped)
			}
		}
	}
}
