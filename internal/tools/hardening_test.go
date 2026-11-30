package tools_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/mark3labs/mcp-go/server"

	"github.com/nemesis312/obsidian-mcp/internal/tools"
	"github.com/nemesis312/obsidian-mcp/internal/vault"
)

// One note with huge tags must not stop a search from returning results or make
// its cursor loop (it used to: every page was empty and had the same cursor).
func TestSearchNotesHugeTagsMakesProgress(t *testing.T) {
	e := newEnv(t)
	seedHostileVault(t, e, 60)
	args := map[string]any{"query": "widget", "limit": 50}
	seen := map[string]bool{}
	total := 0
	var sawCutNote bool
	for page := 0; page < 10; page++ {
		text, isErr := e.call("search_notes", args)
		if isErr {
			t.Fatalf("page %d: %s", page, text)
		}
		if len(text) > tools.HardCapBytes {
			t.Fatalf("page %d is %d bytes", page, len(text))
		}
		var out searchOut
		if err := json.Unmarshal([]byte(text), &out); err != nil {
			t.Fatal(err)
		}
		if out.Returned == 0 {
			t.Fatalf("page %d returned no results although total is %d: %s", page, out.Total, text[:200])
		}
		for _, r := range out.Results {
			total++
			if len(r.Title) > 200+len("…") || len(r.Project) > 64+len("…") {
				t.Errorf("fields must be clipped: title %d project %d", len(r.Title), len(r.Project))
			}
			for _, tag := range r.Tags {
				if len(tag) > 64+len("…") {
					t.Fatalf("a tag of %d bytes was returned", len(tag))
				}
			}
		}
		sawCutNote = sawCutNote || containsNote(out.Notes, "shown cut")
		if out.NextCursor == "" {
			break
		}
		if seen[out.NextCursor] {
			t.Fatalf("page %d repeats a cursor", page)
		}
		seen[out.NextCursor] = true
		args["cursor"] = out.NextCursor
	}
	if total != 61 || !sawCutNote {
		t.Errorf("visited %d of 61 notes, cut note seen: %v", total, sawCutNote)
	}
}

// The vault changes between two pages without the total changing: the top hit is
// deleted and another matching note is added. The second page skips a note of
// the original ranking, and says so.
func TestSearchNotesChangeWithSameTotal(t *testing.T) {
	for _, deleteLast := range []bool{false, true} {
		e := newEnv(t)
		for i := 0; i < 10; i++ {
			e.write(fmt.Sprintf("a%02d.md", i), "design\n")
		}
		first := e.search(map[string]any{"query": "design", "limit": 5})
		if strings.Join(paths(first), ",") != "a00.md,a01.md,a02.md,a03.md,a04.md" || first.NextCursor == "" {
			t.Fatalf("first page = %v", paths(first))
		}
		// Nothing changed (other calls refresh the index in between): no note.
		e.call("get_vault_overview", map[string]any{})
		e.call("search_notes", map[string]any{"query": "design"})
		clean := e.search(map[string]any{"query": "design", "limit": 5, "cursor": first.NextCursor})
		if containsNote(clean.Notes, "changed") {
			t.Fatalf("no change, yet: %v", clean.Notes)
		}

		victim := "a00.md"
		if deleteLast {
			victim = "a04.md"
		}
		if err := os.Remove(filepath.Join(e.root, victim)); err != nil {
			t.Fatal(err)
		}
		e.write("b99.md", "design\n")
		second := e.search(map[string]any{"query": "design", "limit": 5, "cursor": first.NextCursor})
		if second.Total != 10 {
			t.Fatalf("the total must be unchanged for this test: %d", second.Total)
		}
		if !containsNote(second.Notes, "The vault changed since the previous page") || !containsNote(second.Notes, "may repeat or skip") || !containsNote(second.Notes, "without cursor") {
			t.Errorf("deleteLast=%v: the change must be said plainly: %v", deleteLast, second.Notes)
		}
		want := "still exists"
		if deleteLast {
			want = "no longer exists"
		}
		if !containsNote(second.Notes, want) {
			t.Errorf("deleteLast=%v: the continuation point must be reported (%q): %v", deleteLast, want, second.Notes)
		}
	}
}

func TestOverviewSurvivesTagFloodedVault(t *testing.T) {
	e := newEnv(t)
	seedHostileVault(t, e, 60)
	text, isErr := e.call("get_vault_overview", map[string]any{})
	if isErr {
		t.Fatalf("the default call must succeed on any vault: %.300s", text)
	}
	if len(text) > 60*1024 {
		t.Errorf("the overview is %d bytes; its description says under 60 KB", len(text))
	}
	var out overviewOut
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatal(err)
	}
	for _, tg := range out.TopTags {
		if len(tg.Tag) > 64+len("…") {
			t.Errorf("a tag of %d bytes", len(tg.Tag))
		}
	}
	if !containsNote(out.Notes, "shown cut") {
		t.Errorf("the cut must be said: %v", out.Notes)
	}
	if out.NoteCount != 61 {
		t.Errorf("note_count = %d", out.NoteCount)
	}
	if text, isErr := e.call("get_vault_overview", map[string]any{"top": 1}); isErr || len(text) > 20*1024 {
		t.Errorf("top 1: isErr=%v %d bytes", isErr, len(text))
	}
}

// A misspelt parameter name is explained exactly when the call fails because of it.
func TestErrorsCarryArgumentNotes(t *testing.T) {
	e := newEnv(t)
	e.write("A.md", "design\n")
	for name, tc := range map[string]struct {
		args map[string]any
		want []string
	}{
		"misspelt query":       {map[string]any{"qurey": "design"}, []string{"Give query", `"qurey" is not a parameter of this tool and was ignored. Did you mean query?`}},
		"typo plus real error": {map[string]any{"query": "design", "since": "x", "limt": 3}, []string{"since must be a date", `"limt" is not a parameter of this tool and was ignored. Did you mean limit?`}},
		"bad limit":            {map[string]any{"query": "design", "limit": "many", "match_": "all"}, []string{"limit: must be a whole number"}},
	} {
		text, isErr := e.call("search_notes", tc.args)
		if !isErr {
			t.Errorf("%s: want an error", name)
		}
		for _, w := range tc.want {
			if !strings.Contains(text, w) {
				t.Errorf("%s: %q does not contain %q", name, text, w)
			}
		}
	}
}

// The guard names the tool, and a tool with no size parameter gets a hint
// that points to what to call instead. (get_note used to be the subject: it
// now pages, so a stand-in registered under the name of a tool that still has
// a hint takes its place.)
func TestGuardNamesToolAndHint(t *testing.T) {
	e := newEnv(t)
	tools.AddToolForTest(e.s, "get_backlinks", func() string { return strings.Repeat("word ", 40000) }) // 200 KB
	text, isErr := e.call("get_backlinks", map[string]any{})
	if !isErr {
		t.Fatal("a 200 KB result must be refused by the guard")
	}
	for _, want := range []string{"The response of get_backlinks would be", "has no parameter that limits", "search_notes"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q does not contain %q", text, want)
		}
	}
	if strings.Contains(text, "Narrow the request with a more specific argument") {
		t.Errorf("the old generic advice must be gone: %s", text)
	}
	// A tool that has a limit says which one.
	s := server.NewMCPServer("t", "0", tools.ServerOptions()...)
	tools.AddToolForTest(s, "flood", func() string { return strings.Repeat("x", 3*tools.HardCapBytes) })
	res := rpc(t, s, "tools/call", map[string]any{"name": "flood", "arguments": map[string]any{}}, 1)
	msg := res["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(msg, "The response of flood would be") || !strings.Contains(msg, "has no parameter that limits") || strings.Contains(msg, "search_notes") {
		t.Errorf("a hint may name only registered tools: %s", msg)
	}
}

// Every tool name that a description, a parameter description, a hint or a note
// mentions is a registered tool.
func TestToolNamesInTextsExist(t *testing.T) {
	e := newEnv(t)
	e.write("hub.md", "---\ntags: [x]\n---\n[[a]] [[b]] [[Missing]]\n")
	e.write("a.md", "[[hub]]\n")
	e.write("lonely.md", "alone widget\n")
	re := regexp.MustCompile(`[a-z]+(?:_[a-z]+)+`)
	known := map[string]bool{}
	for _, n := range knownToolNames {
		known[n] = true
	}
	registered := map[string]bool{}
	for _, n := range registeredToolNames(e) {
		registered[n] = true
	}
	var texts = map[string]string{}
	for _, tool := range listedTools(t) {
		texts["description of "+tool.Name] = tool.Description
		for p, def := range toolSchema(tool).Properties {
			d, _ := def.(map[string]any)["description"].(string)
			texts[fmt.Sprintf("parameter %s.%s", tool.Name, p)] = d
		}
	}
	for text, needs := range tools.CapHintTexts() {
		texts["cap hint "+text] = text
		for _, n := range needs {
			if !registered[n] {
				t.Errorf("cap hint %q needs %s, which is not registered", text, n)
			}
			if !strings.Contains(text, n) {
				t.Errorf("cap hint %q lists %s in Needs but does not name it", text, n)
			}
		}
	}
	for _, call := range []struct {
		tool string
		args map[string]any
	}{
		{"get_vault_overview", map[string]any{}}, {"search_notes", map[string]any{"query": "nothingmatches"}},
		{"search_notes", map[string]any{"query": "widget", "limt": 1}}, {"search_notes", map[string]any{}},
	} {
		text, _ := e.call(call.tool, call.args)
		texts[fmt.Sprintf("%s(%v)", call.tool, call.args)] = text
	}
	for where, text := range texts {
		for _, tok := range re.FindAllString(text, -1) {
			if known[tok] && !registered[tok] {
				t.Errorf("%s names the tool %s, which is not registered", where, tok)
			}
		}
	}
}

// An empty "required" array is not sent: draft-04 validators refuse it.
func TestSchemasHaveNoEmptyRequired(t *testing.T) {
	e := newEnv(t)
	res := rpc(t, e.s, "tools/list", map[string]any{}, 1)
	b, _ := json.Marshal(res)
	if strings.Contains(string(b), `"required":[]`) {
		t.Error(`a tool lists "required":[]`)
	}
	var sawNone, sawSome bool
	for _, x := range res["result"].(map[string]any)["tools"].([]any) {
		schema := x.(map[string]any)["inputSchema"].(map[string]any)
		if _, has := schema["required"]; has {
			sawSome = true
		} else {
			sawNone = true
		}
		if schema["type"] != "object" || schema["properties"] == nil {
			t.Errorf("%v: schema = %v", x.(map[string]any)["name"], schema)
		}
	}
	if !sawNone || !sawSome {
		t.Errorf("expected both kinds of schema: none=%v some=%v", sawNone, sawSome)
	}
}

// The stat-walk hook can be installed and removed while queries run.
func TestStatWalkHookIsRaceFree(t *testing.T) {
	e := newEnv(t)
	e.write("A.md", "needle\n")
	e.call("search_notes", map[string]any{"query": "needle"})
	var wg sync.WaitGroup
	for g := 0; g < 3; g++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for i := 0; i < 30; i++ {
				restore := vault.SetStatWalkHook(func() {})
				restore()
			}
		}()
		go func() {
			defer wg.Done()
			for i := 0; i < 30; i++ {
				e.call("search_notes", map[string]any{"query": "needle"})
			}
		}()
	}
	wg.Wait()
}
