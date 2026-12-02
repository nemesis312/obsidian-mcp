# Client setup for the acceptance run

Two clients, one fresh workspace each: Claude Code and Codex CLI. The server is
the same binary, with the same settings. What differs is how each client is told
about it.

Items marked **TODO(maintainer)** are client options that could not be verified
against the installed client versions. Check them with the client's own `--help`
or docs before the run, and correct this file in the same commit if they differ.
Facts marked "verified" were checked with the client's `--help` or a throwaway
config directory; the versions are claude 2.1.334 and codex-cli 0.172.0. Everything about the server (binary, flags) comes from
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
  example a memory MCP) are not loaded. Verified with claude 2.1.334: both
  `--mcp-config <configs...>` and `--strict-mcp-config` are in `claude --help`.
- Run `/mcp` in the session before the first prompt: it must list `obsidian`
  and nothing else. Screenshot or copy the list into the result sheet.
- Claude Code also has its own file-based memory (`CLAUDE.md` files and an
  auto-memory folder under `~/.claude`). The empty working directory keeps
  project files out; the user-level `~/.claude/CLAUDE.md` is still read.
  Either run with a clean config directory (`CLAUDE_CONFIG_DIR=<dir>`), or
  temporarily move `~/.claude/CLAUDE.md` aside, and write which you did in the
  result sheet. `CLAUDE_CONFIG_DIR` is not in `claude --help`; claude 2.1.334
  has it in its binary ("CLAUDE_CONFIG_DIR or ~/.claude"), so it is honored.
  **TODO(maintainer):** a clean config directory has no login, so run `claude`
  once with it and log in first (not tested here: it needs your account), and
  note that the transcript then lands under `<dir>/projects/`, not `~/.claude`. A user-level file that says "use the memory MCP"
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
  Verified with claude 2.1.334: folder names in `~/.claude/projects` look like
  `-Users-name-Documents-development` (the leading `/` becomes a leading `-`).
  The `.jsonl` extension and the session id name were not checked, because that
  needs a look inside the folder: run `ls -t <that folder> | head -1` after the
  session and take the newest file.
- Alternatively, the `/export` command writes the conversation as text. The
  checker also works on that, because it only looks for result objects that
  have `action`, `link` and `path`.
- Count the tool calls and errors from the same file: a tool call is a
  `tool_use` line, an error is a `tool_result` with `"is_error": true`.
  **TODO(maintainer):** a one-liner for this (`grep -c`) once the file format is
  confirmed; do it by hand for the first run. Not confirmed on 2.1.334: the field
  names cannot be checked without reading a transcript, and none was read.

## 2. Codex CLI

Server configuration. Codex CLI reads MCP servers from `config.toml` in its
home directory (`~/.codex/config.toml`), under `[mcp_servers.<name>]`.
Verified with codex-cli 0.172.0: `codex mcp add obsidian --env FOO=bar -- <command> <args...>`,
run against a throwaway `CODEX_HOME`, wrote exactly the keys below, plus a
`[mcp_servers.obsidian.env]` table for `--env`. The block is only
`command` and `args`, and this run needs no `env`.

```toml
[mcp_servers.obsidian]
command = "/absolute/path/to/obsidian-mcp"
args = ["--vault", "<work>/vault", "--readonly-folders=raw"]
```

Isolating the run so no other server or memory is enabled:

- Point Codex at a config directory that contains only the block above, so no
  user-level server is loaded: `CODEX_HOME=<work>/codex-home codex`, with
  `<work>/codex-home/config.toml` holding the block. Verified with codex-cli
  0.172.0: `CODEX_HOME` is honored (`codex mcp add` wrote `config.toml` into it
  and `codex mcp list` read it back). The login file in `~/.codex` is
  `auth.json` (name only, contents not read). **TODO(maintainer):** copy only
  `auth.json` into `<work>/codex-home` and check that Codex starts logged in;
  not tested here, because it is a credential. Your real `~/.codex` also has an
  `AGENTS.md`; the isolated `CODEX_HOME` leaves it out, as intended.
- Start it from the empty directory, with no `AGENTS.md` above it
  (Codex reads `AGENTS.md` files from the working directory and its parents):

  ```bash
  mkdir -p <work>/session && cd <work>/session
  CODEX_HOME=<work>/codex-home codex
  ```

  Check that no `AGENTS.md` exists in `<work>/session` or in any of its parent
  directories (a temporary directory normally has none), and that the isolated
  `CODEX_HOME` holds no `AGENTS.md` either.
- In the session, list the MCP servers with `/mcp` (verified with codex-cli
  0.172.0: the command is in the binary; `/mcp verbose` adds tools). It must show
  `obsidian` only. Outside a session, `codex mcp list` with the same
  `CODEX_HOME` does the same check.
- Codex asks for approval before tool calls, depending on its approval mode.
  An approval click is not an intervention in the sense of the sheet, but a
  question the agent asks you is. **TODO(maintainer):** decide the approval mode
  and write it in the sheet, the same for every run. Verified with codex-cli
  0.172.0: `-a, --ask-for-approval` takes `on-request` or `never`, and
  `-s, --sandbox` takes `read-only`, `workspace-write` or `danger-full-access`.
  Whether `-a never` also skips the prompt for MCP tool calls was not tested.

Exporting the transcript to `<work>/transcript.txt`:

- Codex records each session as JSON lines under
  `<CODEX_HOME>/sessions/<year>/<month>/<day>/rollout-<timestamp>-<id>.jsonl`.
  Copy that file to `<work>/transcript.txt`. Verified with codex-cli 0.172.0
  (file names only): that layout holds for recent sessions. Older ones are
  `.jsonl.zst` (compressed), so take the newest file and check it ends in
  `.jsonl`.
- Non-interactive alternative: `codex exec --json "<prompt>"` prints the events
  as JSON lines on stdout; redirect them to the transcript. Verified with codex-cli
  0.172.0: `--json` ("Print events to stdout as JSONL") exists, and so does
  `codex exec resume [SESSION_ID|--last] [PROMPT]`, so the second and third
  prompts can share context with `codex exec resume --last "<prompt>"`. Append
  (`>>`) every call to the same file. `codex exec` also needs `--skip-git-repo-check`
  when the session directory is not a git repository. **TODO(maintainer):**
  confirm that `resume --last` picks your run's session and not another one.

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
