package vault

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// errDirChanged is returned when a folder was replaced between the checks
// and the write; nothing is left written.
var errDirChanged = errors.New("a folder changed while the write was being prepared; retry")

// postWriteHook, when set by a test, runs after a write and before the
// recheck that follows it, with the vault-relative path written.
var postWriteHook func(rel string)

// maxRollbackBytes bounds the previous content kept to undo a write that a
// post-write check refuses.
const maxRollbackBytes = 32 << 20

// pinnedDir is the parent folder of a write, opened as an os.Root so the
// write goes to the folder that was checked, not to whatever the path leads
// to a moment later. Without read-only folders there is nothing to protect
// and root is the vault root itself, base the full root-relative name.
//
// Residual risk (see SECURITY.md): a local actor with write access to the
// vault who moves a folder INTO a read-only folder after the open still
// lands the bytes there; the post-write recheck detects it when the path no
// longer leads to the pinned folder or leads into a read-only one, and rolls
// the write back.
type pinnedDir struct {
	v     *Vault
	root  *os.Root
	own   bool   // root was opened here and is closed by Close
	dir   string // root-relative folder, OS separators
	base  string // the written name inside the folder
	note  string // vault-relative "/" path, for messages
	guard bool   // read-only folders are set: verify and roll back
}

// Close releases the folder.
func (p *pinnedDir) Close() {
	if p.own {
		_ = p.root.Close()
	}
}

// pinParent opens the folder that holds rel (a root-relative name, OS
// separators) through r and refuses it when it is, or lies inside, a
// read-only folder: its identity (Stat(".") on the opened folder) is compared
// with the read-only folders' and the path it resolves to is checked with m
// (identity of every existing ancestor, and folded names). The folder must
// exist. The caller closes the result.
func (v *Vault) pinParent(r *os.Root, rel string) (*pinnedDir, error) {
	p := &pinnedDir{v: v, root: r, dir: filepath.Dir(rel), base: rel, note: filepath.ToSlash(rel)}
	if len(v.readOnly) == 0 {
		return p, nil
	}
	pr, err := r.OpenRoot(p.dir)
	if err != nil {
		return nil, err
	}
	p.root, p.own, p.base, p.guard = pr, true, filepath.Base(rel), true
	if err := v.verifyPinned(p, v.NewReadOnlyMatcher()); err != nil {
		p.Close()
		return nil, err
	}
	return p, nil
}

// verifyPinned checks that the opened folder is outside every read-only
// folder, and that the path the folder is reached by still leads to it.
func (v *Vault) verifyPinned(p *pinnedDir, m *ReadOnlyMatcher) error {
	pfi, err := p.root.Stat(".")
	if err != nil {
		return err
	}
	if folder := m.identity(pfi); folder != "" {
		return errReadOnly(p.note, folder)
	}
	resolved, err := filepath.EvalSymlinks(filepath.Join(v.root, p.dir))
	if err != nil {
		return errDirChanged
	}
	rfi, err := os.Stat(resolved)
	if err != nil || !os.SameFile(pfi, rfi) {
		return errDirChanged
	}
	rr, err := v.rootRel(resolved)
	if err != nil {
		return err
	}
	if folder := m.Folder(filepath.ToSlash(rr)); folder != "" {
		return errReadOnly(p.note, folder)
	}
	return nil
}

// recheck is the detective control run after a write: a fresh matcher
// (the read-only folders' identities are read again) against the pinned
// folder. A non-nil result means the write must be rolled back.
func (p *pinnedDir) recheck() error {
	if !p.guard {
		return nil
	}
	if postWriteHook != nil {
		postWriteHook(p.note)
	}
	return p.v.verifyPinned(p, p.v.NewReadOnlyMatcher())
}

// chainOutside checks, before anything is created, that the existing part of
// dir (root-relative) does not lead into a read-only folder: every prefix is
// stat'ed through r (symlinks inside the vault followed) and compared by
// identity. It narrows the window for MkdirAll, which cannot be pinned.
func (v *Vault) chainOutside(r *os.Root, dir, note string) error {
	if len(v.readOnly) == 0 || dir == "." {
		return nil
	}
	m := v.NewReadOnlyMatcher()
	prefix := ""
	for _, seg := range splitSlash(filepath.ToSlash(dir)) {
		if prefix != "" {
			prefix += "/"
		}
		prefix += seg
		fi, err := r.Stat(filepath.FromSlash(prefix))
		if err != nil {
			return nil // the rest does not exist yet
		}
		if folder := m.identity(fi); folder != "" {
			return errReadOnly(note, folder)
		}
	}
	return nil
}

func splitSlash(s string) []string {
	var out []string
	start := 0
	for i := 0; i <= len(s); i++ {
		if i == len(s) || s[i] == '/' {
			if i > start {
				out = append(out, s[start:i])
			}
			start = i + 1
		}
	}
	return out
}

// prevContent reads the file the write is about to replace, for rollback.
// existed reports whether there was one; ok is false when it could not be
// kept (too big or unreadable), in which case rollback can only report.
func (p *pinnedDir) prevContent() (data []byte, existed, ok bool) {
	if !p.guard {
		return nil, false, true
	}
	fi, err := p.root.Stat(p.base)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, true
	}
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > maxRollbackBytes {
		return nil, false, false
	}
	b, err := p.root.ReadFile(p.base)
	if err != nil {
		return nil, false, false
	}
	return b, true, true
}

// refused wraps the recheck failure with whether the rollback worked.
func refused(cause, rollbackErr error) error {
	if rollbackErr != nil {
		return fmt.Errorf("%w (the write could not be rolled back)", cause)
	}
	return cause
}

// rollbackWrite undoes a write of p.base: the previous content comes back,
// or the new file is removed when there was none.
func (p *pinnedDir) rollbackWrite(prev []byte, existed, ok bool) error {
	if !ok {
		return errors.New("previous content not kept")
	}
	if !existed {
		return removeFile(p.root, p.base)
	}
	return writeFileAtomic(p.root, p.base, prev)
}

// pinError maps a pinParent failure: a read-only or changed-folder refusal
// is returned as is, anything else goes through fsError.
func (v *Vault) pinError(op, arg string, err error) error {
	var pv *PathViolation
	if errors.As(err, &pv) || errors.Is(err, errDirChanged) {
		return err
	}
	return v.fsError(op, arg, err)
}
