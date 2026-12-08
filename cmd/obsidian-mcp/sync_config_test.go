package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSyncConfigPrecedence(t *testing.T) {
	root := t.TempDir()
	settings := map[string]string{
		"OBSIDIAN_VAULT_PATH": root,
		envSyncEnabled:        "true",
		envSyncRepo:           "ssh://git@example.invalid/team/memory.git",
		envSyncBranch:         "team/main",
		envSyncInterval:       "8m",
		envSyncSharedRoot:     "shared/memory",
	}
	cfg, err := parseConfig(nil, env(settings))
	if err != nil || cfg.Vault != root || cfg.Sync == nil {
		t.Fatalf("enabled via environment: %v", err)
	}
	s := cfg.Sync
	if s.Repo != settings[envSyncRepo] || s.Branch != "team/main" || s.Interval != 8*time.Minute ||
		s.Jitter != 30*time.Second || s.Scope.Root() != "shared/memory" {
		t.Fatal("environment settings were not preserved")
	}

	args := []string{"--vault", root, "--sync-enabled=true", "--sync-repo=https://example.invalid/repo.git",
		"--sync-branch=memory", "--sync-interval=3m", "--sync-shared-root=memory"}
	settings[envSyncEnabled] = "false"
	cfg, err = parseConfig(args, env(settings))
	if err != nil || cfg.Sync == nil || cfg.Sync.Repo != "https://example.invalid/repo.git" ||
		cfg.Sync.Branch != "memory" || cfg.Sync.Interval != 3*time.Minute || cfg.Sync.Scope.Root() != "memory" {
		t.Fatalf("flags did not take precedence: %v", err)
	}

	settings[envSyncEnabled] = "true"
	settings[envSyncInterval] = ""
	cfg, err = parseConfig([]string{"--sync-repo="}, env(settings))
	if err != nil || cfg.Sync == nil || cfg.Sync.Repo != settings[envSyncRepo] || cfg.Sync.Interval != 5*time.Minute {
		t.Fatalf("empty flag and interval default: %v", err)
	}

	settings[envSyncRepo] = "invalid"
	cfg, err = parseConfig([]string{"--sync-enabled=false"}, env(settings))
	if err != nil || cfg.Sync != nil {
		t.Fatalf("explicit false should win and ignore other sync settings: %v", err)
	}
	delete(settings, envSyncEnabled)
	cfg, err = parseConfig(nil, env(settings))
	if err != nil || cfg.Sync != nil {
		t.Fatalf("sync must require opt-in: %v", err)
	}
	for _, flag := range []string{"--version", "--check-update"} {
		cfg, err = parseConfig([]string{flag, "--sync-enabled=invalid"}, env(settings))
		if err != nil || cfg.Sync != nil {
			t.Fatalf("%s must ignore sync configuration: %v", flag, err)
		}
	}
}

func TestSyncConfigRejectsInvalidSettings(t *testing.T) {
	const marker = "test-value-do-not-echo"
	for _, tc := range []struct {
		name, key, value, errorContains string
	}{
		{"activation typo", envSyncEnabled, marker, "--sync-enabled"},
		{"missing repo", envSyncRepo, "", "--sync-repo"},
		{"HTTPS user info", envSyncRepo, "https://pat:" + marker + "@example.invalid/repo", "--sync-repo"},
		{"SSH password", envSyncRepo, "ssh://git:" + marker + "@example.invalid/repo", "--sync-repo"},
		{"query", envSyncRepo, "https://example.invalid/repo?" + marker, "--sync-repo"},
		{"bad branch", envSyncBranch, marker + ":other", "--sync-branch"},
		{"missing branch", envSyncBranch, "", "--sync-branch"},
		{"bad duration", envSyncInterval, marker, "--sync-interval"},
		{"too short", envSyncInterval, "500ms", "--sync-interval"},
		{"no room for jitter", envSyncInterval, "2562047h47m16.854775807s", "--sync-interval"},
		{"missing scope", envSyncSharedRoot, "", "--sync-shared-root"},
		{"vault root", envSyncSharedRoot, ".", "--sync-shared-root"},
		{"absolute scope", envSyncSharedRoot, "/" + marker, "--sync-shared-root"},
		{"no explicit vault", "OBSIDIAN_VAULT_PATH", "", "--vault"},
		{"relative vault", "OBSIDIAN_VAULT_PATH", marker, "--vault"},
		{"UNC vault", "OBSIDIAN_VAULT_PATH", `\\server\share`, "--vault"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settings := map[string]string{"OBSIDIAN_VAULT_PATH": t.TempDir(), envSyncEnabled: "true",
				envSyncRepo: "https://example.invalid/repo.git", envSyncBranch: "main", envSyncSharedRoot: "memory"}
			settings[tc.key] = tc.value
			cfg, err := parseConfig(nil, env(settings))
			if err == nil || cfg.Sync != nil || !strings.Contains(err.Error(), tc.errorContains) ||
				strings.Contains(err.Error(), marker) {
				t.Fatalf("expected a redacted error for %s", tc.name)
			}
		})
	}
}

func TestSyncGitSettings(t *testing.T) {
	for _, raw := range []string{
		"https://example.invalid/repo.git", "https://host.example.:8443/team/repo.git",
		"ssh://git@example.invalid:2222/team/repo.git", "ssh://192.0.2.1/team/repo.git",
		"ssh://git@[2001:db8::1]:2222/memory.git",
	} {
		if !validSyncRepo(raw) {
			t.Errorf("rejected valid URL %q", raw)
		}
	}
	for _, raw := range []string{
		"git@example.invalid:repo.git", "file:///repo.git", "ext::git", "http://example.invalid/repo",
		"https:///repo", "https://example.invalid", "https://example.invalid:/repo", "https://example.invalid:0/repo",
		"https://example.invalid:65536/repo", "https://[bogus]/repo", "https://[192.0.2.1]/repo",
		"https://example.invalid/repo//x", "https://example.invalid/../repo", "https://example.invalid/%2e%2e/repo",
		"https://example.invalid/repo#", "ssh://-git@example.invalid/repo", "ssh://git@example.invalid/~repo",
	} {
		if validSyncRepo(raw) {
			t.Errorf("accepted invalid URL %q", raw)
		}
	}
	for _, name := range []string{"main", "sync/alpha-1", "ob.team/_shared"} {
		if !validSyncBranch(name) {
			t.Errorf("rejected valid branch %q", name)
		}
	}
	for _, name := range []string{"", "HEAD", "refs/heads/main", "-main", "a//b", ".private/x", "x.lock/y",
		"a..b", "end.", "@{-1}", "main:other", "team/*", "a\\b", "a\nb", "a b"} {
		if validSyncBranch(name) {
			t.Errorf("accepted invalid branch %q", name)
		}
	}
}

// Re-exec the test binary to exercise the real main and its stdio boundary
// without building another binary or requiring Git or network access.
func TestSyncStartupProcess(t *testing.T) {
	const child = "OBS_MCP_TEST_SYNC_CHILD"
	if os.Getenv(child) == "1" {
		os.Args = append(os.Args[:1], os.Args[3:]...)
		main()
		os.Exit(0)
	}
	personal, shared := t.TempDir(), t.TempDir()
	for _, d := range []string{personal, shared} {
		if err := os.MkdirAll(filepath.Join(d, "memory", "protected"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	const repo = "https://example.invalid/team/memory.git"
	run := func(t *testing.T, root string, flags ...string) ([]string, string, error) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		args := append([]string{"-test.run=^TestSyncStartupProcess$", "--", "--vault", root}, flags...)
		cmd := exec.CommandContext(ctx, os.Args[0], args...)
		for _, e := range os.Environ() {
			if !strings.HasPrefix(strings.ToUpper(e), "OBSIDIAN_") && !strings.HasPrefix(strings.ToUpper(e), "PATH=") {
				cmd.Env = append(cmd.Env, e)
			}
		}
		cmd.Env = append(cmd.Env, child+"=1", "PATH="+t.TempDir())
		cmd.Stdin = strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}` + "\n")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			if len(out) != 0 {
				t.Error("failed startup wrote to stdout")
			}
			return nil, stderr.String(), err
		}
		var response struct {
			Result struct {
				Tools []struct{ Name string } `json:"tools"`
			} `json:"result"`
		}
		if err := json.Unmarshal(out, &response); err != nil || len(response.Result.Tools) == 0 {
			t.Fatalf("expected a JSON-RPC tool list: %v", err)
		}
		var names []string
		for _, tool := range response.Result.Tools {
			names = append(names, tool.Name)
		}
		slices.Sort(names)
		return names, stderr.String(), nil
	}
	flags := []string{"--sync-enabled=true", "--sync-repo=" + repo, "--sync-branch=main", "--sync-shared-root=memory"}
	var personalTools, sharedTools []string
	t.Run("independent instances", func(t *testing.T) {
		t.Run("personal", func(t *testing.T) {
			t.Parallel()
			names, log, err := run(t, personal)
			if err != nil || strings.Contains(log, "shared sync") {
				t.Fatalf("personal startup: %v, %s", err, log)
			}
			personalTools = names
		})
		t.Run("shared", func(t *testing.T) {
			t.Parallel()
			names, log, err := run(t, shared, flags...)
			if err != nil || !strings.Contains(log, "configuration validated") || strings.Contains(log, repo) {
				t.Fatalf("shared startup: %v, %s", err, log)
			}
			sharedTools = names
		})
	})
	if !slices.Equal(personalTools, sharedTools) {
		t.Fatal("sync settings changed the MCP tool list")
	}
	_, log, err := run(t, shared, append(flags, "--memory-root=elsewhere", "--readonly-folders=memory/protected")...)
	if err == nil || !strings.Contains(log, "overlaps a read-only folder") || strings.Contains(log, repo) {
		t.Fatalf("overlapping startup: %v, %s", err, log)
	}
	for _, d := range []string{personal, shared} {
		if _, err := os.Stat(filepath.Join(d, ".obsidian-mcp")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("startup touched sync state: %v", err)
		}
	}
}
