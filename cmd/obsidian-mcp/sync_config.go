package main

import (
	"errors"
	"flag"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"
)

const (
	envSyncEnabled    = "OBSIDIAN_SYNC_ENABLED"
	envSyncRepo       = "OBSIDIAN_SYNC_REPO"
	envSyncBranch     = "OBSIDIAN_SYNC_BRANCH"
	envSyncInterval   = "OBSIDIAN_SYNC_INTERVAL"
	envSyncSharedRoot = "OBSIDIAN_SYNC_SHARED_ROOT"
)

type syncConfig struct {
	Repo     string
	Branch   string
	Interval time.Duration
	Jitter   time.Duration // upper bound for the future worker
	Scope    vault.SyncScope
}

type syncFlags struct {
	enabled, repo, branch, interval, sharedRoot string
}

func addSyncFlags(fs *flag.FlagSet) *syncFlags {
	f := new(syncFlags)
	fs.StringVar(&f.enabled, "sync-enabled", "", "Configure shared memory sync (true or false, default false, env "+envSyncEnabled+")")
	fs.StringVar(&f.repo, "sync-repo", "", "Shared repository SSH or HTTPS URL without credentials (env "+envSyncRepo+")")
	fs.StringVar(&f.branch, "sync-branch", "", "Branch name of the shared repository (env "+envSyncBranch+")")
	fs.StringVar(&f.interval, "sync-interval", "", "Shared sync interval, default 5m (env "+envSyncInterval+")")
	fs.StringVar(&f.sharedRoot, "sync-shared-root", "", "Explicit vault-relative shared folder (env "+envSyncSharedRoot+")")
	return f
}

func (f *syncFlags) config(getenv func(string) string) (*syncConfig, error) {
	value := func(flag, key string) string {
		if flag != "" {
			return flag
		}
		return getenv(key)
	}
	switch strings.ToLower(strings.TrimSpace(value(f.enabled, envSyncEnabled))) {
	case "", "false", "0", "no":
		return nil, nil
	case "true", "1", "yes":
	default:
		return nil, errors.New("sync: --sync-enabled must be true or false")
	}

	repo := value(f.repo, envSyncRepo)
	if !validSyncRepo(repo) {
		return nil, errors.New("sync: --sync-repo must be an explicit ssh:// or https:// repository URL without credentials, query, or fragment")
	}
	branch := value(f.branch, envSyncBranch)
	if !validSyncBranch(branch) {
		return nil, errors.New("sync: --sync-branch must be a valid branch name")
	}
	const jitter = 30 * time.Second
	interval := 5 * time.Minute
	if raw := value(f.interval, envSyncInterval); raw != "" {
		var err error
		interval, err = time.ParseDuration(raw)
		if err != nil || interval < time.Second || interval > time.Duration(1<<63-1)-jitter {
			return nil, errors.New("sync: --sync-interval must be a duration of at least 1s with room for scheduling jitter")
		}
	}
	scope, err := vault.NewSyncScope(value(f.sharedRoot, envSyncSharedRoot))
	if err != nil {
		return nil, err
	}
	return &syncConfig{Repo: repo, Branch: branch, Interval: interval, Jitter: jitter, Scope: scope}, nil
}

// validSyncRepo recognizes an intentionally narrow set of absolute Git URLs.
// Parse and validate only. Never echo the input or the parser error: either
// can include credentials the operator mistakenly put in the URL.
func validSyncRepo(raw string) bool {
	if len(raw) > 2048 || strings.ContainsAny(raw, "?#%") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.HasPrefix(raw, u.Scheme+"://") || !validSyncHost(u) {
		return false
	}
	switch u.Scheme {
	case "https":
		if u.User != nil {
			return false
		}
	case "ssh":
		if u.User != nil {
			if _, password := u.User.Password(); password || !validSyncAtom(u.User.Username()) || strings.HasPrefix(u.User.Username(), "-") {
				return false
			}
		}
	default:
		return false
	}
	for _, part := range strings.Split(strings.TrimPrefix(u.Path, "/"), "/") {
		if !validSyncAtom(part) || part == "." || part == ".." {
			return false
		}
	}
	return u.Path != ""
}

// Host syntax permits DNS/IPv4 names or bracketed IPv6 addresses.
func validSyncHost(u *url.URL) bool {
	host := u.Hostname()
	authority := host
	if strings.Contains(host, ":") {
		addr, err := netip.ParseAddr(host)
		if err != nil || !addr.Is6() {
			return false
		}
		authority = "[" + host + "]"
	} else if !validSyncDNSName(host) {
		return false
	}

	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return false
		}
		authority += ":" + port
	}
	return u.Host == authority
}

func validSyncDNSName(host string) bool {
	host = strings.TrimSuffix(host, ".") // a fully qualified DNS name
	for _, label := range strings.Split(host, ".") {
		if len(label) > 63 || !validSyncAtom(label) || strings.ContainsRune(label, '_') ||
			strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return false
		}
	}
	return len(host) <= 253
}

// Git's branch syntax, narrowed to portable ASCII letters, digits and
// ._- within each slash-separated component. No refspecs or special HEAD.
func validSyncBranch(branch string) bool {
	if len(branch) > 255 || strings.HasPrefix(branch, "-") || strings.HasPrefix(branch, "refs/") ||
		branch == "HEAD" || strings.Contains(branch, "..") || strings.HasSuffix(branch, ".") {
		return false
	}
	for _, part := range strings.Split(branch, "/") {
		if !validSyncAtom(part) || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}

func validSyncAtom(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("._-", c)) {
			return false
		}
	}
	return true
}
