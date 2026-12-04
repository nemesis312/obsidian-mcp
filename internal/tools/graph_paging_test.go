package tools_test

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/nemesis312/obsidian-mcp/v2/internal/tools"
	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"
)

// callWire is e.call that also returns the size the result has on the wire.
func (e *env) callWire(name string, args map[string]any) (text string, wire int, isErr bool) {
	e.t.Helper()
	st := e.s.GetTool(name)
	if st == nil {
		e.t.Fatalf("tool %s not registered", name)
	}
	req := mcp.CallToolRequest{}
	req.Params.Name = name
	req.Params.Arguments = args
	res, err := st.Handler(context.Background(), req)
	if err != nil {
		e.t.Fatalf("%s: protocol error: %v", name, err)
	}
	b, _ := json.Marshal(res)
	var sb strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(mcp.TextContent); ok {
			sb.WriteString(tc.Text)
		}
	}
	return sb.String(), len(b), res.IsError
}

// gpage is one response of a paged tool.
type gpage struct {
	obj  map[string]json.RawMessage
	wire int
}

func (p gpage) str(key string) string {
	var s string
	_ = json.Unmarshal(p.obj[key], &s)
	return s
}

func (p gpage) num(key string) int {
	var n int
	_ = json.Unmarshal(p.obj[key], &n)
	return n
}

func (p gpage) flag(key string) bool {
	var b bool
	_ = json.Unmarshal(p.obj[key], &b)
	return b
}

func (p gpage) items(t *testing.T, key string) []map[string]any {
	t.Helper()
	var out []map[string]any
	if err := json.Unmarshal(p.obj[key], &out); err != nil || p.obj[key] == nil {
		t.Fatalf("%q is not an array of objects: %v (%s)", key, err, p.obj[key])
	}
	return out
}

func (p gpage) notes() []string {
	var n []string
	_ = json.Unmarshal(p.obj["notes"], &n)
	return n
}

func (p gpage) hasNote(sub string) bool {
	for _, n := range p.notes() {
		if strings.Contains(n, sub) {
			return true
		}
	}
	return false
}

// page calls a tool and requires a result under the cap.
func (e *env) page(name string, args map[string]any) gpage {
	e.t.Helper()
	text, wire, isErr := e.callWire(name, args)
	if isErr {
		e.t.Fatalf("%s(%s): %s", name, summarize(args), text)
	}
	if wire > tools.HardCapBytes {
		e.t.Fatalf("%s(%s) is %d bytes on the wire, over the cap", name, summarize(args), wire)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(text), &obj); err != nil {
		e.t.Fatalf("%s: not a JSON object: %v", name, err)
	}
	return gpage{obj, wire}
}

// chain follows next_cursor from the first page until it ends, checking that
// the cursor changes on every page, and returns every page.
func (e *env) chain(name string, args map[string]any, maxPages int) []gpage {
	e.t.Helper()
	a := map[string]any{}
	for k, v := range args {
		a[k] = v
	}
	var pages []gpage
	seen := map[string]bool{}
	for {
		p := e.page(name, a)
		pages = append(pages, p)
		next := p.str("next_cursor")
		if next == "" {
			return pages
		}
		if seen[next] {
			e.t.Fatalf("%s: page %d repeats a cursor", name, len(pages))
		}
		seen[next] = true
		a["cursor"] = next
		if len(pages) > maxPages {
			e.t.Fatalf("%s: the chain has more than %d pages", name, maxPages)
		}
	}
}

// collect gathers the string member key of every item of listKey, over pages.
func collect(t *testing.T, pages []gpage, listKey, key string) []string {
	t.Helper()
	var out []string
	for _, p := range pages {
		for _, it := range p.items(t, listKey) {
			s, _ := it[key].(string)
			out = append(out, s)
		}
	}
	return out
}

// strList gathers a plain string array member over pages.
func strList(t *testing.T, pages []gpage, key string) []string {
	t.Helper()
	var out []string
	for _, p := range pages {
		var l []string
		if err := json.Unmarshal(p.obj[key], &l); err != nil {
			t.Fatalf("%q is not a string array: %v", key, err)
		}
		out = append(out, l...)
	}
	return out
}

func sameList(t *testing.T, what string, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: %d items, want %d\n got %.300v\nwant %.300v", what, len(got), len(want), got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("%s: item %d is %q, want %q", what, i, got[i], want[i])
		}
	}
}

func noRepeats(t *testing.T, what string, items []string) {
	t.Helper()
	seen := map[string]bool{}
	for _, s := range items {
		if seen[s] {
			t.Fatalf("%s: %q appears twice", what, s)
		}
		seen[s] = true
	}
}

// oracleVault opens the vault of e a second time, to read what the tools
// should have returned from the vault layer.
func oracleVault(t *testing.T, e *env) *vault.Vault {
	t.Helper()
	v, err := vault.New(e.root)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func sortedCopy(in []string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}

func spoke(i int) string { return fmt.Sprintf("s%03d.md", i) }
