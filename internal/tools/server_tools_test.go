package tools_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/tools"
	"github.com/nemesis312/obsidian-mcp/v2/internal/update"
)

func init() {
	declareSweep("get_server_version", sweepConfig{})
}

// noNetworkReason is what the check TestMain installs says: the suite never
// reaches the network, because the check that dials is replaced as a whole.
const noNetworkReason = "the test suite has no network"

// failingCheck is what TestMain installs.
func failingCheck(ctx context.Context, cur update.Info) update.Report {
	return update.Report{Current: cur, Latest: "unknown", Reason: noNetworkReason}
}

type versionOut struct {
	Name            string   `json:"name"`
	Version         string   `json:"version"`
	Commit          string   `json:"commit"`
	Date            string   `json:"date"`
	GoVersion       string   `json:"go_version"`
	LatestChecked   bool     `json:"latest_checked"`
	Latest          string   `json:"latest"`
	UpdateAvailable *bool    `json:"update_available"`
	ReleaseURL      string   `json:"release_url"`
	HowToUpdate     string   `json:"how_to_update"`
	Notes           []string `json:"notes"`
}

func callVersion(t *testing.T, e *env, args map[string]any) versionOut {
	t.Helper()
	text, isErr := e.call("get_server_version", args)
	if isErr {
		t.Fatalf("get_server_version: %s", text)
	}
	var out versionOut
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("%v: %.300s", err, text)
	}
	return out
}

// useFake installs a counting fake for the checker and the build info.
func useFake(t *testing.T, latest string, reason string) *atomic.Int32 {
	t.Helper()
	var calls atomic.Int32
	restore := tools.SetLatestCheckForTest(func(ctx context.Context, cur update.Info) update.Report {
		calls.Add(1)
		rep := update.Report{Current: cur, Latest: "unknown", Reason: reason}
		if latest != "" {
			rep.Latest, rep.Reason = latest, ""
			rep.ReleaseURL = "https://github.com/nemesis312/obsidian-mcp/releases/tag/" + latest
			if c, err := update.Compare(cur.Version, latest); err == nil {
				up := c < 0
				rep.UpdateAvailable = &up
			}
		}
		return rep
	})
	t.Cleanup(restore)
	tools.SetBuildInfo(update.Info{Version: "v2.0.0", Commit: "abc1234", Date: "2026-12-10T00:00:00Z", GoVersion: "go1.26.1"})
	t.Cleanup(func() { tools.SetBuildInfo(update.Info{Version: "dev", Commit: "none", Date: "unknown"}) })
	return &calls
}

func TestGetServerVersionNoNetworkByDefault(t *testing.T) {
	calls := useFake(t, "v2.0.1", "")
	e := newEnv(t)
	for _, args := range []map[string]any{{}, {"check_latest": false}} {
		out := callVersion(t, e, args)
		if out.Name != "obsidian-mcp" || out.Version != "v2.0.0" || out.Commit != "abc1234" || out.Date != "2026-12-10T00:00:00Z" || out.GoVersion == "" {
			t.Errorf("got %+v", out)
		}
		if out.LatestChecked || out.UpdateAvailable != nil || out.Latest != "" {
			t.Errorf("no check was asked for: %+v", out)
		}
		if !strings.Contains(out.HowToUpdate, "github.com/nemesis312/obsidian-mcp/v2/cmd/obsidian-mcp@latest") || !strings.Contains(out.HowToUpdate, "releases") {
			t.Errorf("how_to_update = %q", out.HowToUpdate)
		}
	}
	if calls.Load() != 0 {
		t.Errorf("%d checks without check_latest", calls.Load())
	}
}

func TestGetServerVersionCheckLatest(t *testing.T) {
	cases := []struct {
		name, latest, reason string
		wantUpdate           *bool
		wantLatest           string
	}{
		{"newer", "v2.0.1", "", ptrBool(true), "v2.0.1"},
		{"equal", "v2.0.0", "", ptrBool(false), "v2.0.0"},
		{"older", "v1.9.0", "", ptrBool(false), "v1.9.0"},
		{"unknown", "", "the request timed out", nil, "unknown"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			calls := useFake(t, c.latest, c.reason)
			out := callVersion(t, newEnv(t), map[string]any{"check_latest": true})
			if calls.Load() != 1 || !out.LatestChecked || out.Latest != c.wantLatest {
				t.Errorf("calls=%d %+v", calls.Load(), out)
			}
			if (out.UpdateAvailable == nil) != (c.wantUpdate == nil) || (c.wantUpdate != nil && *out.UpdateAvailable != *c.wantUpdate) {
				t.Errorf("update_available = %v", out.UpdateAvailable)
			}
			if c.latest != "" && !strings.HasPrefix(out.ReleaseURL, "https://github.com/nemesis312/obsidian-mcp/releases/") {
				t.Errorf("release_url = %q", out.ReleaseURL)
			}
			joined := strings.Join(out.Notes, " ")
			if c.reason != "" && !strings.Contains(joined, c.reason) {
				t.Errorf("the reason is not in the notes: %v", out.Notes)
			}
			if c.wantUpdate != nil && *c.wantUpdate && !strings.Contains(joined, "never updates itself") {
				t.Errorf("an available update must say the server never updates itself: %v", out.Notes)
			}
		})
	}
}

func ptrBool(b bool) *bool { return &b }

func TestGetServerVersionDisabledByEnv(t *testing.T) {
	calls := useFake(t, "v2.0.1", "")
	tools.DisableUpdateCheck(true)
	t.Cleanup(func() { tools.DisableUpdateCheck(false) })
	out := callVersion(t, newEnv(t), map[string]any{"check_latest": true})
	if calls.Load() != 0 {
		t.Fatal("a request was made although the check is disabled")
	}
	if out.Latest != "unknown" || out.UpdateAvailable != nil || out.LatestChecked {
		t.Errorf("got %+v", out)
	}
	if !strings.Contains(strings.Join(out.Notes, " "), "update check disabled by OBSIDIAN_MCP_NO_UPDATE_CHECK") {
		t.Errorf("notes: %v", out.Notes)
	}
}

func TestGetServerVersionAnnotations(t *testing.T) {
	tool := newEnv(t).s.GetTool("get_server_version")
	if tool == nil {
		t.Fatal("get_server_version is not registered")
	}
	a := tool.Tool.Annotations
	if a.ReadOnlyHint == nil || !*a.ReadOnlyHint || a.IdempotentHint == nil || !*a.IdempotentHint ||
		a.DestructiveHint == nil || *a.DestructiveHint || a.OpenWorldHint == nil || !*a.OpenWorldHint {
		t.Errorf("annotations: %+v", a)
	}
	d := tool.Tool.Description
	for _, want := range []string{"check_latest", "one HTTPS request", "no vault data", "changes nothing", "never updates itself", "unknown"} {
		if !strings.Contains(d, want) {
			t.Errorf("the description does not say %q", want)
		}
	}
}

func TestGetServerVersionHostileArguments(t *testing.T) {
	useFake(t, "v2.0.1", "")
	e := newEnv(t)
	for _, v := range []any{"yes", 1, nil, map[string]any{"a": 1}, []any{true}, "", "false", 1.5} {
		text, wire, isErr := e.callWire("get_server_version", map[string]any{"check_latest": v})
		if wire > tools.HardCapBytes {
			t.Errorf("%v: %d bytes", v, wire)
		}
		if !isErr && !json.Valid([]byte(text)) {
			t.Errorf("%v: invalid JSON %.200s", v, text)
		}
		if strings.Contains(text, e.root) || strings.Contains(text, "/Users/") {
			t.Errorf("%v: the result holds a path: %.200s", v, text)
		}
	}
}

func TestNoTestReachesNetwork(t *testing.T) {
	// A test that installs no fake gets the failing check TestMain installed,
	// so check_latest=true cannot dial from the suite.
	out := callVersion(t, newEnv(t), map[string]any{"check_latest": true})
	if out.Latest != "unknown" || !strings.Contains(strings.Join(out.Notes, " "), noNetworkReason) {
		t.Errorf("the suite's default check is not the failing one: %+v", out)
	}
}

// A server that never answers: the checker's own timeout fires first, the
// failure is cached as "timed out" (not "cancelled"), and the second call
// within the failure TTL makes no request.
func TestGetServerVersionTimeoutIsCached(t *testing.T) {
	var hits atomic.Int32
	release := make(chan struct{})
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() { close(release); srv.Close() })
	c := update.NewChecker(
		update.WithTimeout(150*time.Millisecond),
		update.WithEndpoint(srv.URL+"/repos/x/releases/latest", srv.Client().Transport),
	)
	t.Cleanup(tools.SetCheckerForTest(c))

	e := newEnv(t)
	for i := 0; i < 2; i++ {
		out := callVersion(t, e, map[string]any{"check_latest": true})
		joined := strings.Join(out.Notes, " ")
		if out.Latest != "unknown" || !strings.Contains(joined, "timed out") || strings.Contains(joined, "cancelled") {
			t.Fatalf("call %d: latest=%q notes=%v", i, out.Latest, out.Notes)
		}
	}
	if n := hits.Load(); n != 1 {
		t.Errorf("%d requests for two calls; the timeout should have been cached", n)
	}
}
