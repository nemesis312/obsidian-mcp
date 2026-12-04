package tools_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// The README is part of the contract: a client author copies its examples. These
// tests keep it honest. Every tool call it shows must parse against the schema
// the server registers, every tool name it uses must exist, and every
// registered tool must be named in it.

func readReadme(t *testing.T) string {
	t.Helper()
	return readRepoText(t, "README.md")
}

// readRepoText reads a text file at the repo root with CRLF turned into LF, so
// a checkout with autocrlf (Windows) parses like one without.
func readRepoText(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(b), "\r\n", "\n")
}

// A README checked out with CRLF must yield the same examples once read.
func TestReadmeExamplesSurviveCRLF(t *testing.T) {
	lf := readReadme(t)
	crlf := strings.ReplaceAll(lf, "\n", "\r\n")
	if got, want := len(readmeCalls(t, strings.ReplaceAll(crlf, "\r\n", "\n"))), len(readmeCalls(t, lf)); got != want || want == 0 {
		t.Errorf("CRLF copy has %d examples, LF has %d", got, want)
	}
}

var jsonFence = regexp.MustCompile("(?s)```json\\n(.*?)\\n```")

// readmeCall is one tool call example of the README.
type readmeCall struct {
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments"`
}

// readmeCalls returns the fenced JSON blocks that are tool calls (an object
// with "name" and "arguments"). Other JSON blocks (results, client
// configuration) are not calls and are skipped.
func readmeCalls(t *testing.T, text string) []readmeCall {
	t.Helper()
	var calls []readmeCall
	for _, m := range jsonFence.FindAllStringSubmatch(text, -1) {
		var probe map[string]json.RawMessage
		if err := json.Unmarshal([]byte(m[1]), &probe); err != nil {
			continue // a trimmed result with "..." is not always valid JSON
		}
		_, hasName := probe["name"]
		_, hasArgs := probe["arguments"]
		if !hasName || !hasArgs {
			continue
		}
		var c readmeCall
		if err := json.Unmarshal([]byte(m[1]), &c); err != nil {
			t.Errorf("README example does not parse: %v\n%s", err, m[1])
			continue
		}
		calls = append(calls, c)
	}
	return calls
}

// checkArg returns what is wrong with value for the parameter schema def, or "".
func checkArg(def map[string]any, value any) string {
	typ, _ := def["type"].(string)
	switch typ {
	case "string":
		s, ok := value.(string)
		if !ok {
			return fmt.Sprintf("want a string, got %T", value)
		}
		if enum, ok := def["enum"].([]any); ok {
			found := false
			for _, e := range enum {
				if e == s {
					found = true
				}
			}
			if !found {
				return fmt.Sprintf("%q is not one of %v", s, enum)
			}
		}
		if max, ok := asInt(def["maxLength"]); ok && len(s) > max {
			return fmt.Sprintf("longer than %d", max)
		}
	case "integer":
		f, ok := value.(float64)
		if !ok || f != float64(int(f)) {
			return fmt.Sprintf("want an integer, got %v", value)
		}
		if min, ok := asInt(def["minimum"]); ok && int(f) < min {
			return fmt.Sprintf("%v is below the minimum %d", f, min)
		}
		if max, ok := asInt(def["maximum"]); ok && int(f) > max {
			return fmt.Sprintf("%v is above the maximum %d", f, max)
		}
	case "boolean":
		if _, ok := value.(bool); !ok {
			return fmt.Sprintf("want a boolean, got %T", value)
		}
	case "array":
		list, ok := value.([]any)
		if !ok {
			return fmt.Sprintf("want an array, got %T", value)
		}
		if max, ok := asInt(def["maxItems"]); ok && len(list) > max {
			return fmt.Sprintf("more than %d items", max)
		}
		items, _ := def["items"].(map[string]any)
		for i, it := range list {
			if items != nil {
				if bad := checkArg(items, it); bad != "" {
					return fmt.Sprintf("item %d: %s", i, bad)
				}
			}
		}
	case "object":
		if _, ok := value.(map[string]any); !ok {
			return fmt.Sprintf("want an object, got %T", value)
		}
	}
	return ""
}

func TestReadmeExamplesParseAgainstSchemas(t *testing.T) {
	e := newEnv(t)
	calls := readmeCalls(t, readReadme(t))
	if len(calls) < 6 {
		t.Fatalf("only %d tool call examples found in the README; the extraction is broken", len(calls))
	}
	seen := map[string]bool{}
	for i, c := range calls {
		st := e.s.GetTool(c.Name)
		if st == nil {
			t.Errorf("example %d: tool %q is not registered", i, c.Name)
			continue
		}
		seen[c.Name] = true
		schema := toolSchema(st.Tool)
		for k, v := range c.Arguments {
			def, ok := schema.Properties[k].(map[string]any)
			if !ok {
				t.Errorf("example %d (%s): %q is not a parameter of the tool", i, c.Name, k)
				continue
			}
			if bad := checkArg(def, v); bad != "" {
				t.Errorf("example %d (%s): argument %q: %s", i, c.Name, k, bad)
			}
		}
		for _, req := range schema.Required {
			if _, ok := c.Arguments[req]; !ok {
				t.Errorf("example %d (%s): required argument %q is missing", i, c.Name, req)
			}
		}
	}
	// The phase 5 tools the README shows by example.
	for _, name := range []string{"save_memory", "get_session_context", "list_uningested_sources"} {
		if !seen[name] {
			t.Errorf("the README has no example call of %s", name)
		}
	}
}

// toolVerbs are the first words of every tool name. A name in code or bold type
// that starts with one of them is a tool name, so it must be registered.
var toolVerbs = []string{
	"get", "list", "search", "save", "create", "append", "replace", "update", "delete", "edit",
	"move", "rename", "find", "query", "materialize",
}

// notTools are names that start with a tool verb but are values of a result.
var notTools = map[string]bool{"search_limit_reached": true, "replace_body": true}

var (
	codeName = regexp.MustCompile("`([a-z]+(?:_[a-z]+)+)`")
	boldName = regexp.MustCompile(`\*\*([a-z]+(?:_[a-z]+)+)\*\*`)
)

func TestReadmeToolNamesAreRegistered(t *testing.T) {
	e := newEnv(t)
	// The migration section names removed tools on purpose; the table test
	// checks it against the migration table.
	_, text := splitMigration(readReadme(t))
	registered := map[string]bool{}
	for _, n := range registeredToolNames(e) {
		registered[n] = true
	}

	isToolShaped := func(name string) bool {
		first, _, _ := strings.Cut(name, "_")
		for _, v := range toolVerbs {
			if first == v {
				return true
			}
		}
		return false
	}
	used := map[string]bool{}
	for _, re := range []*regexp.Regexp{codeName, boldName} {
		for _, m := range re.FindAllStringSubmatch(text, -1) {
			if !isToolShaped(m[1]) || notTools[m[1]] {
				continue
			}
			used[m[1]] = true
			if !registered[m[1]] {
				t.Errorf("the README names %q, which is not a registered tool", m[1])
			}
		}
	}

	var missing []string
	for name := range registered {
		if !used[name] {
			missing = append(missing, name)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("registered tools the README never names: %v", missing)
	}

	// The tool count in the README is the number of registered tools.
	want := fmt.Sprintf("**%d MCP Tools**", len(registered))
	if !strings.Contains(readReadme(t), want) {
		t.Errorf("the README does not say %q", want)
	}
}

// The README's flag names are the server's.
func TestReadmeFlagsAreDocumented(t *testing.T) {
	text := readReadme(t)
	install := readRepoText(t, "INSTALLATION.md")
	for _, flag := range []string{"--readonly-folders", "--memory-root", "--check-update", "OBSIDIAN_READONLY_FOLDERS", "OBSIDIAN_MEMORY_ROOT", "OBSIDIAN_MCP_NO_UPDATE_CHECK"} {
		if !strings.Contains(text, flag) {
			t.Errorf("README.md does not mention %s", flag)
		}
		if !strings.Contains(install, flag) {
			t.Errorf("INSTALLATION.md does not mention %s", flag)
		}
	}
}
