package tools

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
)

func testDef(ps ...param) *toolDef { return newReadTool("t", "d", ps...) }

func parseArgs(t *testing.T, d *toolDef, in map[string]any) (*args, error) {
	t.Helper()
	req := mcp.CallToolRequest{}
	req.Params.Arguments = in
	return d.parse(req)
}

func mustParse(t *testing.T, d *toolDef, in map[string]any) *args {
	t.Helper()
	a, err := parseArgs(t, d, in)
	if err != nil {
		t.Fatalf("parse %v: %v", in, err)
	}
	return a
}

func noteList(a *args) []string {
	n := a.Notes()
	var out []string
	b, _ := json.Marshal(n)
	_ = json.Unmarshal(b, &out)
	return out
}

func TestLimitArgClamps(t *testing.T) {
	d := testDef(limitParam(10, 50))
	cases := []struct {
		name     string
		in       any
		want     int
		wantNote string
	}{
		{"absent", nil, 10, ""},
		{"empty string", "", 10, ""},
		{"zero", 0, 1, "below the minimum of 1"},
		{"negative", -5, 1, "-5"},
		{"too big", 9999, 50, "above the maximum of 50"},
		{"float with no fraction", 10.0, 10, ""},
		{"string", "10", 10, ""},
		{"string with spaces", " 25 ", 25, ""},
		{"string float", "10.0", 10, ""},
		{"exponent", "1e1", 10, ""},
		{"huge float", 1e300, 50, "a very large number"},
		{"huge digits", "99999999999999999999999", 50, "a very large number"},
		{"huge negative digits", "-99999999999999999999999", 1, "a very small number"},
		{"huge string exponent", "1e999", 50, "a very large number"},
		{"at the maximum", 50, 50, ""},
		{"at the minimum", 1, 1, ""},
	}
	for _, c := range cases {
		in := map[string]any{}
		if c.in != nil {
			in["limit"] = c.in
		}
		a := mustParse(t, d, in)
		if got := a.Int("limit"); got != c.want {
			t.Errorf("%s: limit = %d, want %d", c.name, got, c.want)
		}
		notes := strings.Join(noteList(a), " | ")
		if c.wantNote == "" && notes != "" || !strings.Contains(notes, c.wantNote) {
			t.Errorf("%s: notes %q, want %q", c.name, notes, c.wantNote)
		}
	}
	for _, bad := range []any{1.5, "ten", "NaN", "Inf", "0x10", "1,000", true, []any{1}, map[string]any{"a": 1}, "1e", "--1"} {
		_, err := parseArgs(t, d, map[string]any{"limit": bad})
		if err == nil {
			t.Errorf("limit %v must be refused", bad)
			continue
		}
		if !strings.HasPrefix(err.Error(), "limit: must be a whole number from 1 to 50") {
			t.Errorf("limit %v: error %q must name the parameter and the accepted forms", bad, err)
		}
	}
	if _, err := parseArgs(t, d, map[string]any{"limit": "SECRET-WORD"}); err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Errorf("the error must not repeat the value: %v", err)
	}
}

func TestStringsArgForms(t *testing.T) {
	d := testDef(listParam("tags", "t", 4), listParam("seeds", "s", 3).truncating())
	get := func(in any) ([]string, error) {
		a, err := parseArgs(t, d, map[string]any{"tags": in})
		if err != nil {
			return nil, err
		}
		return a.List("tags"), nil
	}
	same := func(name string, in any, want ...string) {
		t.Helper()
		got, err := get(in)
		if err != nil || strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("%s: got %q err %v, want %q", name, got, err, want)
		}
	}
	same("array", []any{"a", "b"}, "a", "b")
	same("typed array", []string{"a", "b"}, "a", "b")
	same("numbers", []any{2024, "x"}, "2024", "x")
	same("comma string", "a, b ,c", "a", "b", "c")
	same("empties and dupes", " a,, a ,b,", "a", "b")
	same("json array string", `["a","b c"]`, "a", "b c")
	same("json array string with numbers", `[1, "x"]`, "1", "x")
	same("one item", "solo", "solo")
	same("broken json is comma text", "[draft, final", "[draft", "final")
	same("order is kept", []any{"z", "a", "m"}, "z", "a", "m")
	if _, err := get([]any{"a", nil}); err == nil || !strings.Contains(err.Error(), "tags must not contain null") {
		t.Errorf("null items must be refused and named: %v", err)
	}
	for _, bad := range []any{[]any{"a", map[string]any{"x": 1}}, []any{"a", true}, map[string]any{"a": 1}, 5.5, []any{[]any{"a"}}} {
		if _, err := get(bad); err == nil || !strings.Contains(err.Error(), "tags must be an array of strings, or one comma-separated string") {
			t.Errorf("%v: want the accepted forms, got %v", bad, err)
		}
	}
	if _, err := get("a,b,c,d,e"); err == nil || !strings.Contains(err.Error(), "at most 4 items") {
		t.Errorf("too many items must be refused for a filter: %v", err)
	}
	if _, err := get([]any{strings.Repeat("x", maxListItemBytes+1)}); err == nil || !strings.Contains(err.Error(), "longer than") {
		t.Errorf("a long item must be refused: %v", err)
	}
	if _, err := get(strings.Repeat("a,", maxListInputBytes)); err == nil || !strings.Contains(err.Error(), "too long") {
		t.Errorf("a huge list text must be refused: %v", err)
	}
	a := mustParse(t, d, map[string]any{"seeds": "a,b,c,d,e"})
	if got := a.List("seeds"); strings.Join(got, "") != "abc" || !strings.Contains(strings.Join(noteList(a), " "), "seeds had 5 items; only the first 3 were used") {
		t.Errorf("a truncating list keeps the first items and says so: %v %v", got, noteList(a))
	}
	if a := mustParse(t, d, nil); a.List("tags") != nil && len(a.List("tags")) != 0 {
		t.Error("an absent list is empty")
	}
}

// A list that drops long items leaves an item over itemMax out, reports where
// it stood and still uses the others; a plain list refuses the call.
func TestListDropsLongItems(t *testing.T) {
	d := testDef(listParam("seeds", "s", 4).itemMax(10).droppingLong().truncating())
	long := strings.Repeat("é", 50)
	a := mustParse(t, d, map[string]any{"seeds": []any{"ok", long, long, "b", strings.Repeat("x", 11), "c", "d"}})
	// Items: ok, long, b, long2, c, d. The long repeat counts once; the cut
	// keeps the first 4 of them: ok, long, b, long2.
	if got := a.List("seeds"); len(got) != 2 || got[0] != "ok" || got[1] != "b" {
		t.Errorf("kept items: %q", got)
	}
	if got := a.LongItems("seeds"); len(got) != 2 || got[0] != 1 || got[1] != 3 {
		t.Errorf("long positions: %v", got)
	}
	if !strings.Contains(strings.Join(notesText(a.Notes()), "|"), "had 6 items; only the first 4 were used") {
		t.Errorf("cut note: %v", a.Notes())
	}
	for _, form := range []any{"ok," + long, `["ok","` + long + `"]`} {
		a := mustParse(t, d, map[string]any{"seeds": form})
		if len(a.List("seeds")) != 1 || len(a.LongItems("seeds")) != 1 || a.LongItems("seeds")[0] != 1 {
			t.Errorf("form %T: %q %v", form, a.List("seeds"), a.LongItems("seeds"))
		}
	}
	strict := testDef(listParam("seeds", "s", 5).itemMax(10))
	if _, err := parseArgs(t, strict, map[string]any{"seeds": []any{"ok", strings.Repeat("x", 11)}}); err == nil || !strings.Contains(err.Error(), "longer than 10 bytes") {
		t.Errorf("without droppingLong a long item refuses the call: %v", err)
	}
}

func TestEnumArgListsAllowed(t *testing.T) {
	d := testDef(enumParam("match", "m", "any", "any", "all"))
	for in, want := range map[string]string{"": "any", "all": "all", " ALL ": "all", "Any": "any"} {
		if got := mustParse(t, d, map[string]any{"match": in}).Enum("match"); got != want {
			t.Errorf("match %q = %q, want %q", in, got, want)
		}
	}
	for _, bad := range []any{"most", "ZZZ-secret", 3.0, []any{"all"}} {
		_, err := parseArgs(t, d, map[string]any{"match": bad})
		if err == nil || !strings.Contains(err.Error(), "match must be one of: any, all") {
			t.Errorf("match %v: want the allowed values, got %v", bad, err)
		}
		if err != nil && strings.Contains(err.Error(), "secret") {
			t.Errorf("the error must not repeat the value: %v", err)
		}
	}
}

func TestDateArg(t *testing.T) {
	d := testDef(dateParam("since", "s", false), dateParam("until", "u", true))
	a := mustParse(t, d, map[string]any{"since": "2025-03-01", "until": "2025-03-01"})
	if got := a.Time("since"); !got.Equal(time.Date(2025, 3, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("since = %v", got)
	}
	if got := a.Time("until"); !got.After(time.Date(2025, 3, 1, 23, 59, 59, 0, time.UTC)) || !got.Before(time.Date(2025, 3, 2, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("a date-only until must be the end of that day, got %v", got)
	}
	a = mustParse(t, d, map[string]any{"since": "2025-03-01T10:00:00Z"})
	if got := a.Time("since"); !got.Equal(time.Date(2025, 3, 1, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("RFC 3339 since = %v", got)
	}
	if got := mustParse(t, d, nil).Time("since"); !got.IsZero() {
		t.Errorf("absent date must be the zero time, got %v", got)
	}
	for _, bad := range []any{"yesterday", "2025-13-45", "SECRET", 20250301.0, true} {
		_, err := parseArgs(t, d, map[string]any{"since": bad})
		if err == nil || !strings.HasPrefix(err.Error(), "since must be a date as YYYY-MM-DD or RFC 3339") || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("since %v: %v", bad, err)
		}
	}
}

func TestBoolArgForms(t *testing.T) {
	d := testDef(boolParam("include_tags", "i", false), boolParam("on", "o", true))
	for in, want := range map[any]bool{true: true, false: false, "true": true, "FALSE": false, " yes ": true, "no": false, "1": true, "0": false, 1.0: true, 0.0: false} {
		if got := mustParse(t, d, map[string]any{"include_tags": in}).Bool("include_tags"); got != want {
			t.Errorf("include_tags %v = %v, want %v", in, got, want)
		}
	}
	if !mustParse(t, d, nil).Bool("on") || mustParse(t, d, nil).Bool("include_tags") {
		t.Error("defaults must apply")
	}
	for _, bad := range []any{"maybe", 2.0, []any{true}, map[string]any{}} {
		if _, err := parseArgs(t, d, map[string]any{"include_tags": bad}); err == nil || !strings.Contains(err.Error(), "include_tags must be true or false") {
			t.Errorf("%v: %v", bad, err)
		}
	}
}

func TestTextArgForms(t *testing.T) {
	d := testDef(strParam("query", "q"), strParam("body", "b").rawText(), strParam("tag", "t").maxLen(5), reqStrParam("path", "p"))
	a := mustParse(t, d, map[string]any{"path": "x", "query": "  hello  ", "body": "  keep  ", "tag": 2024.0})
	if a.Str("query") != "hello" || a.Str("body") != "  keep  " || a.Str("tag") != "2024" {
		t.Errorf("text forms: %q %q %q", a.Str("query"), a.Str("body"), a.Str("tag"))
	}
	if _, err := parseArgs(t, d, map[string]any{"path": "x", "tag": true}); err == nil || !strings.Contains(err.Error(), "tag must be text; true and false are not text") {
		t.Errorf("a boolean is not text: %v", err)
	}
	for _, bad := range []any{map[string]any{"a": 1}, []any{"a"}, 1.5} {
		if _, err := parseArgs(t, d, map[string]any{"path": "x", "query": bad}); err == nil || !strings.Contains(err.Error(), "query must be text") {
			t.Errorf("query %v: %v", bad, err)
		}
	}
	if _, err := parseArgs(t, d, map[string]any{"path": "x", "query": strings.Repeat("x", maxStringBytes+1)}); err == nil || !strings.Contains(err.Error(), "query is too long: send at most 8192 bytes") {
		t.Errorf("too long: %v", err)
	}
	if _, err := parseArgs(t, d, map[string]any{"path": "x", "tag": "abcdef"}); err == nil || !strings.Contains(err.Error(), "tag is too long: send at most 5 bytes") {
		t.Errorf("maxLen: %v", err)
	}
	for _, in := range []map[string]any{nil, {}, {"path": nil}, {"path": ""}, {"path": "  "}} {
		if _, err := parseArgs(t, d, in); err == nil || !strings.HasPrefix(err.Error(), "path is required") {
			t.Errorf("missing path %v: %v", in, err)
		}
	}
}

func TestUnknownParameters(t *testing.T) {
	d := testDef(strParam("query", "q"), limitParam(10, 50), intParam("max_tokens", "m", 2000, 100, 8000), cursorParam())
	notes := func(in map[string]any) string { return strings.Join(noteList(mustParse(t, d, in)), " | ") }

	if got := notes(map[string]any{"limt": 3}); !strings.Contains(got, `"limt" is not a parameter of this tool and was ignored. Did you mean limit?`) {
		t.Errorf("a typo must name the right parameter: %q", got)
	}
	if a := mustParse(t, d, map[string]any{"limt": 3}); a.Int("limit") != 10 {
		t.Error("an unknown parameter must be ignored, not applied")
	}
	if got := notes(map[string]any{"curser": "x"}); !strings.Contains(got, "Did you mean cursor?") {
		t.Errorf("cursor typo: %q", got)
	}
	if got := notes(map[string]any{"foo": 1}); !strings.Contains(got, `"foo" is not a parameter of this tool and was ignored. This tool takes: cursor, limit, max_tokens, query.`) {
		t.Errorf("a plain unknown must list the parameters: %q", got)
	}
	// Case and separator variants are read as the declared name.
	for _, k := range []string{"Limit", "LIMIT"} {
		a := mustParse(t, d, map[string]any{k: "7"})
		if a.Int("limit") != 7 || !strings.Contains(strings.Join(noteList(a), " "), "was read as limit") {
			t.Errorf("%q must be read as limit with a note: %v", k, noteList(a))
		}
	}
	for _, k := range []string{"maxTokens", "max-tokens", "MAX_TOKENS"} {
		if a := mustParse(t, d, map[string]any{k: 300}); a.Int("max_tokens") != 300 {
			t.Errorf("%q must be read as max_tokens", k)
		}
	}
	// The exact name wins over a variant.
	a := mustParse(t, d, map[string]any{"limit": 5, "Limit": 9})
	if a.Int("limit") != 5 || !strings.Contains(strings.Join(noteList(a), " "), `is not a parameter of this tool and was ignored`) {
		t.Errorf("exact name must win: limit=%d notes=%v", a.Int("limit"), noteList(a))
	}
	// A key with a space or any other non-identifier character is never folded into a declared name.
	for _, k := range []string{" limit ", "li mit", "Max Tokens", "lim\u00eft"} {
		a := mustParse(t, d, map[string]any{k: 3})
		if a.Int("limit") != 10 || strings.Contains(strings.Join(noteList(a), " "), "was read as") {
			t.Errorf("%q must not be read as a declared parameter: %v", k, noteList(a))
		}
	}
	// A name that is not a plain identifier (a path, control characters) is never repeated.
	for _, k := range []string{"/Users/me/vault/A.md", `C:\Windows\win.ini`, "a\x1b[31mb", strings.Repeat("x", 100), "ünï"} {
		got := notes(map[string]any{k: 1})
		if strings.Contains(got, k) || strings.ContainsAny(got, "\x1b") || !strings.Contains(got, "not a plain identifier") {
			t.Errorf("name %q echoed: %q", k, got)
		}
	}
	// Many unknowns: bounded and in the same order every time.
	many := map[string]any{}
	for _, k := range []string{"e", "d", "c", "b", "a", "z", "y", "x", "w"} {
		many[k+"_unknown"] = 1
	}
	first := notes(many)
	for i := 0; i < 20; i++ {
		if got := notes(many); got != first {
			t.Fatalf("notes depend on map order:\n%s\n%s", first, got)
		}
	}
	if !strings.Contains(first, "4 more unknown parameters were ignored") || strings.Index(first, `"a_unknown"`) > strings.Index(first, `"b_unknown"`) {
		t.Errorf("unknown parameters must be sorted and bounded: %q", first)
	}
	// Two variants of one name: the first in sorted order is used, every time.
	for i := 0; i < 40; i++ {
		if got := mustParse(t, d, map[string]any{"Limit": 9, "LIMIT": 8, "limIT": 7}).Int("limit"); got != 8 {
			t.Fatalf("run %d: limit = %d, the variant that sorts first must win", i, got)
		}
	}
	// null counts as absent.
	if mustParse(t, d, map[string]any{"limit": nil}).Int("limit") != 10 {
		t.Error("null must mean default")
	}
}

func TestArgumentsMustBeObject(t *testing.T) {
	d := testDef(strParam("query", "q"))
	for _, bad := range []any{"query=x", 5.0, []any{"x"}, true} {
		req := mcp.CallToolRequest{}
		req.Params.Arguments = bad
		if _, err := d.parse(req); err == nil || !strings.Contains(err.Error(), "must be a JSON object") {
			t.Errorf("%v: %v", bad, err)
		}
	}
	if _, err := d.parse(mcp.CallToolRequest{}); err != nil {
		t.Errorf("no arguments must be fine: %v", err)
	}
}

func TestFilterFromArgs(t *testing.T) {
	d := testDef(filterParams("folder", "project", "type", "status", "tags", "since", "until")...)
	a := mustParse(t, d, map[string]any{
		"folder": " Memory/API ", "project": "p", "type": "t", "status": "s",
		"tags": "a, #b", "since": "2025-01-01", "until": "2025-01-31",
	})
	f := a.Filter()
	if f.Folder != "Memory/API" || f.Project != "p" || f.Type != "t" || f.Status != "s" || strings.Join(f.Tags, ",") != "a,#b" || f.Since.IsZero() || f.Until.IsZero() {
		t.Errorf("filter = %+v", f)
	}
	d2 := testDef(filterParams("folder")...)
	if f := mustParse(t, d2, map[string]any{"folder": "x"}).Filter(); f.Folder != "x" || f.Project != "" {
		t.Errorf("only declared parameters are read: %+v", f)
	}
}

func TestDefinitionPanicsOnMistakes(t *testing.T) {
	for name, f := range map[string]func(){
		"duplicate":       func() { testDef(strParam("a", ""), strParam("a", "")) },
		"default range":   func() { intParam("n", "", 100, 1, 50) },
		"enum default":    func() { enumParam("e", "", "x", "a", "b") },
		"unknown filter":  func() { filterParams("nope") },
		"undeclared read": func() { mustParse(t, testDef(), nil).Str("zzz") },
		"enum no values":  func() { enumParam("e", "", "x") },
		"nameless":        func() { testDef(strParam("", "")) },
	} {
		func() {
			defer func() {
				if r := recover(); r == nil {
					t.Errorf("%s: expected a panic", name)
				}
			}()
			f()
		}()
	}
}

func TestSchemaOfParams(t *testing.T) {
	d := newReadTool("t", "d",
		reqStrParam("path", "Note path."),
		limitParam(10, 50),
		boolParam("flag", "A flag.", false),
		enumParam("match", "How.", "any", "any", "all"),
		listParam("tags", "Tags.", 10),
		dateParam("since", "Since.", false),
		cursorParam(),
	)
	b, _ := json.Marshal(d.mcpTool())
	var got struct {
		Annotations struct {
			ReadOnly    *bool `json:"readOnlyHint"`
			Destructive *bool `json:"destructiveHint"`
		} `json:"annotations"`
		InputSchema struct {
			Required   []string                  `json:"required"`
			Properties map[string]map[string]any `json:"properties"`
		} `json:"inputSchema"`
	}
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got.Annotations.ReadOnly == nil || !*got.Annotations.ReadOnly || got.Annotations.Destructive == nil || *got.Annotations.Destructive {
		t.Errorf("annotations = %+v", got.Annotations)
	}
	p := got.InputSchema.Properties
	if len(got.InputSchema.Required) != 1 || got.InputSchema.Required[0] != "path" {
		t.Errorf("required = %v", got.InputSchema.Required)
	}
	if p["limit"]["type"] != "integer" || p["limit"]["maximum"] != 50.0 || p["limit"]["minimum"] != 1.0 || p["limit"]["default"] != 10.0 {
		t.Errorf("limit = %v", p["limit"])
	}
	if desc, _ := p["limit"]["description"].(string); !strings.Contains(desc, "Default 10") || !strings.Contains(desc, "Maximum 50") {
		t.Errorf("limit description must state default and maximum: %q", desc)
	}
	if enum, _ := p["match"]["enum"].([]any); len(enum) != 2 {
		t.Errorf("match enum = %v", p["match"])
	}
	if items, _ := p["tags"]["items"].(map[string]any); items["type"] != "string" || p["tags"]["type"] != "array" {
		t.Errorf("tags = %v", p["tags"])
	}
	for name, def := range p {
		if d, _ := def["description"].(string); d == "" {
			t.Errorf("%s has no description", name)
		}
	}
	w := newWriteTool("w", "d", true, strParam("x", "x")).mcpTool()
	if *w.Annotations.ReadOnlyHint || !*w.Annotations.DestructiveHint {
		t.Errorf("write tool annotations = %+v", w.Annotations)
	}
}
