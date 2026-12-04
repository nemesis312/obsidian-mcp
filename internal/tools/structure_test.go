package tools_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/tools"
)

// moduleSources parses every non-test Go file of the module.
func moduleSources(t *testing.T) map[string]*ast.File {
	t.Helper()
	root := filepath.Join("..", "..")
	fset := token.NewFileSet()
	out := map[string]*ast.File{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			// Hidden directories (.git, .claude/worktrees with agent
			// checkouts of this module) are not part of the module.
			if n := d.Name(); (strings.HasPrefix(n, ".") && p != root) || n == "docs" || n == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, p, nil, 0)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		out[filepath.ToSlash(rel)] = f
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) < 20 {
		t.Fatalf("parsed only %d files: wrong root?", len(out))
	}
	return out
}

// Every tool handler goes through the guard. Two checks, one structural at run
// time and one over the whole module's syntax: the code pointer of every
// registered handler is the guard's, and no code but addTool calls an mcp-go
// registration method, whatever the receiver is called.
func TestEveryToolHandlerIsGuarded(t *testing.T) {
	e := newEnv(t)
	for name, st := range e.s.ListTools() {
		if !tools.IsGuardedHandler(st.Handler) {
			t.Errorf("%s is registered without the guard", name)
		}
	}
	registration := map[string]bool{
		"AddTool": true, "AddTools": true, "SetTools": true, "AddSessionTool": true, "AddSessionTools": true,
		"AddTaskTool": true, "AddTaskTools": true, "AddResource": true, "AddResources": true, "AddResourceTemplate": true,
		"AddPrompt": true, "AddPrompts": true, "AddSessionResource": true, "AddSessionPrompt": true,
		"AddSessionResources": true, "AddSessionPrompts": true, "AddSessionResourceTemplate": true,
	}
	var bad []string
	for file, f := range moduleSources(t) {
		if file == "internal/tools/respond.go" {
			continue // addTool and addToolWithHint, the only registration points
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok {
				if sel, ok := call.Fun.(*ast.SelectorExpr); ok && registration[sel.Sel.Name] {
					bad = append(bad, file+": "+sel.Sel.Name)
				}
			}
			return true
		})
	}
	sort.Strings(bad)
	if len(bad) > 0 {
		t.Errorf("registration outside addTool: %v", bad)
	}
}

// A panic in a goroutine started by a handler is not recovered by the guard (a
// recover only sees its own goroutine) and ends the whole server, taking every
// other call with it. So no code in this package starts a goroutine; if one is
// ever needed, it must recover itself and be added here, with the reason.
func TestToolsStartNoGoroutines(t *testing.T) {
	allowed := map[string]bool{} // file -> true; empty on purpose
	for file, f := range moduleSources(t) {
		if !strings.HasPrefix(file, "internal/tools/") || allowed[file] {
			continue
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if g, ok := n.(*ast.GoStmt); ok {
				_ = g
				t.Errorf("%s starts a goroutine: a panic in it would not be recovered", file)
			}
			return true
		})
	}
}
