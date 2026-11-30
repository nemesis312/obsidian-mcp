package tools

import (
	"context"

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
