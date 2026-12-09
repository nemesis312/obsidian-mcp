package main

import (
	"errors"
	"flag"
	"strings"
	"time"

	memorysync "github.com/nemesis312/obsidian-mcp/v2/internal/sync"
	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"
)

const (
	envSyncEnabled          = "OBSIDIAN_SYNC_ENABLED"
	envSyncRepo             = "OBSIDIAN_SYNC_REPO"
	envSyncBranch           = "OBSIDIAN_SYNC_BRANCH"
	envSyncInterval         = "OBSIDIAN_SYNC_INTERVAL"
	envSyncSharedRoot       = "OBSIDIAN_SYNC_SHARED_ROOT"
	envSyncCredentialHelper = "OBSIDIAN_SYNC_CREDENTIAL_HELPER"
)

type syncConfig struct {
	Repo             string
	Branch           string
	Interval         time.Duration
	Jitter           time.Duration
	CredentialHelper string
	Scope            vault.SyncScope
}

type syncFlags struct {
	enabled, repo, branch, interval, sharedRoot, helper string
}

func addSyncFlags(fs *flag.FlagSet) *syncFlags {
	f := new(syncFlags)
	fs.StringVar(&f.enabled, "sync-enabled", "", "Configure shared memory sync (true or false, default false, env "+envSyncEnabled+")")
	fs.StringVar(&f.repo, "sync-repo", "", "Shared repository SSH or HTTPS URL without credentials (env "+envSyncRepo+")")
	fs.StringVar(&f.branch, "sync-branch", "", "Branch name of the shared repository (env "+envSyncBranch+")")
	fs.StringVar(&f.interval, "sync-interval", "", "Shared sync interval, default 5m (env "+envSyncInterval+")")
	fs.StringVar(&f.sharedRoot, "sync-shared-root", "", "Explicit vault-relative shared folder (env "+envSyncSharedRoot+")")
	fs.StringVar(&f.helper, "sync-credential-helper", "", "Installed HTTPS credential helper (env "+envSyncCredentialHelper+")")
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
	if !memorysync.ValidRemote(repo) {
		return nil, errors.New("sync: --sync-repo must be an explicit ssh:// or https:// repository URL without credentials, query, or fragment")
	}
	branch := value(f.branch, envSyncBranch)
	if !memorysync.ValidBranch(branch) {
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
	helper := value(f.helper, envSyncCredentialHelper)
	if !memorysync.ValidCredentialHelper(repo, helper) {
		return nil, errors.New("sync: --sync-credential-helper must be an allowed HTTPS credential helper")
	}
	return &syncConfig{Repo: repo, Branch: branch, Interval: interval, Jitter: jitter, Scope: scope, CredentialHelper: helper}, nil
}
