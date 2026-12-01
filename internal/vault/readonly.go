package vault

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/nemesis312/obsidian-mcp/internal/markdown"
)

// Option configures a Vault in New.
type Option func(*Vault)

// roFolder is one read-only folder as normalized at startup: name is its
// vault-relative "/" spelling (what messages show), keys its segments
// through markdown.Key (what comparisons use).
type roFolder struct {
	name string
	keys []string
}

// WithReadOnlyFolders makes the folders read-only: no write method changes
// a note inside one. The list goes through NormalizeReadOnly; an invalid
// entry makes New fail instead of being dropped, because a protection that
// silently falls away is worse than none.
func WithReadOnlyFolders(folders []string) Option {
	return func(v *Vault) {
		clean, _, err := NormalizeReadOnly(folders, "")
		if err != nil {
			v.optErr = err
			return
		}
		v.readOnly = make([]roFolder, len(clean))
		for i, c := range clean {
			v.readOnly[i] = roFolder{name: c, keys: segKeys(strings.Split(c, "/"))}
		}
	}
}

func segKeys(segs []string) []string {
	keys := make([]string, len(segs))
	for i, s := range segs {
		keys[i] = markdown.Key(s)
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
// markdown.Key) collapsed, first spelling kept.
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
		mem = segKeys(segs)
	}
	clean = []string{}
	seen := map[string]bool{}
	for _, entry := range folders {
		segs, err := folderSegments("read-only folder", entry)
		if err != nil {
			return nil, nil, err
		}
		keys := segKeys(segs)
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

// ReadOnlyWarnings lists the read-only folders that do not exist (yet). A
// missing folder is accepted: it is protected from the moment it exists.
func (v *Vault) ReadOnlyWarnings() []string {
	var out []string
	for _, f := range v.readOnly {
		if _, err := os.Lstat(filepath.Join(v.root, filepath.FromSlash(f.name))); errors.Is(err, os.ErrNotExist) {
			out = append(out, fmt.Sprintf("read-only folder %q does not exist yet; it is protected once it exists", errText(f.name)))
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

// roMatch returns the read-only folder that contains the vault-relative path
// rel, comparing whole segments under markdown.Key, or "" when none does. A
// folder entry that is itself a symlink inside the vault protects its target
// too: the target is looked up now, so a link retargeted while a call waited
// is seen.
func (v *Vault) roMatch(rel string) string {
	rel = cleanRel(rel)
	if rel == "" || len(v.readOnly) == 0 {
		return ""
	}
	keys := segKeys(strings.Split(rel, "/"))
	for _, f := range v.readOnly {
		if hasKeyPrefix(keys, f.keys) {
			return f.name
		}
		resolved, err := filepath.EvalSymlinks(filepath.Join(v.root, filepath.FromSlash(f.name)))
		if err != nil {
			continue
		}
		r, err := filepath.Rel(v.root, resolved)
		if err != nil || !relInside(r) || r == "." {
			continue
		}
		if hasKeyPrefix(keys, segKeys(strings.Split(filepath.ToSlash(r), "/"))) {
			return f.name
		}
	}
	return ""
}

// IsReadOnly reports whether the vault-relative path rel is inside a
// read-only folder, by whole segments under markdown.Key: "raw" protects
// "raw/a.md" and "Raw/a.md" and never "raw2/a.md" or "a/raw/a.md". It is
// lexical; checkWritable also looks at where the path resolves to.
func (v *Vault) IsReadOnly(rel string) bool {
	rel = cleanRel(rel)
	if rel == "" || len(v.readOnly) == 0 {
		return false
	}
	keys := segKeys(strings.Split(rel, "/"))
	for _, f := range v.readOnly {
		if hasKeyPrefix(keys, f.keys) {
			return true
		}
	}
	return false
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
	lex := cleanRel(rel)
	if folder := v.roMatch(lex); folder != "" {
		return errReadOnly(lex, folder)
	}
	resolved, err := v.security.ValidatePath(filepath.FromSlash(lex))
	if err != nil {
		return err
	}
	return v.checkWritableResolved(lex, resolved)
}

// checkWritableResolved is checkWritable for a caller that holds the
// absolute path ValidatePath returned for lex, so the path checked is the
// one written, with no second resolution in between.
func (v *Vault) checkWritableResolved(lex, safeAbs string) error {
	if len(v.readOnly) == 0 {
		return nil
	}
	lex = cleanRel(lex)
	if folder := v.roMatch(lex); folder != "" {
		return errReadOnly(lex, folder)
	}
	rel, err := v.rootRel(safeAbs)
	if err != nil {
		return err
	}
	if folder := v.roMatch(filepath.ToSlash(rel)); folder != "" {
		return errReadOnly(lex, folder)
	}
	return nil
}
