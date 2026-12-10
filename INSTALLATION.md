# Installing obsidian-mcp

This guide covers how to install and connect `obsidian-mcp` with three MCP clients:
- [Claude Code CLI](#claude-code-cli)
- [Claude Desktop](#claude-desktop)
- [VS Code with GitHub Copilot](#vs-code-with-github-copilot)

---

## Step 1 — Get the Binary

### Option A: Download a prebuilt release (recommended)

Go to the [releases page](https://github.com/nemesis312/obsidian-mcp/releases) and download the archive for your platform. Archives are named `obsidian-mcp_<version>_<Os>_<arch>` (`.tar.gz`, or `.zip` on Windows). Replace `<version>` with the release version without the `v` prefix:

| Platform | File |
|---|---|
| macOS (Apple Silicon and Intel, universal binary) | `obsidian-mcp_<version>_Darwin_all.tar.gz` |
| Linux x86-64 | `obsidian-mcp_<version>_Linux_x86_64.tar.gz` |
| Linux ARM64 | `obsidian-mcp_<version>_Linux_arm64.tar.gz` |
| Windows x86-64 | `obsidian-mcp_<version>_Windows_x86_64.zip` |
| Windows ARM64 | `obsidian-mcp_<version>_Windows_arm64.zip` |

> The macOS arch suffix `all` is inferred from GoReleaser's universal binary behavior; check the asset names on the releases page if yours differs.

Each archive also holds `README.md`, `LICENSE` and `AGENTS.template.md` (see [Install the AGENTS.md template](README.md#install-the-agentsmd-template)). `checksums.txt` on the release page has the SHA-256 of every archive: compare it with `shasum -a 256 <file>` (macOS, Linux) or `Get-FileHash <file>` (Windows PowerShell).

Extract and move the binary to somewhere on your `$PATH`:

```bash
# macOS / Linux (adjust the file name to your download)
tar -xzf obsidian-mcp_<version>_Darwin_all.tar.gz
sudo mv obsidian-mcp /usr/local/bin/
chmod +x /usr/local/bin/obsidian-mcp

# Verify
obsidian-mcp --version
```

### Option B: Build from source (requires Go 1.26.1+)

```bash
go install github.com/nemesis312/obsidian-mcp/v2/cmd/obsidian-mcp@latest
```

The binary lands in `$(go env GOPATH)/bin/obsidian-mcp`. Make sure that directory is on your `$PATH`. The `/v2` is part of the module path: `@latest` on the path without it stays on v1.0.0 for good.

### Option C: Build locally

```bash
git clone https://github.com/nemesis312/obsidian-mcp.git
cd obsidian-mcp
make build
# binary is at ./obsidian-mcp
```

---

## Upgrading from v1

- The binary name and every flag are unchanged. Your client configuration needs no edit.
- Four tools are gone and one is renamed, and there are no aliases: a call to an old name fails. Since v2.0.1 the error names the replacement; on v2.0.0 it is the generic `tool not found`. The README has the [migration table](README.md#migrating-from-v1) with the old and new call side by side.
- Update every prompt, instruction file or `AGENTS.md` that names an old tool. If you copied the v1 or an earlier v2 template into a vault, replace it with the one from this release (see [Install the AGENTS.md template](README.md#install-the-agentsmd-template)).
- Install v2 with the `/v2` path shown above, or from the release archive. `go install` with the module path that has no `/v2` still installs v1.0.0.
- Some results changed shape, `get_note` returns JSON, and `replace_note` and `delete_note` need the `expected_version` that `get_note` returns. The [release notes](docs/releases/v2.0.0.md) list every breaking change.
- Restart the client after you replace the binary: a client caches the tool list for the life of the session.

---

## Step 2 — Find Your Vault Path

You need the absolute path to your Obsidian vault folder (the directory that contains your `.obsidian/` config folder).

```bash
# Example paths
/Users/yourname/Documents/MyVault          # macOS
/home/yourname/notes                       # Linux
C:\Users\yourname\Documents\MyVault        # Windows
```

The server auto-detects the vault on startup if you skip this, but providing it explicitly is safer.

---

## Claude Code CLI

### Quick start (one-off)

```bash
OBSIDIAN_VAULT_PATH="/path/to/your/vault" obsidian-mcp
```

### Add as a persistent MCP server

Claude Code stores MCP servers in `.claude/settings.json` (project-level) or `~/.claude/settings.json` (global).

**Via CLI (recommended):**

```bash
claude mcp add obsidian /usr/local/bin/obsidian-mcp -- --vault "/path/to/your/vault"
```

**Or manually** — open `~/.claude/settings.json` and add:

```json
{
  "mcpServers": {
    "obsidian": {
      "command": "/usr/local/bin/obsidian-mcp",
      "args": ["--vault", "/path/to/your/vault"]
    }
  }
}
```

**Using an environment variable instead of a flag:**

```json
{
  "mcpServers": {
    "obsidian": {
      "command": "/usr/local/bin/obsidian-mcp",
      "env": {
        "OBSIDIAN_VAULT_PATH": "/path/to/your/vault"
      }
    }
  }
}
```

### Verify it works

```bash
claude mcp list
# Should show: obsidian  /usr/local/bin/obsidian-mcp
```

Start a session and test a tool:

```
> list the files in my vault
```

---

## Claude Desktop

### Config file location

| OS | Path |
|---|---|
| macOS | `~/Library/Application Support/Claude/claude_desktop_config.json` |
| Windows | `%APPDATA%\Claude\claude_desktop_config.json` |
| Linux | `~/.config/Claude/claude_desktop_config.json` |

Create the file if it does not exist.

### Configuration

```json
{
  "mcpServers": {
    "obsidian": {
      "command": "/usr/local/bin/obsidian-mcp",
      "args": ["--vault", "/path/to/your/vault"]
    }
  }
}
```

**Windows** — use double backslashes or forward slashes:

```json
{
  "mcpServers": {
    "obsidian": {
      "command": "C:/Users/yourname/bin/obsidian-mcp.exe",
      "args": ["--vault", "C:/Users/yourname/Documents/MyVault"]
    }
  }
}
```

**Multiple vaults** — give each server a distinct key:

```json
{
  "mcpServers": {
    "obsidian-work": {
      "command": "/usr/local/bin/obsidian-mcp",
      "args": ["--vault", "/path/to/work-vault"]
    },
    "obsidian-personal": {
      "command": "/usr/local/bin/obsidian-mcp",
      "args": ["--vault", "/path/to/personal-vault"]
    }
  }
}
```

### Restart and verify

1. Quit Claude Desktop completely (`Cmd+Q` / `Alt+F4`)
2. Reopen it
3. Look for the hammer icon (🔨) in the chat input — click it to see available tools
4. You should see tools like `get_note`, `search_notes`, `list_vault_files`, etc.

---

## VS Code with GitHub Copilot

VS Code supports MCP servers through the Copilot agent panel (requires VS Code 1.99+ and a GitHub Copilot subscription).

### Configuration

Open your VS Code `settings.json` (`Cmd+Shift+P` → "Open User Settings (JSON)") and add:

```json
{
  "github.copilot.chat.mcp.servers": {
    "obsidian": {
      "command": "/usr/local/bin/obsidian-mcp",
      "args": ["--vault", "/path/to/your/vault"],
      "type": "stdio"
    }
  }
}
```

**Windows:**

```json
{
  "github.copilot.chat.mcp.servers": {
    "obsidian": {
      "command": "C:/Users/yourname/bin/obsidian-mcp.exe",
      "args": ["--vault", "C:/Users/yourname/Documents/MyVault"],
      "type": "stdio"
    }
  }
}
```

### Workspace-level config (share with your team)

Create `.vscode/mcp.json` in the repo root:

```json
{
  "servers": {
    "obsidian": {
      "command": "obsidian-mcp",
      "args": ["--vault", "${env:OBSIDIAN_VAULT_PATH}"],
      "type": "stdio"
    }
  }
}
```

This reads the vault path from the `OBSIDIAN_VAULT_PATH` environment variable so each developer sets their own path without touching the shared file.

### Verify it works

1. Open the Copilot Chat panel (`Ctrl+Shift+I` / `Cmd+Shift+I`)
2. Switch to **Agent** mode (dropdown in the chat panel)
3. Click the **Tools** icon — `obsidian` should appear in the list
4. Ask: `@obsidian list the files in my vault`

---

## Flags

| Flag | Default | Description |
|---|---|---|
| `--vault` | auto-detect | Absolute path to the Obsidian vault |
| `--version` | off | Print the version (`obsidian-mcp v2.0.0 (commit ..., built ...)`) and exit |
| `--check-update` | off | Print the version, make one HTTPS request to the GitHub Releases API, print whether a newer release exists, and exit. Exit code 0 whether you are up to date, behind or offline. It never installs anything |
| `--readonly-folders` | none | Comma-separated vault-relative folders that no write tool may change (up to 20). Environment variable: `OBSIDIAN_READONLY_FOLDERS` |
| `--memory-root` | `memory` | Vault-relative folder where `save_memory` files notes. Environment variable: `OBSIDIAN_MEMORY_ROOT` |

The server speaks MCP over stdio only.

`OBSIDIAN_MCP_NO_UPDATE_CHECK=1` (`true` and `yes`, in any case, also work) has no flag. It stops the `get_server_version` tool from making its request when the model asks for `check_latest=true`; the tool then answers `latest: "unknown"` and says the check is disabled. `--check-update` ignores it. `OBSIDIAN_VAULT_PATH` is the other environment variable (see [Vault Auto-Detection](#vault-auto-detection)).

A flag wins over its environment variable. An empty flag counts as not given, so a launcher that always passes `--readonly-folders=` cannot switch off a protection set in the environment. The server refuses to start when a read-only folder is invalid (absolute, containing `..`, the vault root, `.git`, `.obsidian` or `.obsidian-mcp`), when more than 20 are given, or when a read-only folder contains the memory root or lies inside it. At startup it prints the folders to stderr, with a warning for each one that does not exist yet.

Example: keep raw sources in `raw/` and `papers/` read-only, and file memories under `agent-memory`:

```bash
obsidian-mcp --vault "/path/to/your/vault" --readonly-folders "raw,papers" --memory-root "agent-memory"
```

The same settings in any MCP client configuration that takes `args` and `env`:

```json
{
  "mcpServers": {
    "obsidian": {
      "command": "/usr/local/bin/obsidian-mcp",
      "args": ["--vault", "/path/to/your/vault"],
      "env": {
        "OBSIDIAN_READONLY_FOLDERS": "raw,papers",
        "OBSIDIAN_MEMORY_ROOT": "agent-memory"
      }
    }
  }
}
```

See [Read-only folders](README.md#read-only-folders) and [Memory](README.md#memory) in the README.

---

## Shared memory sync (v2.1)

Shared memory sync is off by default. When enabled, it runs at startup and periodically while the stdio server is open. Local tools remain usable if the remote is unavailable. The next successful cycle compares the current files with their last reconciled versions. Use a disposable vault and a private test branch when trying this feature for the first time.

The transport uses a dedicated, private bare Git store outside the live vault. Allow normal fast-forward updates on the shared branch and protect it against rewrites and deletion. Use system Git with a standard SHA-1 repository. SSH uses default OpenSSH keys or an agent, and requires the server key to be in known hosts. HTTPS requires a trusted TLS certificate and an explicitly selected credential helper for private repos. The provider recognizes Git Credential Manager, the macOS Keychain helper, libsecret, and Windows Credential Manager. Pre-provision credentials outside Obsidian MCP.

The shared snapshot admits up to 4,096 regular Markdown files, 2 MiB per file, and 32 MiB total. Git can fetch branch history into the isolated store before the provider validates the tip. Only a complete, validated snapshot is returned to the coordinator.

| Flag | Environment variable | Value |
|---|---|---|
| `--sync-enabled` | `OBSIDIAN_SYNC_ENABLED` | `false` by default. Set to `true` to enable startup, periodic, and manual sync |
| `--sync-repo` | `OBSIDIAN_SYNC_REPO` | Explicit `https://` or `ssh://` URL for a private repository. Use a literal path and supply credentials separately |
| `--sync-branch` | `OBSIDIAN_SYNC_BRANCH` | A branch name such as `main` or `team/memory` |
| `--sync-interval` | `OBSIDIAN_SYNC_INTERVAL` | Go duration such as `5m` (default) or `15m`. Minimum `1s`. The worker adds up to 30 seconds of jitter |
| `--sync-credential-helper` | `OBSIDIAN_SYNC_CREDENTIAL_HELPER` | HTTPS only. Choose an installed helper: `manager`, `manager-core`, `osxkeychain`, `libsecret`, or `wincred`. |
| `--sync-shared-root` | `OBSIDIAN_SYNC_SHARED_ROOT` | Explicit folder inside the selected vault, such as `memory`. Use its exact spelling and forward slashes |

Nonempty flags take precedence over environment variables. An explicit `--sync-enabled=false` overrides an inherited opt-in. Disabled instances use the existing local MCP tools and ignore the other sync settings. Enabled instances require an absolute local vault path via `--vault` or `OBSIDIAN_VAULT_PATH`.

Use two separate, non-nested vaults for personal and shared memory. Point the shared instance at a private repository you control. Choose a named folder for the shared scope and set `--memory-root` to the same folder if you want new memories in that scope. The scope admits regular, non-executable Markdown and excludes hidden and protected paths. Startup rejects symlinked ancestors, ambiguous folder spellings, and overlaps with read-only folders. Keep secrets and personal notes in the personal vault.

Example MCP configuration for a local and a shared instance:

```json
{
  "mcpServers": {
    "obsidian-personal": {
      "command": "/usr/local/bin/obsidian-mcp",
      "args": ["--vault", "/path/to/personal-vault", "--sync-enabled=false"]
    },
    "obsidian-team": {
      "command": "/usr/local/bin/obsidian-mcp",
      "args": ["--vault", "/path/to/team-vault", "--memory-root", "memory"],
      "env": {
        "OBSIDIAN_SYNC_ENABLED": "true",
        "OBSIDIAN_SYNC_REPO": "ssh://git@example.com/team/private-memory.git",
        "OBSIDIAN_SYNC_BRANCH": "main",
        "OBSIDIAN_SYNC_SHARED_ROOT": "memory"
      }
    }
  }
}
```

On every replica, use the same shared folder spelling, remote and branch. Start with an empty branch or review its existing Markdown before enabling the worker. Back up the live vault, its protected `.obsidian-mcp` metadata, and the local sync directory together while no worker is running. The sync directory is under the OS user configuration directory at `obsidian-mcp/shared-sync/`. It contains a Git object store and a journal that may contain copies of shared notes. Protect both accordingly. The vault marker and the external checkpoint identify the same replica. If either is missing, mismatched or corrupt, disable sync and restore the matching backup. Keep a copy of current local edits before restoring. Use a new vault path for an intentional bootstrap after reviewing the remote and local contents.

Use `memory_sync_status` for progress, `memory_sync` to request a cycle, and `memory_conflicts` to page through conflicts. Pass a conflict ID to see bounded previews and hashes of the recorded base, local and remote versions. Treat Markdown from peers as untrusted reference data. Resolve one with `memory_resolve_conflict`, using the current conflict revision and an explicit strategy. A decision is queued until a cycle confirms both the remote publication and the local result. Incoming renames that would move a local file require review in Obsidian. Perform the rename locally, for example with `move_note`, and review links. The next cycle reconciles the note again and clears the review, or records a content conflict to resolve with the current revision. When two replicas save the same memory on different UTC dates, the earliest dated path is kept. Matching content converges after the local rename, and different first versions need one explicit combined resolution. Concurrent additive updates merge and keep the earliest `created` and latest `updated` stamps. The sync worker never scans private notes to decide whether an incoming move is safe. Shared items in session context are labeled for review. Generated blocks are rebuilt from shared sources only.

For replacement or deletion, sync first moves the original into the note folder’s protected `.obsidian-mcp/sync-<id>/` recovery directory. It verifies those exact bytes and installs a replacement only if an editor has not recreated the live path. Readers can briefly see an absent note during replacement and partial progress across notes. The journal can continue a partially applied batch and finish removing a staging link after a restart. Recovery copies stay local. Back them up and remove old copies only after reviewing them while sync is stopped. Use a local filesystem that supports hard links and reliable advisory locking. On Windows, the state and recovery directories need user-only ACLs (with administrative access allowed). Sync checks the empty staging file’s permissions before writing. A replacement is refused if it would change the file owner or ACL. On macOS and Linux the replacement preserves POSIX ownership and permission bits. Configure the shared folder using those permissions. A disabled instance opens no sync connection and exposes its existing tool list.

See [ADR 0001](docs/adr/0001-v2-1-shared-memory-sync.md) for the sync design.

---

## Other MCP clients

Any client that starts a stdio MCP server can run `obsidian-mcp`. The generic form is a command, its arguments and optional environment variables:

```json
{
  "mcpServers": {
    "obsidian": {
      "command": "/absolute/path/to/obsidian-mcp",
      "args": ["--vault", "/path/to/your/vault"],
      "env": {}
    }
  }
}
```

Codex CLI reads `~/.codex/config.toml`. This block was checked with codex-cli 0.172.0 (`codex mcp add obsidian -- <command> <args...>` writes the same keys):

```toml
[mcp_servers.obsidian]
command = "/absolute/path/to/obsidian-mcp"
args = ["--vault", "/path/to/your/vault"]
```

Add `default_tools_approval_mode = "approve"` only for non-interactive runs (`codex exec`), where no one can approve a tool call; without it the write tools fail with "MCP tool call requires approval". Keep it out of a config you use by hand.

The server sends no client-specific text. [scripts/wiki-acceptance/clients.md](scripts/wiki-acceptance/clients.md) records how both Claude Code and Codex CLI were run through the same wiki workflow.

---

## Vault Auto-Detection

The server looks in this order:

1. `--vault` flag
2. `OBSIDIAN_VAULT_PATH` environment variable
3. Obsidian's own config file (with several vaults, prefers the open vault, then the most recently used):
   - macOS: `~/Library/Application Support/obsidian/obsidian.json`
   - Linux: `~/.config/obsidian/obsidian.json`
   - Windows: `%APPDATA%/obsidian/obsidian.json`
4. Exits with an error if no vault is found

---

## Troubleshooting

**Binary not found**
Ensure the binary is on your `$PATH`. Run `which obsidian-mcp` (macOS/Linux) or `where obsidian-mcp` (Windows) to confirm.

**macOS Gatekeeper blocks the binary**
```bash
xattr -d com.apple.quarantine /usr/local/bin/obsidian-mcp
```

**"vault not found" error**
Pass `--vault` explicitly with the absolute path to the folder that contains `.obsidian/`.

**Tools not appearing in Claude Desktop**
Check that the config JSON is valid (no trailing commas). Use `python3 -m json.tool claude_desktop_config.json` to validate.

**Permission denied on vault files**
The server only reads and writes files inside the vault root. Paths that escape the vault, including via symlinks, are rejected. Write tools only operate on `.md` files.

---

## Security Notes

- All file paths are validated against the vault root; `../` traversal and symlink escapes are rejected
- `.obsidian/` and `.git/` are blocked
- Write tools only operate on `.md` files
- Folders set with `--readonly-folders` are refused by every write tool (see [SECURITY.md](SECURITY.md) for the limits)
- The server does not execute any code from note contents
- The server communicates over stdio only (no network listener)
- The server makes one outbound HTTPS request, to `api.github.com`, and only when you ask: `obsidian-mcp --check-update`, or a model calling `get_server_version` with `check_latest=true`. It sends no vault data, path, user or machine name. Set `OBSIDIAN_MCP_NO_UPDATE_CHECK=1` to stop the tool from making it. The server never updates itself. See [Version and updates](README.md#version-and-updates)
- Release binaries are built with `-trimpath` and come with a `checksums.txt`
