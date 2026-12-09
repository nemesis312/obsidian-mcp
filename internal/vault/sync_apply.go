package vault

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/nemesis312/obsidian-mcp/v2/internal/syncperm"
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

// ApplyShared compares exact bytes and retains the displaced file under the
// journal's recovery ID. Nil before or after means absence. A matching
// postcondition lets an interrupted batch resume without discarding an edit.
func (v *Vault) ApplyShared(ctx context.Context, scope SyncScope, path string, before, after []byte, maxBytes int, recovery string) error {
	if _, err := hex.DecodeString(recovery); err != nil || len(recovery) != 64 ||
		!scope.AllowsMarkdown(path, 0o644) || len(before) > maxBytes || len(after) > maxBytes {
		return ErrSharedChanged
	}
	unlock, err := v.guard.lock()
	if err != nil {
		return err
	}
	err = v.applySharedLocked(ctx, scope, path, before, after, maxBytes, recovery)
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

func (v *Vault) applySharedLocked(ctx context.Context, scope SyncScope, path string, before, after []byte, maxBytes int, recovery string) error {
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
	if before != nil {
		recoveryDir := filepath.Join(lockDirName, "sync-"+recovery)
		backup := filepath.Join(recoveryDir, name)
		info, statErr := parent.Lstat(recoveryDir)
		if statErr == nil {
			if !info.IsDir() {
				return ErrSharedChanged
			}
			// A retry must validate the displaced bytes even if the live
			// path already looks deleted. The journal may have stopped
			// between the rename and its verification.
			if _, err := parent.Lstat(backup); !errors.Is(err, fs.ErrNotExist) {
				return resumeSharedChange(parent, name, path, recoveryDir, scope, before, after, maxBytes)
			}
		} else if !errors.Is(statErr, fs.ErrNotExist) {
			return ErrSharedChanged
		}
	}
	if same(current, after) {
		return nil
	}
	if !same(current, before) || info != nil && info.Mode().Perm()&0o200 == 0 {
		return ErrSharedChanged
	}
	if before == nil {
		if err := createExclusive(parent, name, after, defaultNoteMode); err != nil {
			return ErrSharedChanged
		}
		return flushSharedDirectory(parent)
	}
	recoveryDir := filepath.Join(lockDirName, "sync-"+recovery)
	dir, err := openOrCreateSharedParent(parent, filepath.ToSlash(recoveryDir), true)
	if err != nil {
		return ErrSharedChanged
	}
	defer dir.Close()
	if info, err := dir.Stat("."); err != nil || !safeSyncRecoveryDirectory(dir, info) {
		return ErrSharedChanged
	}
	if err := flushSharedDirectory(parent); err != nil {
		return err
	}
	// Move the actual directory entry instead of unlinking it or replacing
	// it. An editor that saved just after our check leaves recoverable bytes.
	if err := replaceFile(parent, name, filepath.Join(recoveryDir, name)); err != nil {
		return ErrSharedChanged
	}
	return resumeSharedChange(parent, name, path, recoveryDir, scope, before, after, maxBytes)
}

func resumeSharedChange(parent *os.Root, name, path, recoveryDir string, scope SyncScope, before, after []byte, maxBytes int) error {
	dir, err := openSharedRoot(parent, filepath.ToSlash(recoveryDir))
	if err != nil {
		return ErrSharedChanged
	}
	defer dir.Close()
	dirInfo, err := dir.Stat(".")
	if err != nil || !safeSyncRecoveryDirectory(dir, dirInfo) {
		return ErrSharedChanged
	}
	if err := errors.Join(flushSharedDirectory(dir), flushSharedDirectory(parent)); err != nil {
		return err
	}
	saved, info, err := readSharedVersion(dir, name, path, scope, maxBytes)
	if err != nil || info == nil {
		return ErrSharedChanged
	}
	if !bytes.Equal(saved, before) || info.Mode().Perm()&0o200 == 0 {
		restoreDisplacedNote(parent, filepath.Join(recoveryDir, name), name)
		return ErrSharedChanged
	}
	current, _, err := readSharedVersion(parent, name, path, scope, maxBytes)
	if err != nil {
		return ErrSharedChanged
	}
	if current != nil {
		if after != nil && bytes.Equal(current, after) {
			return nil
		}
		return ErrSharedChanged
	}
	if after == nil {
		return nil
	}
	temp, err := writeTemp(parent, name, after, info.Mode().Perm())
	if err != nil {
		return err
	}
	defer parent.Remove(temp)
	if !sameSyncFilePermissions(dir, name, parent, temp) {
		restoreDisplacedNote(parent, filepath.Join(recoveryDir, name), name)
		return ErrSharedChanged
	}
	// Link publishes a fully written file and fails if an editor has
	// recreated the live path. There is no partial-write fallback here.
	if err := parent.Link(temp, name); err != nil {
		return ErrSharedChanged
	}
	return flushSharedDirectory(parent)
}

// The editor's live file wins if it has already recreated the path. When
// the filesystem cannot restore without clobbering, leave the backup intact.
func restoreDisplacedNote(parent *os.Root, backup, name string) {
	if parent.Link(backup, name) == nil && flushSharedDirectory(parent) == nil {
		_ = parent.Remove(backup)
	}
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
			mode := fs.FileMode(0o755)
			if strings.HasPrefix(rel, lockDirName+"/") {
				mode = 0o700
			}
			err = current.Mkdir(component, mode)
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

// LockSyncBinding prevents loss of the external checkpoint from looking like
// a new replica. It is held under WithSyncLock by the coordinator.
func (v *Vault) LockSyncBinding(replica string, bootstrap bool) error {
	if replica != "" && len(replica) != 64 || bootstrap && replica == "" {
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
	protectedInfo, err := protected.Stat(".")
	if err != nil || !safeSyncRecoveryDirectory(protected, protectedInfo) {
		return ErrSharedChanged
	}
	const name = "sync-binding"
	info, err := protected.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) && bootstrap {
		if err := createExclusive(protected, name, []byte(replica), 0o600); err != nil {
			return ErrSharedChanged
		}
		return flushSharedDirectory(protected)
	}
	if errors.Is(err, fs.ErrNotExist) && replica == "" {
		return nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() != 64 || replica == "" {
		return ErrSharedChanged
	}
	file, err := protected.Open(name)
	if err != nil {
		return ErrSharedChanged
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) || !singleSharedLink(file, opened) || !syncperm.Private(file) {
		return ErrSharedChanged
	}
	data, err := io.ReadAll(io.LimitReader(file, 65))
	if err != nil || string(data) != replica {
		return ErrSharedChanged
	}
	return nil
}

func safeSyncRecoveryDirectory(root *os.Root, info fs.FileInfo) bool {
	dir, err := root.Open(".")
	if err != nil {
		return false
	}
	defer dir.Close()
	actual, err := dir.Stat()
	return err == nil && os.SameFile(info, actual) && syncperm.Private(dir)
}

func sameSyncFilePermissions(original *os.Root, originalName string, replacement *os.Root, nextName string) bool {
	a, err := original.Open(originalName)
	if err != nil {
		return false
	}
	defer a.Close()
	b, err := replacement.Open(nextName)
	if err != nil {
		return false
	}
	defer b.Close()
	return syncperm.Same(a, b)
}
