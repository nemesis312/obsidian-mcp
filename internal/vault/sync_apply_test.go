package vault

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSharedApplyPreservesLateSave(t *testing.T) {
	for _, after := range [][]byte{nil, []byte("remote")} {
		t.Run(string(after), func(t *testing.T) {
			dir := t.TempDir()
			const rel = "Memory/note.md"
			onDisk := filepath.Join(dir, filepath.FromSlash(rel))
			if err := os.Mkdir(filepath.Dir(onDisk), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(onDisk, []byte("before"), 0o600); err != nil {
				t.Fatal(err)
			}
			v, err := New(dir)
			if err != nil {
				t.Fatal(err)
			}
			scope, err := NewSyncScope("Memory")
			if err != nil {
				t.Fatal(err)
			}
			original := replaceFile
			defer func() { replaceFile = original }()
			replaceFile = func(parent *os.Root, from, to string) error {
				if err := os.WriteFile(onDisk, []byte("late save"), 0o600); err != nil {
					return err
				}
				return original(parent, from, to)
			}
			err = v.ApplyShared(t.Context(), scope, rel, []byte("before"), after, 1024, strings.Repeat("a", 64))
			if !errors.Is(err, ErrSharedChanged) {
				t.Fatalf("late save incorrectly accepted: %v", err)
			}
			data, err := os.ReadFile(onDisk)
			if err != nil || string(data) != "late save" {
				t.Fatalf("late save missing: %q, %v", data, err)
			}
		})
	}
}

func TestSharedApplyFinishesInterruptedLink(t *testing.T) {
	for _, tc := range []struct {
		name, hidden, linked string
		before, after        []byte
		wantError            bool
	}{
		{name: "create", hidden: sharedStageName("note.md"), linked: "next", after: []byte("next")},
		{name: "replace", hidden: sharedStageName("note.md"), linked: "next", before: []byte("old"), after: []byte("next")},
		{name: "restore", hidden: "note.md", linked: "late save", before: []byte("old"), after: []byte("next"), wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			const note = "note.md"
			const rel = "Memory/" + note
			token := strings.Repeat("a", 64)
			live := filepath.Join(root, filepath.FromSlash(rel))
			dir := filepath.Join(filepath.Dir(live), lockDirName, "sync-"+token)
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if tc.before != nil && tc.hidden != note {
				if err := os.WriteFile(filepath.Join(dir, note), tc.before, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			hidden := filepath.Join(dir, tc.hidden)
			if err := os.WriteFile(hidden, []byte(tc.linked), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Link(hidden, live); err != nil {
				t.Fatal(err)
			}
			v, err := New(root)
			if err != nil {
				t.Fatal(err)
			}
			scope, err := NewSyncScope("Memory")
			if err != nil {
				t.Fatal(err)
			}
			err = v.ApplyShared(t.Context(), scope, rel, tc.before, tc.after, 1024, token)
			if (!tc.wantError && err != nil) || (tc.wantError && !errors.Is(err, ErrSharedChanged)) {
				t.Fatalf("recovery error = %v", err)
			}
			if _, err := os.Lstat(hidden); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("journal alias remains: %v", err)
			}
			data, err := os.ReadFile(live)
			if err != nil || string(data) != tc.linked {
				t.Fatalf("live bytes = %q, %v", data, err)
			}
		})
	}
}
