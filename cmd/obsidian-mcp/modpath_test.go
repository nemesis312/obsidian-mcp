package main

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const (
	v1Path = "github.com/nemesis312/obsidian-mcp"
	v2Path = v1Path + "/v2"
)

func TestModulePathIsV2(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	var module string
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "module ") {
			module = strings.TrimSpace(strings.TrimPrefix(line, "module "))
		}
		if strings.HasPrefix(line, "replace") || strings.HasPrefix(line, "exclude") {
			t.Errorf("go.mod must not contain %q (go install refuses it)", line)
		}
	}
	if module != v2Path {
		t.Errorf("module = %q, want %q", module, v2Path)
	}
}

func TestNoV1ImportPath(t *testing.T) {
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
		if !strings.HasSuffix(p, ".go") {
			return nil
		}
		f, perr := parser.ParseFile(fset, p, nil, parser.ImportsOnly)
		if perr != nil {
			t.Errorf("parse %s: %v", p, perr)
			return nil
		}
		for _, imp := range f.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			if strings.HasPrefix(path, v1Path+"/") && !strings.HasPrefix(path, v2Path+"/") {
				t.Errorf("%s imports the v1 path %q", filepath.ToSlash(p), path)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestInstallLinesUseV2(t *testing.T) {
	for _, name := range []string{"README.md", "INSTALLATION.md"} {
		data, err := os.ReadFile(filepath.Join("..", "..", name))
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, line := range strings.Split(string(data), "\n") {
			if strings.Contains(line, "go install "+v1Path) {
				found = true
				if !strings.Contains(line, "/v2/cmd/obsidian-mcp@") {
					t.Errorf("%s: install line not on v2: %s", name, line)
				}
			}
		}
		if !found {
			t.Errorf("%s: no go install line found", name)
		}
	}
}
