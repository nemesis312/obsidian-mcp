package memory_test

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
	"github.com/nemesis312/obsidian-mcp/v2/internal/memory"
)

var now = time.Date(2026, 12, 2, 9, 30, 0, 0, time.UTC)

const nowStamp = "2026-12-02T09:30:00Z"

func oldNote() map[string]any {
	return map[string]any{
		"id": "my-api-jwt", "title": "JWT", "type": "decision", "project": "my-api",
		"status": "active", "tags": []any{"auth", "jwt"},
		"created": "2026-12-01T14:05:00Z", "updated": "2026-12-01T14:05:00Z",
	}
}

func TestMergeFrontmatter(t *testing.T) {
	tests := []struct {
		name        string
		old         map[string]any
		save        memory.Save
		wantChanged bool
		want        map[string]any
	}{
		{"nothing sent", oldNote(), memory.Save{}, false, map[string]any{}},
		{"only content sent", oldNote(), memory.Save{Content: "text"}, false, map[string]any{}},
		{"same scalars", oldNote(), memory.Save{Title: "JWT", Status: "active", Project: "my-api", Type: "decision"}, false, map[string]any{}},
		{"same scalars other case project", oldNote(), memory.Save{Project: "MY-API", Type: "Decision"}, false, map[string]any{}},
		{"status overwritten", oldNote(), memory.Save{Status: "resolved"}, true,
			map[string]any{"status": "resolved", "updated": nowStamp}},
		{"outcome and correction", oldNote(), memory.Save{Outcome: "Corrected", Correction: "use RS256"}, true,
			map[string]any{"outcome": "corrected", "correction": "use RS256", "updated": nowStamp}},
		{"title overwritten", oldNote(), memory.Save{Title: "JWT rotation"}, true,
			map[string]any{"title": "JWT rotation", "updated": nowStamp}},
		{"tags unioned in first-seen order", oldNote(), memory.Save{Tags: []string{"jwt", "security", "auth", "oauth"}}, true,
			map[string]any{"tags": []any{"auth", "jwt", "security", "oauth"}, "updated": nowStamp}},
		{"tags dedupe is case-sensitive", oldNote(), memory.Save{Tags: []string{"JWT"}}, true,
			map[string]any{"tags": []any{"auth", "jwt", "JWT"}, "updated": nowStamp}},
		{"tags already there", oldNote(), memory.Save{Tags: []string{"auth", "#jwt"}}, false, map[string]any{}},
		{"tags added when none", func() map[string]any { m := oldNote(); delete(m, "tags"); return m }(),
			memory.Save{Tags: []string{"a"}}, true, map[string]any{"tags": []any{"a"}, "updated": nowStamp}},
		{"scalar tag in old", func() map[string]any { m := oldNote(); m["tags"] = "auth"; return m }(),
			memory.Save{Tags: []string{"jwt"}}, true, map[string]any{"tags": []any{"auth", "jwt"}, "updated": nowStamp}},
		{"supersedes goes to relations", oldNote(), memory.Save{Supersedes: []string{"Old Decision"}}, true,
			map[string]any{"relations": map[string]any{"supersedes": []any{"[[Old Decision]]"}}, "updated": nowStamp}},
		{"derived_from unioned with old relations", func() map[string]any {
			m := oldNote()
			m["relations"] = map[string]any{"derived_from": "[[raw/a]]", "blocks": []any{"[[x]]"}}
			return m
		}(), memory.Save{DerivedFrom: []string{"raw/b", "raw/a"}}, true,
			map[string]any{"relations": map[string]any{"derived_from": []any{"[[raw/a]]", "[[raw/b]]"}, "blocks": []any{"[[x]]"}}, "updated": nowStamp}},
		{"relation already there", func() map[string]any {
			m := oldNote()
			m["relations"] = map[string]any{"supersedes": []any{"[[Old]]"}}
			return m
		}(), memory.Save{Supersedes: []string{"Old", "[[Old]]"}}, false, map[string]any{}},
		{"note without id is not given one (D2)", func() map[string]any { m := oldNote(); delete(m, "id"); return m }(),
			memory.Save{Title: "JWT rotation"}, true,
			map[string]any{"title": "JWT rotation", "updated": nowStamp}},
		{"note without id, id sent: still none written", func() map[string]any { m := oldNote(); delete(m, "id"); return m }(),
			memory.Save{ID: "chosen"}, false, map[string]any{}},
		{"same id different case", oldNote(), memory.Save{ID: "MY-API-JWT"}, false, map[string]any{}},
		{"time created is not an update", func() map[string]any { m := oldNote(); m["created"] = now; return m }(),
			memory.Save{Status: "resolved"}, true, map[string]any{"status": "resolved", "updated": nowStamp}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, changed, err := memory.MergeFrontmatter(tc.old, tc.save, now)
			if err != nil {
				t.Fatalf("error: %v", err)
			}
			if changed != tc.wantChanged {
				t.Errorf("changed = %v, want %v (updates %v)", changed, tc.wantChanged, got)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("updates = %#v\nwant      %#v", got, tc.want)
			}
			for _, never := range []string{"created", "project", "type"} {
				if _, ok := got[never]; ok {
					t.Errorf("%s must not be in an update of a complete note", never)
				}
			}
			if _, ok := got["updated"]; ok != tc.wantChanged {
				t.Errorf("updated present = %v, changed = %v", ok, tc.wantChanged)
			}
		})
	}
}

func TestMergeFrontmatterRefusals(t *testing.T) {
	tests := []struct {
		name string
		save memory.Save
		want string
	}{
		{"project mismatch", memory.Save{Project: "other"}, "update_frontmatter"},
		{"type mismatch", memory.Save{Type: "bug"}, "update_frontmatter"},
		{"id mismatch", memory.Save{ID: "another-id"}, "never changes"},
		{"invalid id", memory.Save{ID: "a/b"}, "id"},
		{"content over 64 KiB", memory.Save{Content: strings.Repeat("x", memory.MaxContentBytes+1)}, "content"},
		{"too many tags", memory.Save{Tags: manyStrings(memory.MaxTags + 1)}, "tags"},
		{"too many supersedes", memory.Save{Supersedes: manyStrings(memory.MaxLinks + 1)}, "supersedes"},
		{"unusable link", memory.Save{Related: []string{"[[ ]]|`"}}, "related"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := memory.MergeFrontmatter(oldNote(), tc.save, now)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want it to mention %q", err, tc.want)
			}
		})
	}
}

func TestContentCapIsExactly64KiB(t *testing.T) {
	ok := memory.Save{Content: strings.Repeat("x", memory.MaxContentBytes)}
	if _, _, err := memory.MergeFrontmatter(oldNote(), ok, now); err != nil {
		t.Errorf("64 KiB is refused: %v", err)
	}
	if memory.MaxContentBytes != 64<<10 {
		t.Errorf("MaxContentBytes = %d", memory.MaxContentBytes)
	}
}

func manyStrings(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = "t" + strings.Repeat("x", i%7) + string(rune('a'+i%26)) + strings.Repeat("y", i/26)
	}
	return out
}

func TestRelationValueNeverCode(t *testing.T) {
	tests := []struct{ in, want string }{
		{"Note", "[[Note]]"},
		{"[[Note]]", "[[Note]]"},
		{"folder/Note", "[[folder/Note]]"},
		{"`Note`", "[[Note]]"},
		{"a`b`c", "[[a b c]]"},
		{"Note|alias", "[[Note alias]]"},
		{"a]]b[[c", "[[a b c]]"},
		{"line\nbreak", "[[line break]]"},
		{"bidi‮Note", "[[bidiNote]]"},
		{"  ", ""},
		{"``", ""},
		{"[[]]", ""},
	}
	for _, tc := range tests {
		got := memory.RelationValue(tc.in)
		if got != tc.want {
			t.Errorf("RelationValue(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if strings.ContainsAny(got, "`\n") || strings.Count(got, "[[") > 1 || strings.Count(got, "]]") > 1 {
			t.Errorf("RelationValue(%q) = %q is not a single plain link", tc.in, got)
		}
	}
}

func TestPlanCreate(t *testing.T) {
	path, content, err := memory.PlanCreate(memory.Save{
		Root: "memory", Project: "My API", Title: "JWT refresh strategy", Type: "Decision",
		Content: "Use refresh tokens.\n", Tags: []string{"auth", "#jwt"}, Related: []string{"Auth Design"},
		Supersedes: []string{"Old JWT"},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if want := "memory/my-api/decision/2026-12-02-jwt-refresh-strategy.md"; path != want {
		t.Errorf("path = %q, want %q", path, want)
	}
	fm, body, err := markdown.ParseFrontmatter(content)
	if err != nil || fm == nil {
		t.Fatalf("the created note does not parse: %v\n%s", err, content)
	}
	wantFM := map[string]any{
		"id": "my-api-jwt-refresh-strategy-4c9b", "title": "JWT refresh strategy", "type": "decision",
		"project": "My API", "status": "active", "tags": []any{"auth", "jwt"},
	}
	for k, want := range wantFM {
		if !reflect.DeepEqual(fm.Data[k], want) {
			t.Errorf("frontmatter %s = %#v, want %#v", k, fm.Data[k], want)
		}
	}
	for _, k := range []string{"created", "updated"} {
		if s := asString(fm.Data[k]); s != nowStamp {
			t.Errorf("%s = %q, want %q", k, s, nowStamp)
		}
	}
	for _, k := range []string{"outcome", "correction"} {
		if _, ok := fm.Data[k]; ok {
			t.Errorf("empty %s was written", k)
		}
	}
	rels, _, issues := markdown.ParseRelations(content)
	if len(issues) != 0 || len(rels) != 1 || rels[0].Name != "supersedes" || rels[0].Value != "[[Old JWT]]" {
		t.Errorf("relations = %v, issues %v", rels, issues)
	}
	if !strings.Contains(body, "Use refresh tokens.") || !strings.Contains(body, "## Related\n\n- [[Auth Design]]\n") {
		t.Errorf("body = %q", body)
	}
	if strings.Index(body, "Use refresh") > strings.Index(body, "## Related") {
		t.Error("related comes before the content")
	}
}

func asString(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case time.Time:
		return t.UTC().Format(memory.TimeLayout)
	}
	return ""
}

func TestPlanCreateStatusByType(t *testing.T) {
	for typ, want := range map[string]string{"bug": "open", "decision": "active", "source": "active"} {
		_, content, err := memory.PlanCreate(memory.Save{Project: "p", Title: "t", Type: typ}, now)
		if err != nil {
			t.Fatal(err)
		}
		fm, _, _ := markdown.ParseFrontmatter(content)
		if fm.Data["status"] != want {
			t.Errorf("type %s: status = %v, want %s", typ, fm.Data["status"], want)
		}
	}
	_, content, _ := memory.PlanCreate(memory.Save{Project: "p", Title: "t", Type: "bug", Status: "resolved"}, now)
	if fm, _, _ := markdown.ParseFrontmatter(content); fm.Data["status"] != "resolved" {
		t.Errorf("caller status was overridden: %v", fm.Data["status"])
	}
}

func TestPlanCreateSourceHasLink(t *testing.T) {
	path, content, err := memory.PlanCreate(memory.Save{
		Root: "memory", Project: "wiki", Title: "Attention Paper", Type: "source",
		DerivedFrom: []string{"raw/wiki/attention.pdf", "raw/wiki/notes.md"}, Content: "Summary.",
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if path != "memory/wiki/source/attention-paper.md" {
		t.Errorf("path = %q (a wiki type has no date)", path)
	}
	_, body, _ := markdown.ParseFrontmatter(content)
	first := strings.SplitN(strings.TrimLeft(body, "\n"), "\n", 2)[0]
	for _, l := range []string{"[[raw/wiki/attention.pdf]]", "[[raw/wiki/notes.md]]"} {
		if !strings.Contains(first, l) {
			t.Errorf("first body line %q lacks %s", first, l)
		}
	}
	rels, _, _ := markdown.ParseRelations(content)
	if len(rels) != 2 || rels[0].Name != "derived_from" {
		t.Errorf("relations = %v", rels)
	}
	if !strings.Contains(body, "Summary.") {
		t.Error("content is missing")
	}
	// A non-source note does not get the line.
	_, other, _ := memory.PlanCreate(memory.Save{Project: "wiki", Title: "X", Type: "concept", DerivedFrom: []string{"a"}}, now)
	if strings.Contains(other, "Derived from") {
		t.Error("a concept note got the source link line")
	}
}

func TestPlanCreateRequiresFields(t *testing.T) {
	for name, s := range map[string]memory.Save{
		"no project":                  {Title: "t", Type: "note"},
		"no type":                     {Project: "p", Title: "t"},
		"no title":                    {Project: "p", Type: "note"},
		"title is only control chars": {Project: "p", Type: "note", Title: "‮\x00\n"},
		"bad id":                      {Project: "p", Type: "note", Title: "t", ID: "a/b"},
	} {
		if _, _, err := memory.PlanCreate(s, now); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// TestPlanCreateHostileText checks that hostile input never reaches a path
// unslugged and never breaks the frontmatter.
func TestPlanCreateHostileText(t *testing.T) {
	for _, in := range hostileTexts {
		if strings.TrimSpace(strings.Map(func(r rune) rune {
			if r < 0x20 || r == 0x7f {
				return -1
			}
			return r
		}, in)) == "" {
			continue
		}
		path, content, err := memory.PlanCreate(memory.Save{Project: in, Title: in, Type: "note", ID: "", Content: in, Tags: []string{in}, Related: []string{in}}, now)
		if err != nil {
			continue // a refusal is fine; a bad write is not
		}
		if strings.Count(path, "/") != 3 {
			t.Errorf("path %q for %.20q has a separator from the input", path, in)
		}
		fm, _, err := markdown.ParseFrontmatter(content)
		if err != nil || fm == nil {
			t.Errorf("frontmatter for %.20q does not parse back: %v", in, err)
			continue
		}
		if id, ok := fm.Data["id"].(string); !ok || memory.ValidID(id) != nil {
			t.Errorf("id %q for %.20q is not valid", fm.Data["id"], in)
		}
	}
}

func TestResolveID(t *testing.T) {
	if id, err := memory.ResolveID(memory.Save{ID: " given-id ", Project: "p", Title: "t"}); err != nil || id != "given-id" {
		t.Errorf("ResolveID = %q, %v", id, err)
	}
	if id, err := memory.ResolveID(memory.Save{Project: "My API", Title: "T One"}); err != nil || id != "my-api-t-one-8cae" {
		t.Errorf("ResolveID = %q, %v", id, err)
	}
	if _, err := memory.ResolveID(memory.Save{Project: "p"}); err == nil {
		t.Error("no id and no title is accepted")
	}
}
