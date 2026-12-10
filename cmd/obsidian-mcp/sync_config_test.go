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
			key, _, _ := strings.Cut(strings.ToUpper(e), "=")
			if !strings.HasPrefix(key, "OBSIDIAN_") && key != "PATH" && key != "HOME" &&
				key != "XDG_CONFIG_HOME" && key != "APPDATA" {
				cmd.Env = append(cmd.Env, e)
			}
		}
		configHome := t.TempDir()
		cmd.Env = append(cmd.Env, child+"=1", "PATH="+t.TempDir(), "HOME="+configHome,
			"XDG_CONFIG_HOME="+configHome, "APPDATA="+configHome)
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
	extra := []string{"memory_conflicts", "memory_resolve_conflict", "memory_sync", "memory_sync_status"}
	expected := append(slices.Clone(personalTools), extra...)
	slices.Sort(expected)
	if !slices.Equal(expected, sharedTools) {
		t.Fatal("only the four sync tools should be added to the opted-in instance")
	}
	_, log, err := run(t, shared, append(flags, "--memory-root=elsewhere", "--readonly-folders=memory/protected")...)
	if err == nil || !strings.Contains(log, "overlaps a read-only folder") || strings.Contains(log, repo) {
		t.Fatalf("overlapping startup: %v, %s", err, log)
	}
	if _, err := os.Stat(filepath.Join(personal, ".obsidian-mcp")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("disabled startup touched sync state: %v", err)
	}
}
