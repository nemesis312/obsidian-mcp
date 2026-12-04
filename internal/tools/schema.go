package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// This file is how a tool declares itself. One declaration gives the JSON
// Schema the client sees AND the rules the handler reads its arguments with,
// so the two cannot drift (the maximum in the schema is the cap the handler
// clamps to). A tool is written like this:
//
//	func registerFoo(s *server.MCPServer, v *vault.Vault) {
//		newReadTool("foo", "What it does, returns, limits, paging, when to prefer another tool.",
//			reqStrParam("path", notePathDesc).notePathArg(),
//			limitParam(50, 200),
//			cursorParam(),
//		).add(s, v, func(ctx context.Context, a *args) *mcp.CallToolResult {
//			cur, err := a.Cursor()
//			if err != nil {
//				return errorResult(err.Error())
//			}
//			n := a.Notes() // clamp notes and ignored-parameter notes so far
//			page, err := v.Something(a.Str("path"), a.Int("limit"), cur.After)
//			if err != nil {
//				return toolError(v, err)
//			}
//			next := ""
//			if page.More {
//				next = a.NextCursor(&n, cursor{After: page.Last, Total: page.Total})
//			}
//			return jsonResult(fooResult{..., NextCursor: next, Notes: n})
//		})
//	}
//
// and registered by adding register(registerFoo) to an init function of its
// file (see register.go), so no shared file needs an edit.

type paramKind int

const (
	kString paramKind = iota
	kInt
	kBool
	kEnum
	kList
	kDate
)

// Bounds of the argument helpers.
const (
	// maxStringBytes is the longest string parameter (a query, a path, a tag).
	maxStringBytes = 8 << 10
	// maxListInputBytes is the most text one list parameter may be sent as.
	maxListInputBytes = 256 << 10
	// maxListItemBytes is the longest item of a list parameter.
	maxListItemBytes = 512
	// maxRawBytes is the longest raw text parameter (note content) unless
	// maxLen says otherwise.
	maxRawBytes = 1 << 20
)

// param is one parameter of a tool. Build it with the constructors below.
type param struct {
	name, desc string
	kind       paramKind
	isRequired bool

	def, min, max int  // kInt
	defBool       bool // kBool
	allowed       []string
	defEnum       string

	raw         bool // kString: keep leading and trailing spaces
	maxBytes    int  // kString: longest accepted text; 0 means maxStringBytes, -1 no check
	maxItems    int  // kList
	itemCap     int  // kList: longest item in bytes; 0 means maxListItemBytes
	truncate    bool // kList: keep the first maxItems and say so, instead of refusing
	strictBytes bool // kList: refuse an item with a NUL or invalid UTF-8 byte instead of cleaning it
	dropLong    bool // kList: leave out an item over itemCap and report its position, instead of refusing
	endOfDay    bool // kDate: a date-only value means the end of that day
	noFp        bool // left out of the cursor fingerprint
	isGuard     bool // protects a write: sent empty or null is an error
	notePath    bool // kString: names an existing note, so "Note#Heading" is addressed by "Note" (noteIgnoredFragments)
}

// strParam is an optional text parameter. Leading and trailing spaces are
// removed. A number or a boolean is accepted and read as its text.
func strParam(name, desc string) param { return param{name: name, desc: desc, kind: kString} }

// reqStrParam is a text parameter the caller must send.
func reqStrParam(name, desc string) param {
	p := strParam(name, desc)
	p.isRequired = true
	return p
}

// intParam is a whole-number parameter. A value above max is lowered to it
// and a value below min is raised to it, each with a note; it is never an
// error. The description gets "Default D. Maximum M." added.
func intParam(name, desc string, def, min, max int) param {
	if min > def || def > max {
		panic("tools: intParam " + name + ": default outside its range")
	}
	return param{name: name, desc: desc, kind: kInt, def: def, min: min, max: max}
}

// limitParam is the standard "limit" parameter (page size, at least 1).
func limitParam(def, max int) param {
	return intParam("limit", "Most results to return in this call.", def, 1, max)
}

// boolParam is a true/false parameter.
func boolParam(name, desc string, def bool) param {
	return param{name: name, desc: desc, kind: kBool, defBool: def}
}

// enumParam is a text parameter that must be one of allowed (lower case).
// The value is matched ignoring case.
func enumParam(name, desc, def string, allowed ...string) param {
	if len(allowed) == 0 {
		panic("tools: enumParam " + name + ": no allowed values")
	}
	ok := false
	for _, a := range allowed {
		ok = ok || a == def
	}
	if !ok {
		panic("tools: enumParam " + name + ": default is not allowed")
	}
	return param{name: name, desc: desc, kind: kEnum, allowed: allowed, defEnum: def}
}

// listParam is an array-of-strings parameter that also accepts one
// comma-separated string or a string that holds a JSON array. Items are
// trimmed, empty ones dropped and duplicates removed (first wins). More than
// maxItems items is an error unless the parameter is truncating().
func listParam(name, desc string, maxItems int) param {
	return param{name: name, desc: desc, kind: kList, maxItems: maxItems}
}

// dateParam is a date parameter: YYYY-MM-DD or RFC 3339. With end true a
// date-only value means the end of that day (an "until" bound).
func dateParam(name, desc string, end bool) param {
	return param{name: name, desc: desc, kind: kDate, endOfDay: end}
}

// cursorParam is the standard "cursor" parameter of a paged tool.
func cursorParam() param {
	return param{name: "cursor", kind: kString, maxBytes: -1, noFp: true,
		desc: "Paging cursor. Pass the next_cursor value of the previous response unchanged, with the same other arguments, to get the next page. Leave empty for the first page."}
}

// req marks p as required.
func (p param) req() param { p.isRequired = true; return p }

// objectParam declares a parameter that takes an object. The declaration layer
// has no object kind, so the parameter is declared as text (the object as JSON
// text) and addCustom turns an object argument into that text before the
// arguments are read; the schema the client sees says "object".
func objectParam(name, desc string, required bool) param {
	p := strParam(name, desc).maxLen(maxObjectBytes)
	p.isRequired = required
	return p
}

// rawText keeps leading and trailing spaces of a text parameter.
func (p param) rawText() param { p.raw = true; return p }

// maxLen sets the longest accepted text of a text parameter, in bytes.
func (p param) maxLen(n int) param { p.maxBytes = n; return p }

// itemMax sets the longest item of a list parameter, in bytes (default
// maxListItemBytes). An item over it is refused with the parameter's name,
// unless the parameter is also droppingLong().
func (p param) itemMax(n int) param { p.itemCap = n; return p }

// droppingLong makes a list leave out an item longer than itemMax instead of
// refusing the whole call. The tool reads where the dropped items stood with
// args.LongItems and must report each one itself (query_graph turns them into
// too_long seed problems and runs the other seeds). Use it only on a read tool
// whose items are independent.
func (p param) droppingLong() param { p.dropLong = true; return p }

// strictItems makes a list refuse an item with a NUL or invalid UTF-8 byte
// instead of cleaning it, for items that name something: cleaning "pro\x00ject"
// would silently name another tag.
func (p param) strictItems() param { p.strictBytes = true; return p }

// itemLimit is the longest item of the list parameter p, in bytes.
func (p param) itemLimit() int {
	if p.itemCap > 0 {
		return p.itemCap
	}
	return maxListItemBytes
}

// truncating makes a list keep its first maxItems items, with a note, instead
// of refusing a longer one. Use it only where dropping items cannot change the
// meaning (a list of seeds), never for a filter.
func (p param) truncating() param { p.truncate = true; return p }

// guard marks p as a parameter that protects a write (expected_version, dry_run,
// mode): a call that sends it null or empty is refused instead of falling back
// to the default, which would let the action go ahead unprotected.
func (p param) guard() param { p.isGuard = true; return p }

// notePathArg marks p as the address of an existing note (a path or a name).
func (p param) notePathArg() param { p.notePath = true; return p }

// notInCursor leaves p out of the cursor fingerprint: a cursor stays valid
// when p changes between pages. limit and cursor are always left out.
func (p param) notInCursor() param { p.noFp = true; return p }

// fingerprinted reports whether p's value is part of a cursor's fingerprint.
func (p param) fingerprinted() bool { return !p.noFp && p.name != "limit" && p.name != "cursor" }

// description is the text the client sees: the author's sentence plus the
// default, range and accepted forms.
func (p param) description() string {
	d := strings.TrimSpace(p.desc)
	add := func(s string) {
		if d != "" && !strings.HasSuffix(d, ".") {
			d += "."
		}
		d += " " + s
	}
	switch p.kind {
	case kInt:
		add(fmt.Sprintf("Integer. Default %d. Minimum %d. Maximum %d; a larger value is lowered to the maximum.", p.def, p.min, p.max))
	case kBool:
		add(fmt.Sprintf("Boolean (true or false). Default %t.", p.defBool))
	case kEnum:
		add(fmt.Sprintf("One of: %s. Default %s.", strings.Join(p.allowed, ", "), p.defEnum))
	case kList:
		add(fmt.Sprintf("Array of strings, or one comma-separated string (no quoting: an item that contains a comma must be sent in an array). At most %d items.", p.maxItems))
	case kDate:
		add("Date as YYYY-MM-DD or RFC 3339, for example 2025-03-01 or 2025-03-01T10:00:00Z.")
	case kString:
		if p.isRequired {
			add("Required.")
		}
	}
	return strings.TrimSpace(d)
}

// schema is the JSON Schema fragment of p.
func (p param) schema() map[string]any {
	m := map[string]any{"description": p.description()}
	switch p.kind {
	case kInt:
		m["type"] = "integer"
		m["minimum"] = p.min
		m["maximum"] = p.max
		m["default"] = p.def
	case kBool:
		m["type"] = "boolean"
		m["default"] = p.defBool
	case kEnum:
		m["type"] = "string"
		m["enum"] = append([]string(nil), p.allowed...)
		m["default"] = p.defEnum
	case kList:
		m["type"] = "array"
		m["items"] = map[string]any{"type": "string"}
		m["maxItems"] = p.maxItems
	default: // kString, kDate
		m["type"] = "string"
	}
	return m
}

// toolDef is the declaration of a tool: its text, its parameters and whether
// it writes.
type toolDef struct {
	name, desc  string
	params      []param
	byName      map[string]int
	writes      bool
	destructive bool
	hintText    string
	hintNeeds   []string
	ro          roMode
	memory      bool
	open        bool // talks to something outside the vault (OpenWorldHint)
}

// hint sets what the over-cap message says when this tool has no parameter that
// limits its response. It names tools, and is shown only when all of them are
// registered (needs).
func (d *toolDef) hint(text string, needs ...string) *toolDef {
	d.hintText, d.hintNeeds = text, needs
	return d
}

func newTool(name, desc string, ps []param) *toolDef {
	d := &toolDef{name: name, desc: desc, params: ps, byName: map[string]int{}}
	for i, p := range ps {
		if p.name == "" {
			panic("tools: tool " + name + ": parameter without a name")
		}
		if _, dup := d.byName[p.name]; dup {
			panic("tools: tool " + name + ": duplicate parameter " + p.name)
		}
		d.byName[p.name] = i
	}
	return d
}

// memoryScope marks a tool that searches memory notes only. The mark is part
// of its filter (args.Filter sets index.Filter.Memory) and of the fingerprint
// of its cursors, so a cursor of a memory search is never valid for a search of
// the whole vault, whatever the other arguments.
func (d *toolDef) memoryScope() *toolDef {
	d.memory = true
	return d
}

// openWorld marks a read tool that may contact a service outside the vault.
func (d *toolDef) openWorld() *toolDef {
	d.open = true
	return d
}

// newReadTool declares a tool that only reads.
func newReadTool(name, desc string, ps ...param) *toolDef { return newTool(name, desc, ps) }

// How a write tool treats a path inside a read-only folder. Its description
// ends with the sentence for its mode (mcpTool adds it, so a tool added later
// has one): roRefuse is the default; a tool that skips or splits uses
// readOnlyMode.
type roMode int

const (
	roRefuse roMode = iota // the path is refused with nothing changed
	roSkip                 // notes there are skipped and reported
	roBoth                 // the target path is refused; linking notes there are skipped and reported
)

var readOnlyDesc = map[roMode]string{
	roRefuse: "A path inside a read-only folder (set with --readonly-folders) is refused with nothing changed; get_vault_overview lists the read-only folders.",
	roSkip:   "Notes inside a read-only folder (set with --readonly-folders) are never changed: they are skipped and reported, not refused; get_vault_overview lists the read-only folders.",
	roBoth:   "A source or destination inside a read-only folder (set with --readonly-folders) is refused with nothing changed; notes there that link the moved note are skipped and reported; get_vault_overview lists the read-only folders.",
}

// readOnlyMode sets how this write tool treats read-only folders (see roMode).
func (d *toolDef) readOnlyMode(m roMode) *toolDef {
	d.ro = m
	return d
}

// newWriteTool declares a tool that changes notes. destructive says it can
// overwrite or delete existing content.
func newWriteTool(name, desc string, destructive bool, ps ...param) *toolDef {
	d := newTool(name, desc, ps)
	d.writes, d.destructive = true, destructive
	return d
}

// inputSchema is the tool's input schema: plain JSON Schema, one level, with
// every parameter described.
func (d *toolDef) inputSchema() mcp.ToolInputSchema {
	props := map[string]any{}
	var required []string
	for _, p := range d.params {
		props[p.name] = p.schema()
		if p.isRequired {
			required = append(required, p.name)
		}
	}
	return mcp.ToolInputSchema{Type: "object", Properties: props, Required: required}
}

// mcpTool is the tool as listed to clients, with its annotations.
func (d *toolDef) mcpTool() mcp.Tool {
	desc := d.desc
	if d.writes {
		desc += " " + readOnlyDesc[d.ro]
	}
	t := mcp.Tool{Name: d.name, Description: desc, InputSchema: d.inputSchema()}
	if d.writes {
		return writes(t, d.destructive)
	}
	t = readOnly(t)
	if d.open {
		t = openWorld(t)
	}
	return t
}

// add registers the tool on s. h receives the arguments already read and
// checked; a bad argument never reaches it (the caller gets the error). h is
// called behind addTool's guard.
//
// Around h, add does what no handler may forget:
//   - an error result (from the parse or from h) also carries the argument
//     notes, so a misspelt parameter name is explained exactly when the call
//     fails because of it;
//   - a successful result of a write tool always has a "notes" member: the
//     handler's own, or the argument notes if it left it out.
func (d *toolDef) add(s *server.MCPServer, v *vault.Vault, h func(ctx context.Context, a *args) *mcp.CallToolResult) {
	addToolWithHint(s, d.mcpTool(), capHint{Text: d.hintText, Needs: d.hintNeeds}, func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		a, err := d.parse(req)
		if err != nil {
			return errorResult(withNotes(err.Error(), a)), nil
		}
		d.noteIgnoredFragments(v, a)
		res := h(ctx, a)
		if res == nil {
			return nil, nil
		}
		switch {
		case res.IsError:
			return errorResult(withNotes(text0(res), a)), nil
		case d.writes:
			return ensureNotes(res, a), nil
		}
		return res, nil
	})
}

// paramNamed returns the declared parameter called name.
func (d *toolDef) paramNamed(name string) (param, bool) {
	for _, p := range d.params {
		if p.name == name {
			return p, true
		}
	}
	return param{}, false
}

// noteIgnoredFragments adds a note for each note-path argument of the call
// whose "#heading" or "#^block" part addressing drops (vault.IgnoredFragment).
// It runs before the handler, so the note travels with the others. A tool
// without a vault (a test probe) has none.
func (d *toolDef) noteIgnoredFragments(v *vault.Vault, a *args) {
	if v == nil {
		return
	}
	// A write without expected_version never takes the fragment fallback (the
	// vault refuses it and names the note), so there is nothing to note.
	if _, versioned := d.paramNamed("expected_version"); versioned && d.writes {
		if ev, _ := a.vals["expected_version"].(string); ev == "" {
			return
		}
	}
	for _, p := range d.params {
		if !p.notePath {
			continue
		}
		if arg, _ := a.vals[p.name].(string); strings.Contains(arg, "#") {
			if frag := v.IgnoredFragment(arg); frag != "" {
				a.notes.Addf("The part of %s from # on was ignored: a heading or block reference is not part of a note name, so the note was found by the name before it.", p.name)
			}
		}
	}
}

// withNotes appends the argument notes to an error message.
func withNotes(msg string, a *args) string {
	if a == nil || a.notes.Len() == 0 {
		return msg
	}
	b, _ := json.Marshal(a.notes)
	var items []string
	_ = json.Unmarshal(b, &items)
	var extra []string
	for _, n := range items {
		if !strings.Contains(msg, n) {
			extra = append(extra, n)
		}
	}
	if len(extra) == 0 {
		return msg
	}
	return msg + " Note: " + strings.Join(extra, " ")
}

// text0 is the joined text of a result.
func text0(res *mcp.CallToolResult) string {
	var sb strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(mcp.TextContent); ok {
			sb.WriteString(tc.Text)
			sb.WriteByte(' ')
		}
	}
	return strings.TrimSpace(sb.String())
}

// ensureNotes gives the JSON object in res a "notes" member (the argument
// notes) when it has none. A result that is not a JSON object is left alone.
func ensureNotes(res *mcp.CallToolResult, a *args) *mcp.CallToolResult {
	if len(res.Content) != 1 {
		return res
	}
	tc, ok := res.Content[0].(mcp.TextContent)
	if !ok {
		return res
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal([]byte(tc.Text), &obj) != nil || obj == nil {
		return res
	}
	if _, has := obj["notes"]; has {
		return res
	}
	b, _ := json.Marshal(a.Notes())
	obj["notes"] = b
	return jsonResult(obj)
}

// filterParams returns the standard note filters, in a fixed order, limited to
// the named ones (folder, project, type, status, tags, since, until). Tools
// that take a filter use these so every tool describes and reads it the same
// way; args.Filter builds the index.Filter from them.
func filterParams(names ...string) []param {
	all := []param{
		strParam("folder", "Only notes inside this vault folder, for example projects/api. Relative to the vault root; includes subfolders."),
		strParam("project", "Only notes whose frontmatter project equals this value, ignoring case."),
		strParam("type", "Only notes whose frontmatter type equals this value, ignoring case."),
		strParam("status", "Only notes whose frontmatter status equals this value, ignoring case."),
		listParam("tags", "Only notes that have every one of these tags, without the # sign. A tag also matches its child tags (a matches a/b).", index.MaxFilterTags),
		dateParam("since", "Only notes updated on or after this date. The date is the frontmatter updated value, else the file modification time.", false),
		dateParam("until", "Only notes updated on or before this date. A date without a time includes that whole day.", true),
	}
	var out []param
	for _, want := range names {
		found := false
		for _, p := range all {
			if p.name == want {
				out = append(out, p)
				found = true
			}
		}
		if !found {
			panic("tools: unknown filter parameter " + want)
		}
	}
	return out
}
