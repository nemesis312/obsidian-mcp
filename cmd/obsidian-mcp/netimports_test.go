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

// TestOnlyUpdateImportsNet fails when any package other than internal/update
// can open a network connection. net/url only parses text; internal/links
// uses it to unescape a link target, so it alone may import it.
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
		dir := filepath.ToSlash(filepath.Dir(p))
		if strings.HasSuffix(dir, "internal/update") {
			return nil
		}
		f, perr := parser.ParseFile(fset, p, nil, parser.ImportsOnly)
		if perr != nil {
			t.Errorf("parse %s: %v", filepath.ToSlash(p), perr)
			return nil
		}
		for _, imp := range f.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			if path != "net" && !strings.HasPrefix(path, "net/") {
				continue
			}
			if path == "net/url" && strings.HasSuffix(dir, "internal/links") {
				continue
			}
			t.Errorf("%s imports %q: only internal/update may", filepath.ToSlash(p), path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
