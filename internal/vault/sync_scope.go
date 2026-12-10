package vault

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

// SyncScope is an explicit, vault-relative folder for shared Markdown. The
// zero value allows no paths. It does not open or change files.
type SyncScope struct {
	root string
}

func NewSyncScope(root string) (SyncScope, error) {
	if len(root) > maxReadOnlyEntryBytes || !portableSyncPath(root) {
		return SyncScope{}, errors.New("sync: --sync-shared-root must name an explicit, portable vault-relative folder")
	}
	return SyncScope{root: root}, nil
}

func (s SyncScope) Root() string { return s.root }

// AllowsMarkdown is the entry allowlist for local snapshots and remote trees.
// rel must be a vault-relative path and mode must describe the entry itself
// (not a followed symlink). Callers still have to validate tree-wide path
// collisions and use confined reads/writes without following links.
func (s SyncScope) AllowsMarkdown(rel string, mode fs.FileMode) bool {
	return s.root != "" && strings.HasPrefix(rel, s.root+"/") &&
		mode.IsRegular() && mode&0o111 == 0 && mode&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) == 0 &&
		strings.EqualFold(path.Ext(rel), ".md") && portableSyncPath(rel)
}

// AllowsDirectory accepts directory entries below or leading to the shared
// root. It never allows a directory with a different spelling of that root.
func (s SyncScope) AllowsDirectory(rel string) bool {
	return s.root != "" && portableSyncPath(rel) &&
		(rel == s.root || strings.HasPrefix(s.root, rel+"/") || strings.HasPrefix(rel, s.root+"/"))
}

// SyncPathKey is the cross-platform identity used to detect aliases in a
// validated portable sync tree. Its result must never be used to open a file.
func SyncPathKey(component string) string { return readOnlyKey(component) }

// ValidateSyncScope checks existing ancestors under the vault root and
// disallows overlap with read-only folders in either direction. A missing
// suffix is valid on a new replica. Snapshot/apply must recheck the filesystem
// under the write guard because nothing keeps the layout stable after startup.
func (v *Vault) ValidateSyncScope(scope SyncScope) error {
	if scope.root == "" {
		return errors.New("sync: an explicit shared root is required")
	}
	root, err := v.openRoot()
	if err != nil {
		return errors.New("sync: cannot open the vault to validate the shared root")
	}
	defer root.Close()

	parent := "."
	for _, seg := range strings.Split(scope.root, "/") {
		if err := checkSyncSpelling(root, parent, seg); err != nil {
			return err
		}
		parent = filepath.Join(parent, seg)
		info, err := root.Lstat(parent)
		if errors.Is(err, fs.ErrNotExist) {
			break
		}
		if err != nil || !info.IsDir() {
			return errors.New("sync: shared root must be a directory without symlink ancestors")
		}
	}

	sharedKeys := foldKeys(strings.Split(scope.root, "/"))
	for _, folder := range v.readOnly {
		if syncFolderOverlap(sharedKeys, folder.fold) {
			return errors.New("sync: shared root overlaps a read-only folder")
		}
		// The configured name may alias the shared folder, including when
		// the final read-only directory has yet to be created.
		resolved, err := resolveExisting(filepath.Join(v.root, filepath.FromSlash(folder.name)))
		if err != nil {
			return errors.New("sync: cannot resolve a configured read-only folder")
		}
		rel, err := v.rootRel(resolved)
		if err != nil {
			continue // a target outside the vault cannot overlap this scope
		}
		if rel == "." || syncFolderOverlap(sharedKeys, foldKeys(strings.Split(filepath.ToSlash(rel), "/"))) {
			return errors.New("sync: shared root overlaps a read-only folder")
		}
	}
	return nil
}

func syncFolderOverlap(a, b []string) bool {
	return hasKeyPrefix(a, b) || hasKeyPrefix(b, a)
}

// Refuse aliases even on a case-sensitive host, so replicas cannot disagree
// over what an explicitly configured component selects.
func checkSyncSpelling(root *os.Root, parent, segment string) error {
	dir, err := root.Open(parent)
	if err != nil {
		return errors.New("sync: cannot read a shared root ancestor")
	}
	defer dir.Close()
	key := readOnlyKey(segment)
	for {
		entries, err := dir.ReadDir(128)
		for _, entry := range entries {
			name := entry.Name()
			if name != segment && readOnlyKey(strings.TrimRight(stripHFSIgnorable(name), ". ")) == key {
				return errors.New("sync: shared root has a case, Unicode, or platform name alias")
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return errors.New("sync: cannot read a shared root ancestor")
		}
	}
}

func portableSyncPath(rel string) bool {
	if len(rel) > 4096 || !utf8.ValidString(rel) {
		return false
	}
	for _, part := range strings.Split(rel, "/") {
		if part == "" || len(part) > 255 || part[0] == '.' || strings.HasSuffix(part, ".") ||
			strings.TrimSpace(part) != part || strings.ContainsAny(part, "<>:\"\\|?*") ||
			strings.ContainsFunc(part, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) ||
			syncReservedName(part) {
			return false
		}
	}
	return true
}

func syncReservedName(part string) bool {
	stem, _, _ := strings.Cut(part, ".")
	stem = strings.ToUpper(strings.TrimRight(stem, " "))
	switch stem {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9", "COM¹", "COM²", "COM³",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9", "LPT¹", "LPT²", "LPT³":
		return true
	}
	// An NTFS short name can address a different entry from its literal
	// spelling on another replica.
	if i := strings.LastIndexByte(stem, '~'); i >= 0 {
		return stem[i+1:] != "" && strings.Trim(stem[i+1:], "0123456789") == ""
	}
	return false
}

// SetContextSyncScope labels shared notes in session context. A replica may
// be offline or another instance may have advanced its conflict journal.
func (v *Vault) SetContextSyncScope(scope SyncScope) {
	v.contextSyncScope.Store(&scope)
}
