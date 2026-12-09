package vault

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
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
	recoveryDir := filepath.Join(lockDirName, "sync-"+recovery)
	backup := filepath.Join(recoveryDir, name)
	stage := filepath.Join(recoveryDir, sharedStageName(name))
	if _, err := parent.Lstat(recoveryDir); err == nil {
		dir, err := openPrivateSyncDirectory(parent, recoveryDir, false)
		if err != nil {
			return err
		}
		defer dir.Close()
		// Only the names reserved by this journal may be unlinked on
		// recovery, and only while they still name the live inode.
		for _, hidden := range []string{stage, backup} {
			if err := finishSharedLink(parent, name, hidden, dir); err != nil {
				return err
			}
		}
		if before != nil {
			if _, err := parent.Lstat(backup); !errors.Is(err, fs.ErrNotExist) {
				return resumeSharedChange(parent, dir, name, path, backup, stage, scope, before, after, maxBytes)
			}
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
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
	dir, err := openPrivateSyncDirectory(parent, recoveryDir, true)
	if err != nil {
		return err
	}
	defer dir.Close()
	if before == nil {
		err := installSharedNote(parent, dir, name, stage, after, defaultNoteMode, "")
		_ = dir.Close()
		if err == nil && parent.Remove(recoveryDir) == nil {
			err = flushSharedDirectory(parent)
		}
		return err
	}
	// Move the actual directory entry instead of unlinking it or replacing
	// it. An editor that saved just after our check leaves recoverable bytes.
	if err := replaceFile(parent, name, backup); err != nil {
		return ErrSharedChanged
	}
	return resumeSharedChange(parent, dir, name, path, backup, stage, scope, before, after, maxBytes)
}

func sharedStageName(name string) string {
	return fmt.Sprintf(".next-%x", sha256.Sum256([]byte(name)))
}

func openPrivateSyncDirectory(parent *os.Root, rel string, create bool) (*os.Root, error) {
	dir, err := openOrCreateSharedParent(parent, filepath.ToSlash(rel), create)
	if err != nil {
		return nil, ErrSharedChanged
	}
	if info, err := dir.Stat("."); err != nil || !safeSyncRecoveryDirectory(dir, info) {
		dir.Close()
		return nil, ErrSharedChanged
	}
	return dir, nil
}

func resumeSharedChange(parent, dir *os.Root, name, path, backup, stage string, scope SyncScope, before, after []byte, maxBytes int) error {
	if err := errors.Join(flushSharedDirectory(dir), flushSharedDirectory(parent)); err != nil {
		return err
	}
	saved, info, err := readSharedVersion(dir, name, path, scope, maxBytes)
	if err != nil || info == nil {
		return ErrSharedChanged
	}
	if !bytes.Equal(saved, before) || info.Mode().Perm()&0o200 == 0 {
		if err := restoreDisplacedNote(parent, dir, backup, name); err != nil {
			return err
		}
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
	err = installSharedNote(parent, dir, name, stage, after, info.Mode().Perm(), name)
	if errors.Is(err, errSharedStagePermissions) {
		if err := restoreDisplacedNote(parent, dir, backup, name); err != nil {
			return err
		}
		return ErrSharedChanged
	}
	return err
}

var errSharedStagePermissions = errors.New("sync: cannot preserve staging permissions")

func installSharedNote(parent, dir *os.Root, name, stage string, data []byte, mode fs.FileMode, original string) error {
	stagedName := filepath.Base(stage)
	// A prior attempt may have stopped while populating the stage. The
	// directory is private and this name belongs to the current journal.
	if err := dir.Remove(stagedName); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := writeSharedStage(dir, stagedName, data, mode, original); err != nil {
		if original == "" && errors.Is(err, errSharedStagePermissions) {
			return ErrSharedChanged
		}
		return err
	}
	if err := flushSharedDirectory(dir); err != nil {
		return err
	}
	if err := parent.Link(stage, name); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return ErrSharedChanged
		}
		return err
	}
	return finishSharedLink(parent, name, stage, dir)
}

func writeSharedStage(dir *os.Root, stage string, data []byte, mode fs.FileMode, original string) error {
	file, err := dir.OpenFile(stage, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer file.Close()
	// On Windows the mode does not protect an inherited ACL. Verify that
	// the empty file is private before giving it any content.
	if !syncperm.Private(file) || dir.Chmod(stage, mode) != nil ||
		original != "" && !sameSyncFilePermissions(dir, original, dir, stage) {
		return errSharedStagePermissions
	}
	if _, err := file.Write(data); err != nil {
		return err
	}
	return file.Sync()
}

// The editor's live file wins if it has already recreated the path. When
// the filesystem cannot restore without clobbering, leave the backup intact.
func restoreDisplacedNote(parent, dir *os.Root, backup, name string) error {
	if err := parent.Link(backup, name); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return nil
		}
		return err
	}
	return finishSharedLink(parent, name, backup, dir)
}

// finishSharedLink handles the crash window between creating the live name
// and unlinking a journal-owned name. Flush the live entry first so it can
// survive loss of the staging entry. Never unlink unknown hard links.
func finishSharedLink(parent *os.Root, name, hidden string, dir *os.Root) error {
	live, err := parent.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	saved, err := dir.Lstat(filepath.Base(hidden))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !live.Mode().IsRegular() || !saved.Mode().IsRegular() || !os.SameFile(live, saved) {
		return nil
	}
	file, err := dir.Open(filepath.Base(hidden))
	if err != nil {
		return err
	}
	actual, err := file.Stat()
	valid := err == nil && os.SameFile(saved, actual) && sharedLinkCount(file, actual, 2)
	if err := file.Close(); err != nil {
		return err
	}
	if !valid {
		return ErrSharedChanged
	}
	if err := flushSharedDirectory(parent); err != nil {
		return err
	}
	if err := dir.Remove(filepath.Base(hidden)); err != nil {
		return err
	}
	return flushSharedDirectory(dir)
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
	if bootstrap {
		const stage = ".sync-binding-next"
		if err := finishSharedLink(protected, name, stage, protected); err != nil {
			return err
		}
		if errors.Is(err, fs.ErrNotExist) {
			return installSharedNote(protected, protected, name, stage, []byte(replica), 0o600, "")
		}
		info, err = protected.Lstat(name)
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
