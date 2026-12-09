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
