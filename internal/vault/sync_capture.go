package vault

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// SharedFile is one exact-byte Markdown file captured within the shared scope.
type SharedFile struct {
	Path string
	Data []byte
}

// SharedSnapshotLimits match the transport's constraints. EntryLimit also
// bounds scans of directories containing unrelated and excluded files.
type SharedSnapshotLimits struct {
	Files, FileBytes, TotalBytes, Entries int
}

var errSharedSnapshot = errors.New("sync: could not capture a complete shared snapshot")

// CaptureShared reads a complete snapshot under the vault's writer guard.
// Manual editors do not honor that guard, so writes based on this snapshot
// still have to verify their expected versions at apply time.
func (v *Vault) CaptureShared(ctx context.Context, scope SyncScope, limits SharedSnapshotLimits) ([]SharedFile, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	unlock, err := v.guard.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	if err := v.ValidateSyncScope(scope); err != nil {
		return nil, err
	}
	root, err := v.openRoot()
	if err != nil {
		return nil, errSharedSnapshot
	}
	defer root.Close()
	shared, err := openSharedRoot(root, scope.Root())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, errSharedSnapshot
	}
	defer shared.Close()
	scan := sharedScan{root: shared, scope: scope, limits: limits}
	if err := scan.directory(ctx, scope.Root()); err != nil {
		return nil, err
	}
	return scan.files, nil
}

// Open one directory component at a time to pin the shared root without
// allowing a symlink to select a different directory in the same vault.
func openSharedRoot(root *os.Root, relative string) (*os.Root, error) {
	current := root
	for _, name := range strings.Split(relative, "/") {
		next, err := openSharedChild(current, name)
		if current != root {
			current.Close()
		}
		if err != nil {
			return nil, err
		}
		current = next
	}
	return current, nil
}

func openSharedChild(parent *os.Root, name string) (*os.Root, error) {
	before, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !before.IsDir() {
		return nil, errSharedSnapshot
	}
	child, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	info, err := child.Stat(".")
	if err != nil || !os.SameFile(before, info) {
		child.Close()
		return nil, errSharedSnapshot
	}
	return child, nil
}

type sharedScan struct {
	root    *os.Root
	scope   SyncScope
	limits  SharedSnapshotLimits
	files   []SharedFile
	entries int
	bytes   int
}

func (s *sharedScan) directory(ctx context.Context, rel string) error {
	dir, _, err := s.open(rel, true)
	if err != nil {
		return err
	}
	defer dir.Close()
	seen := make(map[string]bool)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		entries, err := dir.ReadDir(128)
		for _, entry := range entries {
			if err := s.visit(ctx, rel, entry.Name(), seen); err != nil {
				return err
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return errSharedSnapshot
		}
	}
}

func (s *sharedScan) visit(ctx context.Context, parent, name string, seen map[string]bool) error {
	s.entries++
	if s.entries > s.limits.Entries {
		return errSharedSnapshot
	}
	if strings.HasPrefix(name, ".") {
		return nil
	}
	key := SyncPathKey(strings.TrimRight(stripHFSIgnorable(name), ". "))
	if seen[key] {
		return errSharedSnapshot
	}
	seen[key] = true
	rel := parent + "/" + name
	info, err := s.root.Lstat(s.relative(rel))
	if err != nil || info.Mode()&fs.ModeSymlink != 0 {
		return errSharedSnapshot
	}
	if info.IsDir() {
		if !s.scope.AllowsDirectory(rel) {
			return errSharedSnapshot
		}
		return s.directory(ctx, rel)
	}
	if !strings.EqualFold(path.Ext(rel), ".md") {
		if strings.EqualFold(path.Ext(strings.TrimRight(rel, ". ")), ".md") {
			return errSharedSnapshot
		}
		return nil
	}
	if len(s.files) >= s.limits.Files || !s.scope.AllowsMarkdown(rel, info.Mode()) {
		return errSharedSnapshot
	}
	file, before, err := s.open(rel, false)
	if err != nil {
		return err
	}
	defer file.Close()
	if !os.SameFile(info, before) {
		return errSharedSnapshot
	}
	limit := min(s.limits.FileBytes, s.limits.TotalBytes-s.bytes)
	if before.Size() > int64(limit) {
		return errSharedSnapshot
	}
	data, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil || len(data) > limit {
		return errSharedSnapshot
	}
	after, err := s.root.Lstat(s.relative(rel))
	if err != nil || !os.SameFile(before, after) || before.Size() != int64(len(data)) ||
		after.Size() != before.Size() || !before.ModTime().Equal(after.ModTime()) || !singleSharedLink(file, after) ||
		!s.scope.AllowsMarkdown(rel, after.Mode()) {
		return errSharedSnapshot
	}
	s.files = append(s.files, SharedFile{Path: rel, Data: data})
	s.bytes += len(data)
	return nil
}

func (s *sharedScan) relative(path string) string {
	if path == s.scope.Root() {
		return "."
	}
	return filepath.FromSlash(strings.TrimPrefix(path, s.scope.Root()+"/"))
}

func (s *sharedScan) open(rel string, dir bool) (*os.File, fs.FileInfo, error) {
	name := s.relative(rel)
	before, err := s.root.Lstat(name)
	if err != nil || (dir && !before.IsDir()) || (!dir && !s.scope.AllowsMarkdown(rel, before.Mode())) {
		return nil, nil, errSharedSnapshot
	}
	file, err := s.root.Open(name)
	if err != nil {
		return nil, nil, errSharedSnapshot
	}
	actual, err := file.Stat()
	if err != nil || !os.SameFile(before, actual) ||
		(dir && !actual.IsDir()) || (!dir && !s.scope.AllowsMarkdown(rel, actual.Mode())) {
		file.Close()
		return nil, nil, errSharedSnapshot
	}
	return file, actual, nil
}
