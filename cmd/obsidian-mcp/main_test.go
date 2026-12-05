package main

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestParseConfig(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		env      map[string]string
		wantRO   []string
		wantMem  string
		wantErr  string // a substring; "" means no error
		wantVers bool
	}{
		{name: "empty default", wantRO: []string{}},
		{name: "flag", args: []string{"--readonly-folders", "raw,inbox/clips"}, wantRO: []string{"raw", "inbox/clips"}},
		{name: "env", env: map[string]string{"OBSIDIAN_READONLY_FOLDERS": "raw, wiki/src"}, wantRO: []string{"raw", "wiki/src"}},
		{name: "flag beats env", args: []string{"--readonly-folders=raw"}, env: map[string]string{"OBSIDIAN_READONLY_FOLDERS": "other"}, wantRO: []string{"raw"}},
		{name: "empty flag does not switch the protection off", args: []string{"--readonly-folders="}, env: map[string]string{"OBSIDIAN_READONLY_FOLDERS": "other"}, wantRO: []string{"other"}},
		{name: "normalized and deduplicated", args: []string{`--readonly-folders=./raw/,RAW,sub\dir`}, wantRO: []string{"raw", "sub/dir"}},
		{name: "memory root from env", env: map[string]string{"OBSIDIAN_MEMORY_ROOT": "mem"}, wantRO: []string{}, wantMem: "mem"},
		{name: "memory root flag beats env", args: []string{"--memory-root", "a"}, env: map[string]string{"OBSIDIAN_MEMORY_ROOT": "b"}, wantRO: []string{}, wantMem: "a"},
		{name: "memory root outside read-only is fine", args: []string{"--readonly-folders=raw", "--memory-root=memory"}, wantRO: []string{"raw"}, wantMem: "memory"},
		{name: "memory root is the vault root", args: []string{"--memory-root=."}, wantErr: "vault root"},
		{name: "memory root is the vault root, from env", env: map[string]string{"OBSIDIAN_MEMORY_ROOT": "./"}, wantErr: "vault root"},

		{name: "absolute entry", args: []string{"--readonly-folders=/etc"}, wantErr: "absolute"},
		{name: "drive entry", args: []string{`--readonly-folders=C:\x`}, wantErr: "absolute"},
		{name: "dot dot", args: []string{"--readonly-folders=a/../.."}, wantErr: ".."},
		{name: "vault root", args: []string{"--readonly-folders=."}, wantErr: "vault root"},
		{name: "empty entry", args: []string{"--readonly-folders=raw,,x"}, wantErr: "empty"},
		{name: "protected", args: []string{"--readonly-folders=.obsidian"}, wantErr: "protected"},
		{name: "protected git", args: []string{"--readonly-folders=.git/x"}, wantErr: "protected"},
		{name: "memory root inside read-only", args: []string{"--readonly-folders=raw", "--memory-root=raw/mem"}, wantErr: "memory root"},
		{name: "read-only inside memory root", args: []string{"--readonly-folders=mem/raw", "--memory-root=mem"}, wantErr: "memory root"},
		{name: "memory root conflict from env", args: []string{"--readonly-folders=RAW"}, env: map[string]string{"OBSIDIAN_MEMORY_ROOT": "raw/m"}, wantErr: "memory root"},
		{name: "bad memory root", args: []string{"--memory-root=../x"}, wantErr: ".."},
		{name: "too many", args: []string{"--readonly-folders=" + strings.Repeat("a,", vault.MaxReadOnlyFolders) + "z"}, wantErr: "maximum"},
		{name: "default memory root as read-only", args: []string{"--readonly-folders=memory"}, wantErr: "memory root"},
		{name: "inside the default memory root", args: []string{"--readonly-folders=Memory/x"}, wantErr: "memory root"},
		{name: "default memory root inside read-only", args: []string{"--readonly-folders=memory"}, env: map[string]string{"OBSIDIAN_MEMORY_ROOT": "elsewhere"}, wantRO: []string{"memory"}, wantMem: "elsewhere"},
		{name: "unknown flag", args: []string{"--nope"}, wantErr: "nope"},
	}
	for _, c := range cases {
		if c.wantErr == "" && c.wantMem == "" {
			c.wantMem = "memory" // the default root
		}
		t.Run(c.name, func(t *testing.T) {
			cfg, err := parseConfig(c.args, env(c.env))
			if c.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantErr) {
					t.Fatalf("err = %v, want one containing %q", err, c.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(cfg.ReadOnly, c.wantRO) {
				t.Errorf("ReadOnly = %#v, want %#v", cfg.ReadOnly, c.wantRO)
			}
			if cfg.MemoryRoot != c.wantMem {
				t.Errorf("MemoryRoot = %q, want %q", cfg.MemoryRoot, c.wantMem)
			}
			if cfg.ShowVersion != c.wantVers {
				t.Errorf("ShowVersion = %v", cfg.ShowVersion)
			}
		})
	}
}

// --version answers whatever the other settings say.
func TestVersionIgnoresBadSettings(t *testing.T) {
	cfg, err := parseConfig([]string{"--version", "--memory-root=."}, env(map[string]string{"OBSIDIAN_READONLY_FOLDERS": "/abs,,../x"}))
	if err != nil || !cfg.ShowVersion {
		t.Fatalf("cfg %+v err %v", cfg, err)
	}
}

func TestParseConfigVaultFlag(t *testing.T) {
	cfg, err := parseConfig([]string{"--vault", "/some/vault"}, env(nil))
	if err != nil || cfg.Vault != "/some/vault" {
		t.Fatalf("vault = %q err %v", cfg.Vault, err)
	}
}

func TestStartupReport(t *testing.T) {
	dir := t.TempDir()
	v, err := vault.New(dir, vault.WithReadOnlyFolders([]string{"raw", "not/there"}))
	if err != nil {
		t.Fatal(err)
	}
	lines := startupLines(v)
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "obsidian-mcp: read-only folders: raw, not/there") {
		t.Errorf("missing the list line: %q", lines)
	}
	if !strings.Contains(joined, "warning") || !strings.Contains(joined, "not/there") {
		t.Errorf("a missing folder must give a warning: %q", lines)
	}
	if strings.Contains(joined, v.Root()) {
		t.Errorf("a startup line holds the vault root: %q", lines)
	}

	plain, err := vault.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if got := startupLines(plain); len(got) != 0 {
		t.Errorf("no read-only folder, no lines; got %q", got)
	}
}

func TestShutdownError(t *testing.T) {
	boom := errors.New("boom")
	for _, tc := range []struct {
		name string
		in   error
		want error
	}{
		{"nil", nil, nil},
		{"canceled", context.Canceled, nil},
		{"wrapped canceled", fmt.Errorf("listen: %w", context.Canceled), nil},
		{"other", boom, boom},
		{"deadline", context.DeadlineExceeded, context.DeadlineExceeded},
	} {
		if got := shutdownError(tc.in); !errors.Is(got, tc.want) && got != tc.want {
			t.Errorf("%s: shutdownError(%v) = %v, want %v", tc.name, tc.in, got, tc.want)
		}
	}
}
