package vault

import (
	"go/ast"
	"go/build"
	"go/constant"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
)

// writers lists the functions that change the vault on disk, keyed by
// receiver and name ("name", "(*T).name"). Each one is either a primitive
// (it is handed a path somebody else vetted) or must call checkWritable (or
// one of its siblings) before its first write, with the result used.
// TestAllWritersCallCheckWritable finds writers by type, not by name, so a
// new writer, an alias, a function value or a method value of one all fail
// until they are listed here with a note on where the check is.
var writers = map[string]string{
	// Primitives: they act on a path their caller vetted. Every caller
	// below is itself in this list. Using one counts as a write.
	"writeFileAtomic":            "primitive",
	"createExclusive":            "primitive",
	"renameReplace":              "primitive",
	"removeFile":                 "primitive",
	"writeTemp":                  "primitive",
	"resumeSharedChange":         "primitive",
	"(*Vault).LockSyncBinding":   "exempt: writes only a replica marker inside the protected metadata directory",
	"finishSharedLink":           "primitive",
	"installSharedNote":          "primitive",
	"openPrivateSyncDirectory":   "primitive",
	"writeSharedStage":           "primitive",
	"restoreDisplacedNote":       "primitive",
	"openOrCreateSharedParent":   "primitive",
	"(*pinnedDir).rollbackWrite": "primitive",
	// Exempt: writes that never touch vault content.
	"(*writeGuard).openLockFile": "exempt: creates only the lock file in .obsidian-mcp, a protected segment never addressable as a note",
	// Callers. The text says where the check is for each.
	"(*Vault).writeNoteLocked":   "checks the resolved path before MkdirAll, then pins and verifies the parent folder; the last line of defence for modifyNote and RenameTagContext",
	"(*Vault).createNoteLocked":  "checks the resolved path before MkdirAll, then pins and verifies the parent folder; CreateNote and SaveMemory both create through it, and CreateNote also checks the lexical path before taking the guard",
	"(*Vault).DeleteNote":        "checks after addressing and again on the resolved path under the guard",
	"(*Vault).applyMove":         "checks the source and the destination before the first write (task 3 adds the plan-time refusal and the skipped_read_only report)",
	"(*Vault).applySharedLocked": "checks the shared scope and read-only mapping before creating directories, then pins each ancestor without following symlinks",
	"(*Vault).writeLinker":       "checks each linker on its resolved path before writing it",
}

// checkNames are the *Vault methods whose call, with its result used, is a
// read-only check.
var checkNames = map[string]bool{
	"checkWritable": true, "checkWritableResolved": true,
	"checkWritableWith": true, "checkWritableResolvedWith": true,
}

// rootReadOnly is every *os.Root method that cannot change the file system.
// Any other method (present or added by a later Go release) is a writer.
var rootReadOnly = map[string]bool{
	"Open": true, "Stat": true, "Lstat": true, "ReadFile": true, "Readlink": true,
	"Name": true, "Close": true, "OpenRoot": true, "FS": true,
}

// osWriters are the package-level functions that change the file system.
var osWriters = map[string]map[string]bool{
	"os": {
		"WriteFile": true, "Create": true, "CreateTemp": true, "Remove": true, "RemoveAll": true,
		"Rename": true, "Mkdir": true, "MkdirAll": true, "MkdirTemp": true, "Symlink": true,
		"Link": true, "Chmod": true, "Chown": true, "Lchown": true, "Chtimes": true, "Truncate": true,
	},
	"io/ioutil": {"WriteFile": true, "TempFile": true, "TempDir": true},
}

// scanEnv shares one importer between the scans: the standard library is
// type-checked from source once; every other import gets an empty package,
// whose selectors are errors the scan ignores (only os and the package's own
// types matter).
var scanEnv struct {
	once sync.Once
	fset *token.FileSet
	imp  types.Importer
}

type scanImporter struct{ std types.Importer }

func (i scanImporter) Import(path string) (*types.Package, error) {
	if first, _, _ := strings.Cut(path, "/"); !strings.Contains(first, ".") {
		return i.std.Import(path)
	}
	p := types.NewPackage(path, filepath.Base(path))
	p.MarkComplete()
	return p, nil
}

func scanSetup() (*token.FileSet, types.Importer) {
	scanEnv.once.Do(func() {
		scanEnv.fset = token.NewFileSet()
		scanEnv.imp = scanImporter{importer.ForCompiler(scanEnv.fset, "source", nil)}
	})
	return scanEnv.fset, scanEnv.imp
}

// scanned is one type-checked set of files.
type scanned struct {
	fset  *token.FileSet
	files []*ast.File
	info  *types.Info
	pkg   *types.Package
}

func typeCheck(t *testing.T, name string, files []*ast.File) *scanned {
	t.Helper()
	fset, imp := scanSetup()
	info := &types.Info{
		Types:      map[ast.Expr]types.TypeAndValue{},
		Defs:       map[*ast.Ident]types.Object{},
		Uses:       map[*ast.Ident]types.Object{},
		Selections: map[*ast.SelectorExpr]*types.Selection{},
	}
	conf := types.Config{Importer: imp, Error: func(error) {}, FakeImportC: true}
	pkg, _ := conf.Check(name, fset, files, info)
	return &scanned{fset: fset, files: files, info: info, pkg: pkg}
}

// loadPackage parses and type-checks the non-test files of the package in
// the current directory as built for goos.
func loadPackage(t *testing.T, goos string) *scanned {
	t.Helper()
	ctxt := build.Default
	ctxt.GOOS = goos
	ctxt.CgoEnabled = false
	bp, err := ctxt.ImportDir(".", 0)
	if err != nil {
		t.Fatal(err)
	}
	fset, _ := scanSetup()
	var files []*ast.File
	for _, name := range bp.GoFiles {
		f, err := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	return typeCheck(t, bp.Name, files)
}

// parseSource type-checks a package given as source strings.
func parseSource(t *testing.T, srcs ...string) *scanned {
	t.Helper()
	fset, _ := scanSetup()
	var files []*ast.File
	for i, s := range srcs {
		f, err := parser.ParseFile(fset, "fixture"+string(rune('a'+i))+".go", s, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	return typeCheck(t, "fixture", files)
}

// objKey is the registry key of a function or method: "name" or
// "(*T).name"/"(T).name" with types qualified by package path unless local.
func objKey(pkg *types.Package, obj types.Object) string {
	if v, ok := obj.(*types.Var); ok && v.Parent() == pkg.Scope() {
		return v.Name()
	}
	fn, ok := obj.(*types.Func)
	if !ok {
		return ""
	}
	sig := fn.Type().(*types.Signature)
	if sig.Recv() == nil {
		if fn.Pkg() != nil && fn.Pkg() != pkg {
			return fn.Pkg().Path() + "." + fn.Name()
		}
		return fn.Name()
	}
	q := func(p *types.Package) string {
		if p == pkg {
			return ""
		}
		return p.Path()
	}
	return "(" + types.TypeString(sig.Recv().Type(), q) + ")." + fn.Name()
}

// osWriteKind says whether obj is a file system writer of the standard
// library: "" no, "write" yes, "openfile" depends on the flag argument.
func osWriteKind(obj types.Object) string {
	fn, ok := obj.(*types.Func)
	if !ok || fn.Pkg() == nil {
		return ""
	}
	sig := fn.Type().(*types.Signature)
	if sig.Recv() == nil {
		if fn.Pkg().Path() == "os" && fn.Name() == "OpenFile" {
			return "openfile"
		}
		if osWriters[fn.Pkg().Path()][fn.Name()] {
			return "write"
		}
		return ""
	}
	rt := sig.Recv().Type()
	if p, ok := rt.(*types.Pointer); ok {
		rt = p.Elem()
	}
	named, ok := rt.(*types.Named)
	if !ok || named.Obj().Pkg() == nil || named.Obj().Pkg().Path() != "os" || named.Obj().Name() != "Root" {
		return ""
	}
	switch {
	case fn.Name() == "OpenFile":
		return "openfile"
	case rootReadOnly[fn.Name()]:
		return ""
	}
	return "write"
}

// funcFacts is what one top-level function does, by position.
type funcFacts struct {
	writes []token.Pos // each use of a file system writer or primitive
	checks []token.Pos // each check call whose result is used
	refs   []string    // listed writers used as values, not called
}

// registry classes: a registered writer is "primitive" (its uses count as
// writes in the function that uses them; it acts on a vetted path),
// "exempt: <why>" (writes on its own, never reached with vault content, and
// is not checked) or a note on where its check is (it must check).
func isPrimitive(why string) bool { return why == "primitive" }
func isExempt(why string) bool    { return strings.HasPrefix(why, "exempt: ") }

// scan walks the files and returns the problems against the registry. A
// function is a writer when it uses, as a call or as a value, any os write
// (per osWriteKind: *os.Root methods outside rootReadOnly, the os functions
// of osWriters, OpenFile unless its flag is a constant without write bits),
// any primitive of the registry or the replaceFile variable. Nested function
// literals count for the function that holds them. A writer must be
// registered; a checking writer must call a check, with its result used,
// before its first write in source order; a registered writer used as a
// value (not called) is refused, because the scan cannot follow it; a
// registered writer that does not write any more is stale.
//
// Not followed: calls through interfaces, reflection, and writes through
// packages other than os and io/ioutil (syscall, x/sys), none of which the
// vault uses on vault content. The check order is by source position, not
// by control flow.
func scan(s *scanned, registry map[string]string) []string {
	var problems []string
	osMask := int64(0)
	if osPkg := importedPkg(s.pkg, "os"); osPkg != nil {
		for _, n := range []string{"O_WRONLY", "O_RDWR", "O_APPEND", "O_CREATE", "O_EXCL", "O_TRUNC"} {
			if c, ok := osPkg.Scope().Lookup(n).(*types.Const); ok {
				if v, ok := constant.Int64Val(c.Val()); ok {
					osMask |= v
				}
			}
		}
	}
	found := map[string]*funcFacts{}

	visit := func(owner string, node ast.Node, varInit bool) {
		var facts *funcFacts
		if owner != "" {
			facts = found[owner]
			if facts == nil {
				facts = &funcFacts{}
				found[owner] = facts
			}
		}
		callFun := map[ast.Expr]*ast.CallExpr{}
		discarded := map[*ast.CallExpr]bool{}
		selIdent := map[*ast.Ident]bool{}
		ast.Inspect(node, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.CallExpr:
				callFun[ast.Unparen(x.Fun)] = x
			case *ast.ExprStmt:
				if c, ok := ast.Unparen(x.X).(*ast.CallExpr); ok {
					discarded[c] = true
				}
			case *ast.GoStmt:
				discarded[x.Call] = true
			case *ast.DeferStmt:
				discarded[x.Call] = true
			case *ast.AssignStmt:
				blank := true
				for _, l := range x.Lhs {
					if id, ok := l.(*ast.Ident); !ok || id.Name != "_" {
						blank = false
					}
				}
				if blank && len(x.Rhs) == 1 {
					if c, ok := ast.Unparen(x.Rhs[0]).(*ast.CallExpr); ok {
						discarded[c] = true
					}
				}
			case *ast.SelectorExpr:
				selIdent[x.Sel] = true
			}
			return true
		})
		ast.Inspect(node, func(n ast.Node) bool {
			var id *ast.Ident
			var expr ast.Expr
			switch x := n.(type) {
			case *ast.SelectorExpr:
				id, expr = x.Sel, x
			case *ast.Ident:
				if selIdent[x] {
					return true
				}
				id, expr = x, x
			default:
				return true
			}
			obj := s.info.Uses[id]
			if sel, ok := n.(*ast.SelectorExpr); ok {
				if selection := s.info.Selections[sel]; selection != nil {
					obj = selection.Obj()
				}
			}
			if obj == nil {
				return true
			}
			key := objKey(s.pkg, obj)
			call := callFun[expr]
			why, listed := registry[key]
			writes := false
			switch osWriteKind(obj) {
			case "write":
				writes = true
			case "openfile":
				writes = true
				if call != nil && len(call.Args) >= 2 {
					if tv, ok := s.info.Types[call.Args[1]]; ok && tv.Value != nil {
						if v, ok := constant.Int64Val(tv.Value); ok && v&osMask == 0 {
							writes = false
						}
					}
				}
			}
			if listed && isPrimitive(why) || key == "replaceFile" {
				writes = true
			}
			switch {
			case writes && facts == nil:
				if !varInit {
					problems = append(problems, s.fset.Position(n.Pos()).String()+": "+key+" is used outside a function; only the replaceFile variable may hold a writer")
				}
			case writes:
				facts.writes = append(facts.writes, n.Pos())
			case listed && facts != nil && call == nil:
				if _, isFunc := obj.(*types.Func); isFunc {
					facts.refs = append(facts.refs, key)
				}
			case facts != nil && call != nil && !discarded[call] && strings.HasPrefix(key, "(*Vault).check"):
				if checkNames[obj.Name()] {
					facts.checks = append(facts.checks, n.Pos())
				}
			}
			return true
		})
	}

	for _, file := range s.files {
		for _, decl := range file.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if d.Body == nil {
					continue
				}
				visit(objKey(s.pkg, s.info.Defs[d.Name]), d, false)
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					if vs, ok := spec.(*ast.ValueSpec); ok {
						visit("", vs, len(vs.Names) == 1 && vs.Names[0].Name == "replaceFile")
					}
				}
			}
		}
	}

	var names []string
	for n := range found {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		f := found[name]
		why, listed := registry[name]
		for _, r := range f.refs {
			problems = append(problems, name+" uses the writer "+r+" as a value; call it directly so the scan can see it")
		}
		if len(f.writes) == 0 {
			continue
		}
		switch {
		case !listed:
			problems = append(problems, name+" writes to the vault but is not in the writers list: call checkWritable in it, then list it with a note on where the check is")
		case isPrimitive(why) || isExempt(why):
		case len(f.checks) == 0:
			problems = append(problems, name+" is listed as a checking writer but never calls checkWritable (or a sibling) with its result used")
		default:
			first := f.writes[0]
			for _, w := range f.writes {
				first = min(first, w)
			}
			before := false
			for _, c := range f.checks {
				before = before || c < first
			}
			if !before {
				problems = append(problems, name+" writes before it checks: no check comes before its first write in source order")
			}
		}
	}
	for name := range registry {
		if f := found[name]; f == nil || len(f.writes) == 0 {
			problems = append(problems, name+" is in the writers list but no longer writes: remove it")
		}
	}
	sort.Strings(problems)
	return problems
}

func importedPkg(pkg *types.Package, path string) *types.Package {
	for _, p := range pkg.Imports() {
		if p.Path() == path {
			return p
		}
	}
	return nil
}

func TestAllWritersCallCheckWritable(t *testing.T) {
	seen := map[string]bool{}
	for _, goos := range []string{"linux", "windows", runtime.GOOS} {
		if seen[goos] {
			continue
		}
		seen[goos] = true
		t.Run(goos, func(t *testing.T) {
			s := loadPackage(t, goos)
			for _, p := range scan(s, writers) {
				t.Error(p)
			}
		})
	}
}
