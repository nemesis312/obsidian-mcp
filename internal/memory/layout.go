package memory

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
)

// DefaultRoot is the memory root when none is configured.
const DefaultRoot = "memory"

// NormalizeRoot turns a configured memory root into a vault-relative path
// with "/" separators: "\" becomes "/", "." and empty segments are dropped
// and an empty root means DefaultRoot. A root with "..", an absolute root, a
// drive letter or a control character is an error.
func NormalizeRoot(root string) (string, error) {
	root = strings.ReplaceAll(root, "\\", "/")
	if strings.HasPrefix(root, "/") {
		return "", fmt.Errorf("memory root %q must be relative to the vault", root)
	}
	var segs []string
	for _, seg := range strings.Split(root, "/") {
		seg = strings.TrimSpace(seg)
		switch {
		case seg == "" || seg == ".":
			continue
		case seg == "..":
			return "", fmt.Errorf("memory root %q must not contain \"..\"", root)
		case strings.HasPrefix(seg, "."):
			return "", fmt.Errorf("memory root %q: a folder name must not start with \".\" (hidden folders are not indexed, so notes saved there are never found again)", root)
		case strings.ContainsRune(seg, ':'):
			return "", fmt.Errorf("memory root %q must not contain \":\"", root)
		}
		for _, r := range seg {
			if unicode.IsControl(r) {
				return "", fmt.Errorf("memory root has a control character")
			}
		}
		segs = append(segs, seg)
	}
	if len(segs) == 0 {
		return DefaultRoot, nil
	}
	return strings.Join(segs, "/"), nil
}

// rootOrDefault is NormalizeRoot that never fails: a root that is refused
// falls back to DefaultRoot, so no input can place a file outside the vault.
// It is a last guard, not the configuration check: the server (Task 6) must
// call NormalizeRoot once at startup and refuse to start on an error, so a bad
// --memory-root is reported instead of silently writing under "memory".
func rootOrDefault(root string) string {
	r, err := NormalizeRoot(root)
	if err != nil {
		return DefaultRoot
	}
	return r
}

// Layout returns the vault-relative path (with "/") of a new memory:
// <root>/<project-slug>/<type-slug>/<YYYY-MM-DD>-<title-slug>.md, or
// <root>/<project-slug>/<type-slug>/<title-slug>.md for the wiki types. The
// date is the creation date in UTC. Every part below the root is a slug, so
// no input can add a separator or leave the root.
func Layout(root, project, typ, title string, created time.Time) string {
	name := Slug(title)
	if !IsWikiType(typ) {
		name = created.UTC().Format("2006-01-02") + "-" + name
	}
	return rootOrDefault(root) + "/" + Slug(project) + "/" + Slug(typ) + "/" + name + ".md"
}

// ProjectIndexPath is the wiki index of a project: <root>/<project>/index.md.
func ProjectIndexPath(root, project string) string {
	return rootOrDefault(root) + "/" + Slug(project) + "/index.md"
}

// LessonsPath is the generated lessons file of a project.
func LessonsPath(root, project string) string {
	return rootOrDefault(root) + "/" + Slug(project) + "/lessons.md"
}

// clashSuffix is the 4 hex digits that tell attempt n of id apart: the hash of
// the folded id, and for n > 0 of the id and n.
func clashSuffix(id string, n int) string {
	in := markdown.Key(id)
	if n > 0 {
		in += "\x00" + strconv.Itoa(n)
	}
	sum := sha256.Sum256([]byte(in))
	return hex.EncodeToString(sum[:2])
}

// ClashPath returns path with "-" and 4 hex digits of the hash of id before
// the ".md": the name to use when path is taken by a note of another identity.
func ClashPath(path, id string) string { return ClashPathN(path, id, 0) }

// ClashPathN is ClashPath for attempt n (0, 1, 2...): when the clash path of
// attempt n is taken too, the next attempt gives a different one.
func ClashPathN(path, id string, n int) string {
	return strings.TrimSuffix(path, ".md") + "-" + clashSuffix(id, n) + ".md"
}

// ClashID is the identity of the new note that is saved at ClashPathN(path,
// id, n): id with the same "-" and 4 hex digits, so the id says where the note
// is and no two clash notes share one. It is cut, when it must be, to stay a
// valid id. id is the derived id the new note would have had.
func ClashID(id string, n int) string {
	return cutBytes(id, MaxIDBytes-5) + "-" + clashSuffix(id, n)
}
