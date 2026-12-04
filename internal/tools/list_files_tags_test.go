package tools_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/testvault"
)

// list_vault_files with tags is the one tool that lists the notes of a tag. The
// golden file was generated once from the tool it replaced, on the two fixture
// vaults, on a generated vault of 450 notes with the awkward shapes (code,
// Unicode, case variants, a broken frontmatter) and on every fifth tag of the
// 10k vault.

// tagNotes pages list_vault_files with tags=[tag] to the end.
func (e *env) tagNotes(tag string) []string {
	e.t.Helper()
	return e.allByTag(tag, 500)
}

func vaultTags(t *testing.T, e *env) []string {
	t.Helper()
	var all []string
	for _, x := range e.allTags(1000) {
		all = append(all, x.Tag)
	}
	return all
}

func TestListVaultFilesByTagEqualsOld(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("testdata", "list_files_tags_golden.json"))
	if err != nil {
		t.Fatal(err)
	}
	var golden map[string]json.RawMessage
	if err := json.Unmarshal(b, &golden); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"linkvault", "relvault", "gen450"} {
		var want map[string][]string
		if err := json.Unmarshal(golden[name], &want); err != nil {
			t.Fatal(err)
		}
		e := newEnv(t)
		if name == "gen450" {
			src := t.TempDir()
			testvault.Generate(t, src, testvault.Options{Notes: 450, Folders: 10, Seed: 7, Linked: true})
			copyVault(t, src, e)
			e.write("x1.md", "#Caso #caso #CASO\n```\n#caso\n```\n")
			e.write("x2.md", "---\ntags: [niño, 'a b', \"#ok\"]\n---\n#año/sub\n")
			e.write("x3.md", "---\ntags: [broken\n---\n#caso #area01\n")
		} else {
			copyFixtureInto(t, name, e.root)
		}
		seen := map[string]bool{}
		var tags []string
		for _, tag := range append(vaultTags(t, e), "nope", "Caso", "año") {
			if !seen[tag] {
				seen[tag] = true
				tags = append(tags, tag)
			}
		}
		if len(tags) != len(want) {
			t.Errorf("%s: %d tags, the golden file has %d", name, len(tags), len(want))
		}
		listed := 0
		for _, tag := range tags {
			got := e.tagNotes(tag)
			if fmt.Sprint(got) != fmt.Sprint(nilToEmpty(want[tag])) {
				t.Errorf("%s: tag %q lists %v, the removed tool listed %v", name, tag, got, want[tag])
			}
			listed += len(got)
		}
		if name == "gen450" && listed < 200 {
			t.Errorf("%s: only %d notes listed over %d tags", name, listed, len(tags))
		}
	}

	if testing.Short() {
		return
	}
	var gen struct {
		Tags    int    `json:"tags"`
		AllTags int    `json:"all_tags"`
		SHA256  string `json:"sha256"`
	}
	if err := json.Unmarshal(golden["generated"], &gen); err != nil {
		t.Fatal(err)
	}
	e := shared10kEnv(t)
	tags := vaultTags(t, e)
	if len(tags) != gen.AllTags {
		t.Fatalf("the 10k vault has %d tags, the golden digest was made over %d", len(tags), gen.AllTags)
	}
	h := sha256.New()
	n := 0
	for i := 0; i < len(tags); i += 5 {
		got := e.tagNotes(tags[i])
		fmt.Fprintf(h, "%s %d\n%s\n", tags[i], len(got), strings.Join(got, "\n"))
		n++
	}
	if n != gen.Tags || hex.EncodeToString(h.Sum(nil)) != gen.SHA256 {
		t.Errorf("the notes of %d sampled tags of the 10k vault differ from what the removed tool listed", n)
	}
}

func nilToEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func TestListVaultFilesTagAndFolder(t *testing.T) {
	e := newEnv(t)
	e.write("a/x.md", "#proj #db\n")
	e.write("a/y.md", "#proj\n")
	e.write("b/z.md", "#proj #db\n")
	e.write("c.md", "#db\n")

	list := func(args map[string]any) byTagOut {
		e.t.Helper()
		var out byTagOut
		if err := json.Unmarshal([]byte(e.mustCall("list_vault_files", args)), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if out := list(map[string]any{"tags": []any{"proj"}, "folder": "a"}); fmt.Sprint(out.Notes) != "[a/x.md a/y.md]" || out.Total != 2 {
		t.Errorf("tag and folder: %+v", out)
	}
	// Several tags are ANDed.
	if out := list(map[string]any{"tags": []any{"proj", "db"}}); fmt.Sprint(out.Notes) != "[a/x.md b/z.md]" || out.Total != 2 {
		t.Errorf("proj and db: %+v", out)
	}
	if out := list(map[string]any{"tags": []any{"proj", "db"}, "folder": "b"}); fmt.Sprint(out.Notes) != "[b/z.md]" {
		t.Errorf("proj and db in b: %+v", out)
	}
	none := list(map[string]any{"tags": []any{"proj", "nothing"}})
	if none.Total != 0 || none.Notes == nil || len(none.Messages) == 0 || !strings.Contains(strings.Join(none.Messages, " "), "list_all_tags") {
		t.Errorf("tags nobody holds together: %+v", none)
	}
	// No filter lists everything, as before.
	if out := list(map[string]any{}); out.Total != 4 {
		t.Errorf("no filter: %+v", out)
	}
}

// A cursor belongs to the request it was issued for, tags included.
func TestListVaultFilesTagCursorFingerprint(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 12; i++ {
		e.write(fmt.Sprintf("n%02d.md", i), "#one #two\n")
	}
	first := e.byTag(map[string]any{"tag": "one", "limit": 5})
	if first.NextCursor == "" || len(first.Notes) != 5 {
		t.Fatalf("first page: %+v", first)
	}
	for name, args := range map[string]map[string]any{
		"another tag":       {"tags": []any{"two"}, "limit": 5, "cursor": first.NextCursor},
		"two tags":          {"tags": []any{"one", "two"}, "limit": 5, "cursor": first.NextCursor},
		"no tag":            {"limit": 5, "cursor": first.NextCursor},
		"a folder in":       {"tags": []any{"one"}, "folder": "x", "limit": 5, "cursor": first.NextCursor},
		"another tool":      {"query": "x", "cursor": first.NextCursor},
		"a changed cursor":  {"tags": []any{"one"}, "limit": 5, "cursor": first.NextCursor + "A"},
		"an unrelated text": {"tags": []any{"one"}, "limit": 5, "cursor": "n04.md"},
	} {
		tool := "list_vault_files"
		if name == "another tool" {
			tool = "search_notes"
		}
		text, isErr := e.call(tool, args)
		if !isErr || !strings.Contains(text, "cursor") {
			t.Errorf("%s: error %v: %.200s", name, isErr, text)
		}
	}
	// The same tag continues.
	got := e.byTag(map[string]any{"tag": "one", "limit": 5, "cursor": first.NextCursor})
	if len(got.Notes) != 5 || got.Notes[0] != "n05.md" {
		t.Errorf("next page: %+v", got)
	}
}

func TestListVaultFilesDescribesTags(t *testing.T) {
	e := newEnv(t)
	d := e.s.GetTool("list_vault_files").Tool.Description
	for _, want := range []string{"tags", "children", "case matters", "code", "128 distinct tags per note", "invalid tag name", "list_all_tags", "rename_tag"} {
		if !strings.Contains(strings.ToLower(d), strings.ToLower(want)) {
			t.Errorf("list_vault_files description lacks %q:\n%s", want, d)
		}
	}
}

// A tag item with a NUL or invalid UTF-8 byte is refused, not cleaned into
// another tag: "pro\u0000ject" must not list the notes that hold #project.
func TestListVaultFilesTagsRefuseInvalidBytes(t *testing.T) {
	e := newEnv(t)
	e.write("a.md", "#project\n")
	for name, tags := range map[string]any{
		"nul":               []any{"pro\u0000ject"},
		"invalid utf-8":     []any{"pro\xffject"},
		"comma text":        "pro\u0000ject,db",
		"one good, one bad": []any{"db", "pro\u0000ject"},
	} {
		text, isErr := e.call("list_vault_files", map[string]any{"tags": tags})
		if !isErr || !strings.Contains(text, "tags") || strings.Contains(text, "a.md") {
			t.Errorf("%s: error %v: %.200s", name, isErr, text)
		}
	}
}

// A tags filter that was sent but names no tag is refused: it would otherwise
// list the whole vault, which is the opposite of a filter.
func TestListVaultFilesTagsSentEmptyIsRefused(t *testing.T) {
	e := newEnv(t)
	e.write("a.md", "#project\n")
	for name, tags := range map[string]any{
		"empty item":   []any{""},
		"blank item":   []any{" "},
		"only commas":  ",,",
		"empty array":  []any{},
		"blank + dupe": []any{" ", ""},
	} {
		text, isErr := e.call("list_vault_files", map[string]any{"tags": tags})
		if !isErr || !strings.Contains(text, "tags") || strings.Contains(text, "a.md") {
			t.Errorf("%s: error %v: %.200s", name, isErr, text)
		}
	}
	// Left out, or null, it still lists everything.
	for _, args := range []map[string]any{{}, {"tags": nil}} {
		if text, isErr := e.call("list_vault_files", args); isErr || !strings.Contains(text, "a.md") {
			t.Errorf("%v: error %v: %.200s", args, isErr, text)
		}
	}
}

// A name of only digits is not a tag: the filter and rename_tag refuse it,
// and list_all_tags does not list it.
func TestPureNumberTagsAtTheTools(t *testing.T) {
	e := newEnv(t)
	e.write("a.md", "#2024 #y2024 #2024/q1\n")
	for _, tool := range []struct {
		name string
		args map[string]any
	}{
		{"list_vault_files", map[string]any{"tags": []any{"2024"}}},
		{"rename_tag", map[string]any{"old_tag": "2024", "new_tag": "x"}},
		{"rename_tag", map[string]any{"old_tag": "y2024", "new_tag": "2025"}},
	} {
		text, isErr := e.call(tool.name, tool.args)
		if !isErr || !strings.Contains(text, "digit") {
			t.Errorf("%s %v: error %v: %.200s", tool.name, tool.args, isErr, text)
		}
	}
	text := e.mustCall("list_all_tags", map[string]any{})
	if strings.Contains(text, `"tag":"2024"`) || !strings.Contains(text, `"tag":"y2024"`) || !strings.Contains(text, `"tag":"2024/q1"`) {
		t.Errorf("list_all_tags: %s", text)
	}
	if text := e.mustCall("list_vault_files", map[string]any{"tags": []any{"2024/q1"}}); !strings.Contains(text, "a.md") {
		t.Errorf("2024/q1 filter: %s", text)
	}
}
