package tools_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/tools"
)

// wantTools is the exact number of tools the server registers: 32 (22 read, 10
// write). It changes only when a tool is added or removed on purpose.
const wantTools = 32

// migrationHeading is the README section that lists the removed names; it is the
// only part of the README allowed to name them.
const migrationHeading = "## Migrating from v1"

// splitMigration returns the README migration section (from its heading to the
// next "## " heading) and the rest of the README.
func splitMigration(text string) (section, rest string) {
	i := strings.Index(text, migrationHeading+"\n")
	if i < 0 {
		return "", text
	}
	tail := text[i+len(migrationHeading):]
	end := len(text)
	if j := strings.Index(tail, "\n## "); j >= 0 {
		end = i + len(migrationHeading) + j + 1
	}
	return text[i:end], text[:i] + text[end:]
}

// removedRE matches any removed tool name as a whole word.
func removedRE() *regexp.Regexp {
	var parts []string
	for _, n := range tools.RemovedNames() {
		parts = append(parts, regexp.QuoteMeta(n))
	}
	return regexp.MustCompile(`\b(?:` + strings.Join(parts, "|") + `)\b`)
}

func TestMigrationTableIsWellFormed(t *testing.T) {
	if len(tools.Migrations) != 5 {
		t.Fatalf("%d migration rows, want 5", len(tools.Migrations))
	}
	seen := map[string]bool{}
	for _, m := range tools.Migrations {
		if m.Old == "" || m.New == "" || m.Params == "" || m.Result == "" {
			t.Errorf("incomplete row %+v", m)
		}
		if seen[m.Old] {
			t.Errorf("%s listed twice", m.Old)
		}
		seen[m.Old] = true
		if !strings.Contains(m.Params, m.Old+"(") || !strings.Contains(m.Params, m.New+"(") {
			t.Errorf("row %s: Params does not show both calls: %s", m.Old, m.Params)
		}
	}
	got := tools.RemovedNames()
	if len(got) != len(tools.Migrations) {
		t.Errorf("RemovedNames has %d names for %d rows", len(got), len(tools.Migrations))
	}
}

func TestRemovedToolsNotRegistered(t *testing.T) {
	e := newEnv(t)
	for _, name := range tools.RemovedNames() {
		if e.s.GetTool(name) != nil {
			t.Errorf("%s is still registered", name)
		}
	}
}

func TestMigrationTargetsRegistered(t *testing.T) {
	e := newEnv(t)
	for _, m := range tools.Migrations {
		if e.s.GetTool(m.New) == nil {
			t.Errorf("%s: successor %s is not registered", m.Old, m.New)
		}
	}
}

func TestToolCountExact(t *testing.T) {
	e := newEnv(t)
	if got := len(registeredToolNames(e)); got != wantTools {
		t.Errorf("%d tools registered, want exactly %d", got, wantTools)
	}
}

// walkFiles calls f with the repo-relative slash path and the text of each file
// under dir (relative to the repo root) whose name matches keep.
func walkFiles(t *testing.T, dir string, keep func(rel string) bool, f func(rel, text string)) {
	t.Helper()
	root := filepath.Join("..", "..")
	err := filepath.WalkDir(filepath.Join(root, dir), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if !keep(rel) {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		f(rel, strings.ReplaceAll(string(b), "\r\n", "\n"))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A removed name must appear nowhere a model or a user reads: not in a tool's
// description or parameter descriptions, not in a string literal of the code
// (error messages, cap hints), not in the template, the docs or the acceptance
// notes. Only the migration table and the README migration section name them.
func TestNoRemovedNameReferenced(t *testing.T) {
	re := removedRE()

	e := newEnv(t)
	for name, st := range e.s.ListTools() {
		if re.MatchString(st.Tool.Description) {
			t.Errorf("tool %s: description names a removed tool: %s", name, re.FindString(st.Tool.Description))
		}
		for pname, def := range toolSchema(st.Tool).Properties {
			d, _ := def.(map[string]any)
			if s, _ := d["description"].(string); re.MatchString(s) {
				t.Errorf("tool %s, parameter %s: description names a removed tool: %s", name, pname, re.FindString(s))
			}
		}
	}

	// String literals of every non-test Go file (this covers capHint.Needs,
	// instructions.go and the vault's error strings), except the table itself.
	fset := token.NewFileSet()
	walkFiles(t, "", func(rel string) bool {
		return strings.HasSuffix(rel, ".go") && !strings.HasSuffix(rel, "_test.go") &&
			rel != "internal/tools/migration.go" &&
			(strings.HasPrefix(rel, "internal/") || strings.HasPrefix(rel, "cmd/"))
	}, func(rel, text string) {
		f, err := parser.ParseFile(fset, rel, text, 0)
		if err != nil {
			t.Errorf("%s: %v", rel, err)
			return
		}
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			s, err := strconv.Unquote(lit.Value)
			if err != nil {
				return true
			}
			if m := re.FindString(s); m != "" {
				t.Errorf("%s: a string literal names the removed tool %s", rel, m)
			}
			return true
		})
	})

	for _, rel := range []string{"internal/guide/agents_template.md", "SECURITY.md", "INSTALLATION.md"} {
		if m := re.FindString(readRepoText(t, rel)); m != "" {
			t.Errorf("%s names the removed tool %s", rel, m)
		}
	}
	walkFiles(t, "scripts/wiki-acceptance", func(rel string) bool { return strings.HasSuffix(rel, ".md") }, func(rel, text string) {
		if m := re.FindString(text); m != "" {
			t.Errorf("%s names the removed tool %s", rel, m)
		}
	})

	_, rest := splitMigration(readReadme(t))
	if m := re.FindString(rest); m != "" {
		t.Errorf("README.md names the removed tool %s outside %q", m, migrationHeading)
	}
}

// Every row of the table is in the README migration section, and the section
// accounts for every registered tool: as the successor of a row or as kept.
func TestReadmeMigrationTableMatches(t *testing.T) {
	section, _ := splitMigration(readReadme(t))
	if section == "" {
		t.Fatalf("the README has no %q section", migrationHeading)
	}
	for _, m := range tools.Migrations {
		for _, want := range []string{m.Params, m.Result} {
			if !strings.Contains(section, want) {
				t.Errorf("the README migration section lacks the row text %q", want)
			}
		}
	}
	e := newEnv(t)
	var missing []string
	for _, name := range registeredToolNames(e) {
		if !strings.Contains(section, "`"+name+"`") {
			missing = append(missing, name)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("the README migration section does not list these tools as kept, renamed or new: %v", missing)
	}
}

// The upgrade checklist in the README gives a grep command for the removed
// names; it must list exactly the names of the table.
func TestReadmeGrepLineMatchesTable(t *testing.T) {
	section, _ := splitMigration(readReadme(t))
	want := "grep -rnwE '" + strings.Join(tools.RemovedNames(), "|") + "' ."
	if !strings.Contains(section, want) {
		t.Errorf("the README migration section lacks the grep line %q", want)
	}
}
