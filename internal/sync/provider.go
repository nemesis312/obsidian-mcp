// Package sync transports explicitly shared snapshots without opening the vault.
package sync

import (
	"context"
	"errors"
)

var (
	ErrConfig         = errors.New("sync: invalid Git provider configuration")
	ErrStore          = errors.New("sync: cannot open isolated Git store")
	ErrGit            = errors.New("sync: Git operation failed")
	ErrRemote         = errors.New("sync: Git remote unavailable or authentication failed")
	ErrInvalidTree    = errors.New("sync: Git snapshot contains unsafe or oversized entries")
	ErrInvalidCommit  = errors.New("sync: invalid Git commit")
	ErrHistory        = errors.New("sync: established remote history diverged or disappeared")
	ErrRejected       = errors.New("sync: remote advanced; refetch and retry")
	ErrPublishUnknown = errors.New("sync: publish outcome unknown; fetch before retrying")
)

// Commit is an immutable Git object ID. The empty value denotes an absent tip.
type Commit string

// Note contains exact Markdown bytes and a slash-delimited vault-relative path.
type Note struct {
	Path string
	Data []byte
}

// Snapshot is complete and validated, including when its Notes slice is empty.
// An empty Tip distinguishes a missing remote branch from an empty Git tree.
type Snapshot struct {
	Tip   Commit
	Notes []Note
}

// Provider stores candidate commits independently of the configured branch. A
// caller can journal a candidate before publishing and verify uncertain results
// from the next fetch. It must persist the last observed tip across restarts.
type Provider interface {
	Fetch(ctx context.Context, previous Commit) (Snapshot, error)
	Stage(ctx context.Context, base Commit, notes []Note) (Commit, error)
	Publish(ctx context.Context, base, candidate Commit) error
	Contains(ctx context.Context, tip, candidate Commit) (bool, error)
}
