package vault

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestSyncScopeAllowlist(t *testing.T) {
	for _, root := range []string{"", ".", "./memory", "/memory", "C:/memory", `a\b`, "a//b", "a/",
		"a/../b", ".git", "a/.obsidian", "a/.obsidian-mcp", "a/CON.txt", "a/OBSIDI~1", "a/folder.", "a/folder ",
		"a/b\x00c", "a/b\u200dc", "a/<hidden>"} {
		if _, err := NewSyncScope(root); err == nil {
			t.Errorf("accepted invalid root %q", root)
		}
	}
	scope, err := NewSyncScope("shared/Notes")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path string
		mode fs.FileMode
		want bool
	}{
		{"shared/Notes/design.md", 0o644, true},
		{"shared/Notes/Decisions/Validación.MD", 0o600, true},
		{"shared/Notes/Ars.md", 0o644 | fs.ModeSymlink, false},
		{"shared/Notes/dir.md", fs.ModeDir, false},
		{"shared/Notes/pipe.md", fs.ModeNamedPipe, false},
		{"shared/Notes/executable.md", 0o755, false},
		{"shared/Notes/setuid.md", fs.ModeSetuid | 0o644, false},
		{"shared/Notes/image.png", 0o644, false},
		{"shared/Notes/.obsidian-mcp/conflict.md", 0o644, false},
		{"shared/Notes/.git/config.md", 0o644, false},
		{"shared/Notes/.env.md", 0o644, false},
		{"shared/Notes/.github/workflows/test.md", 0o644, false},
		{"shared/Notes/../secret.md", 0o644, false},
		{"shared/Notes/./secret.md", 0o644, false},
		{"shared/Notes/CON .md", 0o644, false},
		{"shared/Notes/COM¹.md", 0o644, false},
		{"shared/Notes/BUDGET~1.md", 0o644, false},
		{"shared/Notes/a.md:stream", 0o644, false},
		{"shared/Notes/a.md.", 0o644, false},
		{"shared/Notes-Private/secret.md", 0o644, false},
		{"shared/notes/secret.md", 0o644, false},
		{"private/secret.md", 0o644, false},
	} {
		if got := scope.AllowsMarkdown(tc.path, tc.mode); got != tc.want {
			t.Errorf("AllowsMarkdown(%q, %v) = %t, want %t", tc.path, tc.mode, got, tc.want)
		}
	}
	if (SyncScope{}).AllowsMarkdown("note.md", 0o644) {
		t.Fatal("zero scope allows an entry")
	}
}

func TestValidateSyncScope(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"shared", "private", "Straße"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "file"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		root string
		ro   []string
		want bool
	}{
		{root: "shared", want: true},
		{root: "shared/new", want: true},
		{root: "fresh/new", want: true},
		{root: "shared", ro: []string{"private"}, want: true},
		{root: "shared", ro: []string{"private/shared"}, want: true},
		{root: "shared/new", ro: []string{"SHARED"}},
		{root: "shared", ro: []string{"shared/secret"}},
		{root: "shared", ro: []string{"shared"}},
		{root: "file"},
		{root: "file/nested"},
		{root: "Shared"},
		{root: "STRASSE"},
	} {
		v, err := New(dir, WithReadOnlyFolders(tc.ro))
		if err != nil {
			t.Fatal(err)
		}
		scope, err := NewSyncScope(tc.root)
		if err != nil {
			t.Fatal(err)
		}
		if err := v.ValidateSyncScope(scope); (err == nil) != tc.want {
			t.Errorf("ValidateSyncScope(%q, read-only %q) = %v, want success %t", tc.root, tc.ro, err, tc.want)
		}
	}
}

func TestValidateSyncScopeSymlinks(t *testing.T) {
	dir := t.TempDir()
	shared := filepath.Join(dir, "shared")
	if err := os.Mkdir(shared, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(shared, filepath.Join(dir, "alias")); err != nil {
		t.Skipf("test needs symlink creation: %v", err)
	}
	v, err := New(dir, WithReadOnlyFolders([]string{"alias/private"}))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"alias", "alias/missing", "shared"} {
		scope, err := NewSyncScope(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := v.ValidateSyncScope(scope); err == nil {
			t.Errorf("accepted symlink or its read-only overlap at %q", name)
		}
	}
}
