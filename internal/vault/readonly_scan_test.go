package vault

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"sort"
	"strings"
	"testing"
)

// writers lists the functions that change the vault on disk. Each one must
// either be a primitive (it is handed a path somebody else vetted) or call
// checkWritable / checkWritableResolved itself. Adding a function that
// writes without extending this list fails TestAllWritersCallCheckWritable,
// so the check cannot be forgotten by omission.
var writers = map[string]string{
	// Primitives: they act on a path their caller vetted. Every caller below
	// is itself in this list.
	"writeFileAtomic": "primitive",
	"createExclusive": "primitive",
	"renameReplace":   "primitive",
	"removeFile":      "primitive",
	"writeTemp":       "primitive",
	// Callers. The text says where checkWritable is called for each.
	"writeNoteLocked": "checks the resolved path before MkdirAll; the last line of defence for modifyNote and RenameTagContext",
	"CreateNote":      "checks the lexical path before any write, and the resolved path again under the guard",
	"DeleteNote":      "checks after addressing and again on the resolved path under the guard",
	"applyMove":       "checks the source and the destination before the first write (task 3 adds the plan-time refusal and the skipped_read_only report)",
	"writeLinker":     "checks each linker on its resolved path before writing it",
}

var primitives = map[string]bool{}

func init() {
	for name, why := range writers {
		if why == "primitive" {
			primitives[name] = true
		}
	}
}

// writerCalls are the package-level functions whose call marks a writer.
var writerCalls = map[string]bool{"writeFileAtomic": true, "createExclusive": true, "renameReplace": true, "removeFile": true}

// rootMethods are the *os.Root methods that change the file system.
var rootMethods = map[string]bool{"Remove": true, "Rename": true, "Link": true, "MkdirAll": true}

// rootVars returns the names bound to an *os.Root in fn: parameters typed
// *os.Root, and the left side of an assignment from openRoot or os.OpenRoot.
func rootVars(fn *ast.FuncDecl) map[string]bool {
	vars := map[string]bool{}
	if fn.Type.Params != nil {
		for _, f := range fn.Type.Params.List {
			star, ok := f.Type.(*ast.StarExpr)
			if !ok {
				continue
			}
			if sel, ok := star.X.(*ast.SelectorExpr); ok && sel.Sel.Name == "Root" {
				for _, n := range f.Names {
					vars[n.Name] = true
				}
			}
		}
	}
	ast.Inspect(fn, func(n ast.Node) bool {
		as, ok := n.(*ast.AssignStmt)
		if !ok || len(as.Rhs) != 1 || len(as.Lhs) == 0 {
			return true
		}
		call, ok := as.Rhs[0].(*ast.CallExpr)
		if !ok {
			return true
		}
		name := ""
		switch f := call.Fun.(type) {
		case *ast.SelectorExpr:
			name = f.Sel.Name
		case *ast.Ident:
			name = f.Name
		}
		if name == "openRoot" || name == "OpenRoot" {
			if id, ok := as.Lhs[0].(*ast.Ident); ok {
				vars[id.Name] = true
			}
		}
		return true
	})
	return vars
}

func TestAllWritersCallCheckWritable(t *testing.T) {
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, ".", func(fi fs.FileInfo) bool {
		return !strings.HasSuffix(fi.Name(), "_test.go")
	}, 0)
	if err != nil {
		t.Fatal(err)
	}
	pkg := pkgs["vault"]
	if pkg == nil {
		t.Fatal("package vault not found")
	}

	found := map[string]bool{}
	checks := map[string]bool{}
	for _, file := range pkg.Files {
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			roots := rootVars(fn)
			writes, checked := false, false
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				switch f := call.Fun.(type) {
				case *ast.Ident:
					if writerCalls[f.Name] {
						writes = true
					}
				case *ast.SelectorExpr:
					switch f.Sel.Name {
					case "checkWritable", "checkWritableResolved":
						checked = true
					}
					if id, ok := f.X.(*ast.Ident); ok && roots[id.Name] && rootMethods[f.Sel.Name] {
						writes = true
					}
				}
				return true
			})
			if writes {
				found[fn.Name.Name] = true
				checks[fn.Name.Name] = checked
			}
		}
	}

	var names []string
	for n := range found {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		if _, ok := writers[name]; !ok {
			t.Errorf("%s writes to the vault but is not in the writers list: call checkWritable in it, then list it with a note on where the check is", name)
			continue
		}
		if !primitives[name] && !checks[name] {
			t.Errorf("%s is listed as a checking writer but never calls checkWritable or checkWritableResolved", name)
		}
	}
	for name := range writers {
		if !found[name] {
			t.Errorf("%s is in the writers list but no longer writes: remove it", name)
		}
	}
}
