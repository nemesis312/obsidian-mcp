package tools

import (
	"context"

	"github.com/nemesis312/obsidian-mcp/internal/guide"
	"github.com/nemesis312/obsidian-mcp/internal/vault"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

func init() { register(registerGetAgentGuide) }

// guideFolderBudget is the wire bytes the read-only folders written into the
// guide text may take. The folder names come from the server's own
// configuration (up to 512 bytes each), so the list is bounded: the text
// points to get_vault_overview for the rest.
const guideFolderBudget = 8 * 1024

// guideVaultCopyPath is the note whose presence at the vault root means the
// vault has its own copy of the guide.
const guideVaultCopyPath = "AGENTS.md"

type agentGuideResponse struct {
	Text          string `json:"text"`
	Source        string `json:"source"`
	VaultCopy     bool   `json:"vault_copy"`
	VaultCopyPath string `json:"vault_copy_path"`
	Notes         Notes  `json:"notes"`
}

func registerGetAgentGuide(s *server.MCPServer, v *vault.Vault) {
	newReadTool("get_agent_guide",
		"Get the agent guide: the conventions for using this vault as memory and as a wiki, written for any model and any client. "+
			"Read it once at the start of a session, or when you are unsure how to save, link, edit or lint. "+
			"It covers the memory loop (get_session_context before a task, save_memory after it), memory types and identity, additive updates, supersedes, lessons, expected_version, read-only folders, links, and the wiki workflows (ingest, query and lint) with the exact formats of index.md and log.md. "+
			"It takes no parameters and writes nothing: the guide is built into the server, and the server never creates an AGENTS.md. "+
			"The text has this server's memory root and read-only folders filled in; get_vault_overview shows the current read-only folders in read_only_folders. "+
			"Returns text (Markdown), source (always built_in), vault_copy (true when the vault has its own AGENTS.md at its root), vault_copy_path (AGENTS.md when vault_copy is true, else empty) and notes. "+
			"When vault_copy is true, read that file with get_note: it is the vault's own version and wins where it differs. "+
			"get_vault_overview also says, in conventions.read_with, which of get_note and get_agent_guide to use.",
	).add(s, func(ctx context.Context, a *args) *mcp.CallToolResult {
		copyAt, err := v.AgentsMDAtRoot()
		if err != nil {
			return toolError(v, err)
		}
		n := a.Notes()
		var c clipper
		root, _ := c.path(v.MemoryRoot())
		folders, long := pathStrings(&c, v.ReadOnlyFolders())
		folders, dropped := fitItems(folders, guideFolderBudget, nil)
		if dropped > 0 {
			n.Addf("%d read-only folders are not named in the text, to keep it small. get_vault_overview lists them in read_only_folders.", dropped)
		}
		noteLongPaths(&n, long)
		c.addNotes(&n)

		resp := agentGuideResponse{
			Text:   guide.Render(root, folders),
			Source: "built_in",
		}
		if copyAt {
			resp.VaultCopy, resp.VaultCopyPath = true, guideVaultCopyPath
			n.Add("This vault has its own AGENTS.md at its root. Read it with get_note (path AGENTS.md); where it differs from this text, follow the vault's file.")
		} else {
			n.Add("The vault has no AGENTS.md at its root, so this built-in text is the guide. The server does not create the file; a person can copy this text into the vault to adapt it.")
		}
		resp.Notes = n
		return jsonResult(resp)
	})
}
