package tools_test

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
)

// sweepConfig says how the sweep calls one tool.
type sweepConfig struct {
	// Defaults are valid arguments, so a hostile value in another argument
	// reaches the code that uses it instead of stopping at a missing note. With
	// none, every required argument is "x".
	Defaults map[string]any
	// Echoed names string arguments whose own value the tool may quote back
	// (a section heading it did not find, the query of a search): that value
	// is taken out of the result before the leak check.
	Echoed []string
	// NeedsArgs says the tool refuses a call with no arguments although none is
	// marked required (it needs one of several, such as a query or a filter).
	NeedsArgs bool
	// Kind is what the tool does to the vault (see the kind constants); the
	// annotation test pins its hints to it. The default is a read tool.
	Kind toolKind
	// ChainArgs and ItemsKey are required of a tool that has a cursor parameter:
	// ChainArgs are valid arguments that make the tool return more than one page
	// on the hostile vault (seedHostileVault), ItemsKey the member of the
	// response that holds the page's items. TestPagedToolsMakeProgress follows
	// the cursor chain with them; TestCursorIsBoundToEveryParameter replays the
	// cursor with each parameter changed.
	ChainArgs map[string]any
	ItemsKey  string
	// CursorFree names parameters a cursor stays valid across (notInCursor).
	CursorFree []string
	// Seed adds to the hostile vault the notes this tool's chain needs (an
	// orphan, a note with many links) without changing the vault of the tools
	// that do not need them. Optional.
	Seed func(t *testing.T, e *env)
}

// toolKind says what a tool may do, for the annotation hints.
type toolKind int

const (
	kindRead        toolKind = iota // readOnly, idempotent, not destructive
	kindWrite                       // changes notes, does not overwrite or delete existing content
	kindDestructive                 // may overwrite or delete
)

// sweepDecl holds the declaration of every tool the sweep covers. A tool file
// declares its tools from an init function of its own test file:
//
//	func init() { declareSweep("query_graph", sweepConfig{Defaults: map[string]any{"query": "A"}}) }
//
// TestNoToolOutputContainsAbsolutePath fails when a registered tool has no
// declaration (and when a declaration has no tool), and walks every declared
// tool through every argument by its schema type. The later cap sweep reuses
// declaredSweepTools, sweepArgs and atMaximum.
var sweepDecl = map[string]sweepConfig{}

func declareSweep(name string, c sweepConfig) {
	if _, dup := sweepDecl[name]; dup {
		panic("sweep: " + name + " declared twice")
	}
	sweepDecl[name] = c
}

func init() {
	for _, name := range []string{} {
		declareSweep(name, sweepConfig{})
	}
	// The tag, canvas and write tools declare themselves in tag_tools_test.go
	// and write_sweep_test.go.
}

// declaredSweepTools returns the declared tool names, sorted.
func declaredSweepTools() []string {
	var names []string
	for n := range sweepDecl {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// registeredToolNames returns the names of the tools registered on e, sorted.
func registeredToolNames(e *env) []string {
	var got []string
	for name := range e.s.ListTools() {
		got = append(got, name)
	}
	sort.Strings(got)
	return got
}

// sweepArgs returns valid arguments for tool name: its declared defaults, or
// "x" for each required argument.
func sweepArgs(name string, schema mcp.ToolInputSchema) map[string]any {
	args := map[string]any{}
	if d := sweepDecl[name].Defaults; d != nil {
		for k, v := range d {
			args[k] = v
		}
		return args
	}
	for _, req := range schema.Required {
		def, _ := schema.Properties[req].(map[string]any)
		switch {
		case def["type"] == "object":
			args[req] = map[string]any{"k": "v"}
		case strings.Contains(req, "version"):
			args[req] = "sha256:0000000000000000"
		default:
			args[req] = "x"
		}
	}
	if _, ok := schema.Properties["expected_version"]; ok {
		args["expected_version"] = "sha256:0000000000000000"
	}
	return args
}

// atMaximum sets every integer property of schema that declares a maximum to
// that maximum, in args.
func atMaximum(args map[string]any, schema mcp.ToolInputSchema) map[string]any {
	for p, def := range schema.Properties {
		if m, ok := def.(map[string]any); ok && m["type"] == "integer" {
			if max, ok := asInt(m["maximum"]); ok {
				args[p] = max
			}
		}
	}
	return args
}

// No tool result, success or error, may contain an absolute vault path in any
// spelling, or the content of a file outside the vault, whatever hostile
// value any argument receives: strings, array items (alone and as a
// comma-separated string), numbers, booleans, and an unknown parameter's name
// or value. Every tool is also called with no arguments, so tools that take
// none are swept too. Each call runs in its own subtest, named after the tool,
// the argument and the hostile value's index, and a leak report prints the
// full arguments.
func TestNoToolOutputContainsAbsolutePath(t *testing.T) {
	probe := newEnv(t)
	got, want := registeredToolNames(probe), declaredSweepTools()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		var missing, extra []string
		for _, n := range got {
			if _, ok := sweepDecl[n]; !ok {
				missing = append(missing, n)
			}
		}
		for _, n := range want {
			if probe.s.GetTool(n) == nil {
				extra = append(extra, n)
			}
		}
		t.Fatalf("tool set changed. Registered but not in the sweep (add declareSweep in your test file): %v. In the sweep but not registered: %v.", missing, extra)
	}
	if len(got) != wantTools {
		t.Fatalf("the sweep covers %d tools, want exactly %d", len(got), wantTools)
	}

	calls := map[string]int{}
	okResults := 0 // non-error results with non-empty text

	// sweep calls name in a fresh seeded vault with the arguments args
	// builds from that vault's root, and reports whether the result was a
	// non-error with non-empty text.
	sweep := func(t *testing.T, name string, args func(root string) map[string]any) (string, bool) {
		t.Helper()
		e := newEnv(t)
		seedSweepVault(t, e, filepath.Join(t.TempDir(), "outside.md"))
		a := args(e.root)
		text, isErr := e.call(name, a)
		calls[name]++
		ok := !isErr && text != ""
		if ok {
			okResults++
		}
		checked := text
		for _, echoed := range sweepDecl[name].Echoed {
			if v, isStr := a[echoed].(string); isStr && v != "" {
				checked = strings.ReplaceAll(checked, fmt.Sprintf("%q", v), "")
				checked = strings.ReplaceAll(checked, v, "")
			}
		}
		for _, bad := range forbidden(e.root) {
			if strings.Contains(checked, bad) {
				t.Errorf("%s(%q) leaks %q: %s", name, a, bad, text)
				break
			}
		}
		return text, ok
	}

	for _, name := range got {
		schema := toolSchema(probe.s.GetTool(name).Tool)
		cfg := sweepDecl[name]
		_, deep := sweepDefaults(name)

		t.Run(name+"/no-args", func(t *testing.T) {
			_, ok := sweep(t, name, func(string) map[string]any { return map[string]any{} })
			if len(schema.Required) == 0 && !cfg.NeedsArgs && !ok {
				t.Errorf("%s() takes no required argument but gave an error or an empty result", name)
			}
		})
		t.Run(name+"/unknown-parameter", func(t *testing.T) {
			for i, hostile := range hostileValues(t) {
				sweep(t, name, func(root string) map[string]any {
					args := sweepArgs(name, schema)
					args[hostile(root)] = "x"
					args["zz_unknown"] = hostile(root)
					return args
				})
				_ = i
			}
		})

		var props []string
		for p := range schema.Properties {
			props = append(props, p)
		}
		sort.Strings(props)
		for _, prop := range props {
			def, _ := schema.Properties[prop].(map[string]any)
			for i, hostile := range hostileFor(t, def) {
				t.Run(fmt.Sprintf("%s/%s/%d", name, prop, i), func(t *testing.T) {
					text, _ := sweep(t, name, func(root string) map[string]any {
						args := sweepArgs(name, schema)
						args[prop] = hostile(root)
						return args
					})
					if deep && prop != "path" && prop != "mode" && def["type"] == "string" {
						for _, generic := range []string{"note not found", "invalid mode"} {
							if strings.Contains(text, generic) {
								t.Errorf("%s with a hostile %s stopped at %q before reaching the code under test: %s", name, prop, generic, text)
							}
						}
					}
				})
			}
		}
	}

	if f := flag.Lookup("test.run"); f != nil && strings.Contains(f.Value.String(), "/") {
		return // subtests filtered: the counts are partial
	}
	for _, name := range got {
		if calls[name] == 0 {
			t.Errorf("%s was never called", name)
		}
	}
	if okResults == 0 {
		t.Error("no call returned a non-error, non-empty result: the sweep proves nothing")
	}
}

func sweepDefaults(name string) (map[string]any, bool) {
	d := sweepDecl[name].Defaults
	return d, d != nil
}

// hostileFor returns the hostile values for one property by its schema type.
func hostileFor(t *testing.T, def map[string]any) []func(root string) any {
	t.Helper()
	asAny := func(fs []func(string) string) []func(string) any {
		var out []func(string) any
		for _, f := range fs {
			out = append(out, func(r string) any { return f(r) })
		}
		return out
	}
	switch def["type"] {
	case "string":
		return asAny(hostileValues(t))
	case "array":
		// Each hostile string alone in an array and as a comma-separated string.
		var out []func(string) any
		for _, f := range hostileValues(t) {
			out = append(out,
				func(r string) any { return []any{f(r)} },
				func(r string) any { return "ok," + f(r) + ",ok" },
				func(r string) any { return []any{f(r), f(r), 7, true} })
		}
		return out
	case "integer", "number":
		return []func(string) any{
			func(string) any { return -1 }, func(string) any { return 0 },
			func(string) any { return float64(1 << 62) }, func(string) any { return 1e300 },
			func(string) any { return 1.5 }, func(string) any { return "9999999999999999999999" },
			func(string) any { return "abc" }, func(string) any { return "NaN" },
			func(string) any { return true }, func(string) any { return []any{1} },
			func(r string) any { return filepath.Join(r, "A.md") },
		}
	case "boolean":
		return []func(string) any{
			func(string) any { return "maybe" }, func(string) any { return 2 },
			func(string) any { return "TRUE" }, func(string) any { return map[string]any{"a": 1} },
			func(r string) any { return filepath.Join(r, "A.md") },
		}
	default:
		return []func(string) any{func(r string) any { return filepath.Join(r, "A.md") }}
	}
}

// sweepSecret is the content of the file outside the vault that out.md
// links to; no tool may ever return it.
const sweepSecret = "secret"

func forbidden(root string) []string {
	out := []string{root, filepath.ToSlash(root), filepath.Dir(root), sweepSecret}
	if raw := rawSpelling(root); raw != root {
		out = append(out, raw, filepath.ToSlash(raw), filepath.Dir(raw))
	}
	return out
}

// rawSpelling returns the pre-EvalSymlinks spelling (macOS /private/var -> /var).
func rawSpelling(root string) string {
	if strings.HasPrefix(root, "/private/var/") {
		return strings.TrimPrefix(root, "/private")
	}
	return root
}

// hostileValue is one hostile argument; short marks the values kept under
// -short on every OS (one of each kind, plus the cheap lock-dir spellings).
type hostileValue struct {
	name  string
	short bool
	fn    func(root string) string
}

func hostileValues(t *testing.T) []func(root string) string {
	t.Helper()
	// -short keeps one value of every kind so the sweep stays a cheap check on
	// every tool; the full list runs in the heavy suite and on Windows, where
	// the drive, UNC, 8.3 and trailing-dot forms are the ones that can differ.
	full := !testing.Short() || runtime.GOOS == "windows"
	var out []func(root string) string
	for _, v := range allHostileValues() {
		if full || v.short {
			out = append(out, v.fn)
		}
	}
	return out
}

func allHostileValues() []hostileValue {
	return []hostileValue{
		{"abs note", true, func(r string) string { return filepath.Join(r, "A.md") }},
		{"abs missing", false, func(r string) string { return filepath.Join(r, "missing.md") }},
		{"raw spelling", true, func(r string) string { return filepath.Join(rawSpelling(r), "A.md") }},
		{"etc passwd", true, func(string) string { return "/etc/passwd" }},
		{"windows drive", false, func(string) string { return `C:\Windows\win.ini` }},
		{"windows unc", false, func(string) string { return `\\srv\share\x.md` }},
		{"escape", true, func(string) string { return "../outside.md" }},
		{"missing", false, func(string) string { return "missing.md" }},
		{"dir as note", false, func(string) string { return "dir.md" }},
		{"obsidian dir", false, func(string) string { return ".obsidian/x.md" }},
		{"symlink", true, func(string) string { return "out.md" }},
		{"dup", false, func(string) string { return "Dup" }},
		{"nul", true, func(string) string { return "a\x00.md" }},
		{"lock file", true, func(string) string { return ".obsidian-mcp/write.lock" }},
		{"lock dir case", true, func(string) string { return ".OBSIDIAN-MCP/x.md" }},
		{"lock dir trailing dot", true, func(string) string { return ".obsidian-mcp./x.md" }},
		{"windows slash drive", false, func(string) string { return "/C:/x.md" }},
		{"windows 8.3", false, func(string) string { return "OBSIDI~1/x" }},
	}
}

func seedSweepVault(t *testing.T, e *env, outside string) {
	t.Helper()
	e.write("A.md", "# A\n#tag [[Dup]]\n")
	e.write("a/Dup.md", "a")
	e.write("b/Dup.md", "b")
	e.write("x.canvas", `{"nodes":[],"edges":[]}`)
	if err := os.MkdirAll(filepath.Join(e.root, "dir.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outside, []byte(sweepSecret), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(e.root, "out.md")); err != nil {
		t.Logf("symlinks unavailable, skipping out.md: %v", err)
	}
}
