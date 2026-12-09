package sync

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"
)

func TestSharedWorkerThreeReplicas(t *testing.T) {
	cfg := localRemote(t)
	var replicas [3]*Worker
	for i := range replicas {
		dir := t.TempDir()
		local := cfg
		local.VaultDir, local.StoreDir = filepath.Join(dir, "vault"), filepath.Join(dir, "git")
		if err := os.Mkdir(local.VaultDir, 0o700); err != nil {
			t.Fatal(err)
		}
		v, err := vault.New(local.VaultDir)
		if err != nil {
			t.Fatal(err)
		}
		store, err := newCheckpointStore(filepath.Join(dir, "state"), v.Root(), "ssh://git@example.invalid/shared.git", cfg.Branch, cfg.Scope)
		if err != nil {
			t.Fatal(err)
		}
		replicas[i] = newWorker(v, cfg.Scope, store, func(ctx context.Context) (Provider, error) {
			return openGitProvider(ctx, local, true)
		}, time.Minute, 0)
	}
	a, b, c := replicas[0], replicas[1], replicas[2]
	const alpha = "Memory/a.md"
	const beta = "Memory/b.md"
	file(t, a, alpha, "start")
	file(t, a, "Private/secret.md", "private marker")
	cycle := func(ws ...*Worker) {
		t.Helper()
		for _, w := range ws {
			if err := w.Sync(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
	}
	cycle(a, b, c)
	assertReplica(t, b, alpha, "start")
	assertReplica(t, c, alpha, "start")
	if _, err := os.Stat(filepath.Join(c.v.Root(), "Private", "secret.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("private note crossed replicas: %v", err)
	}
	start, err := a.store.load()
	if err != nil {
		t.Fatal(err)
	}
	cycle(a)
	noChange, err := a.store.load()
	if err != nil || noChange.Acknowledged != start.Acknowledged {
		t.Fatal("unchanged snapshot created a new commit")
	}

	prior, _ := os.Stat(filepath.Join(b.v.Root(), alpha))
	file(t, b, alpha, "other")
	if err := os.Chtimes(filepath.Join(b.v.Root(), alpha), prior.ModTime(), prior.ModTime()); err != nil {
		t.Fatal(err)
	}
	file(t, a, alpha, "first")
	file(t, b, beta, "independent")
	cycle(a, b, c)
	assertReplica(t, b, alpha, "other")
	assertReplica(t, c, beta, "independent")
	page, err := b.Conflicts(t.Context(), "", 10)
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("wanted one conflict: %+v %v", page, err)
	}
	conflict := page.Items[0]
	// Reopen a worker using the same durable state and resolve it explicitly.
	b = newWorker(b.v, b.scope, b.store, b.provider, time.Minute, 0)
	if err := b.Resolve(t.Context(), conflict.ID, conflict.Revision+1, "keep_local", "", nil); !errors.Is(err, ErrResolution) {
		t.Fatalf("stale revision: %v", err)
	}
	if err := b.Resolve(t.Context(), conflict.ID, conflict.Revision, "keep_local", "", nil); err != nil {
		t.Fatal(err)
	}
	cycle(b, c, a)
	assertReplica(t, c, alpha, "other")
	assertReplica(t, a, alpha, "other")
	if page, err = b.Conflicts(t.Context(), "", 10); err != nil || len(page.Items) != 0 {
		t.Fatalf("resolved conflict remains: %+v %v", page, err)
	}
	if err := os.Remove(filepath.Join(a.v.Root(), beta)); err != nil {
		t.Fatal(err)
	}
	cycle(a, b, c)
	if _, err := os.Stat(filepath.Join(c.v.Root(), beta)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("deletion did not converge: %v", err)
	}
}

func file(t *testing.T, w *Worker, rel, text string) {
	t.Helper()
	path := filepath.Join(w.v.Root(), filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func assertReplica(t *testing.T, w *Worker, rel, expected string) {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(w.v.Root(), filepath.FromSlash(rel)))
	if err != nil || string(content) != expected {
		t.Fatalf("%s content = %q, expected %q, err %v", rel, content, expected, err)
	}
}

func TestSharedDeltaExactBytesAndStableMoves(t *testing.T) {
	memory := func(path, value string) Note {
		return Note{Path: path, Data: []byte("---\nid: abc\nproject: example\ntitle: Record\ntype: decision\n---\n" + value)}
	}
	base := indexNotes([]Note{memory("Memory/a.md", "same")})
	if got := discoverDelta(base, base); len(got) != 0 {
		t.Fatalf("unchanged delta: %+v", got)
	}
	got := discoverDelta(base, indexNotes([]Note{memory("Memory/b.md", "edited")}))
	if len(got) != 1 || got[0].Kind != deltaMove || got[0].Before.Hash == got[0].After.Hash {
		t.Fatalf("move plus exact hash: %+v", got)
	}
	duplicate := indexNotes([]Note{memory("Memory/a.md", "same"), memory("Memory/b.md", "clone")})
	if got := discoverDelta(base, duplicate); len(got) != 0 || len(duplicate.blocked["id:abc"]) != 2 {
		t.Fatalf("duplicate interpreted as delete: %+v", got)
	}
}

func TestSharedCheckpointBindingAndTamper(t *testing.T) {
	cfg := localRemote(t)
	dir := filepath.Join(filepath.Dir(cfg.VaultDir), "checkpoint")
	store, err := newCheckpointStore(dir, cfg.VaultDir, "ssh://git@example.invalid/shared.git", "main", cfg.Scope)
	if err != nil {
		t.Fatal(err)
	}
	checkpoint, err := store.load()
	if err != nil {
		t.Fatal(err)
	}
	checkpoint.Pending = &journal{Base: Commit(strings.Repeat("1", 40)), Candidate: Commit(strings.Repeat("2", 40))}
	for i := 0; i < 2; i++ {
		if err := store.save(checkpoint); err != nil {
			t.Fatal(err)
		}
	}
	got, err := store.load()
	if err != nil || got.Pending == nil || got.Pending.Candidate != checkpoint.Pending.Candidate {
		t.Fatalf("pending publication not retained: %v", err)
	}
	mismatch, err := newCheckpointStore(dir, cfg.VaultDir, "ssh://git@example.invalid/shared.git", "other", cfg.Scope)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mismatch.load(); !errors.Is(err, errCheckpoint) {
		t.Fatalf("different branch reused state: %v", err)
	}
}

type uncertainPublisher struct {
	Provider
	publications int
}

func (p *uncertainPublisher) Publish(ctx context.Context, base, candidate Commit) error {
	p.publications++
	if err := p.Provider.Publish(ctx, base, candidate); err != nil {
		return err
	}
	return ErrPublishUnknown
}

func TestSharedRecoveryDoesNotRepublishAfterLostResponse(t *testing.T) {
	cfg := localRemote(t)
	v, err := vault.New(cfg.VaultDir)
	if err != nil {
		t.Fatal(err)
	}
	store, err := newCheckpointStore(filepath.Join(filepath.Dir(cfg.VaultDir), "state"), v.Root(), "ssh://git@example.invalid/shared.git", cfg.Branch, cfg.Scope)
	if err != nil {
		t.Fatal(err)
	}
	git := openLocal(t, cfg)
	p := &uncertainPublisher{Provider: git}
	open := func(context.Context) (Provider, error) { return p, nil }
	w := newWorker(v, cfg.Scope, store, open, time.Minute, 0)
	file(t, w, "Memory/created.md", "new data")
	if err := w.Sync(t.Context()); !errors.Is(err, ErrPublishUnknown) {
		t.Fatalf("did not simulate lost response: %v", err)
	}
	state, err := store.load()
	if err != nil || state.Pending == nil || state.Pending.Candidate == "" || state.Acknowledged != "" {
		t.Fatalf("outcome not journaled: %+v %v", state, err)
	}
	w = newWorker(v, cfg.Scope, store, open, time.Minute, 0)
	if err := w.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	resumed, err := store.load()
	if err != nil || resumed.Pending != nil || resumed.Acknowledged != state.Pending.Candidate || p.publications != 1 {
		t.Fatalf("recovery republished or lost data: %d %+v %v", p.publications, resumed, err)
	}
	if err := os.Remove(filepath.Join(store.dir, "checkpoint.json")); err != nil {
		t.Fatal(err)
	}
	if err := w.Sync(t.Context()); !errors.Is(err, errCheckpoint) {
		t.Fatalf("lost checkpoint bootstrapped the established replica: %v", err)
	}
}

func TestSharedApplyChecksScopeAndExactPrecondition(t *testing.T) {
	cfg := localRemote(t)
	v, err := vault.New(cfg.VaultDir)
	if err != nil {
		t.Fatal(err)
	}
	worker := &Worker{v: v}
	file(t, worker, "Memory/one.md", "later manual edit")
	file(t, worker, "Private/secret.md", "private")
	for _, rel := range []string{"Memory/one.md", "Private/secret.md"} {
		if err := v.ApplyShared(t.Context(), cfg.Scope, rel, []byte("expected"), []byte("remote"), maxBlobBytes); !errors.Is(err, vault.ErrSharedChanged) {
			t.Fatalf("refusal for %s: %v", rel, err)
		}
	}
	assertReplica(t, worker, "Memory/one.md", "later manual edit")
	assertReplica(t, worker, "Private/secret.md", "private")
	if err := v.ApplyShared(t.Context(), cfg.Scope, "Memory/one.md", []byte("later manual edit"), []byte("remote"), maxBlobBytes); err != nil {
		t.Fatal(err)
	}
	if err := v.ApplyShared(t.Context(), cfg.Scope, "Memory/one.md", []byte("later manual edit"), []byte("remote"), maxBlobBytes); err != nil {
		t.Fatalf("interrupted apply did not recover from exact postcondition: %v", err)
	}
	assertReplica(t, worker, "Memory/one.md", "remote")
}
