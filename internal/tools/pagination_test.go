package tools_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// seedHostileVault writes notes whose every optional field is hostile to a
// response budget: ten tags of 12,000 bytes each, a 5,000-character title, long
// folder names, a hub that many notes link to, and a vault large enough that
// every paged tool returns several pages. Every paged tool is followed along
// it by TestPagedToolsMakeProgress; a tool's ChainArgs find its notes here (the
// word is "widget").
func seedHostileVault(t *testing.T, e *env, notes int) {
	t.Helper()
	var tags []string
	for k := 0; k < 10; k++ {
		tags = append(tags, fmt.Sprintf("%d%s", k, strings.Repeat("t", 12000)))
	}
	longDir := strings.Repeat("d", 120)
	for i := 0; i < notes; i++ {
		dir := ""
		if i%3 == 0 {
			dir = longDir + "/" + strings.Repeat("e", 100) + "/"
		}
		body := fmt.Sprintf("---\ntitle: %s\nproject: %s\ntags: [%s]\n---\n# %s\nwidget %d [[hub]] [[%s]] [[missing %d]]\n",
			strings.Repeat("T", 5000), strings.Repeat("p", 3000), strings.Join(tags, ", "),
			strings.Repeat("H", 5000), i, fmt.Sprintf("n%03d", (i+1)%notes), i)
		body += hostileTagTail(i) // tag_tools_test.go: short tags, so the tag tools have several pages
		e.write(fmt.Sprintf("%sn%03d.md", dir, i), body)
	}
	e.write("hub.md", "the hub widget\n")
	seedHostileCanvases(t, e) // tag_tools_test.go: canvases for list_canvases and get_canvas
}

func pageCall(t *testing.T, e *env, name string, args map[string]any) map[string]json.RawMessage {
	t.Helper()
	text, isErr := e.call(name, args)
	if isErr {
		t.Fatalf("%s(%v): %s", name, summarize(args), text)
	}
	if len(text) > 100*1024 {
		t.Fatalf("%s returned %d bytes", name, len(text))
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(text), &obj); err != nil {
		t.Fatalf("%s is not a JSON object: %v", name, err)
	}
	return obj
}

func summarize(a map[string]any) string {
	var parts []string
	for k, v := range a {
		s := fmt.Sprint(v)
		if len(s) > 30 {
			s = s[:30] + "…"
		}
		parts = append(parts, k+"="+s)
	}
	return strings.Join(parts, " ")
}

func itemCount(t *testing.T, name string, obj map[string]json.RawMessage, key string) int {
	t.Helper()
	var items []json.RawMessage
	if err := json.Unmarshal(obj[key], &items); err != nil {
		t.Fatalf("%s: %q is not an array: %v", name, key, err)
	}
	return len(items)
}

func pagedTools(t *testing.T) []string {
	t.Helper()
	probe := newEnv(t)
	var out []string
	for _, name := range registeredToolNames(probe) {
		if _, ok := toolSchema(probe.s.GetTool(name).Tool).Properties["cursor"]; ok {
			out = append(out, name)
		}
	}
	return out
}

// For every tool that pages, on a vault whose notes are hostile to the size of a
// response: each page that says there is more holds at least one item, and the
// cursor of a page is never the cursor of the page before. A cursor that does
// not advance is a loop that never ends for the model that follows it.
func TestPagedToolsMakeProgress(t *testing.T) {
	paged := pagedTools(t)
	if len(paged) == 0 {
		t.Fatal("no paged tool found")
	}
	for _, name := range paged {
		cfg := sweepDecl[name]
		if cfg.ChainArgs == nil || cfg.ItemsKey == "" {
			t.Errorf("%s has a cursor but its declareSweep has no ChainArgs and ItemsKey", name)
			continue
		}
		for _, atMax := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/max=%v", name, atMax), func(t *testing.T) {
				e := sharedHostileSeededEnv(t)
				args := map[string]any{}
				for k, v := range cfg.ChainArgs {
					args[k] = v
				}
				if atMax {
					atMaximum(args, toolSchema(e.s.GetTool(name).Tool))
				}
				seen := map[string]bool{}
				total, pages := 0, 0
				for {
					obj := pageCall(t, e, name, args)
					pages++
					n := itemCount(t, name, obj, cfg.ItemsKey)
					total += n
					var next string
					_ = json.Unmarshal(obj["next_cursor"], &next)
					if next == "" {
						break
					}
					if n == 0 {
						t.Fatalf("page %d has no items but offers a cursor", pages)
					}
					if seen[next] {
						t.Fatalf("page %d repeats a cursor already issued", pages)
					}
					seen[next] = true
					args["cursor"] = next
					if pages > 400 {
						t.Fatal("the chain does not end")
					}
				}
				if total < 60 {
					t.Errorf("the chain visited %d items of at least 60", total)
				}
				if pages < 2 && !atMax {
					t.Errorf("only %d page: the chain proves nothing", pages)
				}
			})
		}
	}
}

// A cursor is valid only for the request it was issued for: changing any one
// parameter that is part of the request (every parameter but limit and the ones a
// tool lists in CursorFree) must refuse it.
func TestCursorIsBoundToEveryParameter(t *testing.T) {
	for _, name := range pagedTools(t) {
		cfg := sweepDecl[name]
		if cfg.ChainArgs == nil {
			continue // reported by TestPagedToolsMakeProgress
		}
		t.Run(name, func(t *testing.T) {
			e := sharedHostileSeededEnv(t)
			schema := toolSchema(e.s.GetTool(name).Tool)
			base := map[string]any{}
			for k, v := range cfg.ChainArgs {
				base[k] = v
			}
			base["limit"] = 1
			first := pageCall(t, e, name, base)
			var cur string
			_ = json.Unmarshal(first["next_cursor"], &cur)
			if cur == "" {
				t.Fatal("no cursor to replay")
			}
			ok := map[string]any{"cursor": cur}
			for k, v := range base {
				ok[k] = v
			}
			if text, isErr := e.call(name, ok); isErr {
				t.Fatalf("the same request must accept its cursor: %s", text)
			}
			free := map[string]bool{"cursor": true, "limit": true}
			for _, p := range cfg.CursorFree {
				free[p] = true
			}
			for p, def := range schema.Properties {
				if free[p] {
					continue
				}
				changed := map[string]any{}
				for k, v := range ok {
					changed[k] = v
				}
				changed[p] = otherValue(def.(map[string]any), base[p])
				text, isErr := e.call(name, changed)
				if !isErr || !strings.Contains(text, "does not match this request") {
					t.Errorf("changing %s must invalidate the cursor, got isErr=%v %.200s", p, isErr, text)
				}
			}
		})
	}
}

// otherValue is a valid value for a parameter that differs from cur.
func otherValue(def map[string]any, cur any) any {
	switch def["type"] {
	case "boolean":
		b, _ := cur.(bool)
		if cur == nil {
			b, _ = def["default"].(bool)
		}
		return !b
	case "integer":
		lo, _ := asInt(def["minimum"])
		hi, _ := asInt(def["maximum"])
		if c, ok := asInt(cur); ok && c == hi {
			return lo
		}
		return hi
	case "array":
		return []any{"zzz-other"}
	case "string":
		if enum, ok := def["enum"].([]any); ok {
			for _, v := range enum {
				if v != cur && v != def["default"] {
					return v
				}
			}
			return enum[0]
		}
		if d, _ := def["description"].(string); strings.Contains(d, "YYYY-MM-DD") {
			if cur == "2001-01-01" {
				return "2002-02-02"
			}
			return "2001-01-01"
		}
		if cur == "zzz-other" {
			return "zzz-another"
		}
		return "zzz-other"
	}
	return "x"
}

// Every tool that takes a cursor says in its description how to get the next
// page, in the same words, and search_notes points to query_graph.
func TestPagedToolDescriptionsSayHowToPage(t *testing.T) {
	paged := 0
	for _, tool := range listedTools(t) {
		props := toolSchema(tool).Properties
		if _, ok := props["cursor"]; !ok {
			continue
		}
		paged++
		if !strings.Contains(tool.Description, "when next_cursor is present, call again with") {
			t.Errorf("%s has a cursor but its description lacks \"when next_cursor is present, call again with\"", tool.Name)
		}
	}
	if paged < 11 {
		t.Errorf("only %d paged tools found", paged)
	}
	for _, tool := range listedTools(t) {
		if tool.Name == "search_notes" && !strings.Contains(tool.Description, "query_graph") {
			t.Error("search_notes does not point to query_graph")
		}
	}
}
