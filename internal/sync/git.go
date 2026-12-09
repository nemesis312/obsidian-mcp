package sync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/syncperm"
	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"
)

const (
	defaultTimeout = 45 * time.Second
	fetchedRef     = "refs/obsidian-sync/fetched"
	candidateRefs  = "refs/obsidian-sync/candidates/"
)

// GitConfig comes from trusted startup settings. StoreDir is a dedicated
// private location under an existing, operator-controlled parent, disjoint
// from VaultDir. The vault path is checked here and is never passed to Git.
// HTTPS uses an explicitly selected, installed credential helper when set.
type GitConfig struct {
	Remote           string
	Branch           string
	Scope            vault.SyncScope
	VaultDir         string
	StoreDir         string
	CredentialHelper string
	Timeout          time.Duration
}

type GitProvider struct {
	git, dir, remote, ref, protocol, helper string
	timeout                                 time.Duration
	scope                                   vault.SyncScope
	lease                                   chan struct{} // serialize operations in this instance
}

var _ Provider = (*GitProvider)(nil)

// OpenGitProvider initializes or reopens a dedicated bare object store. The
// coordinator must not share the same store between concurrently running
// processes, and should hold its per-replica sync lock before opening it.
func OpenGitProvider(ctx context.Context, cfg GitConfig) (*GitProvider, error) {
	return openGitProvider(ctx, cfg, false)
}

func openGitProvider(ctx context.Context, cfg GitConfig, localTestRemote bool) (*GitProvider, error) {
	protocol, _, _ := strings.Cut(cfg.Remote, ":")
	switch {
	case localTestRemote && filepath.IsAbs(cfg.Remote):
		protocol = "file"
	case !ValidRemote(cfg.Remote):
		return nil, ErrConfig
	}
	if !ValidBranch(cfg.Branch) || cfg.Scope.Root() == "" ||
		cfg.Timeout < 0 || cfg.Timeout > 5*time.Minute || !validHelper(protocol, cfg.CredentialHelper) {
		return nil, ErrConfig
	}
	dir, err := storeOutsideVault(cfg.StoreDir, cfg.VaultDir)
	if err != nil {
		return nil, err
	}
	git, err := exec.LookPath("git")
	if err != nil || !filepath.IsAbs(git) {
		return nil, ErrGit
	}
	timeout := cfg.Timeout
	if timeout == 0 {
		timeout = defaultTimeout
	}
	p := &GitProvider{
		git: git, dir: dir, remote: cfg.Remote, ref: "refs/heads/" + cfg.Branch,
		protocol: protocol, helper: cfg.CredentialHelper, timeout: timeout, scope: cfg.Scope,
		lease: make(chan struct{}, 1),
	}
	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	if err := p.openStore(ctx); err != nil {
		return nil, err
	}
	return p, nil
}

// begin bounds waiting for the store as well as all subprocesses in one
// operation. Cancellation while another operation runs never starts Git.
func (p *GitProvider) begin(ctx context.Context) (context.Context, func(), error) {
	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	select {
	case p.lease <- struct{}{}:
		release := func() {
			<-p.lease
			cancel()
		}
		if err := ctx.Err(); err != nil {
			release()
			return nil, nil, err
		}
		return ctx, release, nil
	case <-ctx.Done():
		cancel()
		return nil, nil, ctx.Err()
	}
}

// ValidCredentialHelper validates an explicit helper without invoking Git.
func ValidCredentialHelper(remote, helper string) bool {
	protocol, _, _ := strings.Cut(remote, ":")
	return validHelper(protocol, helper)
}

func validHelper(protocol, helper string) bool {
	if helper == "" {
		return true
	}
	if protocol != "https" {
		return false
	}
	switch helper {
	case "manager", "manager-core", "osxkeychain", "libsecret", "wincred":
		return true
	}
	return false
}

func storeOutsideVault(store, vaultPath string) (string, error) {
	if !filepath.IsAbs(store) || !filepath.IsAbs(vaultPath) || filepath.Dir(store) == store {
		return "", ErrConfig
	}
	store = filepath.Clean(store)
	parent, err := filepath.EvalSymlinks(filepath.Dir(store))
	if err != nil {
		return "", ErrStore
	}
	store = filepath.Join(parent, filepath.Base(store))
	root, err := filepath.EvalSymlinks(vaultPath)
	if err != nil {
		return "", ErrConfig
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() || pathsOverlap(root, store) {
		return "", ErrConfig
	}
	// Resolve an existing directory too, to detect platform-specific aliases.
	if resolved, err := filepath.EvalSymlinks(store); err == nil && pathsOverlap(root, resolved) {
		return "", ErrConfig
	}
	return store, nil
}

func pathsOverlap(first, second string) bool {
	// Compare case/Unicode aliases conservatively on all platforms. Use
	// filepath.Rel first so different drive letters do not appear related.
	contains := func(parent, child string) bool {
		rel, err := filepath.Rel(vault.SyncPathKey(parent), vault.SyncPathKey(child))
		return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}
	return contains(first, second) || contains(second, first)
}

func (p *GitProvider) openStore(ctx context.Context) error {
	// The marker is placed outside the object database. A failed init leaves
	// the directory unbound, so a later open fails closed.
	binding, _ := json.Marshal([4]string{"1", p.remote, p.ref, p.scope.Root()})
	err := os.Mkdir(p.dir, 0o700)
	fresh := err == nil
	if !fresh && !errors.Is(err, fs.ErrExist) {
		return ErrStore
	}
	info, err := os.Lstat(p.dir)
	if err != nil || !info.IsDir() || !privatePath(p.dir, info) {
		return ErrStore
	}
	hooks := filepath.Join(p.dir, "empty-hooks")
	objects := filepath.Join(p.dir, "objects.git")
	marker := filepath.Join(p.dir, "binding.json")
	if fresh {
		if err := os.Mkdir(hooks, 0o700); err != nil {
			return ErrStore
		}
		if _, err := p.run(ctx, nil, 4096, "init", "--bare", "--object-format=sha1", "--template=", objects); err != nil {
			return err
		}
		if err := os.Chmod(objects, 0o700); err != nil {
			return ErrStore
		}
		if err := os.WriteFile(marker, binding, 0o600); err != nil {
			return ErrStore
		}
	}
	for _, dir := range []string{hooks, objects} {
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() || !privatePath(dir, info) {
			return ErrStore
		}
	}
	entries, err := os.ReadDir(hooks)
	if err != nil || len(entries) != 0 {
		return ErrStore
	}
	info, err = os.Lstat(marker)
	if err != nil || !info.Mode().IsRegular() || info.Size() != int64(len(binding)) || !privatePath(marker, info) {
		return ErrStore
	}
	data, err := os.ReadFile(marker)
	if err != nil || !bytes.Equal(data, binding) {
		return ErrStore
	}
	value, err := p.run(ctx, nil, 32, "rev-parse", "--is-bare-repository", "--show-object-format")
	if err != nil || strings.Join(strings.Fields(string(value)), " ") != "true sha1" {
		return ErrStore
	}
	return nil
}

func privatePath(path string, before fs.FileInfo) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	actual, err := file.Stat()
	return err == nil && os.SameFile(before, actual) && syncperm.Private(file)
}

func (p *GitProvider) Fetch(ctx context.Context, previous Commit) (Snapshot, error) {
	ctx, release, err := p.begin(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	defer release()
	if previous != "" && !validCommit(previous) {
		return Snapshot{}, ErrInvalidCommit
	}
	tip, err := p.remoteTip(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	if tip == "" {
		if previous != "" {
			return Snapshot{}, ErrHistory
		}
		return Snapshot{}, nil
	}
	// The branch can advance between ls-remote and fetch. Use the commit
	// actually fetched and validate it against the caller's previous tip.
	if _, err := p.run(ctx, nil, 16<<10, "fetch", "--quiet", "--no-tags", "--no-recurse-submodules",
		"--no-write-fetch-head", "--", p.remote, "+"+p.ref+":"+fetchedRef); err != nil {
		return Snapshot{}, remoteError(ctx, err)
	}
	out, err := p.run(ctx, nil, 128, "rev-parse", "--verify", fetchedRef)
	tip = Commit(strings.TrimSpace(string(out)))
	if err != nil || !validCommit(tip) {
		return Snapshot{}, operationError(ctx, err, ErrInvalidCommit)
	}
	kind, err := p.run(ctx, nil, 16, "cat-file", "-t", string(tip))
	if err != nil || strings.TrimSpace(string(kind)) != "commit" {
		return Snapshot{}, operationError(ctx, err, ErrInvalidCommit)
	}
	// A local tracking ref is allowed to point at rewritten history. Never
	// return that snapshot as a continuation of an established replica.
	ok, err := p.contains(ctx, tip, previous)
	if err != nil {
		return Snapshot{}, err
	}
	if !ok {
		return Snapshot{}, ErrHistory
	}
	notes, err := p.readTree(ctx, tip, true)
	if err != nil {
		return Snapshot{}, err
	}
	return Snapshot{Tip: tip, Notes: notes}, nil
}

func (p *GitProvider) Publish(ctx context.Context, base, candidate Commit) error {
	ctx, release, err := p.begin(ctx)
	if err != nil {
		return err
	}
	defer release()
	if (base != "" && !validCommit(base)) || !validCommit(candidate) {
		return ErrInvalidCommit
	}
	// The individual candidate ref survives restart and only Stage creates it.
	out, err := p.run(ctx, nil, 128, "rev-parse", "--verify", candidateRefs+string(candidate))
	if err != nil || strings.TrimSpace(string(out)) != string(candidate) {
		return operationError(ctx, err, ErrInvalidCommit)
	}
	out, err = p.run(ctx, nil, 128, "rev-list", "--parents", "-n", "1", string(candidate), "--")
	fields := strings.Fields(string(out))
	if err != nil || !directChild(fields, base, candidate) {
		return operationError(ctx, err, ErrInvalidCommit)
	}
	tip, err := p.remoteTip(ctx)
	if err != nil {
		return err // no push has started
	}
	if tip == candidate {
		return nil // idempotent retry after a lost acknowledgement
	}
	if tip == "" && base != "" {
		return ErrHistory
	}
	if tip != base {
		return ErrRejected
	}
	// The operator protects the branch from rewrites/deletion. Git's normal
	// push performs its own compare-and-update for concurrent advances.
	out, err = p.run(ctx, nil, 16<<10, "push", "--porcelain", "--no-verify", "--recurse-submodules=no",
		"--", p.remote, string(candidate)+":"+p.ref)
	if err == nil {
		return nil
	}
	if bytes.Contains(out, []byte("\t[rejected] (non-fast-forward)")) ||
		bytes.Contains(out, []byte("\t[rejected] (fetch first)")) {
		return ErrRejected
	}
	// A race can happen at receive-pack after ref advertisement. On
	// failure, a fresh advertisement can distinguish rejection from a
	// successful publish with a lost acknowledgement.
	if changed, probeErr := p.remoteTip(ctx); probeErr == nil {
		if changed == candidate {
			return nil
		}
		if changed != base && bytes.Contains(out, []byte("\t[remote rejected]")) {
			return ErrRejected
		}
	}
	return errors.Join(ErrPublishUnknown, operationError(ctx, err, ErrRemote))
}

func directChild(fields []string, base, candidate Commit) bool {
	if len(fields) == 0 || fields[0] != string(candidate) {
		return false
	}
	if base == "" {
		return len(fields) == 1
	}
	return len(fields) == 2 && fields[1] == string(base)
}

func (p *GitProvider) Contains(ctx context.Context, tip, candidate Commit) (bool, error) {
	ctx, release, err := p.begin(ctx)
	if err != nil {
		return false, err
	}
	defer release()
	return p.contains(ctx, tip, candidate)
}

func (p *GitProvider) contains(ctx context.Context, tip, candidate Commit) (bool, error) {
	if (tip != "" && !validCommit(tip)) || (candidate != "" && !validCommit(candidate)) {
		return false, ErrInvalidCommit
	}
	if candidate == "" || tip == "" {
		return candidate == "", nil
	}
	_, err := p.run(ctx, nil, 128, "merge-base", "--is-ancestor", string(candidate), string(tip))
	if exitCode(err) == 1 {
		return false, nil
	}
	if err != nil {
		return false, operationError(ctx, err, ErrInvalidCommit)
	}
	return true, nil
}

func (p *GitProvider) remoteTip(ctx context.Context) (Commit, error) {
	out, err := p.run(ctx, nil, 4096, "ls-remote", "--exit-code", "--refs", "--", p.remote, p.ref)
	if exitCode(err) == 2 {
		return "", nil
	}
	if err != nil {
		return "", remoteError(ctx, err)
	}
	id, name, ok := strings.Cut(strings.TrimRight(string(out), "\r\n"), "\t")
	if !ok || name != p.ref || !validCommit(Commit(id)) {
		return "", ErrRemote
	}
	return Commit(id), nil
}

func validCommit(id Commit) bool {
	return len(id) == 40 && strings.Trim(string(id), "0123456789abcdef") == ""
}

func remoteError(ctx context.Context, err error) error {
	return operationError(ctx, err, ErrRemote)
}

func operationError(ctx context.Context, err, fallback error) error {
	if ctx.Err() != nil {
		return errors.Join(fallback, ctx.Err())
	}
	if errors.Is(err, errOutputLimit) {
		return errors.Join(fallback, errOutputLimit)
	}
	return fallback
}

func exitCode(err error) int {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode()
	}
	return -1
}
