package tools

import (
	"context"
	"reflect"
	"sync/atomic"

	"github.com/nemesis312/obsidian-mcp/v2/internal/update"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// AddToolForTest registers a read-only tool whose handler returns text(),
// through addTool, so tests of the other package can check the guard.
func AddToolForTest(s *server.MCPServer, name string, text func() string) {
	addTool(s, readOnly(mcp.Tool{Name: name, InputSchema: mcp.ToolInputSchema{Type: "object"}}),
		func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return mcp.NewToolResultText(text()), nil
		})
}

// IsGuardedHandler reports whether h is the guard closure addTool installs: the
// code pointer of every handler registered through addTool is the same, and
// differs from any handler registered by hand.
func IsGuardedHandler(h server.ToolHandlerFunc) bool {
	ref := guard(server.NewMCPServer("x", "0"), mcp.Tool{}, capHint{}, nil)
	return reflect.ValueOf(h).Pointer() == reflect.ValueOf(ref).Pointer()
}

// AddProbeWriteTool registers "probe_write", a tool declared with
// newWriteTool whose action (counted in acted) must never run unguarded:
// guards are dry_run, expected_version (the current version is "v1") and mode.
// It is the model a converted write tool follows, and the subject of the
// guard tests. content is raw text.
func AddProbeWriteTool(s *server.MCPServer, acted *atomic.Int64) {
	newWriteTool("probe_write", "Probe: writes content to a note unless dry_run is true.", true,
		reqStrParam("path", "Note path."),
		boolParam("dry_run", "When true, change nothing and report what would happen.", false).guard(),
		strParam("expected_version", "Version the note must have.").guard(),
		enumParam("mode", "How to write.", "append", "append", "replace").guard(),
		strParam("content", "Text to write, kept exactly.").rawText(),
	).add(s, nil, func(_ context.Context, a *args) *mcp.CallToolResult {
		if a.Bool("dry_run") {
			return jsonResult(map[string]any{"dry_run": true, "would_write": a.Str("path")})
		}
		if v := a.Str("expected_version"); v != "" && v != "v1" {
			return errorResult("version conflict: the note is at version v1")
		}
		acted.Add(1)
		return jsonResult(map[string]any{"success": true, "content_bytes": len(a.Str("content"))})
	})
}

// SetLatestCheckForTest replaces the function get_server_version uses for
// check_latest=true and returns the call that puts the previous one back.
func SetLatestCheckForTest(f func(context.Context, update.Info) update.Report) (restore func()) {
	serverState.Lock()
	prev := serverState.check
	serverState.check = f
	serverState.Unlock()
	return func() {
		serverState.Lock()
		serverState.check = prev
		serverState.Unlock()
	}
}

// SetCheckerForTest makes check_latest=true use c and returns the call that
// puts the previous check back.
func SetCheckerForTest(c *update.Checker) (restore func()) {
	return SetLatestCheckForTest(func(ctx context.Context, cur update.Info) update.Report {
		return update.Check(ctx, cur, c)
	})
}
