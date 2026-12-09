package sync

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"
)

// TestSharedPrivateRemoteSmoke deliberately creates an authorized empty remote
// branch. It is skipped in CI and in local runs without explicit opt-in.
func TestSharedPrivateRemoteSmoke(t *testing.T) {
	remote := os.Getenv("OBSIDIAN_TEST_SYNC_PRIVATE_REMOTE")
	branch := os.Getenv("OBSIDIAN_TEST_SYNC_PRIVATE_BRANCH")
	if remote == "" && branch == "" {
		t.Skip("private remote fixture and branch not configured")
	}
	helper := os.Getenv("OBSIDIAN_TEST_SYNC_PRIVATE_HELPER")
	if !ValidRemote(remote) || !ValidBranch(branch) || !ValidCredentialHelper(remote, helper) {
		t.Fatal("invalid private remote fixture configuration")
	}
	scope, err := vault.NewSyncScope("Memory")
	if err != nil {
		t.Fatal(err)
	}
	setup := func() (*Worker, Provider) {
		t.Helper()
		dir := t.TempDir()
		root := filepath.Join(dir, "vault")
		if err := os.Mkdir(root, 0o700); err != nil {
			t.Fatal(err)
		}
		v, err := vault.New(root)
		if err != nil {
			t.Fatal(err)
		}
		store, err := newCheckpointStore(filepath.Join(dir, "state"), root, remote, branch, scope)
		if err != nil {
			t.Fatal(err)
		}
		provider, err := OpenGitProvider(t.Context(), GitConfig{Remote: remote, Branch: branch, Scope: scope,
			VaultDir: root, StoreDir: filepath.Join(dir, "git"), CredentialHelper: helper})
		if err != nil {
			t.Fatal(err)
		}
		open := func(context.Context) (Provider, error) { return provider, nil }
		return newWorker(v, scope, store, open, time.Minute, 0), provider
	}
	const shared = "Memory/shared.md"
	const private = "Private/sentinel.md"
	writer, source := setup()
	reader, mirror := setup()
	empty, err := source.Fetch(t.Context(), "")
	if err != nil || empty.Tip != "" {
		t.Fatal("test requires a reachable private remote and an unused branch")
	}
	// Route the first publication through the actual worker. Refuse a
	// nonempty remote on the writer, even if one appeared after preflight.
	writer.provider = func(context.Context) (Provider, error) {
		return emptySmokeBranch{Provider: source}, nil
	}
	const fixture = "synthetic v2.1 fixture"
	file(t, writer, private, "private fixture sentinel")
	file(t, writer, shared, fixture)
	if err := writer.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := reader.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	assertReplica(t, reader, shared, fixture)
	if _, err := os.Stat(filepath.Join(reader.v.Root(), filepath.FromSlash(private))); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("private sentinel reached another replica")
	}
	tip, err := mirror.Fetch(t.Context(), "")
	if err != nil || len(tip.Notes) != 1 || tip.Notes[0].Path != shared || string(tip.Notes[0].Data) != fixture {
		t.Fatal("remote tree does not match the synthetic fixture")
	}
}

type emptySmokeBranch struct{ Provider }

func (p emptySmokeBranch) Fetch(ctx context.Context, previous Commit) (Snapshot, error) {
	snapshot, err := p.Provider.Fetch(ctx, previous)
	if err == nil && snapshot.Tip != "" {
		return Snapshot{}, ErrRejected
	}
	return snapshot, err
}
