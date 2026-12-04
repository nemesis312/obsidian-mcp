package tools_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/nemesis312/obsidian-mcp/v2/internal/guide"
	"github.com/nemesis312/obsidian-mcp/v2/internal/tools"
	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"
)

func init() {
	declareSweep("get_agent_guide", sweepConfig{})
}

// phase5Tools are the seven tools of phase 5; the template must mention each.
var phase5Tools = []string{
	"save_memory", "search_memory", "get_session_context", "materialize_lessons",
	"list_stale_notes", "list_uningested_sources", "get_agent_guide",
}

type guideOut struct {
	Text          string          `json:"text"`
	Source        string          `json:"source"`
	VaultCopy     bool            `json:"vault_copy"`
	VaultCopyPath string          `json:"vault_copy_path"`
	Notes         json.RawMessage `json:"notes"`
}

func (e *env) guide() (guideOut, int) {
	e.t.Helper()
	text, wire, isErr := e.callWire("get_agent_guide", map[string]any{})
	if isErr {
		e.t.Fatalf("get_agent_guide: %s", text)
	}
	var out guideOut
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		e.t.Fatalf("get_agent_guide: %v: %.200s", err, text)
	}
	return out, wire
}

// snakeRE matches the snake_case words of a text: tool and parameter names.
var snakeRE = regexp.MustCompile(`\b[a-z][a-z0-9]*(?:_[a-z0-9]+)+\b`)

// extraNames are the snake_case words the guide may use that are neither a
// tool nor a parameter: a value of a parameter and fields of responses. Each
// must be used by the guide (a test fails on an unused one), so the list cannot
// grow stale.
var extraNames = []string{"dead_end", "read_with", "read_only_folders", "next_cursor", "not_superseded", "skipped_read_only"}

// knownNames is every snake_case name the guide may use: the tool names, every
// parameter of every tool, and extraNames.
func knownNames(e *env) map[string]bool {
	known := map[string]bool{}
	for _, n := range registeredToolNames(e) {
		known[n] = true
		for p := range toolSchema(e.s.GetTool(n).Tool).Properties {
			known[p] = true
		}
	}
	for _, w := range extraNames {
		known[w] = true
	}
	return known
}

// Every tool and parameter name in the guide and in the instructions is real,
// so the documents cannot drift from the code.
func TestGuideNamesOnlyRealTools(t *testing.T) {
	e := newEnv(t)
	known := knownNames(e)
	docs := map[string]string{"template": guide.Template(), "instructions": guide.Instructions()}
	for name, text := range docs {
		text = strings.NewReplacer("{{memory_root}}", "", "{{readonly_folders}}", "").Replace(text)
		for _, tok := range snakeRE.FindAllString(text, -1) {
			if !known[tok] {
				t.Errorf("the %s names %q, which is neither a registered tool nor a parameter of one", name, tok)
			}
		}
	}
	both := guide.Template() + "\n" + guide.Instructions()
	for _, w := range extraNames {
		if !strings.Contains(both, w) {
			t.Errorf("%q is allowed by extraNames but the guide never uses it; remove it", w)
		}
	}
	for _, n := range phase5Tools {
		if !strings.Contains(guide.Template(), n) {
			t.Errorf("the template does not mention %s", n)
		}
		if e.s.GetTool(n) == nil {
			t.Errorf("%s is not registered", n)
		}
	}
	// The older tools the guide sends the agent to.
	for _, n := range []string{"get_note", "append_to_note", "edit_section", "search_notes", "get_orphaned_notes", "list_unresolved_links", "get_vault_overview", "query_graph"} {
		if !strings.Contains(both, n) {
			t.Errorf("the guide does not mention %s", n)
		}
		if e.s.GetTool(n) == nil {
			t.Errorf("%s is not registered", n)
		}
	}
}

func TestInstructionsNameTheLoopTools(t *testing.T) {
	e := newEnv(t)
	var found []string
	for _, tok := range snakeRE.FindAllString(guide.Instructions(), -1) {
		if e.s.GetTool(tok) != nil {
			found = append(found, tok)
		}
	}
	sort.Strings(found)
	for _, want := range []string{"get_agent_guide", "get_session_context", "save_memory"} {
		i := sort.SearchStrings(found, want)
		if i == len(found) || found[i] != want {
			t.Errorf("the instructions do not name the tool %s", want)
		}
	}
}

// No tool description or parameter description names a vendor, a model or a
// client file.
func TestDescriptionsVendorNeutral(t *testing.T) {
	e := newEnv(t)
	for _, n := range registeredToolNames(e) {
		tool := e.s.GetTool(n).Tool
		texts := []string{tool.Description}
		for _, def := range toolSchema(tool).Properties {
			if m, ok := def.(map[string]any); ok {
				if d, ok := m["description"].(string); ok {
					texts = append(texts, d)
				}
			}
		}
		for _, text := range texts {
			for _, w := range guide.VendorWords {
				if regexp.MustCompile(`\b` + regexp.QuoteMeta(w) + `\b`).MatchString(text) {
					t.Errorf("%s: %q appears in %.80q", n, w, text)
				}
			}
		}
	}
}

func TestGetAgentGuideSchema(t *testing.T) {
	e := newEnv(t)
	tool := e.s.GetTool("get_agent_guide")
	if tool == nil {
		t.Fatal("get_agent_guide is not registered")
	}
	if n := len(toolSchema(tool.Tool).Properties); n != 0 {
		t.Errorf("get_agent_guide has %d parameters, want none", n)
	}
	a := tool.Tool.Annotations
	if a.ReadOnlyHint == nil || !*a.ReadOnlyHint {
		t.Error("get_agent_guide is not marked read-only")
	}
	d := tool.Tool.Description
	for _, want := range []string{"AGENTS.md", "writes nothing", "get_vault_overview"} {
		if !strings.Contains(d, want) {
			t.Errorf("the description does not say %q", want)
		}
	}
	if strings.Contains(d, "wins") || !strings.Contains(d, "always apply") {
		t.Errorf("the description must not say the vault copy wins, and must say the safety rules always apply: %s", d)
	}
}

func TestGetAgentGuideTool(t *testing.T) {
	e := newROEnv(t, []string{"raw", "sources/papers"}, vault.WithMemoryRoot("wiki-mem"))
	before := treeHash(t, e.root)

	out, wire := e.guide()
	if out.Source != "built_in" || out.VaultCopy || out.VaultCopyPath != "" {
		t.Errorf("source %q, vault_copy %v, path %q", out.Source, out.VaultCopy, out.VaultCopyPath)
	}
	if string(out.Notes) == "" || string(out.Notes) == "null" {
		t.Errorf("notes is %s, want an array", out.Notes)
	}
	for _, want := range []string{"wiki-mem/<project>", "`raw`", "`sources/papers`", "save_memory", "expected_version"} {
		if !strings.Contains(out.Text, want) {
			t.Errorf("the guide does not contain %q", want)
		}
	}
	if strings.Contains(out.Text, "{{") {
		t.Error("a placeholder is left unfilled")
	}
	for _, bad := range leaks(e.root) {
		if strings.Contains(out.Text, bad) {
			t.Errorf("the guide shows %q", bad)
		}
	}
	t.Logf("the guide is %d bytes on the wire (cap %d)", wire, tools.HardCapBytes)
	if wire > tools.HardCapBytes/2 {
		t.Errorf("the guide is %d bytes on the wire; the cap is %d and it must leave room", wire, tools.HardCapBytes)
	}
	if got := treeHash(t, e.root); got != before {
		t.Error("get_agent_guide changed the vault")
	}

	// An AGENTS.md at the root of the vault: vault_copy, and the overview
	// agrees on how to read the guide.
	if rw := e.readWith(); rw != "get_agent_guide" {
		t.Errorf("read_with is %q with no AGENTS.md", rw)
	}
	e.write("AGENTS.md", "# Local rules\n")
	out, _ = e.guide()
	if !out.VaultCopy || out.VaultCopyPath != "AGENTS.md" {
		t.Errorf("vault_copy %v, path %q with an AGENTS.md at the root", out.VaultCopy, out.VaultCopyPath)
	}
	if rw := e.readWith(); rw != "get_note" {
		t.Errorf("read_with is %q with an AGENTS.md", rw)
	}
	if !strings.Contains(strings.Join(notesOf(t, out.Notes), " "), "get_note") {
		t.Errorf("with a vault copy the notes must say to read it with get_note: %s", out.Notes)
	}
	// The vault's file sets conventions; it does not replace the safety rules.
	joined := strings.ToLower(strings.Join(notesOf(t, out.Notes), " "))
	if !strings.Contains(joined, "always apply") || strings.Contains(joined, "wins") {
		t.Errorf("the vault copy note must say the safety rules always apply: %s", out.Notes)
	}
	// The built-in text is still the one returned, and nothing was written.
	if strings.Contains(out.Text, "Local rules") {
		t.Error("the vault copy leaked into the built-in text")
	}
	if e.read("AGENTS.md") != "# Local rules\n" {
		t.Error("get_agent_guide changed AGENTS.md")
	}
}

// readWith is conventions.read_with of get_vault_overview.
func (e *env) readWith() string {
	e.t.Helper()
	text, isErr := e.call("get_vault_overview", map[string]any{})
	if isErr {
		e.t.Fatalf("get_vault_overview: %s", text)
	}
	var ov struct {
		Conventions struct {
			ReadWith string `json:"read_with"`
		} `json:"conventions"`
	}
	if err := json.Unmarshal([]byte(text), &ov); err != nil {
		e.t.Fatal(err)
	}
	return ov.Conventions.ReadWith
}

func notesOf(t *testing.T, raw json.RawMessage) []string {
	t.Helper()
	var n []string
	if err := json.Unmarshal(raw, &n); err != nil {
		t.Fatalf("notes %s: %v", raw, err)
	}
	return n
}

// The default memory root and no read-only folder.
func TestGetAgentGuideDefaults(t *testing.T) {
	e := newEnv(t)
	out, _ := e.guide()
	if !strings.Contains(out.Text, "memory/<project>") || !strings.Contains(out.Text, "No read-only folder is configured") {
		t.Errorf("defaults not filled in: %.300s", out.Text)
	}
}

// Many long, hostile read-only folder names are bounded: the guide stays under
// the cap and shows no absolute path.
func TestGetAgentGuideHostileFolders(t *testing.T) {
	var folders []string
	for i := 0; i < 20; i++ { // the most the server accepts
		folders = append(folders, fmt.Sprintf("d%03d%s", i, strings.Repeat("<", 480)))
	}
	e := newROEnv(t, folders)
	out, wire := e.guide()
	t.Logf("with 20 folders of 480 bytes of angle brackets: %d bytes on the wire", wire)
	if wire > tools.HardCapBytes/2 {
		t.Errorf("%d bytes on the wire", wire)
	}
	if strings.Contains(out.Text, "{{") {
		t.Error("a placeholder is left")
	}
	for _, bad := range leaks(e.root) {
		if strings.Contains(out.Text, bad) {
			t.Errorf("the guide shows %q", bad)
		}
	}
	if !strings.Contains(out.Text, "get_vault_overview") {
		t.Error("the guide must point to get_vault_overview for the read-only folders")
	}
}

// An initialize request returns the instructions of the server.
func TestServerSendsInstructions(t *testing.T) {
	e := newEnv(t)
	msg := json.RawMessage(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}`)
	resp := e.s.HandleMessage(context.Background(), msg)
	b, err := json.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Result mcp.InitializeResult `json:"result"`
	}
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	if got.Result.Instructions != guide.Instructions() || got.Result.Instructions == "" {
		t.Errorf("initialize returned instructions %q", got.Result.Instructions)
	}
}

var (
	callRE      = regexp.MustCompile(`\b([a-z]+(?:_[a-z]+)+)\(((?:[a-z_]+=[^\n]*\n?\s*)+)`)
	argNameRE   = regexp.MustCompile(`\b([a-z][a-z_]*)=`)
	ofToolRE    = regexp.MustCompile("`([a-z_]+)` of `([a-z]+(?:_[a-z]+)+)`")
	toolWithRE  = regexp.MustCompile("`([a-z]+(?:_[a-z]+)+)` with `([a-z_]+)`")
	takesFolder = regexp.MustCompile("`([a-z]+(?:_[a-z]+)+)` (?:with|takes) (?:a |an )?`([a-z_]+)`")
)

// Where the template writes a call, tool(param=...), or says "`param` of
// `tool`" or "`tool` with `param`", the parameter belongs to that tool.
func TestGuideParamsBelongToTheirTool(t *testing.T) {
	e := newEnv(t)
	has := func(tool, param string) bool {
		st := e.s.GetTool(tool)
		if st == nil {
			return false
		}
		_, ok := toolSchema(st.Tool).Properties[param]
		return ok
	}
	checked := 0
	tpl := guide.Template()
	for _, m := range callRE.FindAllStringSubmatch(tpl, -1) {
		for _, am := range argNameRE.FindAllStringSubmatch(m[2], -1) {
			checked++
			if !has(m[1], am[1]) {
				t.Errorf("the example call %s(%s=...) names a parameter the tool does not have", m[1], am[1])
			}
		}
	}
	for _, m := range ofToolRE.FindAllStringSubmatch(tpl, -1) {
		checked++
		if !has(m[2], m[1]) {
			t.Errorf("%q: %s is not a parameter of %s", m[0], m[1], m[2])
		}
	}
	for _, re := range []*regexp.Regexp{toolWithRE, takesFolder} {
		for _, m := range re.FindAllStringSubmatch(tpl, -1) {
			if e.s.GetTool(m[1]) == nil {
				continue // not a tool: "`param` with ..." prose
			}
			if !has(m[1], m[2]) {
				// "`save_memory` with `project`" style: the second word may be
				// a value or a field, not a parameter. Only flag a name that
				// is a parameter of some other tool but not of this one.
				if knownNames(e)[m[2]] && !contains(extraNames, m[2]) {
					t.Errorf("%q: %s is not a parameter of %s", m[0], m[2], m[1])
				}
				continue
			}
			checked++
		}
	}
	if checked < 6 {
		t.Errorf("only %d tool and parameter pairs were checked: the patterns no longer match the template", checked)
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// The guide says what is true about the links, identity and read-only skips.
func TestTemplateClaims(t *testing.T) {
	tpl := guide.Template()
	for _, want := range []string{
		"never its title",
		"unique within a project, whatever the type",
		"`skipped_read_only`",
		"repeats the latest entry",
		"ideally under 160 characters",
		"Read tools ignore an unknown parameter",
		"must be a read-only folder",
	} {
		if !strings.Contains(tpl, want) {
			t.Errorf("the template does not say %q", want)
		}
	}
	for _, bad := range []string{"[[Acme Corp]]`, which", "at most 160", "Saving the same content again"} {
		if strings.Contains(tpl, bad) {
			t.Errorf("the template still says %q", bad)
		}
	}
	// Every wikilink in an example fence is a slug: no capitals, no spaces.
	inFence := false
	for _, line := range strings.Split(tpl, "\n") {
		if strings.HasPrefix(line, "```") {
			inFence = !inFence
			continue
		}
		if !inFence {
			continue
		}
		for _, m := range regexp.MustCompile(`\[\[([^\]]*)\]\]`).FindAllStringSubmatch(line, -1) {
			if !regexp.MustCompile(`^[a-z0-9/_-]+$`).MatchString(m[1]) {
				t.Errorf("the example link %q is not a file name", m[0])
			}
		}
	}
}

// A lowercase agents.md at the root is the vault copy, with its real path.
func TestGetAgentGuideLowercaseFile(t *testing.T) {
	e := newEnv(t)
	e.write("agents.md", "# local\n")
	out, _ := e.guide()
	if !out.VaultCopy || out.VaultCopyPath != "agents.md" {
		t.Errorf("vault_copy %v, path %q for agents.md", out.VaultCopy, out.VaultCopyPath)
	}
	if !strings.Contains(strings.Join(notesOf(t, out.Notes), " "), "path agents.md") {
		t.Errorf("the note must name the real path: %s", out.Notes)
	}
}

// An AGENTS.md over the read cap cannot be read by get_note, so it is not the
// vault copy and the overview says to use the built-in guide.
func TestGetAgentGuideHugeFileIsNotACopy(t *testing.T) {
	if testing.Short() {
		t.Skip("creates a 65 MiB sparse file")
	}
	e := newEnv(t)
	e.sparse("AGENTS.md", "# huge\n", vault.MaxNoteBytes+1024)
	out, _ := e.guide()
	if out.VaultCopy || out.VaultCopyPath != "" {
		t.Errorf("vault_copy %v, path %q for a file over the read cap", out.VaultCopy, out.VaultCopyPath)
	}
	if rw := e.readWith(); rw != "get_agent_guide" {
		t.Errorf("read_with is %q for a file over the read cap", rw)
	}
}

// The guide is returned even when the vault cannot be scanned.
func TestGetAgentGuideWithBrokenVault(t *testing.T) {
	e := newEnv(t)
	e.write("AGENTS.md", "# local\n")
	if err := os.RemoveAll(e.root); err != nil {
		t.Fatal(err)
	}
	text, isErr := e.call("get_agent_guide", map[string]any{})
	if isErr {
		t.Fatalf("get_agent_guide failed on a vault that cannot be scanned: %s", text)
	}
	var out guideOut
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatal(err)
	}
	if out.Text == "" || out.VaultCopy || out.VaultCopyPath != "" {
		t.Errorf("text %d bytes, vault_copy %v, path %q", len(out.Text), out.VaultCopy, out.VaultCopyPath)
	}
}
