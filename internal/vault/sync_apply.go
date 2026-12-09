package vault

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

var ErrSharedChanged = errors.New("sync: shared content changed or cannot be safely applied")

// WithSyncLock serializes replica work across processes. It is independent of
// the writer guard, so the callback can perform network I/O while edits proceed.
func (v *Vault) WithSyncLock(run func() error) error {
	guard := newWriteGuard(v.root, defaultLockTimeout)
	guard.file = "sync.lock"
	unlock, err := guard.lock()
	if err != nil {
		return err
	}
	defer unlock()
	return run()
}

// CheckSharedMove refuses moves the existing link planner cannot prove safe.
// Link edits not already in the reconciled snapshot require explicit review.
func (v *Vault) CheckSharedMove(ctx context.Context, scope SyncScope, from, to string, before []byte) error {
	if !scope.AllowsMarkdown(from, 0o644) || !scope.AllowsMarkdown(to, 0o644) ||
		SyncPathKey(from) == SyncPathKey(to) {
		return ErrSharedChanged
	}
	result, err := v.MoveNote(ctx, from, to, VersionOf(before), true)
	if err != nil || len(result.Updated) != 0 || len(result.Warnings) != 0 ||
		len(result.Failed) != 0 || result.SkippedReadOnlyTotal != 0 {
		return ErrSharedChanged
	}
	return nil
}

// ApplyShared compares exact bytes immediately before making a root-confined
// atomic change. Nil before or after means absence. A matching postcondition
// makes recovery retryable even if the previous process died after publishing
// the file but before recording progress in the journal.
func (v *Vault) ApplyShared(ctx context.Context, scope SyncScope, path string, before, after []byte, maxBytes int) error {
	if !scope.AllowsMarkdown(path, 0o644) || len(before) > maxBytes || len(after) > maxBytes {
		return ErrSharedChanged
	}
	unlock, err := v.guard.lock()
	if err != nil {
		return err
	}
	err = v.applySharedLocked(ctx, scope, path, before, after, maxBytes)
	unlock()
	if err != nil {
		return err
	}
	if after == nil {
		v.indexRemove(path)
	} else {
		v.indexUpdate(path)
	}
	return nil
}

func (v *Vault) applySharedLocked(ctx context.Context, scope SyncScope, path string, before, after []byte, maxBytes int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := v.ValidateSyncScope(scope); err != nil {
		return ErrSharedChanged
	}
	if err := v.checkWritable(path); err != nil {
		return ErrSharedChanged
	}
	root, err := v.openRoot()
	if err != nil {
		return ErrSharedChanged
	}
	defer root.Close()

	parentPath, name := filepath.Split(filepath.FromSlash(path))
	parentPath = filepath.ToSlash(filepath.Clean(parentPath))
	parent, err := openOrCreateSharedParent(root, parentPath, before == nil && after != nil)
	if errors.Is(err, fs.ErrNotExist) && after == nil {
		return nil
	}
	if err != nil {
		return ErrSharedChanged
	}
	defer parent.Close()
	if checkSyncSpelling(parent, ".", name) != nil {
		return ErrSharedChanged
	}
	current, info, err := readSharedVersion(parent, name, path, scope, maxBytes)
	if err != nil {
		return ErrSharedChanged
	}
	same := func(a, b []byte) bool { return (a == nil) == (b == nil) && bytes.Equal(a, b) }
	if same(current, after) {
		return nil
	}
	if !same(current, before) || info != nil && info.Mode().Perm()&0o200 == 0 {
		return ErrSharedChanged
	}

	switch {
	case after == nil:
		err = removeFile(parent, name)
	case before == nil:
		err = createExclusive(parent, name, after, defaultNoteMode)
	default:
		err = replaceSharedVersion(parent, name, path, scope, before, after, info.Mode().Perm(), maxBytes)
	}
	if err != nil || flushSharedDirectory(parent) != nil {
		return ErrSharedChanged
	}
	return nil
}

func openOrCreateSharedParent(root *os.Root, rel string, create bool) (*os.Root, error) {
	current := root
	for _, component := range strings.Split(rel, "/") {
		if err := checkSyncSpelling(current, ".", component); err != nil {
			if current != root {
				current.Close()
			}
			return nil, err
		}
		next, err := openSharedChild(current, component)
		if errors.Is(err, fs.ErrNotExist) && create {
			err = current.Mkdir(component, 0o755)
			if err == nil {
				err = flushSharedDirectory(current)
			}
			if err == nil || errors.Is(err, fs.ErrExist) {
				next, err = openSharedChild(current, component)
			}
		}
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

func readSharedVersion(parent *os.Root, name, path string, scope SyncScope, limit int) ([]byte, fs.FileInfo, error) {
	info, err := parent.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil || !scope.AllowsMarkdown(path, info.Mode()) || info.Size() > int64(limit) {
		return nil, nil, ErrSharedChanged
	}
	file, err := parent.Open(name)
	if err != nil {
		return nil, nil, ErrSharedChanged
	}
	defer file.Close()
	actual, err := file.Stat()
	if err != nil || !os.SameFile(info, actual) || !singleSharedLink(file, actual) {
		return nil, nil, ErrSharedChanged
	}
	data, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil || len(data) > limit || int64(len(data)) != info.Size() {
		return nil, nil, ErrSharedChanged
	}
	return data, info, nil
}

// Recheck after preparing and flushing the replacement so a slow temp write
// does not enlarge the editor race window before rename.
func replaceSharedVersion(parent *os.Root, name, path string, scope SyncScope, before, after []byte, mode fs.FileMode, maxBytes int) error {
	temp, err := writeTemp(parent, name, after, mode)
	if err != nil {
		return err
	}
	defer parent.Remove(temp)
	data, info, err := readSharedVersion(parent, name, path, scope, maxBytes)
	if err != nil || info == nil || !bytes.Equal(data, before) || info.Mode().Perm()&0o200 == 0 {
		return ErrSharedChanged
	}
	return replaceFile(parent, temp, name)
}

// LockSyncBinding prevents loss of the external checkpoint from looking like
// a new replica. It is held under WithSyncLock by the coordinator.
func (v *Vault) LockSyncBinding(binding string, checkpointExists bool) error {
	if len(binding) != 64 {
		return ErrSharedChanged
	}
	root, err := v.openRoot()
	if err != nil {
		return ErrSharedChanged
	}
	defer root.Close()
	protected, err := openSharedChild(root, lockDirName)
	if err != nil {
		return ErrSharedChanged
	}
	defer protected.Close()
	const name = "sync-binding"
	info, err := protected.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) && checkpointExists {
		if err := createExclusive(protected, name, []byte(binding), 0o600); err != nil {
			return ErrSharedChanged
		}
		return flushSharedDirectory(protected)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() != 64 || !checkpointExists {
		return ErrSharedChanged
	}
	file, err := protected.Open(name)
	if err != nil {
		return ErrSharedChanged
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) || !singleSharedLink(file, opened) {
		return ErrSharedChanged
	}
	data, err := io.ReadAll(io.LimitReader(file, 65))
	if err != nil || string(data) != binding {
		return ErrSharedChanged
	}
	return nil
}
