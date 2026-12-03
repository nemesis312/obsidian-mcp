package tools_test

import (
	"encoding/json"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
)

// toolSchema returns the input schema of a registered tool as the client sees
// it. addTool stores the schema as raw JSON (so an empty "required" is not
// sent), so the structured field is empty; this reads the JSON back. Numbers
// in it are float64, as after any JSON round trip: use asInt.
func toolSchema(t mcp.Tool) mcp.ToolInputSchema {
	if t.RawInputSchema == nil {
		return t.InputSchema
	}
	var v struct {
		Type       string         `json:"type"`
		Properties map[string]any `json:"properties"`
		Required   []string       `json:"required"`
	}
	if err := json.Unmarshal(t.RawInputSchema, &v); err != nil {
		panic(err)
	}
	return mcp.ToolInputSchema{Type: v.Type, Properties: v.Properties, Required: v.Required}
}

// asInt reads a number of a decoded schema.
func asInt(v any) (int, bool) {
	switch x := v.(type) {
	case float64:
		return int(x), true
	case int:
		return x, true
	}
	return 0, false
}

func rawSchemaJSON(t *testing.T, tool mcp.Tool) string {
	t.Helper()
	if tool.RawInputSchema != nil {
		return string(tool.RawInputSchema)
	}
	b, err := json.Marshal(tool.InputSchema)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// knownToolNames are every tool name that exists or is planned for this
// server. A text that names one of them must name a tool that is registered
// (TestToolNamesInTextsExist); keep it complete when a tool is added.
var knownToolNames = []string{
	"append_to_note", "create_note", "delete_note", "edit_section", "find_path", "get_backlinks", "get_canvas",
	"get_frontmatter", "get_link_graph", "get_linked_mentions", "get_neighbors", "get_note", "get_note_metadata",
	"get_notes_by_tag", "get_orphaned_notes", "get_outgoing_links", "get_vault_overview", "list_all_tags",
	"list_canvases", "list_unresolved_links", "list_vault_files", "move_note", "patch_note", "query_graph",
	"rename_tag", "search_notes", "search_vault", "update_frontmatter",
}
