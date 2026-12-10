package sync

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"
)

// Two replicas save the same logical memory on different UTC dates. Sync
// must keep one identity, never publish a second dated copy, and converge on
// the earliest path after the owner moves the local note, which also repairs
// the shared links to it.
func TestSharedSameMemoryOnDifferentDates(t *testing.T) {
	const early = "Memory/example/decision/2026-12-09-cache-policy.md"
	const late = "Memory/example/decision/2026-12-10-cache-policy.md"
	t.Run("same body converges after the local move", func(t *testing.T) {
		a, b, c := dateReplicas(t)
		saveCachePolicy(t, a, "Use LRU eviction.", early)
		saveCachePolicy(t, b, "Use LRU eviction.", late)
		file(t, b, "Memory/b-links.md", "See [[2026-12-10-cache-policy]]\n")
		syncAll(t, a, b, a)
		item := onlyConflict(t, b)
		if item.Reason != "move needs link or path review" {
			t.Fatalf("unexpected conflict: %+v", item)
		}
		assertSingleCopy(t, a, early)
		moveLocally(t, b, late, early)
		syncAll(t, b, a, b, c)
		for _, w := range []*Worker{a, b, c} {
			assertNoConflicts(t, w)
			assertSingleCopy(t, w, early)
			assertBody(t, w, early, "Use LRU eviction.")
			assertReplica(t, w, "Memory/b-links.md", "See [[2026-12-09-cache-policy]]\n")
		}
	})
	t.Run("different bodies need one explicit combined resolution", func(t *testing.T) {
		a, b, c := dateReplicas(t)
		saveCachePolicy(t, a, "A: use LRU eviction.", early)
		saveCachePolicy(t, b, "B: entries expire after five minutes.", late)
		file(t, a, "Memory/a-links.md", "See [[2026-12-09-cache-policy]]\n")
		file(t, b, "Memory/b-links.md", "See [[2026-12-10-cache-policy]]\n")
		syncAll(t, a, b, a)
		item := onlyConflict(t, b)
		if len(item.Local) != 1 || item.Local[0] != late || len(item.Remote) != 1 || item.Remote[0] != early {
			t.Fatalf("conflict lost a variant: %+v", item)
		}
		assertSingleCopy(t, a, early)
		assertBody(t, a, early, "A: use LRU eviction.")
		assertBody(t, b, late, "B: entries expire after five minutes.")

		moveLocally(t, b, late, early)
		syncAll(t, b)
		item = onlyConflict(t, b)
		live, err := os.ReadFile(filepath.Join(b.v.Root(), filepath.FromSlash(early)))
		if err != nil {
			t.Fatal(err)
		}
		combined := strings.TrimRight(string(live), "\n") + "\n\nA: use LRU eviction.\n"
		if err := b.Resolve(t.Context(), item.ID, item.Revision, "custom", early, []byte(combined)); err != nil {
			t.Fatal(err)
		}
		syncAll(t, b, a, b, c)
		for _, w := range []*Worker{a, b, c} {
			assertNoConflicts(t, w)
			assertSingleCopy(t, w, early)
			assertBody(t, w, early, "A: use LRU eviction.")
			assertBody(t, w, early, "B: entries expire after five minutes.")
			assertReplica(t, w, "Memory/a-links.md", "See [[2026-12-09-cache-policy]]\n")
			assertReplica(t, w, "Memory/b-links.md", "See [[2026-12-09-cache-policy]]\n")
		}
	})
}

func dateReplicas(t *testing.T) (a, b, c *Worker) {
	t.Helper()
	cfg := localRemote(t)
	open := func(day int) *Worker {
		dir := t.TempDir()
		local := cfg
		local.VaultDir, local.StoreDir = filepath.Join(dir, "vault"), filepath.Join(dir, "git")
		if err := os.Mkdir(local.VaultDir, 0o700); err != nil {
			t.Fatal(err)
		}
		clock := func() time.Time { return time.Date(2026, 12, day, 23, 30, 0, 0, time.UTC) }
		v, err := vault.New(local.VaultDir, vault.WithMemoryRoot("Memory"), vault.WithClock(clock))
		if err != nil {
			t.Fatal(err)
		}
		store, err := newCheckpointStore(filepath.Join(dir, "state"), v.Root(), "ssh://git@example.invalid/shared.git", cfg.Branch, cfg.Scope)
		if err != nil {
			t.Fatal(err)
		}
		return newWorker(v, cfg.Scope, store, func(ctx context.Context) (Provider, error) {
			return openGitProvider(ctx, local, true)
		}, time.Minute, 0)
	}
	return open(9), open(10), open(11)
}

func saveCachePolicy(t *testing.T, w *Worker, content, want string) {
	t.Helper()
	res, err := w.v.SaveMemory(t.Context(), vault.SaveRequest{Project: "Example", Title: "Cache policy", Type: "decision", Content: content}, "")
	if err != nil || res.Path != want || res.ID != "example-cache-policy" {
		t.Fatalf("save = %+v, %v", res, err)
	}
}

func syncAll(t *testing.T, ws ...*Worker) {
	t.Helper()
	for _, w := range ws {
		if err := w.Sync(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
}

func onlyConflict(t *testing.T, w *Worker) ConflictSummary {
	t.Helper()
	page, err := w.Conflicts(t.Context(), "", 10)
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("wanted one conflict: %+v %v", page, err)
	}
	return page.Items[0]
}

func assertNoConflicts(t *testing.T, w *Worker) {
	t.Helper()
	if page, err := w.Conflicts(t.Context(), "", 10); err != nil || len(page.Items) != 0 {
		t.Fatalf("unexpected conflicts: %+v %v", page, err)
	}
}

func moveLocally(t *testing.T, w *Worker, from, to string) {
	t.Helper()
	if res, err := w.v.MoveNote(t.Context(), from, to, "", false); err != nil || len(res.Failed) != 0 {
		t.Fatalf("local move = %+v, %v", res, err)
	}
}

// assertSingleCopy checks the live shared tree, ignoring local recovery copies.
func assertSingleCopy(t *testing.T, w *Worker, want string) {
	t.Helper()
	var found []string
	root := filepath.Join(w.v.Root(), "Memory", "example")
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == ".obsidian-mcp" {
			return filepath.SkipDir
		}
		if !d.IsDir() && strings.HasSuffix(d.Name(), "cache-policy.md") {
			rel, _ := filepath.Rel(w.v.Root(), p)
			found = append(found, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil || !slices.Equal(found, []string{want}) {
		t.Fatalf("memory copies = %v, want only %s (err %v)", found, want, err)
	}
}

func assertBody(t *testing.T, w *Worker, rel, fragment string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(w.v.Root(), filepath.FromSlash(rel)))
	if err != nil || !strings.Contains(string(data), fragment) {
		t.Fatalf("%s lacks %q: %q %v", rel, fragment, data, err)
	}
}

func TestSharedConcurrentAdditiveUpdatesMerge(t *testing.T) {
	const path = "Memory/example/decision/2026-12-09-cache-policy.md"
	a, b, c := dateReplicas(t)
	saveCachePolicy(t, a, "Use LRU eviction.", path)
	syncAll(t, a, b, c)
	assertSingleCopy(t, b, path)
	for _, w := range []*Worker{b, c} {
		text := "Update from " + w.v.Root()
		if _, err := w.v.SaveMemory(t.Context(), vault.SaveRequest{Project: "Example", Title: "Cache policy", Type: "decision", Content: text}, ""); err != nil {
			t.Fatal(err)
		}
	}
	syncAll(t, b, c, b, a)
	for _, w := range []*Worker{a, b, c} {
		assertNoConflicts(t, w)
		assertBody(t, w, path, "Update from "+b.v.Root())
		assertBody(t, w, path, "Update from "+c.v.Root())
	}
}

func memoryNote(path, id, title, body string) Note {
	return Note{Path: path, Data: []byte("---\nid: " + id + "\nproject: Example\ntitle: " + title + "\ntype: decision\n---\n" + body)}
}

func TestSharedIdentityAmbiguityIsReported(t *testing.T) {
	t.Run("derived ID shared by different titles", func(t *testing.T) {
		local := memoryNote("Memory/example/decision/2026-12-09-cache-policy.md", "example-cache-policy", "Cache policy", "LRU.\n")
		remote := memoryNote("Memory/example/decision/2026-12-10-cache-policy.md", "example-cache-policy", "Cache Policy (draft)", "TTL.\n")
		state := checkpoint{Bases: map[string]reconciled{}}
		plan := reconcileSnapshots(&state, []Note{local}, []Note{remote}, "")
		item := plan.conflicts[conflictKey("id:example-cache-policy")]
		if len(plan.operations) != 0 || item.Reason != "derived ID refers to different memories" ||
			len(plan.remote) != 1 || plan.remote[0].Path != remote.Path {
			t.Fatalf("different memories were merged: %+v", plan)
		}
	})
	t.Run("case and Unicode aliases across replicas", func(t *testing.T) {
		for _, paths := range [][2]string{
			{"Memory/Café.md", "Memory/café.md"},
			{"Memory/Note.md", "Memory/note.md"},
		} {
			local := memoryNote(paths[0], "local-note", "Local note", "Local.\n")
			remote := memoryNote(paths[1], "remote-note", "Remote note", "Remote.\n")
			state := checkpoint{Bases: map[string]reconciled{}}
			plan := reconcileSnapshots(&state, []Note{local}, []Note{remote}, "")
			if len(plan.operations) != 0 || len(plan.conflicts) != 2 || len(plan.remote) != 1 || plan.remote[0].Path != remote.Path {
				t.Fatalf("%q and %q were not held for review: %+v", paths[0], paths[1], plan)
			}
			for _, item := range plan.conflicts {
				if item.Reason != "identity or path is ambiguous" {
					t.Fatalf("unexpected reason: %+v", item)
				}
			}
		}
	})
}

func TestSharedRenameCarriesConcurrentEdit(t *testing.T) {
	base := memoryNote("Memory/example/decision/a.md", "example-a", "A", "Old.\n")
	moved := memoryNote("Memory/example/decision/b.md", "example-a", "A", "Old.\n")
	edited := memoryNote("Memory/example/decision/a.md", "example-a", "A", "New.\n")
	bases := func() checkpoint {
		return checkpoint{Bases: map[string]reconciled{"id:example-a": {Version: indexNotes([]Note{base}).versions["id:example-a"]}}}
	}
	// The replica that renamed keeps its path and takes the remote edit.
	state := bases()
	plan := reconcileSnapshots(&state, []Note{moved}, []Note{edited}, "")
	if len(plan.conflicts) != 0 || len(plan.operations) != 1 || plan.operations[0].After.Path != moved.Path ||
		string(plan.operations[0].After.Data) != string(edited.Data) || len(plan.remote) != 1 || plan.remote[0].Path != moved.Path {
		t.Fatalf("rename and edit were not combined: %+v", plan)
	}
	// The replica that edited publishes nothing until its owner moves the note.
	state = bases()
	plan = reconcileSnapshots(&state, []Note{edited}, []Note{moved}, "")
	if len(plan.operations) != 0 || plan.conflicts[conflictKey("id:example-a")].Reason != moveNeedsReview {
		t.Fatalf("inbound rename bypassed link review: %+v", plan)
	}
}
