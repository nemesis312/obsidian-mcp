package sync

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/nemesis312/obsidian-mcp/v2/internal/memory"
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
	connected := b.provider
	b.provider = func(context.Context) (Provider, error) { return nil, ErrRemote }
	if err := b.Sync(t.Context()); !errors.Is(err, ErrRemote) {
		t.Fatalf("offline replica should pause: %v", err)
	}
	assertReplica(t, b, alpha, "other")
	assertReplica(t, b, beta, "independent")
	b.provider = connected
	cycle(a, b, c)
	assertReplica(t, b, alpha, "other")
	assertReplica(t, c, beta, "independent")
	page, err := b.Conflicts(t.Context(), "", 10)
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("wanted one conflict: %+v %v", page, err)
	}
	conflict := page.Items[0]
	detail, err := b.InspectConflict(t.Context(), conflict.ID, 0)
	if err != nil || detail.Base == nil || detail.Base.Preview != "start" || len(detail.Local) != 1 ||
		detail.Local[0].Preview != "other" || len(detail.Remote) != 1 || detail.Remote[0].Preview != "first" ||
		len(detail.Remote[0].SHA256) != 64 || detail.Revision != conflict.Revision {
		t.Fatalf("recorded variants were not inspectable: %+v %v", detail, err)
	}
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
	checkpoint.Initialized, checkpoint.Replica = true, strings.Repeat("b", 64)
	checkpoint.Pending = &journal{Recovery: strings.Repeat("a", 64), Base: Commit(strings.Repeat("1", 40)), Candidate: Commit(strings.Repeat("2", 40))}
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
		if err := v.ApplyShared(t.Context(), cfg.Scope, rel, []byte("expected"), []byte("remote"), maxBlobBytes, strings.Repeat("a", 64)); !errors.Is(err, vault.ErrSharedChanged) {
			t.Fatalf("refusal for %s: %v", rel, err)
		}
	}
	assertReplica(t, worker, "Memory/one.md", "later manual edit")
	assertReplica(t, worker, "Private/secret.md", "private")
	if err := v.ApplyShared(t.Context(), cfg.Scope, "Memory/one.md", []byte("later manual edit"), []byte("remote"), maxBlobBytes, strings.Repeat("a", 64)); err != nil {
		t.Fatal(err)
	}
	if err := v.ApplyShared(t.Context(), cfg.Scope, "Memory/one.md", []byte("later manual edit"), []byte("remote"), maxBlobBytes, strings.Repeat("a", 64)); err != nil {
		t.Fatalf("interrupted apply did not recover from exact postcondition: %v", err)
	}
	assertReplica(t, worker, "Memory/one.md", "remote")
}

func TestSharedReplacementVaultStopsBeforeRemote(t *testing.T) {
	cfg := localRemote(t)
	v, err := vault.New(cfg.VaultDir)
	if err != nil {
		t.Fatal(err)
	}
	store, err := newCheckpointStore(filepath.Join(filepath.Dir(cfg.VaultDir), "state"), v.Root(),
		"ssh://git@example.invalid/shared.git", cfg.Branch, cfg.Scope)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	git := openLocal(t, cfg)
	open := func(context.Context) (Provider, error) {
		calls++
		return git, nil
	}
	w := newWorker(v, cfg.Scope, store, open, time.Minute, 0)
	file(t, w, "Memory/a.md", "must not be remotely deleted")
	if err := w.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(cfg.VaultDir, cfg.VaultDir+"-original"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(cfg.VaultDir, 0o700); err != nil {
		t.Fatal(err)
	}
	v, err = vault.New(cfg.VaultDir)
	if err != nil {
		t.Fatal(err)
	}
	w = newWorker(v, cfg.Scope, store, open, time.Minute, 0)
	if err := w.Sync(t.Context()); !errors.Is(err, errCheckpoint) || calls != 1 {
		t.Fatalf("replacement vault reused established checkpoint: calls=%d error=%v", calls, err)
	}
	if _, err := os.Stat(filepath.Join(cfg.VaultDir, ".obsidian-mcp", "sync-binding")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("replacement vault got a new marker: %v", err)
	}
}

func TestSharedMalformedMoveQuarantinesDeletion(t *testing.T) {
	note := Note{Path: "Memory/a.md", Data: []byte("---\nid: abc\nproject: example\ntitle: Record\ntype: decision\n---\nold\n")}
	version := indexNotes([]Note{note}).versions["id:abc"]
	unrelated := Note{Path: "Memory/b.md", Data: []byte("unrelated")}
	moved := Note{Path: "Memory/moved.md", Data: []byte("---\nid: abc\ntitle: [\n---\ninvalid\n")}
	state := checkpoint{Bases: map[string]reconciled{"id:abc": {Version: version}}}
	plan := reconcileSnapshots(&state, []Note{moved, unrelated}, []Note{note}, "")
	if len(plan.remote) != 2 || plan.remote[0].Path != note.Path || len(plan.operations) != 1 ||
		plan.operations[0].After == nil || plan.operations[0].After.Path != unrelated.Path {
		t.Fatalf("invalid move affected valid note or unrelated work: %+v", plan)
	}
	id := conflictKey("id:abc")
	old := plan.conflicts[id]
	if old.Reason != "missing note may have moved to an invalid version" || old.Revision == 0 {
		t.Fatalf("missing ambiguous-deletion conflict: %+v", old)
	}
	// A conflict recreated for the same identity must never reuse its revision.
	plan = reconcileSnapshots(&state, []Note{moved, unrelated}, []Note{note}, "")
	if next := plan.conflicts[id]; next.Revision <= old.Revision {
		t.Fatalf("recreated conflict reused its old revision: %+v", next)
	}
}

func TestSharedMoveRequiresLocalReviewWithoutReadingPrivateLinks(t *testing.T) {
	note := Note{Path: "Memory/a.md", Data: []byte("---\nid: abc\nproject: example\ntitle: Record\ntype: decision\n---\nold\n")}
	moved := Note{Path: "Memory/moved.md", Data: note.Data}
	state := checkpoint{Bases: map[string]reconciled{"id:abc": {Version: indexNotes([]Note{note}).versions["id:abc"]}}}
	plan := reconcileSnapshots(&state, []Note{note}, []Note{moved}, "")
	if len(plan.operations) != 0 || len(plan.conflicts) != 1 || plan.conflicts[conflictKey("id:abc")].Reason != "move needs link or path review" {
		t.Fatalf("sync planned an inbound move without local review: %+v", plan)
	}
}

func TestSharedDerivationsDiscardPrivateSourcesRegardlessOfMemoryRoot(t *testing.T) {
	const private = "PRIVATE_SENTINEL"
	lesson := Note{Path: "Memory/alternate/example/lessons.md",
		Data: []byte("# human heading\n\n" + memory.RenderLessons([]memory.Lesson{{Path: "Private/secret.md", Text: private, Title: private}}))}
	source := Note{Path: "Memory/alternate/example/bug/a.md",
		Data: []byte("---\nid: abc\nproject: example\ntitle: Fixed a bug\ntype: bug\noutcome: corrected\ncorrection: shared correction\n---\nold\n")}
	state := checkpoint{}
	plan := reconcileSnapshots(&state, []Note{lesson, source}, nil, "")
	for _, note := range plan.remote {
		if strings.Contains(string(note.Data), private) || strings.Contains(string(note.Data), "Private/secret.md") {
			t.Fatalf("published a derived private source from %s", note.Path)
		}
		if note.Path == lesson.Path && (!strings.Contains(string(note.Data), "shared correction") ||
			!strings.Contains(string(note.Data), "# human heading")) {
			t.Fatalf("expected shared derivation and preserved human heading: %s", note.Data)
		}
	}
	if len(plan.remote) != 2 {
		t.Fatalf("incomplete shared tree: %+v", plan)
	}
}

func TestSharedWorkerRecoversPartialApply(t *testing.T) {
	t.Run("interrupted after displacement", func(t *testing.T) {
		checkPartialApplyRecovery(t, false)
	})
	t.Run("earlier conflict and interrupted installation", func(t *testing.T) {
		checkPartialApplyRecovery(t, true)
	})
}

func checkPartialApplyRecovery(t *testing.T, conflictFirst bool) {
	t.Helper()
	cfg := localRemote(t)
	v, err := vault.New(cfg.VaultDir)
	if err != nil {
		t.Fatal(err)
	}
	store, err := newCheckpointStore(filepath.Join(filepath.Dir(cfg.VaultDir), "state"), v.Root(),
		"ssh://git@example.invalid/shared.git", cfg.Branch, cfg.Scope)
	if err != nil {
		t.Fatal(err)
	}
	git := openLocal(t, cfg)
	open := func(context.Context) (Provider, error) { return git, nil }
	w := newWorker(v, cfg.Scope, store, open, time.Minute, 0)
	const a, b = "Memory/a.md", "Memory/b.md"
	file(t, w, a, "old A")
	file(t, w, b, "old B")
	if err := w.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	state, err := store.load()
	if err != nil {
		t.Fatal(err)
	}
	current, err := captureNotes(t.Context(), v, cfg.Scope)
	if err != nil {
		t.Fatal(err)
	}
	updated := []Note{{Path: a, Data: []byte("new A")}, {Path: b, Data: []byte("new B")}}
	tip, err := git.Stage(t.Context(), state.Fetched, updated)
	if err != nil {
		t.Fatal(err)
	}
	if err := git.Publish(t.Context(), state.Fetched, tip); err != nil {
		t.Fatal(err)
	}
	plan := reconcileSnapshots(&state, current, updated, tip)
	if len(plan.operations) != 2 {
		t.Fatalf("expected two operations: %+v", plan)
	}
	const recovery = "1234567890abcdef1234567890abcdef1234567890abcdef1234567890abcdef"
	state.Fetched = tip
	state.Pending = &journal{Base: tip, Recovery: recovery, Operations: plan.operations}
	if err := store.save(state); err != nil {
		t.Fatal(err)
	}
	wantA := "new A"
	backup := filepath.Join(cfg.VaultDir, "Memory", ".obsidian-mcp", "sync-"+recovery, "b.md")
	stage := filepath.Join(filepath.Dir(backup), fmt.Sprintf(".next-%x", sha256.Sum256([]byte("b.md"))))
	live := filepath.Join(cfg.VaultDir, filepath.FromSlash(b))
	if conflictFirst {
		wantA = "late local A"
		file(t, w, a, wantA)
		if err := os.MkdirAll(filepath.Dir(backup), 0o700); err != nil {
			t.Fatal(err)
		}
	} else if err := w.apply(t.Context(), plan.operations[0], state.Bases[plan.operations[0].Identity].Version, recovery); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(live, backup); err != nil {
		t.Fatal(err)
	}
	if conflictFirst {
		// Simulate interruption after installing B and before unlinking
		// the stage. A still needs conflict capture before this fix.
		if err := os.WriteFile(stage, []byte("new B"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(stage, live); err != nil {
			t.Fatal(err)
		}
	}
	w = newWorker(v, cfg.Scope, store, open, time.Minute, 0)
	if err := w.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	assertReplica(t, w, a, wantA)
	assertReplica(t, w, b, "new B")
	finished, err := store.load()
	if err != nil || finished.Pending != nil || finished.Acknowledged != tip {
		t.Fatalf("partial apply did not finish: %+v %v", finished, err)
	}
	if conflictFirst {
		item := finished.Conflicts[conflictKey(plan.operations[0].Identity)]
		if len(item.Local) != 1 || string(item.Local[0].Data) != wantA ||
			len(item.Remote) != 1 || string(item.Remote[0].Data) != "new A" {
			t.Fatalf("the conflict lost a version: %+v", item)
		}
		if _, err := os.Lstat(stage); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("journal alias remains: %v", err)
		}
	}
	data, err := os.ReadFile(backup)
	if err != nil || string(data) != "old B" {
		t.Fatalf("recovery copy changed: %q, %v", data, err)
	}
}

func TestSharedDerivationsNeverPublishUnsanitizedFallback(t *testing.T) {
	const sentinel = "PRIVATE_SENTINEL"
	const lessonPath = "Memory/example/lessons.md"
	const sourcePath = "Memory/example/bug/a.md"
	source := Note{Path: sourcePath, Data: []byte("---\nid: abc\nproject: example\ntitle: Fixed a bug\ntype: bug\noutcome: corrected\ncorrection: " +
		strings.Repeat("words ", 200) + "\n---\n")}
	privateBlock := memory.RenderLessons([]memory.Lesson{{Path: "Private/secret.md", Text: sentinel}})
	for _, tc := range []struct {
		name, data string
		published  bool
	}{
		{name: "overflow drops generated entries", data: strings.Repeat("x", maxBlobBytes-len(privateBlock)-2) + "\n\n" + privateBlock, published: true},
		{name: "malformed markers", data: memory.LessonsStart + "\n" + sentinel + "\n"},
		{name: "end without start", data: sentinel + "\n" + memory.LessonsEnd + "\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := checkpoint{}
			lesson := Note{Path: lessonPath, Data: []byte(tc.data)}
			plan := reconcileSnapshots(&state, []Note{lesson, source}, nil, "")
			found := false
			for _, note := range plan.remote {
				if note.Path == lessonPath {
					found = true
					if len(note.Data) > maxBlobBytes || strings.Contains(string(note.Data), sentinel) {
						t.Fatal("the publication contains an unsafe derivation")
					}
				}
			}
			for _, op := range plan.operations {
				if op.After != nil && strings.Contains(string(op.After.Data), sentinel) {
					t.Fatal("the apply plan contains an unsafe derivation")
				}
			}
			if found != tc.published || len(plan.remote) < 1 || (len(plan.conflicts) == 0) != tc.published {
				t.Fatalf("unexpected plan: published lesson=%v, tree entries=%d conflicts=%d", found, len(plan.remote), len(plan.conflicts))
			}
		})
	}
}

func TestSharedConflictPreviewKeepsUTF8AndByteLimit(t *testing.T) {
	for _, data := range []string{strings.Repeat("a", 767) + "😀", strings.Repeat("a\xff", 380)} {
		preview := conflictPreview(&Version{Note: Note{Data: []byte(data)}})
		if !preview.Truncated || len(preview.Preview) > 768 || !utf8.ValidString(preview.Preview) || preview.Bytes != len(data) {
			t.Fatalf("invalid bounded preview: %d bytes, truncated=%v", len(preview.Preview), preview.Truncated)
		}
	}
}
