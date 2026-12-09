package sync

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"
)

func TestGitRoundTrip(t *testing.T) {
	cfg := localRemote(t)
	a := openLocal(t, cfg)
	cfg.StoreDir += " replica"
	b := openLocal(t, cfg)
	ctx := t.Context()

	empty, err := a.Fetch(ctx, "")
	if err != nil || empty.Tip != "" || len(empty.Notes) != 0 {
		t.Fatalf("empty remote: %+v, %v", empty, err)
	}
	notes := []Note{
		{Path: "Memory/Project Notes/Résumé.md", Data: []byte("hello\r\nhello\n")},
		{Path: "Memory/empty.md"},
	}
	first, err := a.Stage(ctx, "", notes)
	if err != nil {
		t.Fatal(err)
	}
	// Candidates must remain usable after a crash/restart.
	cfgA := cfg
	cfgA.StoreDir = strings.TrimSuffix(cfg.StoreDir, " replica")
	a = openLocal(t, cfgA)
	if err := a.Publish(ctx, "", first); err != nil {
		t.Fatal(err)
	}
	if err := a.Publish(ctx, "", first); err != nil {
		t.Fatalf("idempotent publish: %v", err)
	}
	loaded, err := b.Fetch(ctx, "")
	if err != nil || loaded.Tip != first || len(loaded.Notes) != 2 {
		t.Fatalf("first fetch: %+v, %v", loaded, err)
	}
	for i, want := range notes {
		if got := loaded.Notes[i]; got.Path != want.Path || !bytes.Equal(got.Data, want.Data) {
			t.Fatalf("note %d mismatch: %+v", i, got)
		}
	}
	tombstone, err := b.Stage(ctx, first, nil)
	if err != nil {
		t.Fatalf("stage empty snapshot for deletion: %v", err)
	}
	other, err := a.Stage(ctx, first, []Note{{Path: "Memory/second.md"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Publish(ctx, first, tombstone); err != nil {
		t.Fatal(err)
	}
	if err := a.Publish(ctx, first, other); !errors.Is(err, ErrRejected) {
		t.Fatalf("stale publish = %v", err)
	}
	result, err := a.Fetch(ctx, first)
	if err != nil || result.Tip != tombstone || len(result.Notes) != 0 {
		t.Fatalf("established empty tree: %+v, %v", result, err)
	}
	if ok, err := a.Contains(ctx, tombstone, first); err != nil || !ok {
		t.Fatalf("first commit is recoverable from tip: %v, %v", ok, err)
	}
	if ok, err := a.Contains(ctx, tombstone, other); err != nil || ok {
		t.Fatalf("staged candidate was not published: %v, %v", ok, err)
	}
	if err := a.Publish(ctx, tombstone, other); !errors.Is(err, ErrInvalidCommit) {
		t.Fatalf("publish a candidate with a different base: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cfg.VaultDir, ".git")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("transport touched vault: %v", err)
	}
}

func TestGitRejectsUnsafeSnapshots(t *testing.T) {
	cfg := localRemote(t)
	p := openLocal(t, cfg)
	for _, tc := range []struct {
		name  string
		notes []Note
	}{
		{"outside root", []Note{{Path: "Private/note.md"}}},
		{"traversal", []Note{{Path: "Memory/../note.md"}}},
		{"reserved", []Note{{Path: "Memory/CON.md"}}},
		{"duplicate", []Note{{Path: "Memory/a.md"}, {Path: "Memory/a.md"}}},
		{"directory alias", []Note{{Path: "Memory/A/a.md"}, {Path: "Memory/a/b.md"}}},
		{"Unicode alias", []Note{{Path: "Memory/café.md"}, {Path: "Memory/cafe\u0301.md"}}},
		{"file-directory alias", []Note{{Path: "Memory/a.md"}, {Path: "Memory/a.md/b.md"}}},
		{"oversize", []Note{{Path: "Memory/large.md", Data: make([]byte, maxBlobBytes+1)}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := p.Stage(t.Context(), "", tc.notes); !errors.Is(err, ErrInvalidTree) {
				t.Fatalf("unsafe outgoing snapshot: %v", err)
			}
		})
	}
	object := gitFixture(t, cfg.Remote, "sample", "hash-object", "-w", "--stdin")
	target := gitFixture(t, cfg.Remote, "", "commit-tree", gitFixture(t, cfg.Remote, "", "mktree"), "-m", "target")
	for _, tc := range []struct{ name, mode, kind, id, file string }{
		{"symlink", "120000", "blob", object, "link.md"},
		{"executable", "100755", "blob", object, "script.md"},
		{"submodule", "160000", "commit", target, "submodule.md"},
		{"attributes", "100644", "blob", object, ".gitattributes"},
		{"attachment", "100644", "blob", object, "attachment.txt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			line := fmt.Sprintf("%s %s %s\t%s\n", tc.mode, tc.kind, tc.id, tc.file)
			subtree := gitFixture(t, cfg.Remote, line, "mktree")
			root := gitFixture(t, cfg.Remote, "040000 tree "+subtree+"\tMemory\n", "mktree")
			tip := gitFixture(t, cfg.Remote, "", "commit-tree", root, "-m", "unsafe fixture")
			gitFixture(t, cfg.Remote, "", "update-ref", "refs/heads/"+cfg.Branch, tip)
			if result, err := p.Fetch(t.Context(), ""); !errors.Is(err, ErrInvalidTree) || result.Tip != "" || len(result.Notes) != 0 {
				t.Fatalf("unsafe remote snapshot returned: %+v, %v", result, err)
			}
			if _, err := p.Stage(t.Context(), Commit(tip), []Note{{Path: "Memory/valid.md"}}); !errors.Is(err, ErrInvalidTree) {
				t.Fatalf("built candidate from unsafe base: %v", err)
			}
		})
	}
}

func TestGitHistoryAndRemoteErrors(t *testing.T) {
	cfg := localRemote(t)
	p := openLocal(t, cfg)
	ctx := t.Context()
	first, err := p.Stage(ctx, "", []Note{{Path: "Memory/a.md"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Publish(ctx, "", first); err != nil {
		t.Fatal(err)
	}
	branch := "refs/heads/" + cfg.Branch
	gitFixture(t, cfg.Remote, "", "update-ref", "-d", branch)
	if _, err := p.Fetch(ctx, first); !errors.Is(err, ErrHistory) {
		t.Fatalf("branch disappearance = %v", err)
	}
	newRoot := gitFixture(t, cfg.Remote, "", "commit-tree", gitFixture(t, cfg.Remote, "", "mktree"), "-m", "replacement")
	gitFixture(t, cfg.Remote, "", "update-ref", branch, newRoot)
	if _, err := p.Fetch(ctx, first); !errors.Is(err, ErrHistory) {
		t.Fatalf("rewritten branch = %v", err)
	}

	cfg.Remote = filepath.Join(filepath.Dir(cfg.Remote), "secret-diagnostic-marker")
	cfg.StoreDir += " offline"
	offline := openLocal(t, cfg)
	if _, err := offline.Fetch(ctx, ""); !errors.Is(err, ErrRemote) ||
		strings.Contains(err.Error(), "secret-diagnostic-marker") {
		t.Fatalf("fetch diagnostics not classified/redacted: %v", err)
	}
	expired, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer cancel()
	if _, err := p.Fetch(expired, ""); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("deadline = %v", err)
	}
}

func TestGitRejectsStoreAndAuthOverrides(t *testing.T) {
	cfg := localRemote(t)
	_ = openLocal(t, cfg)
	edited := cfg
	edited.Branch = "different"
	if _, err := openGitProvider(t.Context(), edited, true); !errors.Is(err, ErrStore) {
		t.Fatalf("bound store opened for a different branch: %v", err)
	}
	edited = cfg
	edited.StoreDir = filepath.Join(cfg.VaultDir, "store")
	if _, err := openGitProvider(t.Context(), edited, true); !errors.Is(err, ErrConfig) {
		t.Fatalf("store opened inside vault: %v", err)
	}
	if _, err := OpenGitProvider(t.Context(), cfg); !errors.Is(err, ErrConfig) {
		t.Fatalf("production accepted file remote: %v", err)
	}
	edited = cfg
	edited.Remote = "https://example.invalid/team/repo.git"
	edited.CredentialHelper = "!custom-command"
	if _, err := OpenGitProvider(t.Context(), edited); !errors.Is(err, ErrConfig) {
		t.Fatalf("production accepted an arbitrary credential command: %v", err)
	}

	// Ignore session/global overrides in both the subprocess environment
	// and Git config sources. These would otherwise disable the local remote.
	t.Setenv("GIT_ALLOW_PROTOCOL", "https")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "protocol.file.allow")
	t.Setenv("GIT_CONFIG_VALUE_0", "never")
	t.Setenv("GIT_DIR", filepath.Join(cfg.VaultDir, "unrelated"))
	t.Setenv("GIT_SSH_COMMAND", "untrusted")
	t.Setenv("GIT_SSL_NO_VERIFY", "true")
	p := openLocal(t, cfg)
	if _, err := p.Fetch(t.Context(), ""); err != nil {
		t.Fatalf("inherited override affected Git: %v", err)
	}
}

func TestGitHTTPSVerifiesHostIdentity(t *testing.T) {
	cfg := localRemote(t)
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	defer server.Close()
	cfg.Remote = server.URL + "/memory.git"
	t.Setenv("GIT_SSL_NO_VERIFY", "true")
	p, err := OpenGitProvider(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if _, err := p.Fetch(ctx, ""); !errors.Is(err, ErrRemote) || strings.Contains(err.Error(), server.URL) {
		t.Fatalf("TLS failure not classified/redacted: %v", err)
	}
	if requests.Load() != 0 {
		t.Fatal("HTTP request reached an unverified HTTPS host")
	}
}

func localRemote(t *testing.T) GitConfig {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("system Git unavailable")
	}
	root := t.TempDir()
	vaultPath := filepath.Join(root, "vault with spaces")
	if err := os.Mkdir(vaultPath, 0o700); err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(root, "bare remote.git")
	gitFixture(t, root, "", "init", "--bare", "--object-format=sha1", "--template=", repo)
	scope, err := vault.NewSyncScope("Memory")
	if err != nil {
		t.Fatal(err)
	}
	return GitConfig{
		VaultDir: vaultPath, StoreDir: filepath.Join(root, "object store"),
		Scope: scope, Remote: repo, Branch: "sync/notes",
	}
}

func openLocal(t *testing.T, cfg GitConfig) *GitProvider {
	t.Helper()
	p, err := openGitProvider(t.Context(), cfg, true)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func gitFixture(t *testing.T, dir, input string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@localhost",
		"GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@localhost")
	cmd.Stdin = strings.NewReader(input)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("fixture Git %v failed: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestGitConcurrentFastForwards(t *testing.T) {
	cfg := localRemote(t)
	a := openLocal(t, cfg)
	cfg.StoreDir += " replica"
	b := openLocal(t, cfg)
	ctx := t.Context()
	first, err := a.Stage(ctx, "", []Note{{Path: "Memory/a.md"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Publish(ctx, "", first); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Fetch(ctx, ""); err != nil {
		t.Fatal(err)
	}
	left, err := a.Stage(ctx, first, []Note{{Path: "Memory/left.md"}})
	if err != nil {
		t.Fatal(err)
	}
	right, err := b.Stage(ctx, first, []Note{{Path: "Memory/right.md"}})
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	go func() { <-start; results <- a.Publish(ctx, first, left) }()
	go func() { <-start; results <- b.Publish(ctx, first, right) }()
	close(start)
	x, y := <-results, <-results
	if x != nil {
		x, y = y, x
	}
	if x != nil || !errors.Is(y, ErrRejected) {
		t.Fatalf("concurrent publish expected one winner and one retryable rejection: %v, %v", x, y)
	}
	tip, err := a.Fetch(ctx, first)
	if err != nil || (tip.Tip != left && tip.Tip != right) || len(tip.Notes) != 1 {
		t.Fatalf("unexpected concurrent tip: %+v, %v", tip, err)
	}
}

type fakeProvider struct {
	snapshot Snapshot
	err      error
}

var _ Provider = fakeProvider{}

func (f fakeProvider) Fetch(context.Context, Commit) (Snapshot, error) {
	return f.snapshot, f.err
}

func (f fakeProvider) Stage(context.Context, Commit, []Note) (Commit, error) {
	return f.snapshot.Tip, f.err
}

func (f fakeProvider) Publish(context.Context, Commit, Commit) error { return f.err }

func (f fakeProvider) Contains(_ context.Context, _, candidate Commit) (bool, error) {
	return candidate == f.snapshot.Tip, f.err
}

func TestProviderPreservesUnknownPublishOutcome(t *testing.T) {
	ctx := t.Context()
	candidate := Commit(strings.Repeat("a", 40))
	var provider Provider = fakeProvider{
		snapshot: Snapshot{Tip: candidate},
		err:      ErrPublishUnknown,
	}
	if err := provider.Publish(ctx, "", candidate); !errors.Is(err, ErrPublishUnknown) {
		t.Fatalf("lost publish status: %v", err)
	}
	provider = fakeProvider{snapshot: Snapshot{Tip: candidate}}
	snapshot, err := provider.Fetch(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if seen, err := provider.Contains(ctx, snapshot.Tip, candidate); err != nil || !seen {
		t.Fatalf("candidate recovery: %v, %v", seen, err)
	}
}
