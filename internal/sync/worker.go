package sync

import (
	"context"
	cryptorand "crypto/rand"
	"encoding/hex"
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"
)

type WorkerConfig struct {
	Remote, Branch   string
	CredentialHelper string
	Scope            vault.SyncScope
	Interval, Jitter time.Duration
}

type Status struct {
	State       string     `json:"state"`
	LastSuccess *time.Time `json:"last_success,omitempty"`
	Pending     int        `json:"pending"`
	Conflicts   int        `json:"conflicts"`
	Problem     string     `json:"problem,omitempty"`
	ProblemCode string     `json:"problem_code,omitempty"`
	NextRetry   *time.Time `json:"next_retry,omitempty"`
}

type Worker struct {
	v        *vault.Vault
	scope    vault.SyncScope
	store    checkpointStore
	provider func(context.Context) (Provider, error)
	interval time.Duration
	jitter   time.Duration
	run      chan struct{}
	mu       sync.RWMutex
	status   Status
}

func NewWorker(v *vault.Vault, cfg WorkerConfig) (*Worker, error) {
	if cfg.Interval <= 0 || cfg.Jitter < 0 || cfg.Interval > time.Duration(1<<63-1)-cfg.Jitter {
		return nil, ErrConfig
	}
	cache, err := os.UserConfigDir()
	if err != nil {
		return nil, ErrStore
	}
	if !filepath.IsAbs(cache) || pathsOverlap(cache, v.Root()) {
		return nil, ErrConfig
	}
	parent := filepath.Join(cache, "obsidian-mcp", "shared-sync")
	resolved, err := resolveStoreParent(parent)
	if err != nil || pathsOverlap(resolved, v.Root()) {
		return nil, ErrStore
	}
	parent = resolved
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return nil, ErrStore
	}
	dir, err := storeOutsideVault(filepath.Join(parent, conflictKey(v.Root())), v.Root())
	if err != nil {
		return nil, err
	}
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, ErrStore
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() || !privatePath(dir, info) {
		return nil, ErrStore
	}
	store, err := newCheckpointStore(filepath.Join(dir, "state"), v.Root(), cfg.Remote, cfg.Branch, cfg.Scope)
	if err != nil {
		return nil, err
	}
	open := func(ctx context.Context) (Provider, error) {
		return OpenGitProvider(ctx, GitConfig{Remote: cfg.Remote, Branch: cfg.Branch, Scope: cfg.Scope,
			VaultDir: v.Root(), StoreDir: filepath.Join(dir, "transport"), CredentialHelper: cfg.CredentialHelper})
	}
	return newWorker(v, cfg.Scope, store, open, cfg.Interval, cfg.Jitter), nil
}

func resolveStoreParent(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err == nil {
		return resolved, nil
	}
	if !errors.Is(err, os.ErrNotExist) || filepath.Dir(path) == path {
		return "", err
	}
	parent, err := resolveStoreParent(filepath.Dir(path))
	if err != nil {
		return "", err
	}
	return filepath.Join(parent, filepath.Base(path)), nil
}

func newWorker(v *vault.Vault, scope vault.SyncScope, store checkpointStore, open func(context.Context) (Provider, error), interval, jitter time.Duration) *Worker {
	return &Worker{v: v, scope: scope, store: store, provider: open, run: make(chan struct{}, 1),
		interval: interval, jitter: jitter, status: Status{State: "idle"}}
}

func (w *Worker) Status() Status {
	if w == nil {
		return Status{State: "disabled"}
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.status
}

func (w *Worker) Run(ctx context.Context) {
	for {
		err := w.Sync(ctx)
		delay := w.interval
		if err != nil {
			delay = min(delay, time.Minute)
		}
		if w.jitter > 0 {
			delay += rand.N(w.jitter)
		}
		next := time.Now().UTC().Add(delay)
		w.mu.Lock()
		w.status.NextRetry = &next
		w.mu.Unlock()
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (w *Worker) Sync(ctx context.Context) error {
	if w == nil {
		return ErrConfig
	}
	select {
	case w.run <- struct{}{}:
		defer func() { <-w.run }()
	case <-ctx.Done():
		return ctx.Err()
	default:
		return vault.ErrBusy
	}
	w.mu.Lock()
	w.status.State = "syncing"
	w.mu.Unlock()
	err := w.v.WithSyncLock(func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		state, err := w.store.load()
		if err != nil {
			return err
		}
		if err := w.initialize(&state); err != nil {
			return err
		}
		provider, err := w.provider(ctx)
		if err == nil {
			err = w.syncWithRetries(ctx, provider, &state)
		}
		w.mu.Lock()
		w.status.Pending = 0
		if state.Pending != nil {
			w.status.Pending = len(state.Pending.Operations)
		}
		w.status.Conflicts = len(state.Conflicts)
		w.status.LastSuccess = state.LastSuccess
		w.mu.Unlock()
		return err
	})
	w.mu.Lock()
	defer w.mu.Unlock()
	w.status.State, w.status.Problem, w.status.ProblemCode = "idle", "", ""
	if err != nil {
		w.status.State = "waiting"
		w.status.ProblemCode, w.status.Problem = statusProblem(err)
	}
	return err
}

func (w *Worker) initialize(state *checkpoint) error {
	if state.Initialized {
		if err := w.v.LockSyncBinding(state.Replica, false); err != nil {
			return errCheckpoint
		}
		return nil
	}
	if state.Replica == "" {
		// Refuse an orphaned marker before writing any new checkpoint.
		if err := w.v.LockSyncBinding("", false); err != nil {
			return errCheckpoint
		}
		var nonce [32]byte
		if _, err := cryptorand.Read(nonce[:]); err != nil {
			return errCheckpoint
		}
		state.Replica = hex.EncodeToString(nonce[:])
		if err := w.store.save(*state); err != nil {
			return err
		}
	}
	// No remote I/O has taken place yet, so a prepared bootstrap can
	// finish even if the process stopped before installing its marker.
	if err := w.v.LockSyncBinding(state.Replica, true); err != nil {
		return errCheckpoint
	}
	state.Initialized = true
	return w.store.save(*state)
}

func StatusProblem(err error) string {
	code, message := statusProblem(err)
	return code + ": " + message
}

func statusProblem(err error) (code, message string) {
	switch {
	case errors.Is(err, ErrPublishUnknown), errors.Is(err, ErrRejected):
		return "publication_unconfirmed", "publication needs reconfirmation"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "cancelled_or_timed_out", "cancelled or timed out"
	case errors.Is(err, vault.ErrBusy):
		return "busy", "another sync or vault write is in progress"
	case errors.Is(err, ErrRemote):
		return "remote_or_authentication", "remote unavailable or authentication failed"
	case errors.Is(err, ErrHistory):
		return "history_diverged", "remote history diverged or disappeared"
	case errors.Is(err, ErrInvalidTree):
		return "invalid_shared_snapshot", "unsafe or oversized shared snapshot"
	case errors.Is(err, ErrResolution):
		return "invalid_conflict_resolution", ErrResolution.Error()
	case errors.Is(err, errCheckpoint):
		return "invalid_checkpoint", "checkpoint inaccessible or invalid"
	default:
		return "sync_failed", "sync could not complete"
	}
}

func (w *Worker) syncWithRetries(ctx context.Context, p Provider, state *checkpoint) error {
	for attempt := 0; ; attempt++ {
		err := w.cycle(ctx, p, state)
		if !errors.Is(err, ErrRejected) || attempt == 2 {
			return err
		}
		timer := time.NewTimer(time.Duration(1<<attempt) * 250 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func (w *Worker) cycle(ctx context.Context, p Provider, state *checkpoint) error {
	// Prove the outcome of any journalled publication against fresh history
	// before taking a new local snapshot or replacing the journal.
	snapshot, err := p.Fetch(ctx, state.Fetched)
	if err != nil {
		return err
	}
	if state.Pending != nil {
		if err := w.recover(ctx, p, state, snapshot); err != nil {
			return err
		}
		snapshot, err = p.Fetch(ctx, state.Fetched)
		if err != nil {
			return err
		}
	}
	local, err := captureNotes(ctx, w.v, w.scope)
	if err != nil {
		return err
	}
	plan := reconcileSnapshots(state, local, snapshot.Notes, snapshot.Tip)
	state.Fetched, state.Conflicts = snapshot.Tip, plan.conflicts
	if len(plan.operations) == 0 && sameTree(plan.remote, snapshot) {
		state.Acknowledged = snapshot.Tip
		return w.complete(state)
	}

	var recovery [32]byte
	if _, err := cryptorand.Read(recovery[:]); err != nil {
		return errCheckpoint
	}
	pending := &journal{Base: snapshot.Tip, Operations: plan.operations, Recovery: hex.EncodeToString(recovery[:])}
	if !sameTree(plan.remote, snapshot) {
		candidate, err := p.Stage(ctx, snapshot.Tip, plan.remote)
		if err != nil {
			return err
		}
		pending.Candidate = candidate
	}
	state.Pending = pending
	if err := w.store.save(*state); err != nil {
		return err
	}
	return w.recover(ctx, p, state, snapshot)
}

func (w *Worker) recover(ctx context.Context, p Provider, state *checkpoint, snapshot Snapshot) error {
	pending := state.Pending
	applied := pending.Base
	if pending.Candidate != "" {
		landed, err := p.Contains(ctx, snapshot.Tip, pending.Candidate)
		if err != nil {
			return err
		}
		if !landed {
			if snapshot.Tip != pending.Base {
				// The fetched tip proves the candidate never landed on the
				// protected branch. All inputs still exist in the vault,
				// remote tree, and reconciled checkpoint.
				state.Pending = nil
				state.Fetched = snapshot.Tip
				return w.store.save(*state)
			}
			if err := p.Publish(ctx, pending.Base, pending.Candidate); err != nil {
				return err
			}
		}
		applied = pending.Candidate
	}
	state.Acknowledged = applied
	if snapshot.Tip != pending.Base && snapshot.Tip != "" {
		state.Fetched = snapshot.Tip
	} else {
		state.Fetched = applied
	}
	if err := w.store.save(*state); err != nil {
		return err
	}
	var conflicts []operation
	for _, op := range pending.Operations {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := w.apply(ctx, op, state.Bases[op.Identity].Version, pending.Recovery)
		if err != nil {
			if !errors.Is(err, vault.ErrSharedChanged) {
				return err
			}
			conflicts = append(conflicts, op)
			continue
		}
		if op.After == nil {
			delete(state.Bases, op.Identity)
		} else {
			state.Bases[op.Identity] = reconciled{Version: op.After, Remote: applied}
		}
		delete(state.Conflicts, conflictKey(op.Identity))
	}
	// An interrupted operation may still have its staging link. Let every
	// journal entry finish recovery before the vault-wide capture rejects
	// any hard links that remain.
	if len(conflicts) != 0 {
		notes, err := captureNotes(ctx, w.v, w.scope)
		if err != nil {
			return err
		}
		local := indexNotes(notes)
		for _, op := range conflicts {
			recordApplyConflict(state, op, applied, local)
		}
	}
	state.Pending = nil
	return w.complete(state)
}

func recordApplyConflict(state *checkpoint, op operation, tip Commit, local inventory) {
	id := conflictKey(op.Identity)
	prior := state.Conflicts[id]
	item := conflict{ID: id, Revision: state.nextConflictRevision(), Identity: op.Identity,
		Reason: "local content changed during application", Base: state.Bases[op.Identity].Version,
		Local: variants(local, op.Identity), Tip: tip}
	if op.After != nil {
		item.Remote = []*Version{op.After}
	}
	if prior.Revision != 0 {
		item.OriginalLocal, item.OriginalRemote = prior.OriginalLocal, prior.OriginalRemote
		if item.OriginalLocal == nil && item.OriginalRemote == nil {
			item.OriginalLocal, item.OriginalRemote = prior.Local, prior.Remote
		}
	}
	state.Conflicts[id] = item
}

func (w *Worker) apply(ctx context.Context, op operation, base *Version, recovery string) error {
	check := func(path string, before, after *Version) error {
		return w.v.ApplyShared(ctx, w.scope, path, versionBytes(before), versionBytes(after), maxBlobBytes, recovery)
	}
	switch {
	case op.Before == nil && op.After == nil:
		if base != nil {
			return check(base.Path, nil, nil)
		}
		return nil
	case op.Before == nil:
		return check(op.After.Path, nil, op.After)
	case op.After == nil:
		return check(op.Before.Path, op.Before, nil)
	case op.Before.Path == op.After.Path:
		return check(op.Before.Path, op.Before, op.After)
	}
	return vault.ErrSharedChanged
}

func (w *Worker) complete(state *checkpoint) error {
	now := time.Now().UTC()
	state.LastSuccess = &now
	return w.store.save(*state)
}
