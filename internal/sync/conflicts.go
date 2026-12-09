package sync

import (
	"context"
	"crypto/sha256"
	"errors"
	"slices"
	"sort"

	"github.com/nemesis312/obsidian-mcp/v2/internal/memory"
)

var ErrResolution = errors.New("sync: conflict revision or resolution is invalid")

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
	state, err := w.store.load()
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
		item.Revision++
		state.Conflicts[id] = item
		return w.store.save(state)
	})
}
