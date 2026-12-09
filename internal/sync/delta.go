package sync

import (
	"bytes"
	"crypto/sha256"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
	"github.com/nemesis312/obsidian-mcp/v2/internal/memory"
	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"
)

// Version contains the exact bytes needed for later reconciliation. An absent
// note is represented by a nil *Version, including in persisted checkpoints.
type Version struct {
	Note
	Hash [sha256.Size]byte
}

type deltaKind string

const (
	deltaCreate deltaKind = "create"
	deltaEdit   deltaKind = "edit"
	deltaMove   deltaKind = "move"
	deltaDelete deltaKind = "delete"
)

type delta struct {
	Identity string
	Kind     deltaKind
	Before   *Version
	After    *Version
}

type inventory struct {
	versions  map[string]*Version
	blocked   map[string][]*Version
	malformed bool
}

// indexNotes must receive a complete, scope-validated snapshot. A malformed
// file or duplicate ID is retained, so it cannot masquerade as a deletion.
func indexNotes(notes []Note) inventory {
	result := inventory{versions: make(map[string]*Version, len(notes)), blocked: make(map[string][]*Version)}
	for _, note := range notes {
		version := &Version{Note: note, Hash: sha256.Sum256(note.Data)}
		key, trusted := noteIdentity(note)
		if !trusted {
			result.malformed = true
		}
		if !trusted || len(result.blocked[key]) > 0 {
			result.blocked[key] = append(result.blocked[key], version)
			continue
		}
		if duplicate := result.versions[key]; duplicate != nil {
			result.blocked[key] = []*Version{duplicate, version}
			delete(result.versions, key)
			continue
		}
		result.versions[key] = version
	}
	for _, versions := range result.blocked {
		slices.SortFunc(versions, func(a, b *Version) int { return strings.Compare(a.Path, b.Path) })
	}
	return result
}

func noteIdentity(note Note) (key string, trusted bool) {
	pathKey := "path:" + vault.SyncPathKey(note.Path)
	if !utf8.Valid(note.Data) {
		return pathKey, false
	}
	if bytes.Contains(note.Data, []byte(memory.LessonsStart)) || bytes.Contains(note.Data, []byte(memory.LessonsEnd)) {
		if _, err := memory.ReplaceBlock(string(note.Data), memory.RenderLessons(nil)); err != nil {
			return pathKey, false
		}
	}
	fm, _, err := markdown.ParseFrontmatter(string(note.Data))
	if err != nil {
		return pathKey, false
	}
	if fm == nil {
		return pathKey, true
	}
	if fm.Data["type"] == nil || fm.Data["project"] == nil || fm.Data["title"] == nil {
		return pathKey, fm.Data["id"] == nil
	}
	id, ok := fm.ScalarText("id")
	project, projectOK := fm.ScalarText("project")
	title, titleOK := fm.ScalarText("title")
	if !ok || !projectOK || !titleOK || strings.TrimSpace(project) == "" || strings.TrimSpace(title) == "" || memory.ValidID(id) != nil {
		return pathKey, false
	}
	return "id:" + markdown.Key(id), true
}

func sameVersion(a, b *Version) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Path == b.Path && a.Hash == b.Hash
}

func blockedPaths(inputs ...inventory) map[string]bool {
	paths := make(map[string]bool)
	for _, input := range inputs {
		for _, variants := range input.blocked {
			for _, variant := range variants {
				paths[vault.SyncPathKey(variant.Path)] = true
			}
		}
	}
	return paths
}

func discoverDelta(base, current inventory) []delta {
	ids := make(map[string]bool, len(base.versions)+len(current.versions))
	paths := blockedPaths(base, current)
	for key := range base.versions {
		ids[key] = true
	}
	for key := range current.versions {
		ids[key] = true
	}
	var changes []delta
	for key := range ids {
		before, after := base.versions[key], current.versions[key]
		if before != nil && after == nil && current.malformed ||
			len(base.blocked[key]) > 0 || len(current.blocked[key]) > 0 ||
			(before != nil && paths[vault.SyncPathKey(before.Path)]) ||
			(after != nil && paths[vault.SyncPathKey(after.Path)]) || sameVersion(before, after) {
			continue
		}
		var kind deltaKind
		switch {
		case before == nil:
			kind = deltaCreate
		case after == nil:
			kind = deltaDelete
		case before.Path != after.Path:
			kind = deltaMove
		default:
			kind = deltaEdit
		}
		changes = append(changes, delta{Identity: key, Kind: kind, Before: before, After: after})
	}
	slices.SortFunc(changes, func(a, b delta) int { return strings.Compare(a.Identity, b.Identity) })
	return changes
}
