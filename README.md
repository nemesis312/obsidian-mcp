# Obsidian Vault MCP Server

A high-performance Model Context Protocol (MCP) server for Obsidian vaults, written in Go. Provides filesystem-based access to your Obsidian notes with full support for frontmatter, wikilinks, tags, and canvas files.

## Features

- **Zero Dependencies**: Single binary, no runtime requirements
- **Fast & Secure**: Built in Go with path traversal protection
- **Filesystem-Based**: Direct vault access, no Obsidian app required
- **Full Obsidian Support**: Frontmatter (YAML), wikilinks, tags, canvas files
- **32 MCP Tools**: CRUD, ranked search, link-graph navigation, tags, agent memory and LLM wiki support, every response bounded to 100 KB
- **Memory and wiki for any model**: `save_memory` keeps one note per decision, bug or wiki page, `get_session_context` summarizes a project, and read-only folders protect raw sources. No client or model is assumed

## Installation

### Binary Releases

Download prebuilt binaries from the [releases page](https://github.com/nemesis312/obsidian-mcp/releases).

Available for:
- macOS (Universal Binary — arm64 + amd64)
- Linux (amd64, arm64)
- Windows (amd64, arm64)

Each archive holds the binary, `README.md`, `LICENSE` and `AGENTS.template.md` (see [Install the AGENTS.md template](#install-the-agentsmd-template)). `checksums.txt` on the release page lists the SHA-256 of every archive. Binaries are built with `-trimpath`, so they carry no build paths.

Coming from v1? Read [Migrating from v1](#migrating-from-v1) and the [v2.0.0 release notes](docs/releases/v2.0.0.md) first: the module path and some tool names changed.

### From Source

Requires Go 1.26.1+ (see `go.mod`):

```bash
go install github.com/nemesis312/obsidian-mcp/v2/cmd/obsidian-mcp@latest
```

Or build locally:

```bash
git clone https://github.com/nemesis312/obsidian-mcp.git
cd obsidian-mcp
make build
```

## Usage

### Environment Variable

```bash
export OBSIDIAN_VAULT_PATH="/path/to/your/vault"
obsidian-mcp
```

### Command Line Flag

```bash
obsidian-mcp --vault="/path/to/your/vault"
```

If neither is set, the server falls back to Obsidian's own `obsidian.json`. With multiple vaults it prefers the open vault, then the most recently used.

### Version and updates

```bash
obsidian-mcp --version        # obsidian-mcp v2.0.0 (commit abc1234, built 2026-12-10T00:00:00Z)
obsidian-mcp --check-update   # the same line, then the latest release
```

The version always starts with `v`, for a release archive and for a `go install` build alike (a `go install` build reads it from the module version; a build with no version information at all reports `dev`). The server only tells you about a newer release. It never downloads or installs anything.

- `--check-update` makes one HTTPS request to the GitHub Releases API, prints two lines and exits 0 whether you are up to date, behind, or offline (a usage error exits 1, like every other flag error). The second line is `latest release: v2.0.1, update available: <release page>`, `latest release: v2.0.0, up to date` or `latest release: unknown (<reason>)`.
- The `get_server_version` tool returns the same version, commit and build date. Only with `check_latest=true` does it make that one request; the default makes none.
- `OBSIDIAN_MCP_NO_UPDATE_CHECK=1` (`true` and `yes`, in any case, also work) stops the tool from making the request: `check_latest=true` then answers `latest: "unknown"` and says why. The flag `--check-update` ignores it, because a person typed it.
- What the request sends: a `GET` to `api.github.com` with the user agent `obsidian-mcp`. No vault data, path, user name, machine name, operating system or version. Redirects must stay on that host over HTTPS, the answer is limited to 256 KiB, the call times out after 3 seconds (5 for the flag), and a result is cached in the process for an hour (five minutes after a failure). Only a plain `vX.Y.Z` tag counts as a newer release, and the release link is built from that tag. The release's name, notes and URL fields are never read, so they cannot put text in front of a model.
- These two are the only network requests the server can make. It listens on no port.

### Memory and read-only folders

Both settings are optional. A flag wins over its environment variable.

| Flag | Environment variable | Default | Meaning |
| --- | --- | --- | --- |
| `--readonly-folders` | `OBSIDIAN_READONLY_FOLDERS` | none | Comma-separated vault-relative folders that no write tool may change, up to 20. See [Read-only folders](#read-only-folders). |
| `--memory-root` | `OBSIDIAN_MEMORY_ROOT` | `memory` | Vault-relative folder where `save_memory` files notes. See [Memory](#memory). |

```bash
obsidian-mcp --vault="/path/to/your/vault" --readonly-folders="raw,papers" --memory-root="agent-memory"
```

### MCP Configuration

Add to your MCP client configuration (e.g., Claude Desktop):

```json
{
  "mcpServers": {
    "obsidian": {
      "command": "/path/to/obsidian-mcp",
      "env": {
        "OBSIDIAN_VAULT_PATH": "/path/to/your/vault"
      }
    }
  }
}
```

## Shared Memory Sync (v2.1)

Use an explicitly selected folder in a dedicated shared vault to synchronize Markdown through a private Git branch. Sync is disabled on existing configurations and runs only while the opted-in stdio instance is open. The worker compares exact contents, retains unresolved variants for review, and keeps personal notes and the local journal outside the shared snapshot. The [installation guide](INSTALLATION.md#shared-memory-sync-v21) covers SSH/HTTPS setup, backups and the four optional sync tools.

## Available Tools

### Addressing, versions and errors

Every tool that takes a note accepts `path` as a vault-relative path (with or without `.md`) or as a bare note name (`"Deep Note"`), resolved the way a `[[Deep Note]]` link written at the vault root would be. A leading `/` means the vault root. Absolute filesystem paths are refused (`absolute paths are not accepted`). A name that matches several notes is an error that lists them (`ambiguous note name "Dup": matches a/Dup.md, b/Dup.md; pass one of these paths`); an unknown name lists close matches (`note not found: Deep Not; did you mean: sub/Deep Note.md?`). Results report the canonical path.

A link-style `#heading` or `#^block` after a path (`"Deep Note#Setup"`, `"notes/a.md#^abc123"`) addresses the note. It is dropped only when no note has that exact path or name (a note whose real name contains `#` still wins), and what is left goes through the same checks as any other path. The tools that take a note path add a note saying the fragment was ignored. It does not select a section: use `edit_section` for that. A write that sends no `expected_version` (`append_to_note`, `update_frontmatter`, `edit_section` with `append` or `prepend`, `move_note`) does not take this shortcut: it is refused with the name of the note the part before the `#` addresses, so a path such as `proj#2024/plan` cannot change `proj.md` by mistake. `create_note` takes its path as written. A note whose file name contains `\` cannot be addressed, because `\` is read as a folder separator in a path; rename it first.

Every note has a `version`: `sha256:` plus 16 hex characters of the hash of its bytes. `get_note` and `get_note_metadata` return it, and every write returns the new one.

| Tool | `expected_version` | Result |
| --- | --- | --- |
| `replace_note`, `delete_note` | Required. Without it the call is refused (`expected_version is required ...`). If the note changed, the call is refused with `version conflict: ... current version: sha256:...`. | `replace_note`: `{"success":true,"path":"n.md","version":"sha256:..."}`. `delete_note`: `{"success":true,"path":"n.md"}`. |
| `edit_section` | Required for `mode=replace`, optional for `append` and `prepend`. Checked the same way. | `{"success":true,"path":"n.md","version":"sha256:..."}` |
| `move_note` | Optional: a move does not change the note's content. Required when `new_path` is inside a hidden folder (a folder name starting with `.`). Checked the same way when given. | See [Moving and renaming notes](#moving-and-renaming-notes). |
| `append_to_note`, `update_frontmatter` | Optional. When given, it is checked the same way. | `{"success":true,"path":"n.md","version":"sha256:..."}` |
| `create_note` | Not used. `path` is a path, not a name; a leading `/` means the vault root. | `{"success":true,"path":"n.md","version":"sha256:..."}` |

`get_note` returns `{"path":"n.md","version":"sha256:...","content":"..."}`. `get_note_metadata` returns its usual object plus `version`, with `path` canonical. `get_frontmatter` returns `{"path":"n.md","frontmatter":{...},"notes":[]}`.

Error messages that changed: `append_to_note`, `replace_note`, `update_frontmatter` and `delete_note` on a path that is not a `.md` note now say `note not found`. `create_note` still refuses another extension with `only .md notes are supported (got ".png" extension)`. `get_linked_mentions` with an unknown name now says `note not found` too. `get_canvas` reads `.canvas` files only and refuses anything else with `not a canvas file`.

### Read Tools (4)

1. **list_vault_files** - List markdown files, optionally in a folder or holding given tags, one page at a time
2. **get_note** - Read note content with its path and version; a large note comes in parts
3. **get_frontmatter** - Extract YAML frontmatter
4. **get_note_metadata** - Get frontmatter, links, and backlinks (up to 50 of each, with exact totals)

### Write Tools (7)

5. **create_note** - Create new note with optional frontmatter
6. **append_to_note** - Append content to existing note
7. **replace_note** - Replace note content
8. **update_frontmatter** - Update frontmatter fields (preserves body)
9. **delete_note** - Delete a note
10. **edit_section** - Replace, append to or prepend to one section of a note
11. **move_note** - Move or rename a note and rewrite the links the move changes

#### Section edits

`edit_section` takes `path`, `heading`, `mode` (`replace`, `append` or `prepend`), `content` and `expected_version`. The heading is matched by its text, ignoring case. A section includes its subsections: `append` adds at the end of the whole section, `prepend` right after the heading, `replace` swaps the body and keeps the heading line. If several headings have the same text, the call is refused and lists them; pass `"Parent > Child"` to pick one. Every byte outside the section is left as it was.

#### Moving and renaming notes

`move_note` takes `path`, `new_path`, `expected_version` (optional, except for a hidden destination folder) and `dry_run` (optional, default `false`). It moves one `.md` note; a rename is a move within the same folder. `new_path` is vault-relative, `.md` is optional and missing folders are created. A folder that already exists keeps its spelling on disk: on macOS or Windows, `Projects/x` moves the note into an existing `projects/`, and the result reports `projects/x.md`. A case-only rename (`note.md` to `Note.md`) is allowed. The moved note keeps its file mode; extended attributes and ACLs are not carried over.

The move rewrites every link it changes, in other notes and in the moved note's own relative links: wikilinks, embeds and markdown links, in the body and in the frontmatter, keeping each link's alias, `#heading` or `#^block` fragment and form. A name-only link such as `[[note]]` stays name-only while it is unambiguous. A link that starts resolving to a different note because of the tie-break rules is rewritten too. References inside `.canvas` files are not rewritten.

A ghost link (one that resolved to nothing) that starts resolving because of the move is left as written and reported in `warnings` as `<note>: <link> now resolves to <path>`. Usually `<path>` is the moved note: `[[New Name]]` written before `New Name.md` existed. It can also be another note, when one of the moved note's own `./` or `../` links was a ghost in the old folder and matches a note in the new one.

```json
{
  "success": true,
  "from": "inbox/idea.md",
  "to": "projects/idea.md",
  "version": "sha256:...",
  "dry_run": false,
  "updated": [{"path": "daily/2026-10-30.md", "links": [{"old": "[[inbox/idea]]", "new": "[[projects/idea]]"}]}],
  "failed": [],
  "warnings": []
}
```

- **Refusals.** The move is refused, before anything is written, when:
  - the destination exists (`destination already exists`);
  - `expected_version` is stale, or missing for a destination inside a hidden folder (`expected_version is required to move a note into a hidden folder ...`);
  - the destination is in a protected folder (`.git`, `.obsidian`, `.obsidian-mcp`), is not a `.md` file, or is absolute;
  - a folder on the destination path is a symlink (`a folder in the path is a symlink`);
  - the destination name contains `#`, `|`, `[`, `]` or `^`, a control character, or a leading or trailing space in a folder or file name: no link could point to it;
  - the note is a symlink (move its target instead);
  - the moved note's own links cannot be rewritten safely (the error names the first such link), or the rewrite would break its frontmatter;
  - a linking note could not be rewritten safely: a rewritten link would not resolve where it should once read back, or the note's YAML frontmatter would no longer parse or would lose a key (for example `up: '[[Old]]'` and a new name with an apostrophe). The error names up to 10 such notes; a dry run lists them all in `failed`.
- **Dry run.** `dry_run=true` returns the same result without taking the write lock and without writing anything. Paths in it are vault-relative.
- **Planning and the lock.** The move plans without the write lock, then takes it, re-reads the note and every linking note, and plans again whatever changed in between, including a note that started linking to it. Edits made meanwhile are kept, and a note changed since `expected_version` is a version conflict. Cancelling the request stops the move only until the note is written; after that the move finishes, so no link is left pointing at the old path.
- **Per-file failures.** The note moves first. A linking note that cannot be written (an I/O error) is listed in `failed` with the reason; the move is not rolled back and the other notes are still updated.

### Graph/Link Tools (3)

12. **get_orphaned_notes** - Find notes with no incoming or outgoing links
13. **get_linked_mentions** - Find notes that say the target's name without linking it
14. **get_link_graph** - Page through the vault link graph

Links are resolved the way Obsidian does it; see [How links are resolved](#how-links-are-resolved). Paths in results are vault-relative and use `/` on every OS.

| Tool | Result |
| --- | --- |
| `get_neighbors` (`direction` `in` or `out`, `depth` 1) | `{"path": "b.md", "neighbors": [{"path": "a.md", "kind": "note", "depth": 1, "via": "b.md", "relations": ["links_to"], "forward": false, "link_kinds": ["wikilink"], "ambiguous": false}], "total": 1}`. Sorted by `path`, one entry per linked note, complete however many links the note has. A note is never its own neighbor. `link_kinds` lists every syntax the pair uses (`wikilink`, `embed`, `markdown`). `relations` lists at most 10 names per pair: when there are more, `relations_truncated` is `true` and `get_link_graph` lists them all. |
| `get_orphaned_notes` | `{"orphans": ["lonely.md"], "count": 1}`. Sorted. |
| `get_link_graph` | `{"nodes": [{"id": "a.md", "kind": "note"}], "edges": [{"from": "a.md", "to": "b.md", "to_kind": "note", "kind": "wikilink", "ambiguous": false}], "node_count": 1, "edge_count": 1}`. |

Every list result also carries `total` (the full count), `truncated`, and `next_cursor` when there is more; `count` is the number returned. `get_neighbors` takes an optional `relation` (see [Typed relations](#typed-relations)), and every edge has a `relation` field when it is typed. A tool error is the vault's own message, with no tool name in front of it.

`kind` is `wikilink`, `embed` or `markdown`. `to_kind` is `note`, `attachment` or `ghost` (`get_neighbors` calls a ghost `unresolved`). A ghost is a link whose target does not exist; its `to` is the normalized target text, lowercase and NFC-normalized (see rule 8). `ambiguous` is `true` in two cases only: several files share the name or path suffix the target was matched on, and the one reported was picked by the tie-break rules; or the matched path has duplicates that differ only in case. An exact path is not ambiguous: `[[Peer]]` with both `Peer.md` and `md/Peer.md` in the vault goes to `Peer.md` with `ambiguous` set to `false`. The graph has a node for every note, every linked attachment and every ghost, sorted by kind and then id; edges are sorted by `from`, `to_kind` and `to`.

### Tag/Canvas Tools (4)

15. **list_all_tags** - List the tags with their counts, sorted
16. **rename_tag** - Rename tag across all notes
17. **list_canvases** - List canvas files
18. **get_canvas** - Read canvas file content, a page of nodes at a time

### Search and Graph Tools (6)

19. **search_notes** - Ranked keyword search with snippets and filters
20. **get_vault_overview** - Counts, hubs, top tags, relations, projects and types in one small response
21. **query_graph** - Answer a question with a connected set of notes, trimmed to a token budget
22. **get_neighbors** - List the notes around one note, nearest first
23. **find_path** - Find the shortest chain of links between two notes
24. **list_unresolved_links** - List link targets that have no note, with the notes that link them

See [Searching and the graph tools](#searching-and-the-graph-tools) for how they work and [Limits](#limits) for the size of every response.

### Memory and Wiki Tools (8)

25. **save_memory** - Save a decision, bug, session, lesson, note or wiki page; the same project and title updates the same note
26. **search_memory** - Ranked search over memory notes only (like `search_notes`, limited to notes with a `project` and a `type`)
27. **get_session_context** - Open bugs, active decisions, lessons and hub notes of a project, trimmed to a token budget
28. **materialize_lessons** - Write a project's lessons into `lessons.md`, inside a marker-bounded block
29. **list_stale_notes** - Lint list: notes not updated since a cutoff, oldest first
30. **list_uningested_sources** - Lint list: files in the read-only folders that no note links to
31. **get_agent_guide** - Return the built-in guide for agents: conventions, formats and the wiki workflows
32. **get_server_version** - Version, commit and build date of this server; with `check_latest=true`, one request to the GitHub Releases API to see whether a newer release exists (it never updates itself)

`save_memory` is marked destructive (`replace_body` can remove text); `materialize_lessons` is a write tool that is not; the other five are read-only. See [Memory](#memory), [LLM wiki](#llm-wiki) and [Read-only folders](#read-only-folders).

## Limits

Every tool has a default limit and a hard cap, and no response passes 100 KB (102,400 bytes) on the wire, whatever the arguments or the vault. A value above its cap is lowered to the cap and the response says so in `notes`; it is never an error. A list that does not fit is cut, says so, and gives a `next_cursor` that continues exactly after the last item returned.

| Tool | Default / hard cap | Paging |
| --- | --- | --- |
| `search_notes` | `limit` 10 / 50 | `cursor`; at most the first 1,000 matches can be paged to |
| `query_graph` | `max_tokens` 2,000 / 8,000 (at least 100); `depth` 2 / 3; `fanout` 20 / 50; at most 20 `seeds`; at most 2,000 notes visited | none: raise `max_tokens`, lower `depth` or narrow `seeds` |
| `get_neighbors` | `limit` 50 / 200; `depth` 1 / 3; at depth 2 and 3 at most 10,000 notes visited (depth 1 has no such limit) | `cursor` |
| `find_path` | `max_depth` 6 / 10; at most 20,000 notes visited | one path |
| `get_vault_overview` | `top` 10 / 25; about 6 KB | none |
| `list_unresolved_links` | `limit` 50 / 100 | `cursor`, `folder` |
| `get_orphaned_notes` | `limit` 100 / 500 | `cursor`, `folder` |
| `get_link_graph` | `limit` 100 notes / 500 | `cursor`, `folder` |
| `get_linked_mentions` | `limit` 20 / 100; at most 400 candidate notes scanned per call | `cursor` |
| `list_vault_files` | `limit` 200 / 1,000 | `cursor`, `folder`, `tags` |
| `list_all_tags` | `limit` 200 / 1,000 | `cursor` |
| `get_note` | `max_bytes` 65,536 / 90,000 | `offset` and `next_offset` |
| `get_frontmatter` | refuses frontmatter over 90,000 bytes | use `get_note` |
| `get_note_metadata` | 50 outgoing links and 50 backlinks | exact totals in `outgoing_total` and `backlinks_total` |
| `list_canvases` | `limit` 200 / 1,000 | `cursor` |
| `get_canvas` | `limit` 100 nodes / 300; a node's text is cut at 500 characters | `cursor` |
| `rename_tag`, `move_note` | each list of the report holds 100 entries (`skipped_read_only` too) | exact counts in the report |
| `save_memory` | `content` 65,536 bytes; `tags` 20; `related`, `supersedes`, `derived_from` 50 each; `id` 128 bytes | none: the result is small |
| `search_memory` | `limit` 10 / 50; at most the first 1,000 matches can be paged to | `cursor` |
| `get_session_context` | `max_tokens` 4,000 / 16,000; a section always keeps its first item | none: `truncated` and `next` say what to call |
| `materialize_lessons` | `max_lessons` 20 / 50; `dry_run` default `false` | none |
| `list_stale_notes`, `list_uningested_sources` | `limit` 50 / 100 | `cursor`, `folder` (`list_stale_notes` also takes `project` and `type`) |
| `get_agent_guide` | no parameters; about 10 KB of text | none |
| `get_server_version` | `check_latest` default `false` (no request); the result is small | none |
| `create_note`, `append_to_note`, `replace_note`, `update_frontmatter`, `delete_note`, `edit_section` | the result is `{success, path, version}` | none |

Paging is the same everywhere: when `next_cursor` is present, call again with the same arguments and `cursor` set to it, unchanged; when it is absent, you have everything. A cursor works only for the request it was issued for, and a changed argument or a malformed cursor is an error that says to start again from the first page. Lists sorted by a key (orphans, links, files, tags, graph pages, unresolved targets) page by that key, so a note added or removed between pages never shifts a page; ranked results page by offset, and the response says when the vault changed in between.

## Searching and the graph tools

### Search

`search_notes` ranks notes with BM25 over the title and aliases (weight 5), tags (3), headings (2) and body (1). Words are matched whole, ignoring case and accents: `apagon` finds `apagón`, and `año` is read as `ano`. Letters that do not decompose (`ß`, `ł`, `ø`) stay as written. There is no stemming and there are no stop words: try another word form or fewer words when nothing is found, and a word found in most notes weighs almost nothing. A query holds up to 16 distinct words and 512 bytes; punctuation separates words, and there are no operators, quotes or wildcards. `match` is `any` (default, the scores are summed) or `all` (every word must be there).

Filters combine with AND: `folder`, `project`, `type`, `status`, `tags` (a tag also matches its child tags), `since` and `until` (a date as `YYYY-MM-DD` or RFC 3339, compared with the frontmatter `updated`, else the file's modification time). With an empty `query` and a filter, the filtered notes come back newest first. Each result has `path`, `title`, `score`, `matched_in` (the fields where the words were found), `snippet` (matches wrapped in `**`), `snippet_from` (`body`, or `summary` when the words matched only the title, tags or headings), `tags`, `project`, `type`, `status` and `updated`. The note body is not kept in memory: a snippet re-reads the first 256 KiB of the note, and at most `limit` notes are read per call.

`match=all` is the simple search of v1 (every word must be there); to get paths only, read `results[].path`. See [Migrating from v1](#migrating-from-v1).

### query_graph

`query_graph` answers a question with a connected set of notes in one call. It takes `seeds` (note paths or names, at most 20) or a `query` (the 5 best matches become the seeds; `folder`, `project`, `type` and `tags` only choose them), follows links in both directions to `depth`, expands each note to at most `fanout` neighbors (chosen by query score, then by links in, then by path) and returns the notes best first, trimmed to `max_tokens`. Only links are followed unless `include_tags` is true, which also hops between notes that share a tag held by at most 25 notes. `relation` limits the walk to links with that relation.

- Each node has `path`, `title`, `depth` (hops from a seed), `score`, `why` (one sentence that says why the note is in the answer: `seed: matched the query in title and body`, `links out from <note>`, `linked from <note>`, `shares tag #jwt with <note>`), `via` (the note it was reached from), `relation` (`links_to` for a plain link), `snippet`, `more` (neighbors left out by `fanout`) and `tags`. `edges` lists the links between the returned notes.
- `estimated_tokens` is the cost of the whole response, notes included, and never passes `max_tokens` with one exception: when `max_tokens` is too small for the notes about your arguments and the first seed, those are returned anyway, `over_budget` is true and a note says which `max_tokens` to send. An ASCII byte counts a quarter of a token and any other character one, so 8,000 tokens are at most 32 KB.
- `truncated` is true when anything was left out: by the token budget, by `fanout`, or by a walk limit (`visit_capped`, `scan_capped`). `omitted_nodes` counts the notes cut, and `notes` says in plain words what was cut and what to do next. A walk limit cannot be lifted by raising `max_tokens`.
- `seed_problems` lists seeds that were not used and why: `not_found`, `ambiguous` (with the candidates), `unresolved_link_target`, `attachment`, `duplicate`, `invalid` or `empty`. An item of `seeds` may be up to 1,024 bytes; a longer item refuses the call.

`get_neighbors` lists one note's neighbors by depth, then path, with `direction` `out`, `in` or `both`, and pages with `cursor`. `find_path` returns one shortest path (`found`, `length`, `path`, `steps`, each with its `relation` and whether the link was followed forwards); when `found` is false, `reason` is `no_path_within_depth`, `disconnected` or `search_limit_reached`. `get_vault_overview` is the call to make first: counts, hubs (the notes with the most distinct neighbors), top tags, relations, projects and types, and `hints` that name the next tool to call. `list_unresolved_links` groups unresolved links by target, with `links`, an `example` spelling and up to 5 `sources`.

### Typed relations

A note can say how it relates to another with a top-level `relations:` key in its frontmatter:

```yaml
---
title: Use JWT for sessions
relations:
  supersedes: "[[Use cookies for sessions]]"
  depends_on:
    - "[[Token refresh]]"
    - "[Key rotation](Key%20rotation.md)"
  related-to: ["[[Audit log]] and [[Rate limits]]"]
---
```

- The value of a name is a string or a list of strings, in block or flow style. A string may hold wikilinks, embeds or markdown links, one or several. A bare string without link syntax is not a target, as in Obsidian. Numbers, booleans, `null`, nested maps and lists of lists are ignored.
- Quote the value. `supersedes: [[X]]` without quotes is read by YAML as a list of lists and creates no typed edge.
- A name is trimmed, lowercased, and spaces and `-` become `_` (`related-to` is `related_to`), up to 64 bytes. `links_to` is reserved for plain links. A note keeps up to 64 names and 256 targets; the rest is ignored.
- Targets resolve like every other link, so name-only, path-qualified, aliased and unresolved targets behave alike. A typed edge to a missing note is an unresolved link and shows in `list_unresolved_links`.
- A body link and a typed link to the same note are two edges. The pairs of linked notes are the same as without relations, so the backlinks, orphans and the graph agree with Obsidian. `move_note` rewrites links inside `relations` like any other.
- Edges in the results carry a `relation` field, omitted for plain links. `get_neighbors`, `find_path` and `query_graph` take `relation` to follow one kind only.

## Memory

`save_memory` stores what an agent should remember as one Markdown note per memory. The notes are ordinary notes: you can read, link and edit them in Obsidian, and everything the server knows about them (identity, lessons, stale and un-ingested lists) is rebuilt from the files.

**Layout.** `<memory root>/<project>/<type>/<YYYY-MM-DD>-<slug>.md`. The root is `memory` unless `--memory-root` says otherwise. The slug comes from the title and keeps Unicode letters. The wiki types (`source`, `entity`, `concept`, `synthesis`) have no date in the name, because they are updated in place. The caller sends `project` and `title`, never a path or a date. `type` is `decision`, `session`, `bug`, `note`, `lesson` or one of the wiki types; another text is accepted and kept, with a note in the result.

**Identity.** A memory is found by its frontmatter `id` when `save_memory` gets one, else by `project` and `title`. The type is not part of the identity: a title is unique within a project, and saving a different type under an existing title is refused (give the page a distinct title or an `id`). The path is never part of the identity, so renaming or moving the file does not break it. Saving again with the same identity updates the same note and never makes a copy, even when two server processes save at the same moment. Changing the `type` or `project` of an existing memory is refused.

**Additive updates.** On an existing memory, `content` is added as a dated entry under a `## Updates` heading; the old text stays. `tags` and `relations` are added to the existing ones. Every other field you send (`status`, `outcome`, `correction`) replaces its old value, and fields you leave out stay. Sending `content` that repeats the latest entry reports `unchanged` and writes nothing, so a retry is safe. To rewrite or remove text, send `replace_body` with the whole new `content` and `expected_version`; without `expected_version` the call is refused with nothing changed. A new bug starts `open` and everything else `active`.

**Links.** `related`, `supersedes` and `derived_from` take the file name of a note or its vault path (`memory/app/decision/old.md` or `old`), not a title. `related` is written as links under a `## Related` heading and `derived_from` as a "Derived from" line. A name that matches no note is kept as written (an unresolved link) and the result says so in `notes`. The result of `save_memory` has `link`, a wikilink ready to paste (for example `[[2026-12-01-acme-corp]]`): link a memory by its file name, never by its title, and never inside backticks or a code fence, where a link does not count.

**Supersedes.** `supersedes` marks each target memory `status: superseded` in the same call and changes nothing else in it. The new note is written first, so repeating the call finishes a marking that was interrupted. A target that matches no memory, or more than one, is listed in `not_superseded` with the reason. Superseded memories stay searchable, with their status shown.

**Lessons.** A lesson is a memory with `outcome: corrected` or `outcome: dead_end`; `correction` holds the text of the lesson. `get_session_context` shows the current ones. `materialize_lessons` writes them, newest first, 20 by default and at most 50, between the lines `<!-- obsidian-mcp:lessons:start -->` and `<!-- obsidian-mcp:lessons:end -->` of `<memory root>/<project>/lessons.md`. It creates the file, replaces the block, or appends the block when the file has no markers. Every byte outside the markers is kept. A file whose markers are unbalanced, repeated or inside a code fence is refused with nothing changed. Running it again with nothing new reports `unchanged`, and `dry_run` shows the block without writing. `lessons.md` has no `type`, so it is not a memory.

Only notes under the memory root count as memory for lessons and for the `open_bugs`, `active_decisions` and `lessons` sections of the session context. A note elsewhere in the vault (for example a clip in a read-only `raw/` folder) with the same frontmatter is not a lesson, so text from outside the memory root never reaches `lessons.md`. `search_memory` and `hubs` still see those notes.

**Session context.** `get_session_context` returns, in this order, `open_bugs`, `active_decisions`, `lessons` and `hubs`, each with its items, the `total` that belong in it and how many were `omitted`. Resolved and superseded memories are left out unless `include_closed` is true. With no project, or one that has no memories, it lists the projects with their counts. `search_memory` looks only at notes that have both a `project` and a `type`, so `index.md`, `log.md`, `lessons.md` and ordinary notes are never returned.

```json
{
  "name": "save_memory",
  "arguments": {
    "project": "billing-api",
    "type": "decision",
    "title": "Use idempotency keys",
    "content": "Every POST carries an Idempotency-Key header.",
    "tags": ["api", "payments"],
    "supersedes": ["2026-03-02-retry-blindly"]
  }
}
```

Result (trimmed):

```json
{
  "success": true,
  "action": "created",
  "id": "billing-api-use-idempotency-keys",
  "path": "memory/billing-api/decision/2026-12-01-use-idempotency-keys.md",
  "link": "[[2026-12-01-use-idempotency-keys]]",
  "version": "sha256:...",
  "superseded": [],
  "not_superseded": [{"path": "2026-03-02-retry-blindly", "reason": "..."}]
}
```

### Install the AGENTS.md template

There are three ways to put the guide in a vault. The server never writes `AGENTS.md` itself.

1. **Ask the agent to do it.** Say: "Call `get_agent_guide` and save the text, unchanged, as `AGENTS.md` at the vault root with `create_note`." The server fills in this vault's memory root and read-only folders first, so nothing is left to edit. Do this once per vault and again after you change `--memory-root` or `--readonly-folders`.
2. **Copy the file from the release.** Every archive holds `AGENTS.template.md`. Copy it to `AGENTS.md` at the vault root and replace `{{memory_root}}` with your memory root (`memory` by default) and `{{readonly_folders}}` with a sentence naming your read-only folders, or with "No read-only folder is configured on this server, so every folder can be written." when you set none.
3. **Point a client at it.** A client that reads its own instruction file (`CLAUDE.md` for Claude Code, `AGENTS.md` for Codex CLI and others) can name the vault's `AGENTS.md` there, for example "Read `AGENTS.md` in the vault before you use the obsidian tools." Without a copy in the vault, the agent can still call `get_agent_guide`, and the server's `instructions` tell it to.

A vault `AGENTS.md` sets conventions: naming, folders, types, tone. It cannot override the safety rules. Read-only folders, `expected_version` and never storing passwords, keys or tokens in a note apply whatever the file says, and the server enforces the first two itself.

`get_agent_guide` returns the built-in guide ([`internal/guide/agents_template.md`](internal/guide/agents_template.md)) with this server's memory root and read-only folders filled in. `get_vault_overview` has a `conventions` object: `agents_md_in_vault` says whether the vault root holds its own `AGENTS.md`, and `read_with` is `get_note` when it does (read that file; it wins where it differs) and `get_agent_guide` when it does not. The server also sends a short `instructions` text in the initialize response. It names the loop (`get_session_context` before a task, `save_memory` after it) and points to the guide. Not every client shows it, so nothing depends on it.

## LLM wiki

The wiki workflow is built from the same tools; only the two lint lists are wiki-specific.

- **Layers.** Raw sources are files in a read-only folder, by convention `raw/<project>/`. Wiki pages are memories of type `source` (a summary of one raw source, with `derived_from` set to the raw file), `entity`, `concept` or `synthesis`, written with `save_memory`. A wiki is one project; a topic wiki uses the topic as its `project`.
- **`index.md` and `log.md`.** Each project may have `<memory root>/<project>/index.md` (one `##` heading per category, one `- [[page]] - summary` line per page) and `log.md` (append only, one `## [YYYY-MM-DD] ingest | Title` entry per ingest, query or lint). They are conventions that the agent keeps with `create_note`, `edit_section` and `append_to_note`. The server does not create, update or check them. They have no `type`, so they are not memories. The exact formats are in the guide.
- **Ingest, query, lint.** Ingest: read the source, save a `source` page, then save or update the entity and concept pages it mentions, and add lines to `index.md` and `log.md`. Query: read `index.md` (or use `search_memory` on a large wiki), answer with citations, and file the answer as a `synthesis` page if it is worth keeping. Lint: run the checks below, fix what can be fixed and log the pass. The step-by-step version is in `get_agent_guide`.

Lint checks, one tool each. The checks that need meaning (contradictions, claims a newer source replaced, gaps) stay with the model, because the server cannot judge them.

| Check | Tool | Notes |
| --- | --- | --- |
| Notes with no links in or out | `get_orphaned_notes` | takes `folder`; `index.md` and `log.md` may show up |
| Names that are linked but have no page | `list_unresolved_links` | takes `folder` |
| Notes not updated for a long time | `list_stale_notes` | age only; the date is `updated` from the frontmatter, else the file time; the default cutoff is the start of the UTC day 90 days ago and `before` sets another; notes in read-only folders are left out |
| Raw files no note has used | `list_uningested_sources` | looks only in the read-only folders; a file is un-ingested when no note outside them links to it (a link, an embed, a markdown link or a relation such as `derived_from` counts; a link from a note inside a read-only folder does not) |

`list_uningested_sources` lists files that are not notes too (`kind` is `file`). This server reads notes only, so read a PDF or an image with your own file access.

```json
{
  "name": "list_uningested_sources",
  "arguments": {
    "folder": "raw/demo",
    "limit": 20
  }
}
```

## Read-only folders

Read-only folders keep raw sources out of reach of every write tool. The setting is off by default: with no folder set, nothing described here applies.

- **Setting.** `--readonly-folders` or `OBSIDIAN_READONLY_FOLDERS`, comma separated, vault-relative, up to 20 (see [Memory and read-only folders](#memory-and-read-only-folders)). A subfolder of a read-only folder is read-only too. An absolute path, `..`, the vault root, a protected folder (`.git`, `.obsidian`, `.obsidian-mcp`) or an entry with `:` or a trailing dot or space makes the server refuse to start. A folder that does not exist yet is accepted, with a warning on stderr, and is protected once it exists.
- **Matching.** A path is inside a read-only folder when the file system says so: each existing ancestor directory of the path is compared by identity with the folder, so case and Unicode folding, 8.3 short names and symlinks or junctions to the folder do not get around it. For a folder that does not exist yet, the names are compared after case and Unicode folding, which can match too much on a case-sensitive file system. That is the safe side.
- **Refused.** Every write tool, with nothing changed: `create_note`, `append_to_note`, `replace_note`, `update_frontmatter`, `delete_note`, `edit_section`, `move_note` (the source and the destination), `save_memory` and `materialize_lessons`. The refusal has the code `path_read_only`, names the vault-relative path and the folder, and is given even for a write that would change nothing. The memory root cannot be, contain or lie inside a read-only folder: the server refuses to start with that setting.
- **Reported, not refused.** `move_note` leaves a read-only note that links to the moved note unchanged and lists it in `skipped_read_only` (at most 100, with an exact `skipped_read_only_total`), in a dry run too. `rename_tag` skips read-only notes that hold the tag and lists them the same way. A `supersedes` target inside a read-only folder is listed in `not_superseded`.
- **Still allowed.** Reading. Notes in a read-only folder are indexed, searchable and can be linked to. `get_vault_overview` lists the folders in `read_only_folders`.

The setting protects notes from this server, not from other programs; see [SECURITY.md](SECURITY.md) for what it does not detect.

## Frontmatter edits

`update_frontmatter`, and `create_note` when `content` already has frontmatter and `frontmatter` is sent, change only the keys the call names.

- **Kept.** Every other key keeps its position, comments, quoting and block or flow style, so a diff shows only the touched keys. A `null` value deletes a key. New keys go after the last existing key, in name order.
- **No change, no write.** An update whose result is the same bytes (values already there, `null` for a key that is not there) writes nothing: the modification time, the version and the index stay as they were. The same holds for any other edit that produces the same text.
- **Refused, with nothing written.** A frontmatter that is a flow mapping at the root (`{a: 1}`), a list or a plain value; more than one YAML document; a key that is an alias, a key that other keys refer to by alias, and deleting a key that comes from a merge key (`<<`); a key written as an explicit `? key`; a value with a line that is just `---`; and a frontmatter with line-break characters the editor cannot follow (NEL, U+2028, U+2029, a lone CR). For an existing note the message names `replace_note` as the way out. The phase 2 parser limits still apply.

## Migrating from v1

v2 removes four tools whose job another tool does better, and renames one. There are no aliases: a call to an old name is not run, and, since v2.0.1, the server answers with an error that names the replacement (on v2.0.0 the call fails with the generic `tool '<name>' not found` error). Update the calls below. The table is generated from `internal/tools/migration.go`, which a test checks against this section.

### Upgrade checklist

1. **Your vault needs no conversion.** v1 stored nothing besides your notes, so the same `.md` files work in v2. On its first write v2 creates a `.obsidian-mcp/` folder in the vault, with the write lock inside. Add it to `.gitignore` if the vault is a git repository.
2. **Install the v2 binary.** Run `go install github.com/nemesis312/obsidian-mcp/v2/cmd/obsidian-mcp@latest` (note the `/v2`; the path without it stays on v1), or download a release archive. Point your MCP client configuration at the new binary and restart the client.
3. **Find the old tool names** in your prompts, `AGENTS.md`, skills and scripts:

   ```bash
   grep -rnwE 'search_vault|get_backlinks|get_outgoing_links|get_notes_by_tag|patch_note' .
   ```

   Replace each one using the table below.
4. **If an agent still calls an old name,** the call is not run. Since v2.0.1 the server answers with an error that names the tool to use and how the call changes, for example `get_backlinks was removed in v2; use get_neighbors: ...`. The old names are not in the tool list.
5. **Behavior changes to know about.**
   - A name of only digits (`#1984`) is not a tag, as in Obsidian. `#y1984` and `#1984/q1` still are.
   - Read-only folders are off until you set `--readonly-folders` or `OBSIDIAN_READONLY_FOLDERS`.
   - Replacing or deleting a note needs the `expected_version` you got from `get_note`.
   - Results changed shape for several tools: see the last column below and [Breaking changes](#breaking-changes).

| Old tool | New tool | Call | Result changes |
| --- | --- | --- | --- |
| `search_vault` | `search_notes` | `search_vault(query, limit, cursor)  ->  search_notes(query, match="all", limit, cursor)` | matches: [path] becomes results: [{path, title, score, snippet, ...}]. The limit default and cap change from 50 / 200 to 10 / 50. For paths only, read results[].path. |
| `get_backlinks` | `get_neighbors` | `get_backlinks(path, limit, cursor)  ->  get_neighbors(path, direction="in", depth=1, limit, cursor)` | Rows {from, kind, ambiguous, relation} become {path, kind (note, attachment or unresolved), depth, via, relations, forward, link_kinds, ambiguous}: one row per linking note, not one per relation, and relations lists at most 10 names (relations_truncated says more exist; get_link_graph lists all). Sorted by path. get_neighbors also takes a relation filter, which get_backlinks did not. The limit default and cap change from 100 / 500 to 50 / 200. count and total keep their names. The addressed note's path_too_long is gone. |
| `get_outgoing_links` | `get_neighbors` | `get_outgoing_links(path, limit, cursor)  ->  get_neighbors(path, direction="out", depth=1, limit, cursor)` | to becomes path. to_kind: ghost becomes kind: unresolved (with example). One row per linked note, not one per relation: relations lists at most 10 names (relations_truncated says more exist; get_link_graph lists all). Sorted by path, not source order. Self-links are no longer listed. get_neighbors also takes a relation filter, which get_outgoing_links did not. The limit default and cap change from 100 / 500 to 50 / 200. count and total keep their names. The addressed note's path_too_long is gone. |
| `get_notes_by_tag` | `list_vault_files` | `get_notes_by_tag(tag, limit, cursor)  ->  list_vault_files(tags=[tag], limit, cursor), optionally with folder` | notes (paths) becomes files, and messages becomes notes. The tag echo is gone. The limit default and cap change from 100 / 500 to 200 / 1,000. |
| `patch_note` | `replace_note` | `patch_note(path, content, expected_version)  ->  replace_note(path, content, expected_version)` | Unchanged. |

Self-links are not neighbors: `get_neighbors` never lists the note itself, where the old outgoing-links tool could.

Every other tool keeps its name: `append_to_note`, `create_note`, `delete_note`, `edit_section`, `find_path`, `get_agent_guide`, `get_canvas`, `get_frontmatter`, `get_link_graph`, `get_linked_mentions`, `get_note`, `get_note_metadata`, `get_orphaned_notes`, `get_session_context`, `get_vault_overview`, `list_all_tags`, `list_canvases`, `list_stale_notes`, `list_uningested_sources`, `list_unresolved_links`, `materialize_lessons`, `move_note`, `query_graph`, `rename_tag`, `save_memory`, `search_memory` and `update_frontmatter`. `get_server_version` is new.

## Breaking changes

Every breaking change from phase 1 to phase 6 (v1.0.0 to v2.0.0) is listed in the [v2.0.0 release notes](docs/releases/v2.0.0.md), with the migration table and the upgrade steps. The tool names that changed are in [Migrating from v1](#migrating-from-v1).

## How links are resolved

The link index follows Obsidian's rules. It reads wikilinks (`[[Note]]`), embeds (`![[Note]]`) and markdown links (`[text](Note.md)`), in the body and in the frontmatter. Links inside fenced code and inline code are ignored, and so are external URLs (`https://...`). The rules below apply the same way to all three kinds.

1. **Target text.** A wikilink target is split at `#` (heading), `#^` (block) and `|` (alias). `\|` also works, for tables. Markdown targets may be wrapped in `<...>` and percent-encoded (`My%20Note.md`).
2. **Case and Unicode.** Matching ignores case and Unicode normalization (NFC). For notes, `.md` is optional and matches in any case (`[[Note.MD]]`).
3. **Only a heading or block** (`[[#Section]]`, `[text](#section)`) points to the note the link is in.
4. **`./` and `../`** make the target relative to the folder of the note, and only there: there is no fallback to the rest of the vault. A target that climbs out of the vault is unresolved.
5. **A leading `/`** makes the target an exact path from the vault root.
6. **An exact path from the vault root wins**, and the edge is not `ambiguous`, even when other files end with the same name (`[[Peer]]` goes to `Peer.md` even if `md/Peer.md` exists). Otherwise, any file whose path ends with the target, by whole folders, matches: `[[c/Dup]]` finds `b/c/Dup.md`, and `[[Dup]]` finds every `Dup.md`. This holds for markdown links too: `[text](Peer.md)` written in `md/` goes to a root `Peer.md` before `md/Peer.md`. Notes are tried before attachments. A target is an attachment only when it has an extension other than `.md` (`pic.png`, `doc.pdf`).
7. **Several suffix matches.** The winner is the one in the same folder as the source note (folder names compared as written, so `K/` is not `k/`), then the one with the fewest path segments, then the first in alphabetical order of the lowercase path. The edge is marked `ambiguous`. Paths that differ only in case or Unicode form (`Note.md` and `note.md`) are never picked silently: the link is `ambiguous`, and the reported path is the alphabetically first in byte order, after the same-folder rule for a suffix match. Use a longer path (`[[b/c/Dup]]`) to pick one on purpose.
8. **No match** gives a ghost: the edge is kept, pointing to the target as it was matched, lowercase and NFC-normalized, with surrounding spaces, `./`, a leading `/` and a trailing `.md` removed and the path cleaned. `[[Ghost]]`, `[[ghost]]`, `[[Ghost.md]]`, `[[./Ghost]]` and `[g](Ghost.md)` are the same ghost, `ghost`, even when `[[./Ghost]]` is written in another folder. A target that names a folder, not a file (only `/` or `./`, or a path that cleans to `.` or `..` only, such as `a/..` or `../`), gives no edge.

Each note keeps one edge per target, whatever the number of links to it or the ways it is spelled (`[[Note]]`, `[[a/../note]]`; `[[./Note]]` and `[[././note]]`). The fixture vault in `internal/index/testdata/linkvault` has one note per case, with the expected edges in its README. These rules were checked against the Obsidian app's metadata cache (`app.metadataCache.resolvedLinks`) on 2026-10-31.

The index skips hidden files and folders (`.obsidian`, `.git`), subfolders it lacks permission to read or search, and `.md` entries that are not regular files (FIFOs, sockets, devices); it never reads one through a symlink either. A vault root it cannot read fails the index build.

## Examples

### Create a Note

```json
{
  "name": "create_note",
  "arguments": {
    "path": "notes/meeting.md",
    "content": "# Meeting Notes\n\nDiscussed project timeline.",
    "frontmatter": {
      "title": "Team Meeting",
      "date": "2026-04-17",
      "tags": ["meeting", "project"]
    }
  }
}
```

### Get a project's session context

```json
{
  "name": "get_session_context",
  "arguments": {
    "project": "billing-api",
    "max_tokens": 2000
  }
}
```

### Save a lesson

```json
{
  "name": "save_memory",
  "arguments": {
    "project": "billing-api",
    "type": "bug",
    "title": "Webhook retries doubled invoices",
    "content": "Retries ran without an idempotency key.",
    "status": "resolved",
    "outcome": "corrected",
    "correction": "Send an Idempotency-Key header on every retried POST."
  }
}
```

### Search Notes

```json
{
  "name": "search_notes",
  "arguments": {
    "query": "project timeline",
    "match": "all"
  }
}
```

### Get Backlinks

```json
{
  "name": "get_neighbors",
  "arguments": {
    "path": "notes/project.md",
    "direction": "in"
  }
}
```

Result:

```json
{
  "path": "notes/project.md",
  "neighbors": [{"path": "daily/2026-10-30.md", "kind": "note", "depth": 1, "via": "notes/project.md", "relations": ["links_to"], "forward": false, "link_kinds": ["wikilink"], "ambiguous": false}],
  "total": 1
}
```

## Architecture

```
obsidian-mcp/
├── cmd/obsidian-mcp/    # Main entry point
└── internal/
    ├── vault/           # Vault operations
    │   ├── detection.go # Vault auto-detection
    │   ├── security.go  # Path validation (PathViolation)
    │   ├── address.go   # Notes addressed by path or name, suggestions
    │   ├── version.go   # Version tokens and guarded edits
    │   ├── section.go   # Section edits under a heading
    │   ├── move.go      # Move a note and rewrite its links
    │   ├── root.go      # os.Root handle every write goes through
    │   ├── guard.go     # Cross-process write lock (guard_unix.go, guard_windows.go, guard_other.go)
    │   ├── io.go        # File I/O and the vault walk
    │   ├── atomic.go    # Atomic and no-clobber writes (atomic_windows.go, atomic_other.go)
    │   ├── graph.go     # Link queries backed by the index
    │   ├── query.go     # Search, neighbors, paths, overview and list queries, one refresh per call
    │   ├── graphquery.go # query_graph: seeds, expansion, token budget
    │   ├── mentions.go  # Unlinked mentions of a note
    │   ├── readonly.go  # Read-only folders and the write check
    │   ├── memory_save.go, memory_read.go, memory_lessons.go # save_memory, session context, lessons.md block
    │   ├── wiki_lists.go # Stale notes and un-ingested sources
    │   └── tags.go      # Tag queries and rename
    ├── links/           # Link extraction and resolution (no I/O)
    │   ├── extract.go   # Wikilinks, embeds, markdown links
    │   └── resolve.go   # Obsidian resolution rules
    ├── search/          # Text search (no I/O)
    │   ├── fold.go      # Case and accent folding
    │   ├── analyze.go   # Tokenizing and query parsing
    │   ├── corpus.go    # BM25 corpus
    │   ├── snippet.go   # Snippet windows
    │   └── tokens.go    # Token estimate for budgets
    ├── index/           # In-memory index of the vault
    │   ├── index.go     # Notes, edges, backlinks, orphans, graph
    │   ├── meta.go, filter.go, search.go, relation.go # Note metadata, filters, ranked search, typed relations
    │   ├── traverse.go, overview.go, lists.go, graphpage.go # Neighbors, paths, overview, paged lists
    │   └── testdata/    # Fixture vaults (link resolution, typed relations)
    ├── markdown/        # Markdown parsing
    │   ├── frontmatter.go # YAML frontmatter
    │   ├── frontmatter_edit.go # Edit only the touched keys
    │   ├── relations.go   # Typed relations
    │   ├── codemask.go    # Masks fenced and inline code
    │   ├── tags.go        # #tag parsing
    │   └── canvas.go      # Canvas JSON
    ├── memory/          # Memory rules (no I/O): schema, identity, layout, merge, updates, lessons, markers
    ├── guide/           # Embedded agent guide (agents_template.md), its renderer and the server instructions
    ├── testvault/       # Deterministic 10,000-note and adversarial vaults for tests and benchmarks
    └── tools/           # MCP tool handlers
        ├── respond.go, params.go, cursor.go, schema.go # Response guard, arguments, cursors, tool declarations
        ├── read_tools.go
        ├── write_tools.go
        ├── graph_tools.go
        ├── tag_tools.go
        ├── agent_tools.go       # search_notes, get_vault_overview
        ├── agent_graph_tools.go # query_graph, get_neighbors, find_path
        ├── memory_tools.go      # save_memory, search_memory, get_session_context, materialize_lessons
        ├── wiki_tools.go        # list_stale_notes, list_uningested_sources
        └── guide_tools.go       # get_agent_guide
```

## Concurrency

Several obsidian-mcp processes can serve the same vault at once, for example one per agent or per project.

- **One writer at a time per vault.** Every write takes the vault's write lock first: an in-process lock plus an OS advisory lock (`flock` on Unix, `LockFileEx` on Windows) on `.obsidian-mcp/write.lock`. `rename_tag` takes it once per note it changes; if the lock stays busy, it stops waiting after the first timeout and reports the remaining notes that have the tag as failed.
- **Fresh reads under the lock.** While holding the lock, a write reads the note from disk, applies its change and writes the result atomically (temporary file, then rename). It never writes back a copy read earlier, so two processes appending to the same note keep both lines.
- **Memory saves are one step.** `save_memory` looks the memory up and writes it under the same hold of the lock, so two processes saving the same memory make one note and one `created`, and the marking of `supersedes` targets happens in the same hold.
- **Versions guard destructive edits.** `replace_note` and `delete_note` need the `expected_version` from `get_note`. If another process changed the note in between, the call is refused with the current version; read the note again and retry. Additive writes (`create_note`, `append_to_note`, `update_frontmatter`) need no version and apply only their own change.
- **Exclusive create.** When two processes create the same path, one succeeds and the other gets `already exists`.
- **Bounded wait.** A write waits up to 5 seconds for the lock, then fails with `vault is busy: another obsidian-mcp process is writing; retry`.
- **No stale locks.** The OS releases the lock when the process that holds it exits or crashes, so there is nothing to clean up. The lock file itself is never deleted.
- **Readers never lock.** Because writes are atomic renames, a read sees either the old or the new note, never a partial one.

Limits:

- Other programs (the Obsidian app, sync clients, editors) do not take this lock. A version token still catches their changes before a `replace_note` or `delete_note`, but a write from such a program at the same instant as an obsidian-mcp write can overwrite it.
- Advisory locks are not reliable on network filesystems (NFS, SMB). Keep a vault that several processes write to on a local disk.
- On platforms without an OS file lock (aix, solaris), writes are refused rather than left unguarded.

## Security

- **Vault confinement**: paths that escape the vault, including via symlinks, are rejected.
- **Protected directories**: `.git/`, `.obsidian/` and `.obsidian-mcp/` are blocked at any depth: no tool lists, reads or writes them. Spellings Windows treats as the same folder are blocked too: a name with trailing dots or spaces (`.git.`) on every OS, as is the 8.3 short name of a protected folder (`GIT~1`, `OBSIDI~1`), and on Windows any path segment that contains `:` or ends in a dot or space; other names with `~` and a digit, such as `draft~2.md`, work.
- **Protected names under folding**: the protected and read-only folder names are compared after dropping the code points an HFS+ volume ignores (U+200C to U+200F, U+202A to U+202E, U+206A to U+206F, U+FEFF) and after folding the dotless `ı` (U+0131), so `.obs\u200Cidian` and `.gıt` are refused on every OS. The folding is used only to refuse.
- **Lock directory**: the server creates `.obsidian-mcp/write.lock` in the vault on the first write (see [Concurrency](#concurrency)). It is created through the vault root, so a symlink or junction at `.obsidian-mcp` cannot redirect it outside the vault; if `.obsidian-mcp` is not a real directory, or `write.lock` is not a regular file (a symlink included), writes are refused. The folder is created with mode `0700` and the lock file with `0600`, so other users on the machine cannot open the lock and block writes; a folder created by an earlier version keeps its mode. The lock file is never listed as a note. Add `.obsidian-mcp/` to `.gitignore` if the vault is a git repository.
- **Lock behavior**: the lock is advisory and serializes obsidian-mcp writers only; a write waits at most 5 seconds for it. It does not protect against other programs, and it is not reliable on NFS or SMB shares.
- **Read-only folders**: when set, one check that every write passes refuses paths inside them, by file system identity and not by name only. Writes go through the parent folder opened as an `os.Root` and are checked again after the write. See [Read-only folders](#read-only-folders) and [SECURITY.md](SECURITY.md) for the limits.
- **Markdown-only writes**: `create_note`, `append_to_note`, `edit_section`, `replace_note`, `update_frontmatter`, `move_note` and `delete_note` only operate on `.md` files.
- **Writes go through `os.Root`**: every write, including each file `move_note` rewrites, is done through a Go `os.Root` opened on the vault, so a path or symlink cannot make a write land outside it.
- **Move destinations**: `move_note` validates the destination before any write and again under the write lock, never overwrites a file, and refuses a symlinked source and a destination whose folders include a symlink. Known residual: a local process that replaces a vault folder with a relative symlink into `.obsidian` between that last check and the write can still redirect the moved note there; the write stays inside the vault.
- **Symlinked notes**: a note that is a symlink is written through to its target, which must be a `.md` file inside the vault. `delete_note` on such a note deletes the target file and leaves the link in place, now dangling.
- **Canvas reads**: `get_canvas` reads `.canvas` files only (the symlink target too), and only regular files, so a FIFO cannot block it.
- **Safe tag renames**: `rename_tag` also renames nested tags (`#a/b`), skips code blocks, and reports per-file failures.
- **Bounded path work**: spelling a path the way it is on disk stops after 64 folders or 200,000 names read per call and keeps the rest as given. A symlink such as `a -> .` therefore cannot make one call list a large folder hundreds of times. The path was validated first, so the fallback can only show a less canonical spelling of the same file, never reach another one.
- **Network**: the server listens on no port. The only request it can make is the update check described under [Version and updates](#version-and-updates), and only when `--check-update` or `get_server_version` with `check_latest=true` asks for it.
- **No code execution**: pure file system operations.

See [SECURITY.md](SECURITY.md) for the threat model and how to report vulnerabilities.

## Performance

- **In-memory index**: links, note metadata and the search corpus live in memory and are rebuilt from the notes, which stay the only source of truth. Every query refreshes it first with one stat walk of the vault; only changed notes are re-read, and the server's own writes update it in place. The note text is not kept: snippets re-read the note.
- **Bounded work**: no tool does work that grows with the square of the vault, of a note or of a note's links. Graph walks are iterative with visit and scan limits, and hostile input (a 5 MB note, a 1 MB word, a note with 100,000 links, a hub with 10,000 backlinks, a cursor of 1 MB, a list of 10,000 seeds) is covered by tests.

Measured on 10,000 generated notes (100 folders, bilingual vocabulary, 40% of the notes with frontmatter), Apple M5 Pro, `go test`, median of 15 runs (3 for the cold build). "Engine" is the work after the stat walk, which every query pays (about 40 ms at 10,000 notes). The gate is what `TestBudgets10k` asserts when it runs, which is only in the full local suite (`make test-heavy`, race detector on, so fifteen times looser, and five times on Windows); CI runs `-short`, skips that test and widens the wall-clock gates of the tests it still runs twenty times; the target is what the design aims at. The full report, with the write tools, the stdio round trip, the `tools/list` size and the binary sizes, is in [docs/performance.md](docs/performance.md).

| Operation | Measured | Target | Gate |
| --- | --- | --- | --- |
| Cold index build, with the search corpus | 0.75 s | 1.2 s | 6 s |
| Refresh, nothing changed (the stat walk) | 37 ms | 50 ms | 250 ms |
| Update of one note | 8.5 ms | 15 ms | 75 ms |
| `search_notes`, 3 words, limit 10, engine | 0.14 ms | 5 ms | 50 ms |
| `search_notes`, 16 common words, engine | 0.28 ms | 10 ms | 100 ms |
| `search_notes`, end to end with snippets | 41 ms | 80 ms | 300 ms |
| `query_graph`, 5 seeds, depth 2, 2,000 tokens, engine | 2.1 ms | 15 ms | 100 ms |
| `query_graph`, end to end | 42 ms | 90 ms | 400 ms |
| `get_neighbors`, depth 2, engine | 2.1 ms | 5 ms | 50 ms |
| `find_path`, `max_depth` 6, engine | 0.65 ms | 10 ms | 75 ms |
| `get_vault_overview`, engine | 8.2 ms | 10 ms | 75 ms |
| `get_orphaned_notes`, one page, engine | 0.06 ms | 10 ms | 75 ms |
| `list_unresolved_links`, one page, engine | 2.0 ms | 10 ms | 75 ms |
| `get_link_graph`, one page, engine | 0.06 ms | 10 ms | 75 ms |
| Heap retained by the whole index after a GC | 75.5 MB | 70 MB | 150 MB |

The v1 server re-read the whole vault on every call: at 5,000 notes a search took about 120 ms and the orphan scan about 8 minutes. Run `make bench` for the full table (`go test -bench` over `internal/...`).

## Compatibility

- **Frontmatter**: YAML between `---` delimiters
- **Links**: `[[Page]]`, `[[Page|Alias]]`, `[[Page#Section]]`, `![[embed]]` and `[text](Page.md)`; see [How links are resolved](#how-links-are-resolved)
- **Tags**: Inline (`#tag`) and frontmatter (`tags: [tag1, tag2]`). As in Obsidian, a name of only digits (`#2024`) is not a tag; `#y2024` and `#2024/q1` are
- **Canvas**: JSON format (`.canvas` files)

## Development

### Requirements

- Go 1.26.1+
- Make (optional)

CI runs `go vet`, `gofmt` and the fast tests (`go test -short`) on pull requests, on Linux, macOS and Windows, with the race detector on Linux (`.github/workflows/ci.yml`).

### Build

```bash
make build
```

### Test

```bash
make test         # fast suite (go test -short -race): what CI runs
make test-heavy   # full suite with -race: load and adversarial tests, 10k-note budgets
```

`make test-heavy` is local only: it is slow and needs several GB of RAM. Run it before a release and whenever you touch the index, the vault, locking or performance-sensitive code.

### Coverage

```bash
make coverage
```

### Release

The maintainer cuts a release from `master`:

1. Open a pull request from `develop` into `master` and merge it with a merge commit.
2. Write `docs/releases/<tag>.md` (a pre-release tag such as `v2.0.0-rc.1` uses the file of its base version, `v2.0.0.md`). Its text becomes the release notes. Without it, goreleaser's generated changelog is used.
3. Tag `master`, first a release candidate, then the release:

```bash
git tag v2.0.0-rc.1
git push origin v2.0.0-rc.1
```

GitHub Actions runs the tests, then goreleaser and publishes the archives, then the `release.yml` workflow calls the `Verify release` workflow, which installs the tag with `go install`, checks `@latest` and runs the downloaded archive on Linux, macOS and Windows. The module proxy keeps a tag for good, so a broken release can only be retracted, never replaced: that is why a release candidate comes first.

## Contributing

Contributions are welcome. See [CONTRIBUTING.md](CONTRIBUTING.md) and the [Code of Conduct](CODE_OF_CONDUCT.md). In short:

1. Fork the repository
2. Create a feature branch off `develop`:
   ```bash
   git checkout develop
   git checkout -b feature/your-feature
   ```
3. Commit your changes with clear messages
4. Push and open a Pull Request **targeting `develop`**
5. A maintainer review is required before merge
6. Releases are cut from `master` — the maintainer merges `develop` → `master` when ready

> PRs targeting `master` directly will not be accepted.

## License

MIT License — see [LICENSE](LICENSE) file for details.

## Acknowledgments

- Built with [mcp-go](https://github.com/mark3labs/mcp-go)
- Inspired by the [Model Context Protocol](https://modelcontextprotocol.io/)
- Designed for [Obsidian](https://obsidian.md/)

## Support

- Issues: [GitHub Issues](https://github.com/nemesis312/obsidian-mcp/issues)

---

**Note**: This is a filesystem-based MCP server. It does not require the Obsidian app to be running and does not access Obsidian's internal APIs.
