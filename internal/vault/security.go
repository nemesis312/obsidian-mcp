package vault

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// protectedSegments are directory/file names that are never reachable, at any depth.
var protectedSegments = []string{".git", ".obsidian", ".obsidian-mcp"}

type SecurityLayer struct {
	root    string // absolute vault root with symlinks resolved
	rawRoot string // cleaned root as given (may be a symlink alias of root)
}

// NewSecurityLayer builds a layer for root. The root is resolved with
// filepath.EvalSymlinks when possible so containment checks compare like with like.
func NewSecurityLayer(root string) *SecurityLayer {
	raw := filepath.Clean(root)
	resolved := raw
	if r, err := filepath.EvalSymlinks(raw); err == nil {
		resolved = r
	}
	return &SecurityLayer{root: resolved, rawRoot: raw}
}

// ValidatePath ensures target path is within the vault (after resolving symlinks)
// and does not touch a protected segment (.git, .obsidian, .obsidian-mcp).
// Returns the resolved absolute path if valid, error otherwise.
func (s *SecurityLayer) ValidatePath(targetPath string) (string, error) {
	// 0. A volume name without an absolute path ("Z:x.md", Windows drive-relative)
	// is neither inside the vault nor safely joinable: reject before any join or FS call.
	if filepath.VolumeName(targetPath) != "" && !filepath.IsAbs(targetPath) {
		return "", errOutside
	}

	// 1. Convert to absolute, cleaned path
	var absPath string
	if filepath.IsAbs(targetPath) {
		absPath = filepath.Clean(targetPath)
	} else {
		absPath = filepath.Clean(filepath.Join(s.root, targetPath))
	}

	// 2. Lexical containment BEFORE any filesystem call, so paths outside the
	// vault (UNC shares, other volumes, "..") are never stat'ed or resolved.
	lexRel, ok := s.lexicalRel(absPath)
	if !ok {
		return "", errOutside
	}
	// 2b. Windows name forms that alias another name (trailing "." or space,
	// "::$INDEX_ALLOCATION" streams, 8.3 short names) are refused before any
	// filesystem call, so they can never reach a protected folder. The 8.3
	// alias of a protected folder is refused on every OS: a vault synced to
	// Windows must not hold one.
	if hasProtectedShortSegment(lexRel) || checkWindowsNames && hasWindowsUnsafeSegment(lexRel) {
		return "", errWindowsName
	}

	// 3. Resolve symlinks (deepest existing ancestor for paths that don't exist
	// yet) and re-check containment against the resolved root.
	resolved, err := resolveExisting(absPath)
	if err != nil {
		return "", errInvalid
	}
	relPath, err := filepath.Rel(s.root, resolved)
	if err != nil || !relInside(relPath) {
		return "", errOutside
	}

	// 4. Reject protected segments, on both the lexical and the resolved path
	// (so a symlink pointing into .obsidian is caught too).
	if lex, err := filepath.Rel(s.root, absPath); err == nil && hasProtectedSegment(lex) {
		return "", errProtected
	}
	if hasProtectedSegment(relPath) {
		return "", errProtected
	}

	return resolved, nil
}

// Codes of a PathViolation, for callers that branch on the kind of refusal.
const (
	CodePathOutside   = "path_outside_vault"
	CodePathInvalid   = "path_invalid"
	CodePathName      = "path_name_not_allowed"
	CodePathProtected = "path_protected"
	CodePathNotNote   = "path_not_markdown"
	CodePathReadOnly  = "path_read_only"
)

// PathViolation is a refusal of a path by the security layer. Its text is
// plain: it names no path (neither the caller's nor the vault's), so it is
// safe to show as it is. Code says which rule refused; match it with
// errors.As, or compare the value with errors.Is.
type PathViolation struct {
	Code string
	Msg  string
}

func (e *PathViolation) Error() string { return e.Msg }

var (
	errOutside = &PathViolation{CodePathOutside, "path is outside the vault"}
	errInvalid = &PathViolation{CodePathInvalid, "invalid path"}
	// errWindowsName rejects a segment Windows would read as another name.
	errWindowsName = &PathViolation{CodePathName, `name not allowed (a ':', a trailing '.' or space, or an 8.3 short name of a protected folder like "OBSIDI~1")`}
	// errProtected rejects a path that goes through a protected folder.
	errProtected = &PathViolation{CodePathProtected, "the path is in a protected folder (.git, .obsidian or .obsidian-mcp), which cannot be read or written"}
	// errNotMarkdown rejects a note that is a link to another kind of file.
	errNotMarkdown = &PathViolation{CodePathNotNote, "note resolves to a non-markdown file"}
)

// checkWindowsNames enables hasWindowsUnsafeSegment in ValidatePath.
var checkWindowsNames = runtime.GOOS == "windows"

func relInside(rel string) bool {
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// lexicalRel returns abs relative to the root (resolved or as given) when
// it lies under it, using string operations only. UNC paths and other
// volumes are rejected.
func (s *SecurityLayer) lexicalRel(abs string) (string, bool) {
	if strings.HasPrefix(abs, `\\`) || strings.HasPrefix(abs, "//") {
		return "", false // UNC / device paths; never touch them
	}
	for _, root := range []string{s.root, s.rawRoot} {
		if !strings.EqualFold(filepath.VolumeName(abs), filepath.VolumeName(root)) {
			continue
		}
		if rel, err := filepath.Rel(root, abs); err == nil && relInside(rel) {
			return rel, true
		}
	}
	return "", false
}

// hasProtectedSegment reports whether a segment of rel names a protected
// folder, ignoring case and any trailing dots and spaces (which Windows
// strips, so ".git." is ".git" there) and the code points HFS+ ignores
// (stripHFSIgnorable). It does so on every OS. The folding only widens what
// is refused.
func hasProtectedSegment(rel string) bool {
	for _, seg := range strings.Split(rel, string(filepath.Separator)) {
		// Trimming (after the HFS strip) is enough: a protected name has no
		// trailing dot or space, so every other spelling that matches does
		// so after it too. The key folds like a file system does, where
		// strings.EqualFold does not ("\u0131" is "I" on NTFS).
		key := readOnlyKey(strings.TrimRight(stripHFSIgnorable(seg), ". "))
		for _, p := range protectedKeys {
			if key == p {
				return true
			}
		}
	}
	return false
}

// protectedKeys are protectedSegments under readOnlyKey.
var protectedKeys = func() []string {
	keys := make([]string, len(protectedSegments))
	for i, p := range protectedSegments {
		keys[i] = readOnlyKey(p)
	}
	return keys
}()

// hasWindowsUnsafeSegment reports whether a segment of rel (other than ".")
// contains ':', ends in '.' or space, or is the 8.3 short-name alias of a
// protected folder (isProtectedShortName). Windows reads each of these as
// another name.
func hasWindowsUnsafeSegment(rel string) bool {
	for _, seg := range strings.Split(rel, string(filepath.Separator)) {
		if seg == "" || seg == "." {
			continue
		}
		if strings.ContainsRune(seg, ':') || strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, " ") {
			return true
		}
		if isProtectedShortName(seg) {
			return true
		}
	}
	return false
}

// hasProtectedShortSegment reports whether a segment of rel is the 8.3
// short-name alias of a protected folder (isProtectedShortName).
func hasProtectedShortSegment(rel string) bool {
	for _, seg := range strings.Split(rel, string(filepath.Separator)) {
		if isProtectedShortName(seg) {
			return true
		}
	}
	return false
}

// isProtectedShortName reports whether seg can be the 8.3 short-name alias
// of a protected folder: Windows drops the leading dot, so ".git" is
// "GIT~1" and ".obsidian" or ".obsidian-mcp" is "OBSIDI~1". It matches,
// under readOnlyKey (case and Unicode folding), ^\.*(GIT|OBSIDI)~[0-9]+$. Other names with "~<digit>",
// such as "draft~2.md", are not aliases of a protected folder.
func isProtectedShortName(seg string) bool {
	seg = strings.TrimLeft(stripHFSIgnorable(seg), ".")
	stem, num, ok := strings.Cut(seg, "~")
	if !ok || num == "" {
		return false
	}
	if k := readOnlyKey(stem); k != "git" && k != "obsidi" { // like hasProtectedSegment: U+0131 is "I" on NTFS
		return false
	}
	for i := 0; i < len(num); i++ {
		if num[i] < '0' || num[i] > '9' {
			return false
		}
	}
	return true
}

// resolveExisting resolves symlinks in p. If p (or a suffix of it) does not
// exist, the deepest existing ancestor is resolved and the missing tail is
// appended unchanged. A dangling symlink is an error: writing "through" it
// would create its target, wherever that is.
func resolveExisting(p string) (string, error) {
	resolved, err := filepath.EvalSymlinks(p)
	if err == nil {
		return resolved, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if _, lerr := os.Lstat(p); lerr == nil {
		return "", fmt.Errorf("dangling symlink: %s", errText(p))
	}
	parent := filepath.Dir(p)
	if parent == p {
		return "", err
	}
	resolvedParent, err := resolveExisting(parent)
	if err != nil {
		return "", err
	}
	return filepath.Join(resolvedParent, filepath.Base(p)), nil
}

// stripHFSIgnorable removes the code points HFS+ ignores in file names
// (Apple TN1150): U+200C-U+200F, U+202A-U+202E, U+206A-U+206F and U+FEFF.
// It is used only to refuse: a name that matches a protected or read-only
// name once these are removed is treated as that name. It is never used to
// open, create or rename anything.
func stripHFSIgnorable(s string) string {
	if !strings.ContainsFunc(s, isHFSIgnorable) {
		return s
	}
	return strings.Map(func(r rune) rune {
		if isHFSIgnorable(r) {
			return -1
		}
		return r
	}, s)
}

func isHFSIgnorable(r rune) bool {
	return r >= 0x200C && r <= 0x200F || r >= 0x202A && r <= 0x202E || r >= 0x206A && r <= 0x206F || r == 0xFEFF
}
