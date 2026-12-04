package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/update"
)

func TestParseConfigCheckUpdate(t *testing.T) {
	cfg, err := parseConfig([]string{"--check-update", "--readonly-folders=/abs"}, env(nil))
	if err != nil || !cfg.CheckUpdate {
		t.Fatalf("cfg=%+v err=%v", cfg, err)
	}
	cfg, err = parseConfig([]string{"--check-update"}, env(map[string]string{"OBSIDIAN_MEMORY_ROOT": "."}))
	if err != nil || !cfg.CheckUpdate || cfg.Vault != "" {
		t.Fatalf("env must not matter: cfg=%+v err=%v", cfg, err)
	}
	cfg, err = parseConfig(nil, env(nil))
	if err != nil || cfg.CheckUpdate {
		t.Fatalf("default: %+v %v", cfg, err)
	}
}

func TestVersionLineCanonical(t *testing.T) {
	got := versionLine(update.Info{Version: "v2.0.0", Commit: "abc1234", Date: "2026-12-10T00:00:00Z"})
	if want := "obsidian-mcp v2.0.0 (commit abc1234, built 2026-12-10T00:00:00Z)"; got != want {
		t.Errorf("got %q want %q", got, want)
	}
	if got := versionLine(update.Info{Version: "dev", Commit: "none", Date: "unknown"}); !strings.HasPrefix(got, "obsidian-mcp dev (") {
		t.Errorf("dev: %q", got)
	}
}

func yes() *bool { b := true; return &b }
func no() *bool  { b := false; return &b }

func TestCheckUpdateOutput(t *testing.T) {
	info := update.Info{Version: "v2.0.0", Commit: "abc1234", Date: "2026-12-10T00:00:00Z"}
	const url = "https://github.com/nemesis312/obsidian-mcp/releases/tag/v2.0.1"
	cases := []struct {
		name string
		rep  update.Report
		want string
	}{
		{"update available", update.Report{Latest: "v2.0.1", UpdateAvailable: yes(), ReleaseURL: url},
			"latest release: v2.0.1, update available: " + url},
		{"up to date", update.Report{Latest: "v2.0.0", UpdateAvailable: no(), ReleaseURL: url},
			"latest release: v2.0.0, up to date"},
		{"unknown", update.Report{Latest: "unknown", Reason: "the request timed out"},
			"latest release: unknown (the request timed out)"},
		{"dev", update.Report{Latest: "v2.0.1", ReleaseURL: url, Reason: "development build"},
			"latest release: v2.0.1 (development build), see " + url},
	}
	for _, c := range cases {
		var out bytes.Buffer
		called := 0
		checkUpdate(context.Background(), &out, info, func(ctx context.Context, cur update.Info) update.Report {
			called++
			if cur != info {
				t.Errorf("%s: info %+v", c.name, cur)
			}
			if _, ok := ctx.Deadline(); !ok {
				t.Errorf("%s: no deadline", c.name)
			}
			return c.rep
		})
		lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
		if called != 1 || len(lines) != 2 {
			t.Fatalf("%s: called %d, output %q", c.name, called, out.String())
		}
		if lines[0] != versionLine(info) || lines[1] != c.want {
			t.Errorf("%s: got %q", c.name, lines)
		}
	}
}

func TestServerInfoVersion(t *testing.T) {
	s := newMCPServer(update.Info{Version: "v2.0.0"})
	msg := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}`
	resp := s.HandleMessage(context.Background(), json.RawMessage(msg))
	raw, err := json.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Result struct {
			ServerInfo struct{ Name, Version string } `json:"serverInfo"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if out.Result.ServerInfo.Version != "v2.0.0" || out.Result.ServerInfo.Name != "obsidian-mcp" {
		t.Errorf("serverInfo = %+v (%s)", out.Result.ServerInfo, raw)
	}
}

func TestParseConfigNoUpdateCheck(t *testing.T) {
	for val, want := range map[string]bool{"1": true, " 1 ": true, "true": true, "TRUE": true, "True": true, "yes": true, "YES": true, "": false, "0": false, "false": false, "no": false, "2": false} {
		cfg, err := parseConfig(nil, env(map[string]string{"OBSIDIAN_MCP_NO_UPDATE_CHECK": val}))
		if err != nil || cfg.NoUpdateCheck != want {
			t.Errorf("%q: %v, %v", val, cfg.NoUpdateCheck, err)
		}
	}
}
