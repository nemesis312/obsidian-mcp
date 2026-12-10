package main

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// denied checks imports that enable network access or operating-system work.
// Only the update package can open network connections directly. The sync
// provider gets a file-scoped exception for Git and process-tree handling.
func denied(importPath, source string) (restricted, allowed bool) {
	pkg := filepath.ToSlash(filepath.Dir(source))
	gitProcess := source == "internal/sync/process.go" || source == "internal/sync/process_unix.go" ||
		source == "internal/sync/process_windows.go"
	switch {
	case importPath == "net/url":
		return true, pkg == "internal/update" || pkg == "internal/links" || source == "internal/sync/remote.go"
	case importPath == "net/netip":
		return true, source == "internal/sync/remote.go"
	case importPath == "net" || strings.HasPrefix(importPath, "net/"):
		return true, pkg == "internal/update"
	case importPath == "crypto/tls":
		return true, pkg == "internal/update"
	case importPath == "os/exec":
		return true, gitProcess || source == "internal/sync/git.go"
	case source == "internal/syncperm/permissions_unix.go" && importPath == "syscall",
		source == "internal/syncperm/permissions_windows.go" && importPath == "golang.org/x/sys/windows":
		return true, true
	case importPath == "syscall", importPath == "golang.org/x/sys", strings.HasPrefix(importPath, "golang.org/x/sys/"):
		return true, pkg == "internal/vault" || pkg == "cmd/obsidian-mcp" || gitProcess
	}
	return false, false
}

// TestOnlyUpdateImportsNet protects the network and OS import boundaries.
func TestOnlyUpdateImportsNet(t *testing.T) {
	root := filepath.Join("..", "..")
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if n := d.Name(); n == ".git" || n == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			t.Errorf("rel %s: %v", p, rerr)
			return nil
		}
		source := filepath.ToSlash(rel)
		f, perr := parser.ParseFile(fset, p, nil, parser.ImportsOnly)
		if perr != nil {
			t.Errorf("parse %s: %v", filepath.ToSlash(p), perr)
			return nil
		}
		for _, imp := range f.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			if restricted, allowed := denied(path, source); restricted && !allowed {
				t.Errorf("%s imports %q: %q may not", filepath.ToSlash(p), path, source)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
