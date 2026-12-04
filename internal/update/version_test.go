package update_test

import (
	"runtime/debug"
	"strings"
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/update"
)

func fakeBuildInfo(main string) func() (*debug.BuildInfo, bool) {
	return func() (*debug.BuildInfo, bool) {
		return &debug.BuildInfo{
			Main: debug.Module{Version: main},
			Settings: []debug.BuildSetting{
				{Key: "vcs.revision", Value: "0123456789abcdef0123456789abcdef01234567"},
				{Key: "vcs.time", Value: "2026-12-03T12:00:00Z"},
				{Key: "vcs.modified", Value: "false"},
			},
		}, true
	}
}

func TestResolveLdflagsWin(t *testing.T) {
	info := update.Resolve("2.0.0", "abc1234", "2026-12-10T00:00:00Z", fakeBuildInfo("v9.9.9"))
	if info.Version != "v2.0.0" || info.Source != "ldflags" || info.Commit != "abc1234" || info.Date != "2026-12-10T00:00:00Z" {
		t.Errorf("got %+v", info)
	}
	if info.GoVersion == "" {
		t.Error("GoVersion empty")
	}
}

func TestResolveBuildInfoFallback(t *testing.T) {
	info := update.Resolve("dev", "none", "unknown", fakeBuildInfo("v2.0.0"))
	if info.Version != "v2.0.0" || info.Source != "buildinfo" {
		t.Errorf("got %+v", info)
	}
	if info.Commit != "0123456789ab" || info.Date != "2026-12-03T12:00:00Z" {
		t.Errorf("commit/date: %+v", info)
	}
	for _, mv := range []string{"(devel)", ""} {
		info := update.Resolve("dev", "none", "unknown", fakeBuildInfo(mv))
		if info.Version != "dev" || info.Source != "none" {
			t.Errorf("main %q: %+v", mv, info)
		}
	}
	info = update.Resolve("dev", "none", "unknown", nil)
	if info.Version != "dev" || info.Source != "none" {
		t.Errorf("nil read: %+v", info)
	}
	info = update.Resolve("dev", "none", "unknown", func() (*debug.BuildInfo, bool) { return nil, false })
	if info.Version != "dev" {
		t.Errorf("not ok: %+v", info)
	}
	info = update.Resolve("dev", "none", "unknown", func() (*debug.BuildInfo, bool) { return nil, true })
	if info.Version != "dev" {
		t.Errorf("nil info: %+v", info)
	}
}

func TestResolveDescribeVersion(t *testing.T) {
	info := update.Resolve("v2.0.0-3-gabc1234-dirty", "abc1234", "x", nil)
	if info.Version != "v2.0.0+3.gabc1234.dirty" {
		t.Errorf("got %q", info.Version)
	}
}

func TestResolveBoundsLongInput(t *testing.T) {
	info := update.Resolve(strings.Repeat("x", 5000), "none", "unknown", nil)
	if len(info.Version) > 128 {
		t.Errorf("version not bounded: %d", len(info.Version))
	}
}
