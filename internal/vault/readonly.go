package vault

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
	"github.com/nemesis312/obsidian-mcp/v2/internal/memory"
)

// Option configures a Vault in New.
type Option func(*Vault)

// MaxReadOnlyFolders is the most read-only folders one vault takes. It is
// index.MaxExcludeFolders on purpose: the tools that hide read-only folders
// from a listing pass every one of them as Filter.ExcludeFolders, so a
// larger setting would make those listings fail for good.
const MaxReadOnlyFolders = index.MaxExcludeFolders

// maxReadOnlyEntryBytes bounds one read-only setting entry.
const maxReadOnlyEntryBytes = 512

// roFolder is one read-only folder as normalized at startup: name is its
// vault-relative "/" spelling (what messages show), fold its segments
// through readOnlyKey (what the lexical comparison uses).
type roFolder struct {
	name string
	fold []string
}

// WithReadOnlyFolders makes the folders read-only: no write method changes
// a note inside one. Several options add up. The whole list goes through
// NormalizeReadOnly in New; an invalid entry makes New fail instead of
// being dropped, because a protection that silently falls away is worse
// than none.
func WithReadOnlyFolders(folders []string) Option {
	return func(v *Vault) { v.roEntries = append(v.roEntries, folders...) }
}

// NormalizeMemoryRoot normalizes a configured memory root with
// memory.NormalizeRoot: an empty root is memory.DefaultRoot. A root that was
// given but names no folder (".", "./", " . / . ") is an error, not the
// default: it would be the vault root.
func NormalizeMemoryRoot(root string) (string, error) {
	if strings.TrimSpace(root) != "" {
		named := false
		for _, seg := range strings.FieldsFunc(root, func(r rune) bool { return r == '/' || r == '\\' }) {
			if t := strings.TrimSpace(seg); t != "" && t != "." {
				named = true
			}
		}
		if !named {
			return "", fmt.Errorf("memory root %q is the vault root; name a folder", errText(root))
		}
	}
	return memory.NormalizeRoot(root)
}

// checkMemoryRootIdentity refuses a memory root that is, or leads into, a
// read-only folder, and a read-only folder that is, or leads into, the
// memory root, by what the file system says: the matcher compares each
// existing ancestor of the root by identity with every read-only folder, and
// the symlink-resolved vault-relative paths of both are compared by whole
// segments. The names alone were checked by NormalizeReadOnly.
func (v *Vault) checkMemoryRootIdentity() error {
	if len(v.readOnly) == 0 {
		return nil
	}
	if folder := v.NewReadOnlyMatcher().Folder(v.memRoot); folder != "" {
		return fmt.Errorf("read-only folder %q contains the memory root %q; change either --readonly-folders or --memory-root", errText(folder), errText(v.memRoot))
	}
	mem := foldKeys(strings.Split(v.resolvedRel(v.memRoot), "/"))
	for _, f := range v.readOnly {
		ro := foldKeys(strings.Split(v.resolvedRel(f.name), "/"))
		if hasKeyPrefix(ro, mem) || hasKeyPrefix(mem, ro) {
			return fmt.Errorf("read-only folder %q contains or is inside the memory root %q (through a symlink); change either --readonly-folders or --memory-root", errText(f.name), errText(v.memRoot))
		}
	}
	return nil
}

// resolvedRel is the vault-relative "/" path rel leads to after symlinks, or
// rel itself when it does not exist or leads outside the vault.
func (v *Vault) resolvedRel(rel string) string {
	resolved, err := filepath.EvalSymlinks(filepath.Join(v.root, filepath.FromSlash(rel)))
	if err != nil {
		return rel
	}
	r, err := v.rootRel(resolved)
	if err != nil {
		return rel
	}
	if out := cleanRel(filepath.ToSlash(r)); out != "" {
		return out
	}
	return rel
}

// MaxSkippedReadOnly is the most read-only notes a move or a tag rename
// lists as skipped; the exact count is reported beside the list.
const MaxSkippedReadOnly = 100

// readOnlyKey is the key read-only folder names are compared under. It is
// deliberately stronger than readOnlyKey (which links use): file systems
// fold more than ToLower+NFC does (APFS and NTFS equate "ſources" with
// "sources", "straße" with "STRASSE", "ﬀ" with "ff", "ς" with "σ"), so the
// key is NFC(ToLower(ToUpper(fold(NFD(s))))), full Unicode case folding
// first. It over-matches on a case-sensitive file system, which is the safe
// side. The identity comparison (ReadOnlyMatcher) is the primary check; this
// key covers folders that do not exist yet and the lexical pre-check.
func readOnlyKey(s string) string {
	f := cases.Fold().String(norm.NFD.String(s))
	return norm.NFC.String(strings.ToLower(strings.ToUpper(f)))
}

// foldKeys is segKeys of the segments with the code points HFS+ ignores
// removed: the form a configured read-only folder is stored and compared in.
func foldKeys(segs []string) []string {
	stripped := make([]string, len(segs))
	for i, s := range segs {
		stripped[i] = stripHFSIgnorable(s)
	}
	return segKeys(stripped)
}

func segKeys(segs []string) []string {
	keys := make([]string, len(segs))
	for i, s := range segs {
		keys[i] = readOnlyKey(s)
	}
	return keys
}

// driveLike reports a "C:..." start, an absolute or drive-relative path on
// Windows, refused on every OS so one setting means the same everywhere.
func driveLike(s string) bool {
	if len(s) < 2 || s[1] != ':' {
		return false
	}
	c := s[0] | 0x20
	return c >= 'a' && c <= 'z'
}

// folderSegments normalizes one vault-relative folder setting to its
// segments: "\" becomes "/", "." and empty segments are dropped, and a
// trailing slash is irrelevant. The error text never echoes an absolute
// entry.
func folderSegments(what, entry string) ([]string, error) {
	if len(entry) > maxReadOnlyEntryBytes {
		return nil, fmt.Errorf("%s: an entry is longer than %d bytes", what, maxReadOnlyEntryBytes)
	}
	if strings.IndexByte(entry, 0) >= 0 {
		return nil, fmt.Errorf("%s: invalid entry (NUL byte)", what)
	}
	s := strings.ReplaceAll(strings.TrimSpace(entry), `\`, "/")
	if s == "" {
		return nil, fmt.Errorf("%s: empty entry", what)
	}
	if strings.HasPrefix(s, "/") || driveLike(s) || filepath.VolumeName(s) != "" {
		return nil, fmt.Errorf("%s: an absolute path is not allowed, give a path relative to the vault", what)
	}
	var segs []string
	for _, seg := range strings.Split(s, "/") {
		switch seg {
		case "", ".":
		case "..":
			return nil, fmt.Errorf("%s %q: %q is not allowed", what, entry, "..")
		default:
			// What Windows reads as another name, refused on every OS so
			// one setting means the same everywhere (hasWindowsUnsafeSegment).
			if strings.ContainsRune(seg, ':') || strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, " ") {
				return nil, fmt.Errorf("%s %q: a folder name must not contain ':' or end in '.' or a space", what, errText(entry))
			}
			segs = append(segs, seg)
		}
	}
	if len(segs) == 0 {
		return nil, fmt.Errorf("%s %q: that is the vault root, which cannot be read-only; name a folder", what, entry)
	}
	joined := strings.Join(segs, string(filepath.Separator))
	if hasProtectedSegment(joined) || hasProtectedShortSegment(joined) {
		return nil, fmt.Errorf("%s %q: the folder is protected already (.git, .obsidian and .obsidian-mcp)", what, entry)
	}
	return segs, nil
}

func hasKeyPrefix(keys, prefix []string) bool {
	if len(prefix) > len(keys) {
		return false
	}
	for i, p := range prefix {
		if keys[i] != p {
			return false
		}
	}
	return true
}

// NormalizeReadOnly validates and normalizes the read-only folder setting
// (see the plan, "Read-only folders"). memoryRoot is the vault-relative
// memory root, or "" when none is configured. It returns the folders as
// vault-relative "/" paths with duplicates (same segments under
// readOnlyKey) collapsed, first spelling kept.
//
// An absolute entry, an entry with "..", the vault root, a protected folder
// or a folder that contains the memory root or lies inside it is an error.
// The warnings result is for conditions found without touching the file
// system and is empty today: a folder that does not exist yet is reported
// by Vault.ReadOnlyWarnings, which has a vault to look at.
func NormalizeReadOnly(folders []string, memoryRoot string) (clean []string, warnings []string, err error) {
	var mem []string
	if strings.TrimSpace(memoryRoot) != "" {
		segs, err := folderSegments("memory root", memoryRoot)
		if err != nil {
			return nil, nil, err
		}
		mem = foldKeys(segs)
	}
	if len(folders) > MaxReadOnlyFolders {
		return nil, nil, fmt.Errorf("read-only folders: %d entries given; the maximum is %d", len(folders), MaxReadOnlyFolders)
	}
	clean = []string{}
	seen := map[string]bool{}
	for _, entry := range folders {
		segs, err := folderSegments("read-only folder", entry)
		if err != nil {
			return nil, nil, err
		}
		keys := foldKeys(segs)
		if mem != nil && (hasKeyPrefix(keys, mem) || hasKeyPrefix(mem, keys)) {
			return nil, nil, fmt.Errorf("read-only folder %q contains or is inside the memory root %q; change either --readonly-folders or --memory-root", errText(entry), errText(memoryRoot))
		}
		id := strings.Join(keys, "/")
		if seen[id] {
			continue
		}
		seen[id] = true
		clean = append(clean, strings.Join(segs, "/"))
	}
	return clean, nil, nil
}

// ReadOnlyFolders returns the read-only folders as vault-relative "/" paths,
// as normalized.
func (v *Vault) ReadOnlyFolders() []string {
	out := make([]string, len(v.readOnly))
	for i, f := range v.readOnly {
		out[i] = f.name
	}
	return out
}

// ReadOnlyWarnings lists the read-only folders that are not (yet) a folder:
// missing (protected once it exists), a dangling symlink or a regular file
// (protected by name only; nothing there can hold notes).
func (v *Vault) ReadOnlyWarnings() []string {
	var out []string
	for _, f := range v.readOnly {
		p := filepath.Join(v.root, filepath.FromSlash(f.name))
		lfi, err := os.Lstat(p)
		if errors.Is(err, os.ErrNotExist) {
			out = append(out, fmt.Sprintf("read-only folder %q does not exist yet; it is protected once it exists", errText(f.name)))
			continue
		}
		if err != nil {
			continue
		}
		fi, err := os.Stat(p)
		switch {
		case errors.Is(err, os.ErrNotExist) && lfi.Mode()&os.ModeSymlink != 0:
			out = append(out, fmt.Sprintf("read-only folder %q is a symlink that leads nowhere; it is protected by name only until its target exists", errText(f.name)))
		case err == nil && !fi.IsDir():
			out = append(out, fmt.Sprintf("read-only folder %q is a file, not a folder; it is protected by name only", errText(f.name)))
		}
	}
	return out
}

// cleanRel returns rel as a cleaned vault-relative "/" path, or "" for the
// vault root.
func cleanRel(rel string) string {
	c := path.Clean(strings.ReplaceAll(rel, `\`, "/"))
	if c == "." {
		return ""
	}
	return strings.TrimPrefix(c, "/")
}

// ReadOnlyMatcher answers "is this vault-relative path inside a read-only
// folder" by file system identity first and by folded name second. It is a
// snapshot: it stats every read-only folder once, when made, and remembers
// what it learns about each directory, so a listing that asks about
// thousands of notes costs one stat per distinct directory. Make a new one
// per operation (or per write guard hold); it is not safe for concurrent
// use.
//
//   - Identity (primary): each existing read-only folder's os.FileInfo is
//     kept, and every existing ancestor directory of the path (symlinks
//     followed) is compared with os.SameFile. That is what the file system
//     itself calls the same folder: APFS and NTFS folding, Unicode
//     normalization, Windows 8.3 names, a symlink or junction to the folder.
//   - Name (fallback): readOnlyKey on whole segments, for folders that do
//     not exist yet and as the lexical pre-check.
type ReadOnlyMatcher struct {
	v    *Vault
	ids  []roIdent
	memo map[string]string // vault-relative dir -> the folder it is, or ""
}

type roIdent struct {
	folder *roFolder
	fi     os.FileInfo // nil when the folder does not exist
}

// NewReadOnlyMatcher snapshots the read-only folders now.
func (v *Vault) NewReadOnlyMatcher() *ReadOnlyMatcher {
	m := &ReadOnlyMatcher{v: v, memo: map[string]string{}}
	for i := range v.readOnly {
		f := &v.readOnly[i]
		fi, err := os.Stat(filepath.Join(v.root, filepath.FromSlash(f.name)))
		if err != nil {
			fi = nil
		}
		m.ids = append(m.ids, roIdent{folder: f, fi: fi})
	}
	return m
}

// Folder returns the read-only folder (as set) that contains the
// vault-relative path rel, or "" when none does.
func (m *ReadOnlyMatcher) Folder(rel string) string {
	rel = cleanRel(rel)
	if rel == "" || len(m.ids) == 0 {
		return ""
	}
	segs := strings.Split(rel, "/")
	// A path is read-only when it, or the same path with the code points
	// HFS+ ignores removed, is under a folder by name. The second form only
	// widens the refusal; folders are stored in that stripped form.
	keys, strippedKeys := segKeys(segs), foldKeys(segs)
	for _, id := range m.ids {
		if hasKeyPrefix(keys, id.folder.fold) || hasKeyPrefix(strippedKeys, id.folder.fold) {
			return id.folder.name
		}
	}
	prefix := ""
	for _, seg := range segs {
		if seg == ".." {
			return ""
		}
		if prefix != "" {
			prefix += "/"
		}
		prefix += seg
		if hit, ok := m.memo[prefix]; ok {
			if hit != "" {
				return hit
			}
			continue
		}
		fi, err := os.Stat(filepath.Join(m.v.root, filepath.FromSlash(prefix)))
		if err != nil {
			return "" // nothing deeper exists either
		}
		hit := m.identity(fi)
		m.memo[prefix] = hit
		if hit != "" {
			return hit
		}
	}
	return ""
}

// identity returns the read-only folder fi is, or "".
func (m *ReadOnlyMatcher) identity(fi os.FileInfo) string {
	for _, id := range m.ids {
		if id.fi != nil && os.SameFile(id.fi, fi) {
			return id.folder.name
		}
	}
	return ""
}

// IsReadOnly reports whether rel is inside a read-only folder.
func (m *ReadOnlyMatcher) IsReadOnly(rel string) bool { return m.Folder(rel) != "" }

// IsReadOnly reports whether the vault-relative path rel is inside a
// read-only folder: by file system identity of its existing ancestors, and
// by whole segments under readOnlyKey ("raw" protects "raw/a.md", "Raw/a.md"
// and, on a case-insensitive or Unicode-folding file system, whatever
// spelling reaches the same folder; never "raw2/a.md" or "a/raw/a.md"). For
// many paths, make one NewReadOnlyMatcher.
func (v *Vault) IsReadOnly(rel string) bool {
	if len(v.readOnly) == 0 {
		return false
	}
	return v.NewReadOnlyMatcher().IsReadOnly(rel)
}

// errReadOnly refuses a write to rel inside folder. It names the cleaned
// vault-relative path and the setting, never an absolute path.
func errReadOnly(rel, folder string) *PathViolation {
	return &PathViolation{CodePathReadOnly, fmt.Sprintf(`%q is inside read-only folder %q. Write outside it, or change --readonly-folders.`, errText(rel), errText(folder))}
}

// checkWritable is the choke point every write passes: it returns nil, or a
// *PathViolation with CodePathReadOnly when the vault-relative path rel, or
// the path it resolves to through symlinks, is inside a read-only folder. It
// is cheap when no folder is set.
func (v *Vault) checkWritable(rel string) error {
	if len(v.readOnly) == 0 {
		return nil
	}
	return v.checkWritableWith(v.NewReadOnlyMatcher(), rel)
}

// checkWritableWith is checkWritable with the matcher the caller made for
// this guard hold.
func (v *Vault) checkWritableWith(m *ReadOnlyMatcher, rel string) error {
	if len(v.readOnly) == 0 {
		return nil
	}
	lex := cleanRel(rel)
	if folder := m.Folder(lex); folder != "" {
		return errReadOnly(lex, folder)
	}
	resolved, err := v.security.ValidatePath(filepath.FromSlash(lex))
	if err != nil {
		return err
	}
	return v.checkWritableResolvedWith(m, lex, resolved)
}

// checkWritableResolved is checkWritable for a caller that holds the
// absolute path ValidatePath returned for lex, so the path checked is the
// one written, with no second resolution in between.
func (v *Vault) checkWritableResolved(lex, safeAbs string) error {
	if len(v.readOnly) == 0 {
		return nil
	}
	return v.checkWritableResolvedWith(v.NewReadOnlyMatcher(), lex, safeAbs)
}

// checkWritableResolvedWith is checkWritableResolved with the caller's
// matcher.
func (v *Vault) checkWritableResolvedWith(m *ReadOnlyMatcher, lex, safeAbs string) error {
	if len(v.readOnly) == 0 {
		return nil
	}
	lex = cleanRel(lex)
	if folder := m.Folder(lex); folder != "" {
		return errReadOnly(lex, folder)
	}
	rel, err := v.rootRel(safeAbs)
	if err != nil {
		return err
	}
	if folder := m.Folder(filepath.ToSlash(rel)); folder != "" {
		return errReadOnly(lex, folder)
	}
	return nil
}
