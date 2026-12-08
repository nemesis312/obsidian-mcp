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

// denied reports whether importing path is restricted, and the packages
// (relative to the module root, slash-separated, matched exactly) allowed to
// import it.
//
//   - net, net/...: open a connection; only internal/update may. net/url only
//     parses text; internal/links and the startup config use it for validation.
//   - net/netip: parses startup IP literals without opening a connection.
//   - crypto/tls: only internal/update, for the version check's transport.
//   - os/exec: nothing in the shipped code runs a program.
//   - syscall, golang.org/x/sys/...: internal/vault, for the write lock and
//     the atomic rename (file locking, open flags, Windows file APIs), and
//     cmd/obsidian-mcp, only for syscall.SIGTERM/SIGINT in serveStdio (the
//     same signals server.ServeStdio handles).
func denied(path, pkg string) (restricted, allowed bool) {
	switch {
	case path == "net/url":
		return true, pkg == "internal/update" || pkg == "internal/links" || pkg == "cmd/obsidian-mcp"
	case path == "net/netip":
		return true, pkg == "cmd/obsidian-mcp"
	case path == "net" || strings.HasPrefix(path, "net/"):
		return true, pkg == "internal/update"
	case path == "crypto/tls":
		return true, pkg == "internal/update"
	case path == "os/exec":
		return true, false
	case path == "syscall", path == "golang.org/x/sys", strings.HasPrefix(path, "golang.org/x/sys/"):
		return true, pkg == "internal/vault" || pkg == "cmd/obsidian-mcp"
	}
	return false, false
}

// TestOnlyUpdateImportsNet fails when a first-party package other than the
// allowed ones can open a network connection, speak TLS, run a program or
// reach the operating system directly.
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
		rel, rerr := filepath.Rel(root, filepath.Dir(p))
		if rerr != nil {
			t.Errorf("rel %s: %v", p, rerr)
			return nil
		}
		pkg := filepath.ToSlash(rel)
		f, perr := parser.ParseFile(fset, p, nil, parser.ImportsOnly)
		if perr != nil {
			t.Errorf("parse %s: %v", filepath.ToSlash(p), perr)
			return nil
		}
		for _, imp := range f.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			if restricted, allowed := denied(path, pkg); restricted && !allowed {
				t.Errorf("%s imports %q: package %q may not", filepath.ToSlash(p), path, pkg)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
