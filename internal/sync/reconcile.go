package sync

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"

	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
	"github.com/nemesis312/obsidian-mcp/v2/internal/memory"
	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"
)

type conflict struct {
	ID             string
	Revision       uint64
	Identity       string
	Reason         string
	Base           *Version
	Local          []*Version
	Remote         []*Version
	Tip            Commit
	Resolution     *resolution
	OriginalLocal  []*Version
	OriginalRemote []*Version
}

type syncPlan struct {
	remote     []Note
	operations []operation
	conflicts  map[string]conflict
}

func variants(input inventory, key string) []*Version {
	if versions := input.blocked[key]; len(versions) != 0 {
		return versions
	}
	if version := input.versions[key]; version != nil {
		return []*Version{version}
	}
	return nil
}

func reconcileSnapshots(state *checkpoint, local, remote []Note, tip Commit) syncPlan {
	loc, rem := indexNotes(local), indexNotes(remote)
	ids := make(map[string]bool)
	reserved := make(map[string]string)
	for _, tree := range []inventory{loc, rem} {
		for id, version := range tree.versions {
			ids[id] = true
			key := vault.SyncPathKey(version.Path)
			if previous, exists := reserved[key]; exists && previous != id {
				reserved[key] = "" // ambiguous across replicas
			} else {
				reserved[key] = id
			}
		}
		for id := range tree.blocked {
			ids[id] = true
		}
	}
	baseline := inventory{versions: make(map[string]*Version, len(state.Bases))}
	for id, base := range state.Bases {
		ids[id] = true
		baseline.versions[id] = base.Version
	}
	changed := make(map[string]bool)
	for _, current := range []inventory{loc, rem} {
		for _, change := range discoverDelta(baseline, current) {
			changed[change.Identity] = true
		}
	}
	ordered := make([]string, 0, len(ids))
	for id := range ids {
		ordered = append(ordered, id)
	}
	slices.Sort(ordered)
	paths := blockedPaths(loc, rem)
	out := syncPlan{conflicts: make(map[string]conflict)}
	remoteByPath := make(map[string]Note, len(remote))
	for _, note := range remote {
		remoteByPath[note.Path] = note
	}
	for _, id := range ordered {
		base, l, r := state.Bases[id].Version, loc.versions[id], rem.versions[id]
		conflictID := conflictKey(id)
		prior, unresolved := state.Conflicts[conflictID]
		record := func(reason string) {
			item := conflict{ID: conflictID, Identity: id, Reason: reason,
				Base: base, Local: variants(loc, id), Remote: variants(rem, id), Tip: tip}
			if unresolved {
				item.Revision = prior.Revision
				item.Resolution = prior.Resolution
				item.OriginalLocal, item.OriginalRemote = prior.OriginalLocal, prior.OriginalRemote
				if prior.Reason != reason || !equalVariants(prior.Local, item.Local) || !equalVariants(prior.Remote, item.Remote) {
					if item.OriginalLocal == nil && item.OriginalRemote == nil {
						item.OriginalLocal, item.OriginalRemote = prior.Local, prior.Remote
					}
					item.Revision = state.nextConflictRevision()
					item.Resolution = nil
				}
			} else {
				item.Revision = state.nextConflictRevision()
			}
			out.conflicts[conflictID] = item
		}
		ready := unresolved && prior.Resolution != nil &&
			equalVariants(prior.Local, variants(loc, id)) && equalVariants(prior.Remote, variants(rem, id))
		// The owner settled a path review by moving the local note to the
		// remote path. Reconcile it again; this can still record a conflict.
		reviewedMove := unresolved && !ready && prior.Reason == moveNeedsReview &&
			l != nil && r != nil && l.Path == r.Path
		if unresolved && !ready && !reviewedMove {
			record(prior.Reason)
			continue
		}
		collision := func(version *Version) bool {
			if version == nil {
				return false
			}
			key := vault.SyncPathKey(version.Path)
			owner, exists := reserved[key]
			return paths[key] || exists && owner != id
		}
		if len(loc.blocked[id]) > 0 || len(rem.blocked[id]) > 0 || collision(base) || collision(l) || collision(r) {
			record("identity or path is ambiguous")
			continue
		}
		if base != nil && (l == nil && loc.malformed || r == nil && rem.malformed) {
			record("missing note may have moved to an invalid version")
			continue
		}
		if !ready && !changed[id] {
			continue
		}
		var target *Version
		var reason string
		if ready {
			switch prior.Resolution.Kind {
			case "keep_local":
				target = l
			case "keep_remote":
				target = r
			case "custom":
				target = prior.Resolution.Custom
			}
		} else {
			target, reason = reconcileVersion(base, l, r)
		}
		if reason != "" {
			record(reason)
			continue
		}
		if collision(target) {
			record("destination path is occupied")
			continue
		}
		// An inbound move could break references outside the shared scope.
		// Let the owner perform the local move without scanning private notes.
		if target != nil && l != nil && target.Path != l.Path {
			record(moveNeedsReview)
			continue
		}
		if !sameVersion(target, r) {
			if r != nil {
				delete(remoteByPath, r.Path)
			}
			if target != nil {
				remoteByPath[target.Path] = target.Note
			}
		}
		applies := ready || !sameVersion(target, l) || !sameVersion(target, base)
		if applies {
			out.operations = append(out.operations, operation{Identity: id, Before: l, After: target})
		}
		if ready || reviewedMove && applies {
			out.conflicts[conflictID] = prior // clear only after acknowledged apply
		}
	}
	out.recomputeLessons(state, loc, rem, remoteByPath, tip)
	for _, note := range remoteByPath {
		out.remote = append(out.remote, note)
	}
	slices.SortFunc(out.remote, func(a, b Note) int { return strings.Compare(a.Path, b.Path) })
	return out
}

// moveNeedsReview marks an inbound move left for the owner to perform locally.
const moveNeedsReview = "move needs link or path review"

func reconcileVersion(base, local, remote *Version) (*Version, string) {
	if local != nil && remote != nil && !compatibleIdentity(base, local, remote) {
		return nil, "derived ID refers to different memories"
	}
	switch {
	case sameVersion(local, remote), sameVersion(remote, base):
		return local, ""
	case sameVersion(local, base):
		return remote, ""
	case local == nil || remote == nil:
		return nil, "deletion conflicts with an edit or move"
	}

	path := local.Path
	if local.Path != remote.Path {
		switch {
		case base == nil:
			// Independent creation can use different date prefixes. Choose a
			// stable path only when both notes identify the same memory.
			if strings.HasPrefix(identityKey(local), "path:") {
				return nil, "competing paths without a stable identity"
			}
			path = min(local.Path, remote.Path)
		case local.Path == base.Path:
			path = remote.Path
		case remote.Path != base.Path:
			return nil, "competing moves"
		}
	}
	var lessons *string
	if strings.HasPrefix(identityKey(local), "path:") {
		if !managedLessons(local.Note) || !managedLessons(remote.Note) {
			return nil, "concurrent edits to path-only Markdown"
		}
		block := memory.RenderLessons(nil)
		lessons = &block
	}
	data, err := memory.Reconcile(versionBytes(base), local.Data, remote.Data, lessons)
	if err != nil {
		return nil, "concurrent content changes require resolution"
	}
	return &Version{Note: Note{Path: path, Data: data}, Hash: sha256.Sum256(data)}, ""
}

func identityKey(version *Version) string {
	key, _ := noteIdentity(version.Note)
	return key
}

func versionBytes(version *Version) []byte {
	if version == nil {
		return nil
	}
	if version.Data == nil {
		return []byte{}
	}
	return version.Data
}

func compatibleIdentity(base, local, remote *Version) bool {
	if !strings.HasPrefix(identityKey(local), "id:") {
		return true
	}
	type identity struct{ id, project, title string }
	read := func(note *Version) identity {
		fm, _, _ := markdown.ParseFrontmatter(string(note.Data))
		id, _ := fm.ScalarText("id")
		project, _ := fm.ScalarText("project")
		title, _ := fm.ScalarText("title")
		return identity{id, project, title}
	}
	l, r := read(local), read(remote)
	derived := func(value identity) bool {
		return markdown.Key(value.id) == markdown.Key(memory.DeriveID(value.project, value.title))
	}
	if derived(l) || derived(r) || base != nil && derived(read(base)) {
		return markdown.Key(l.project) == markdown.Key(r.project) && markdown.Key(l.title) == markdown.Key(r.title)
	}
	return true
}

func conflictKey(identity string) string {
	hash := sha256.Sum256([]byte(identity))
	return hex.EncodeToString(hash[:16])
}

func equalVariants(a, b []*Version) bool {
	return slices.EqualFunc(a, b, sameVersion)
}

func sameTree(notes []Note, snapshot Snapshot) bool {
	if len(notes) != len(snapshot.Notes) {
		return false
	}
	remote := make(map[string][]byte, len(snapshot.Notes))
	for _, note := range snapshot.Notes {
		remote[note.Path] = note.Data
	}
	for _, note := range notes {
		data, exists := remote[note.Path]
		if !exists || !bytes.Equal(note.Data, data) {
			return false
		}
	}
	return true
}
