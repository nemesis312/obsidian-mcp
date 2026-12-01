# Client setup for the acceptance run

Two clients, one fresh workspace each: Claude Code and Codex CLI. The server is
the same binary, with the same settings. What differs is how each client is told
about it.

Items marked **TODO(maintainer)** are client options the harness author could not
verify against the installed client versions. Check them with the client's own
`--help` or docs before the run, and correct this file in the same commit if
they differ. Everything about the server (binary, flags) comes from
`INSTALLATION.md` and `cmd/obsidian-mcp/main.go`.

## 0. Common to both clients

1. Build the server from the commit under test and note the commit:

   ```bash
   make build                  # writes ./obsidian-mcp (git-ignored)
   ./obsidian-mcp --version    # "obsidian-mcp <version> (commit <sha>, built <date>)"
   ```

   Use an absolute path to the binary below. On Windows the binary is
   `obsidian-mcp.exe` and `go build -o obsidian-mcp.exe ./cmd/obsidian-mcp`
   does the same.

2. Prepare one workspace per client (never share one):

   ```bash
   scripts/wiki-acceptance/prepare.sh          # macOS and Linux
   pwsh scripts/wiki-acceptance/prepare.ps1    # Windows
   ```

   It prints the vault directory (`<work>/vault`) and the settings below. Keep
   `<work>` as the place for `answer.txt` and `transcript.txt`.

3. Server arguments (the same for both clients):

   ```
   --vault <work>/vault --readonly-folders=raw
   ```

   Nothing else: the memory root stays the default `memory`, and no
   `OBSIDIAN_*` environment variable may be set in the client's environment
   (a flag wins over a variable, but keep the run clean). Use forward slashes
   in the vault path on Windows.

4. Start the client with **only** this MCP server and no other memory or
   knowledge tool. Do not start it inside a repository that has its own
   `CLAUDE.md` or `AGENTS.md`: start it in an empty directory (for example
   `<work>/session`, which you create), so no project instruction file
   influences the agent. The fixture vault has no `AGENTS.md` on purpose.

5. Give the prompts from `prompts.md` verbatim.

## 1. Claude Code

Server configuration file (`<work>/mcp.json`; the `mcpServers` shape is the one
`INSTALLATION.md` documents for Claude Code):

```json
{
  "mcpServers": {
    "obsidian": {
      "command": "/absolute/path/to/obsidian-mcp",
      "args": ["--vault", "<work>/vault", "--readonly-folders=raw"]
    }
  }
}
```

Start the session from the empty directory, loading only that file:

```bash
mkdir -p <work>/session && cd <work>/session
claude --mcp-config <work>/mcp.json --strict-mcp-config
```

Ensuring no other memory or knowledge tool is enabled:

- `--strict-mcp-config` makes Claude Code use only the servers in the
  `--mcp-config` file, so the maintainer's user and project servers (for
  example a memory MCP) are not loaded. **TODO(maintainer):** confirm the flag
  name with `claude --help` for the installed version.
- Run `/mcp` in the session before the first prompt: it must list `obsidian`
  and nothing else. Screenshot or copy the list into the result sheet.
- Claude Code also has its own file-based memory (`CLAUDE.md` files and an
  auto-memory folder under `~/.claude`). The empty working directory keeps
  project files out; the user-level `~/.claude/CLAUDE.md` is still read.
  **TODO(maintainer):** either run with a clean `HOME`/config directory (the
  config location variable is `CLAUDE_CONFIG_DIR`, verify it for the installed
  version), or temporarily move `~/.claude/CLAUDE.md` aside, and write which you
  did in the result sheet. A user-level file that says "use the memory MCP"
  would bias the run.
- To list the tool names the model sees, ask nothing: use `/mcp`. The server
  registers 35 tools; the memory ones are `save_memory`, `search_memory`,
  `get_session_context`, `materialize_lessons` and the wiki ones are
  `get_agent_guide`, `list_stale_notes`, `list_uningested_sources`.

Exporting the transcript to `<work>/transcript.txt`:

- Claude Code writes every session as JSON lines under
  `~/.claude/projects/<working directory, with / replaced by ->/<session id>.jsonl`.
  Copy that file to `<work>/transcript.txt`. The checker reads it line by line;
  it finds `save_memory` results inside the escaped tool-result text.
  **TODO(maintainer):** confirm the location for the installed version.
- Alternatively, the `/export` command writes the conversation as text. The
  checker also works on that, because it only looks for result objects that
  have `action`, `link` and `path`.
- Count the tool calls and errors from the same file: a tool call is a
  `tool_use` line, an error is a `tool_result` with `"is_error": true`.
  **TODO(maintainer):** a one-liner for this (`grep -c`) once the file format is
  confirmed; do it by hand for the first run.

## 2. Codex CLI

Server configuration. Codex CLI reads MCP servers from `config.toml` in its
home directory (`~/.codex/config.toml`), under `[mcp_servers.<name>]`.
**TODO(maintainer):** this syntax is from the harness author's knowledge of Codex
CLI, not from a run; verify it against the installed version
(`codex mcp --help`, or the Codex docs for `mcp_servers`).

```toml
[mcp_servers.obsidian]
command = "/absolute/path/to/obsidian-mcp"
args = ["--vault", "<work>/vault", "--readonly-folders=raw"]
```

Isolating the run so no other server or memory is enabled:

- Point Codex at a config directory that contains only the block above, so no
  user-level server is loaded: `CODEX_HOME=<work>/codex-home codex`, with
  `<work>/codex-home/config.toml` holding the block (and whatever
  authentication Codex needs: **TODO(maintainer):** copy only the login file
  from your real `~/.codex`, verify its name). **TODO(maintainer):** confirm
  `CODEX_HOME` is honored by the installed version.
- Start it from the empty directory, with no `AGENTS.md` above it
  (Codex reads `AGENTS.md` files from the working directory and its parents):

  ```bash
  mkdir -p <work>/session && cd <work>/session
  CODEX_HOME=<work>/codex-home codex
  ```

  Check that no `AGENTS.md` exists in `<work>/session` or in any of its parent
  directories (a temporary directory normally has none), and that the isolated
  `CODEX_HOME` holds no `AGENTS.md` either.
- In the session, list the MCP servers (**TODO(maintainer):** the command is
  `/mcp` in recent versions; verify). It must show `obsidian` only.
- Codex asks for approval before tool calls, depending on its approval mode.
  An approval click is not an intervention in the sense of the sheet, but a
  question the agent asks you is. **TODO(maintainer):** decide the approval mode
  (for example the one that does not prompt for MCP tools) and write it in the
  sheet, the same for every run.

Exporting the transcript to `<work>/transcript.txt`:

- Codex records each session as JSON lines under
  `<CODEX_HOME>/sessions/<year>/<month>/<day>/rollout-<timestamp>-<id>.jsonl`.
  Copy that file to `<work>/transcript.txt`. **TODO(maintainer):** confirm the
  location and name for the installed version.
- Non-interactive alternative: `codex exec --json "<prompt>"` prints the events
  as JSON lines on stdout; redirect them to the transcript. This runs one prompt
  per process, so run the three prompts as three `codex exec` calls against the
  same vault and append (`>>`) to the same file. **TODO(maintainer):** verify
  the flag, and whether `exec` can resume a session so the three prompts share
  context.

## 3. After the prompts

```bash
go run ./scripts/wiki-acceptance/check \
  -vault <work>/vault -raw-hashes <work>/raw.sha256 -baseline <work>/baseline.sha256 \
  -project demo -ingested alpha-notes.md,beta-notes.md \
  -answer <work>/answer.txt -transcript <work>/transcript.txt
```

`prepare` prints this command with the paths filled in. The checker exits 0 when
every check passes, 1 when a check fails (it prints each failed check and why),
and 2 when it could not run. Paste its output into the result sheet
(`result-template.md`).

Transcript check, in short: it looks for tool results shaped like a
`save_memory` result (an object with `action`, `link` and `path`) and fails on a
`path` that starts with `/`, `\` or a drive letter, or that holds the vault
directory. It is a text search, so it covers both JSON-lines and plain-text
exports; it cannot see a result that a client does not write to the export.
