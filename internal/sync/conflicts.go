package sync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/nemesis312/obsidian-mcp/v2/internal/memory"
)

var ErrResolution = errors.New("sync: conflict revision or resolution is invalid")

const maxConflictRevision = 1<<53 - 1

func (state *checkpoint) nextConflictRevision() uint64 {
	state.Revision++
	return state.Revision
}

type resolution struct {
	Kind   string
	Custom *Version
}

func validResolution(rule *resolution) bool {
	if rule == nil {
		return true
	}
	switch rule.Kind {
	case "keep_local", "keep_remote":
		return rule.Custom == nil
	case "custom":
		return rule.Custom != nil
	}
	return false
}

type ConflictSummary struct {
	ID       string   `json:"id"`
	Revision uint64   `json:"revision"`
	Reason   string   `json:"reason"`
	Local    []string `json:"local,omitempty"`
	Remote   []string `json:"remote,omitempty"`
	Queued   bool     `json:"resolution_queued,omitempty"`
}

type ConflictPage struct {
	Items []ConflictSummary `json:"items"`
	Next  string            `json:"next,omitempty"`
}

func (w *Worker) Conflicts(ctx context.Context, after string, limit int) (ConflictPage, error) {
	page := ConflictPage{Items: []ConflictSummary{}}
	if err := ctx.Err(); err != nil {
		return page, err
	}
	if w == nil || limit < 1 || limit > 25 {
		return page, ErrConfig
	}
	state, err := w.readConflicts()
	if err != nil {
		return page, err
	}
	keys := make([]string, 0, len(state.Conflicts))
	for id := range state.Conflicts {
		if id > after {
			keys = append(keys, id)
		}
	}
	sort.Strings(keys)
	if len(keys) > limit {
		keys = keys[:limit]
		page.Next = keys[len(keys)-1]
	}
	paths := func(versions []*Version) []string {
		out := make([]string, 0, min(len(versions), 2))
		for _, version := range versions[:min(len(versions), 2)] {
			out = append(out, version.Path)
		}
		return out
	}
	for _, id := range keys {
		item := state.Conflicts[id]
		page.Items = append(page.Items, ConflictSummary{ID: id, Revision: item.Revision, Reason: item.Reason,
			Local: paths(item.Local), Remote: paths(item.Remote), Queued: item.Resolution != nil})
	}
	return page, nil
}

type ConflictVersion struct {
	Path      string `json:"path"`
	SHA256    string `json:"sha256"`
	Bytes     int    `json:"bytes"`
	Preview   string `json:"preview"`
	Truncated bool   `json:"truncated,omitempty"`
}

type ConflictDetail struct {
	ID       string            `json:"id"`
	Revision uint64            `json:"revision"`
	Reason   string            `json:"reason"`
	Base     *ConflictVersion  `json:"base"`
	Local    []ConflictVersion `json:"local"`
	Remote   []ConflictVersion `json:"remote"`
}

func conflictPreview(v *Version) *ConflictVersion {
	if v == nil {
		return nil
	}
	const previewLimit = 768
	n := min(len(v.Data), previewLimit)
	if n < len(v.Data) {
		for n > 0 && !utf8.RuneStart(v.Data[n]) {
			n--
		}
	}
	preview := strings.ToValidUTF8(string(v.Data[:n]), "\uFFFD")
	length := len(preview)
	if length > previewLimit {
		length = previewLimit
		for !utf8.RuneStart(preview[length]) {
			length--
		}
	}
	return &ConflictVersion{Path: v.Path, SHA256: hex.EncodeToString(v.Hash[:]),
		Bytes: len(v.Data), Preview: preview[:length], Truncated: n != len(v.Data) || length != len(preview)}
}

func (w *Worker) InspectConflict(ctx context.Context, id string, offset int) (ConflictDetail, error) {
	out := ConflictDetail{}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	if _, err := hex.DecodeString(id); w == nil || err != nil || len(id) != 32 || offset < 0 {
		return out, ErrResolution
	}
	state, err := w.readConflicts()
	if err != nil {
		return out, err
	}
	item, exists := state.Conflicts[id]
	if !exists || offset > max(len(item.Local), len(item.Remote)) {
		return out, ErrResolution
	}
	out.ID, out.Revision, out.Reason = item.ID, item.Revision, item.Reason
	variants := func(items []*Version) []ConflictVersion {
		start := min(offset, len(items))
		out := make([]ConflictVersion, 0, 2)
		for _, v := range items[start:min(start+2, len(items))] {
			out = append(out, *conflictPreview(v))
		}
		return out
	}
	out.Base, out.Local, out.Remote = conflictPreview(item.Base), variants(item.Local), variants(item.Remote)
	return out, nil
}

func (w *Worker) readConflicts() (checkpoint, error) {
	state, err := w.store.load()
	if err != nil {
		return checkpoint{}, err
	}
	if state.Initialized && w.v.LockSyncBinding(state.Replica, false) != nil {
		return checkpoint{}, errCheckpoint
	}
	return state, nil
}

// Resolve queues an explicit, versioned choice without performing network I/O.
// The next cycle rechecks the variants before trusting it. Multi-note identity
// collisions must first be disambiguated by the owner.
func (w *Worker) Resolve(ctx context.Context, id string, revision uint64, kind, path string, content []byte) error {
	if w == nil || revision == 0 || len(id) != 32 || len(content) > maxBlobBytes ||
		kind != "custom" && (path != "" || content != nil) {
		return ErrResolution
	}
	if kind != "keep_local" && kind != "keep_remote" && kind != "custom" {
		return ErrResolution
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return w.v.WithSyncLock(func() error {
		state, err := w.store.load()
		if err != nil {
			return err
		}
		if !state.Initialized || w.v.LockSyncBinding(state.Replica, false) != nil {
			return errCheckpoint
		}
		item, exists := state.Conflicts[id]
		if !exists || item.Revision != revision || state.Pending != nil ||
			len(item.Local) > 1 || len(item.Remote) > 1 {
			return ErrResolution
		}
		// Reject a stale request before writing its choice, even if a prior
		// scheduled cycle has not yet noticed the local edit.
		notes, err := captureNotes(ctx, w.v, w.scope)
		if err != nil {
			return err
		}
		if !equalVariants(item.Local, variants(indexNotes(notes), item.Identity)) {
			return ErrResolution
		}
		choice := &resolution{Kind: kind}
		if kind == "custom" {
			if content == nil || !w.scope.AllowsMarkdown(path, 0o644) {
				return ErrResolution
			}
			all := slices.Concat(item.Local, item.Remote)
			if !slices.ContainsFunc(all, func(version *Version) bool { return version.Path == path }) {
				return ErrResolution
			}
			note := Note{Path: path, Data: content}
			key, trusted := noteIdentity(note)
			if !trusted || key != item.Identity {
				return ErrResolution
			}
			if _, err := memory.Reconcile(content, content, content, nil); err != nil {
				return ErrResolution
			}
			choice.Custom = &Version{Note: note, Hash: sha256.Sum256(content)}
		}
		item.Resolution = choice
		item.Revision = state.nextConflictRevision()
		state.Conflicts[id] = item
		return w.store.save(state)
	})
}
