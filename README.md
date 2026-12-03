# Obsidian Vault MCP Server

A high-performance Model Context Protocol (MCP) server for Obsidian vaults, written in Go. Provides filesystem-based access to your Obsidian notes with full support for frontmatter, wikilinks, tags, and canvas files.

## Features

- **Zero Dependencies**: Single binary, no runtime requirements
- **Fast & Secure**: Built in Go with path traversal protection
- **Filesystem-Based**: Direct vault access, no Obsidian app required
- **Full Obsidian Support**: Frontmatter (YAML), wikilinks, tags, canvas files
- **28 MCP Tools**: CRUD, ranked search, link-graph navigation and tags, every response bounded to 100 KB

## Installation

### Binary Releases

Download prebuilt binaries from the [releases page](https://github.com/nemesis312/obsidian-mcp/releases).

Available for:
- macOS (Universal Binary — arm64 + amd64)
- Linux (amd64, arm64)
- Windows (amd64, arm64)

### From Source

Requires Go 1.26.1+ (see `go.mod`):

```bash
go install github.com/nemesis312/obsidian-mcp/cmd/obsidian-mcp@latest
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

### Version

```bash
obsidian-mcp --version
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

## Available Tools

### Addressing, versions and errors

Every tool that takes a note accepts `path` as a vault-relative path (with or without `.md`) or as a bare note name (`"Deep Note"`), resolved the way a `[[Deep Note]]` link written at the vault root would be. A leading `/` means the vault root. Absolute filesystem paths are refused (`absolute paths are not accepted`). A name that matches several notes is an error that lists them (`ambiguous note name "Dup": matches a/Dup.md, b/Dup.md; pass one of these paths`); an unknown name lists close matches (`note not found: Deep Not; did you mean: sub/Deep Note.md?`). Results report the canonical path.

Every note has a `version`: `sha256:` plus 16 hex characters of the hash of its bytes. `get_note` and `get_note_metadata` return it, and every write returns the new one.

| Tool | `expected_version` | Result |
| --- | --- | --- |
| `patch_note`, `delete_note` | Required. Without it the call is refused (`expected_version is required ...`). If the note changed, the call is refused with `version conflict: ... current version: sha256:...`. | `patch_note`: `{"success":true,"path":"n.md","version":"sha256:..."}`. `delete_note`: `{"success":true,"path":"n.md"}`. |
| `edit_section` | Required for `mode=replace`, optional for `append` and `prepend`. Checked the same way. | `{"success":true,"path":"n.md","version":"sha256:..."}` |
| `move_note` | Optional: a move does not change the note's content. Required when `new_path` is inside a hidden folder (a folder name starting with `.`). Checked the same way when given. | See [Moving and renaming notes](#moving-and-renaming-notes). |
| `append_to_note`, `update_frontmatter` | Optional. When given, it is checked the same way. | `{"success":true,"path":"n.md","version":"sha256:..."}` |
| `create_note` | Not used. `path` is a path, not a name; a leading `/` means the vault root. | `{"success":true,"path":"n.md","version":"sha256:..."}` |

`get_note` returns `{"path":"n.md","version":"sha256:...","content":"..."}`. `get_note_metadata` returns its usual object plus `version`, with `path` canonical. `get_frontmatter` still returns the bare frontmatter map.

Error messages that changed: `append_to_note`, `patch_note`, `update_frontmatter` and `delete_note` on a path that is not a `.md` note now say `note not found`. `create_note` still refuses another extension with `only .md notes are supported (got ".png" extension)`. `get_linked_mentions` with an unknown name now says `note not found` too. `get_canvas` reads `.canvas` files only and refuses anything else with `not a canvas file`.

### Read Tools (5)

1. **list_vault_files** - List markdown files, optionally in a folder, one page at a time
2. **get_note** - Read note content with its path and version; a large note comes in parts
3. **search_vault** - Search for notes containing query (ranked; use `search_notes` for snippets and filters)
4. **get_frontmatter** - Extract YAML frontmatter
5. **get_note_metadata** - Get frontmatter, links, and backlinks (up to 50 of each, with exact totals)

### Write Tools (7)

6. **create_note** - Create new note with optional frontmatter
7. **append_to_note** - Append content to existing note
8. **patch_note** - Replace note content
9. **update_frontmatter** - Update frontmatter fields (preserves body)
10. **delete_note** - Delete a note
11. **edit_section** - Replace, append to or prepend to one section of a note
12. **move_note** - Move or rename a note and rewrite the links the move changes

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

### Graph/Link Tools (5)

13. **get_backlinks** - Find notes linking to target
14. **get_outgoing_links** - Get the links from a note: wikilinks, embeds and markdown links
15. **get_orphaned_notes** - Find notes with no incoming or outgoing links
16. **get_linked_mentions** - Find notes that say the target's name without linking it
17. **get_link_graph** - Page through the vault link graph

Links are resolved the way Obsidian does it; see [How links are resolved](#how-links-are-resolved). Paths in results are vault-relative and use `/` on every OS.

| Tool | Result |
| --- | --- |
| `get_backlinks` | `{"path": "b.md", "backlinks": [{"from": "a.md", "kind": "wikilink", "ambiguous": false}], "count": 1}`. Sorted by `from`. Self-links are left out. |
| `get_outgoing_links` | `{"path": "a.md", "links": [{"to": "b.md", "to_kind": "note", "kind": "wikilink", "ambiguous": false}], "count": 1}`. Source order, one entry per target. |
| `get_orphaned_notes` | `{"orphans": ["lonely.md"], "count": 1}`. Sorted. |
| `get_link_graph` | `{"nodes": [{"id": "a.md", "kind": "note"}], "edges": [{"from": "a.md", "to": "b.md", "to_kind": "note", "kind": "wikilink", "ambiguous": false}], "node_count": 1, "edge_count": 1}`. |

Every list result also carries `total` (the full count), `truncated`, and `next_cursor` when there is more; `count` is the number returned. `get_backlinks`, `get_outgoing_links` and `get_neighbors` take an optional `relation` (see [Typed relations](#typed-relations)), and every edge has a `relation` field when it is typed.

`kind` is `wikilink`, `embed` or `markdown`. `to_kind` is `note`, `attachment` or `ghost`. A ghost is a link whose target does not exist; its `to` is the normalized target text, lowercase and NFC-normalized (see rule 8). `ambiguous` is `true` in two cases only: several files share the name or path suffix the target was matched on, and the one reported was picked by the tie-break rules; or the matched path has duplicates that differ only in case. An exact path is not ambiguous: `[[Peer]]` with both `Peer.md` and `md/Peer.md` in the vault goes to `Peer.md` with `ambiguous` set to `false`. The graph has a node for every note, every linked attachment and every ghost, sorted by kind and then id; edges are sorted by `from`, `to_kind` and `to`.

### Tag/Canvas Tools (5)

18. **list_all_tags** - List the tags with their counts, sorted
19. **get_notes_by_tag** - Find notes with specific tag
20. **rename_tag** - Rename tag across all notes
21. **list_canvases** - List canvas files
22. **get_canvas** - Read canvas file content, a page of nodes at a time

### Search and Graph Tools (6)

23. **search_notes** - Ranked keyword search with snippets and filters
24. **get_vault_overview** - Counts, hubs, top tags, relations, projects and types in one small response
25. **query_graph** - Answer a question with a connected set of notes, trimmed to a token budget
26. **get_neighbors** - List the notes around one note, nearest first
27. **find_path** - Find the shortest chain of links between two notes
28. **list_unresolved_links** - List link targets that have no note, with the notes that link them

See [Searching and the graph tools](#searching-and-the-graph-tools) for how they work and [Limits](#limits) for the size of every response.

## Limits

Every tool has a default limit and a hard cap, and no response passes 100 KB (102,400 bytes) on the wire, whatever the arguments or the vault. A value above its cap is lowered to the cap and the response says so in `notes`; it is never an error. A list that does not fit is cut, says so, and gives a `next_cursor` that continues exactly after the last item returned.

| Tool | Default / hard cap | Paging |
| --- | --- | --- |
| `search_notes` | `limit` 10 / 50 | `cursor`; at most the first 1,000 matches can be paged to |
| `query_graph` | `max_tokens` 2,000 / 8,000 (at least 100); `depth` 2 / 3; `fanout` 20 / 50; at most 20 `seeds`; at most 2,000 notes visited | none: raise `max_tokens`, lower `depth` or narrow `seeds` |
| `get_neighbors` | `limit` 50 / 200; `depth` 1 / 3; at most 10,000 notes visited | `cursor` |
| `find_path` | `max_depth` 6 / 10; at most 20,000 notes visited | one path |
| `get_vault_overview` | `top` 10 / 25; about 6 KB | none |
| `list_unresolved_links` | `limit` 50 / 100 | `cursor`, `folder` |
| `get_orphaned_notes` | `limit` 100 / 500 | `cursor`, `folder` |
| `get_backlinks`, `get_outgoing_links` | `limit` 100 / 500 | `cursor` |
| `get_link_graph` | `limit` 100 notes / 500 | `cursor`, `folder` |
| `get_linked_mentions` | `limit` 20 / 100; at most 400 candidate notes scanned per call | `cursor` |
| `search_vault` | `limit` 50 / 200 | `cursor` |
| `list_vault_files` | `limit` 200 / 1,000 | `cursor`, `folder` |
| `list_all_tags` | `limit` 200 / 1,000 | `cursor` |
| `get_notes_by_tag` | `limit` 100 / 500 | `cursor` |
| `get_note` | `max_bytes` 65,536 / 90,000 | `offset` and `next_offset` |
| `get_frontmatter` | refuses frontmatter over 90,000 bytes | use `get_note` |
| `get_note_metadata` | 50 outgoing links and 50 backlinks | exact totals in `outgoing_total` and `backlinks_total` |
| `list_canvases` | `limit` 200 / 1,000 | `cursor` |
| `get_canvas` | `limit` 100 nodes / 300; a node's text is cut at 500 characters | `cursor` |
| `rename_tag`, `move_note` | each list of the report holds 100 entries | exact counts in the report |
| `create_note`, `append_to_note`, `patch_note`, `update_frontmatter`, `delete_note`, `edit_section` | the result is `{success, path, version}` | none |

Paging is the same everywhere: when `next_cursor` is present, call again with the same arguments and `cursor` set to it, unchanged; when it is absent, you have everything. A cursor works only for the request it was issued for, and a changed argument or a malformed cursor is an error that says to start again from the first page. Lists sorted by a key (orphans, links, files, tags, graph pages, unresolved targets) page by that key, so a note added or removed between pages never shifts a page; ranked results page by offset, and the response says when the vault changed in between.

## Searching and the graph tools

### Search

`search_notes` ranks notes with BM25 over the title and aliases (weight 5), tags (3), headings (2) and body (1). Words are matched whole, ignoring case and accents: `apagon` finds `apagón`, and `año` is read as `ano`. Letters that do not decompose (`ß`, `ł`, `ø`) stay as written. There is no stemming and there are no stop words: try another word form or fewer words when nothing is found, and a word found in most notes weighs almost nothing. A query holds up to 16 distinct words and 512 bytes; punctuation separates words, and there are no operators, quotes or wildcards. `match` is `any` (default, the scores are summed) or `all` (every word must be there).

Filters combine with AND: `folder`, `project`, `type`, `status`, `tags` (a tag also matches its child tags), `since` and `until` (a date as `YYYY-MM-DD` or RFC 3339, compared with the frontmatter `updated`, else the file's modification time). With an empty `query` and a filter, the filtered notes come back newest first. Each result has `path`, `title`, `score`, `matched_in` (the fields where the words were found), `snippet` (matches wrapped in `**`), `snippet_from` (`body`, or `summary` when the words matched only the title, tags or headings), `tags`, `project`, `type`, `status` and `updated`. The note body is not kept in memory: a snippet re-reads the first 256 KiB of the note, and at most `limit` notes are read per call.

`search_vault` keeps its name and keys and runs on the same engine (see the breaking changes below).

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
- A body link and a typed link to the same note are two edges. The pairs of linked notes are the same as without relations, so `get_backlinks`, orphans and the graph agree with Obsidian. `move_note` rewrites links inside `relations` like any other.
- Edges in the results carry a `relation` field, omitted for plain links. `get_neighbors`, `get_backlinks`, `get_outgoing_links`, `find_path` and `query_graph` take `relation` to follow one kind only.

## Breaking changes in phase 4

These change the shape or the meaning of a v1 result. Tool names do not change.

1. `search_vault`: matching changes from substring to whole words (ignoring case and accents), and results are ranked and capped (50 by default, 200 at most). The keys stay: `matches` and `count`, plus `total`, `truncated` and `next_cursor`.
2. `get_linked_mentions`: the old tool matched any substring of the note name, wikilinks included. The new one returns whole-word mentions in notes that do not link to the target.
3. `get_link_graph`: no longer the whole graph; it is a page. `nodes` holds the page's notes and the unresolved targets and attachments its edges reach, not every node. `node_count` and `edge_count` count the page. Join pages to rebuild the graph.
4. `get_note`: a note over 65,536 bytes is returned in part by default (`truncated: true`, with `next_offset`), unless `max_bytes` is raised (cap 90,000).
5. `list_vault_files`, `get_orphaned_notes`, `get_backlinks`, `get_outgoing_links`, `list_all_tags`, `get_notes_by_tag`, `list_canvases` and `get_canvas`: capped at their default limit. `count` is the number returned and `total` the full count. Under the default limit nothing changes.
6. `list_all_tags` is sorted, and the tag tools follow the same tag rules as `rename_tag`: tags inside code are ignored, and tags with non-ASCII letters (`#acción`) are found.
7. `get_note_metadata`: `outgoing` and `backlinks` hold up to 50 distinct paths each, with `outgoing_total`, `backlinks_total` and `*_truncated`.
8. `rename_tag` and `move_note` reports are capped at 100 entries per list, with exact counts added.
9. Outputs gain a `relation` field on edges (additive).

Error texts changed too: a refused path now gets a plain sentence (`the path is in a protected folder (.git, .obsidian or .obsidian-mcp), which cannot be read or written`) instead of `path_violation: protected directory: x.md`. It names no path and no vault root.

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

### Search Vault

```json
{
  "name": "search_vault",
  "arguments": {
    "query": "project timeline"
  }
}
```

### Get Backlinks

```json
{
  "name": "get_backlinks",
  "arguments": {
    "path": "notes/project.md"
  }
}
```

Result:

```json
{
  "path": "notes/project.md",
  "backlinks": [{"from": "daily/2026-10-30.md", "kind": "wikilink"}],
  "count": 1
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
    │   ├── relations.go   # Typed relations
    │   ├── codemask.go    # Masks fenced and inline code
    │   ├── tags.go        # #tag parsing
    │   └── canvas.go      # Canvas JSON
    ├── testvault/       # Deterministic 10,000-note and adversarial vaults for tests and benchmarks
    └── tools/           # MCP tool handlers
        ├── respond.go, params.go, cursor.go, schema.go # Response guard, arguments, cursors, tool declarations
        ├── read_tools.go
        ├── write_tools.go
        ├── graph_tools.go
        ├── tag_tools.go
        ├── agent_tools.go       # search_notes, get_vault_overview
        └── agent_graph_tools.go # query_graph, get_neighbors, find_path
```

## Concurrency

Several obsidian-mcp processes can serve the same vault at once, for example one per agent or per project.

- **One writer at a time per vault.** Every write takes the vault's write lock first: an in-process lock plus an OS advisory lock (`flock` on Unix, `LockFileEx` on Windows) on `.obsidian-mcp/write.lock`. `rename_tag` takes it once per note it changes; if the lock stays busy, it stops waiting after the first timeout and reports the remaining notes that have the tag as failed.
- **Fresh reads under the lock.** While holding the lock, a write reads the note from disk, applies its change and writes the result atomically (temporary file, then rename). It never writes back a copy read earlier, so two processes appending to the same note keep both lines.
- **Versions guard destructive edits.** `patch_note` and `delete_note` need the `expected_version` from `get_note`. If another process changed the note in between, the call is refused with the current version; read the note again and retry. Additive writes (`create_note`, `append_to_note`, `update_frontmatter`) need no version and apply only their own change.
- **Exclusive create.** When two processes create the same path, one succeeds and the other gets `already exists`.
- **Bounded wait.** A write waits up to 5 seconds for the lock, then fails with `vault is busy: another obsidian-mcp process is writing; retry`.
- **No stale locks.** The OS releases the lock when the process that holds it exits or crashes, so there is nothing to clean up. The lock file itself is never deleted.
- **Readers never lock.** Because writes are atomic renames, a read sees either the old or the new note, never a partial one.

Limits:

- Other programs (the Obsidian app, sync clients, editors) do not take this lock. A version token still catches their changes before a `patch_note` or `delete_note`, but a write from such a program at the same instant as an obsidian-mcp write can overwrite it.
- Advisory locks are not reliable on network filesystems (NFS, SMB). Keep a vault that several processes write to on a local disk.
- On platforms without an OS file lock (aix, solaris), writes are refused rather than left unguarded.

## Security

- **Vault confinement**: paths that escape the vault, including via symlinks, are rejected.
- **Protected directories**: `.git/`, `.obsidian/` and `.obsidian-mcp/` are blocked at any depth: no tool lists, reads or writes them. Spellings Windows treats as the same folder are blocked too: a name with trailing dots or spaces (`.git.`) on every OS, as is the 8.3 short name of a protected folder (`GIT~1`, `OBSIDI~1`), and on Windows any path segment that contains `:` or ends in a dot or space; other names with `~` and a digit, such as `draft~2.md`, work.
- **Lock directory**: the server creates `.obsidian-mcp/write.lock` in the vault on the first write (see [Concurrency](#concurrency)). It is created through the vault root, so a symlink or junction at `.obsidian-mcp` cannot redirect it outside the vault; if `.obsidian-mcp` is not a real directory, or `write.lock` is not a regular file (a symlink included), writes are refused. The folder is created with mode `0700` and the lock file with `0600`, so other users on the machine cannot open the lock and block writes; a folder created by an earlier version keeps its mode. The lock file is never listed as a note. Add `.obsidian-mcp/` to `.gitignore` if the vault is a git repository.
- **Lock behavior**: the lock is advisory and serializes obsidian-mcp writers only; a write waits at most 5 seconds for it. It does not protect against other programs, and it is not reliable on NFS or SMB shares.
- **Markdown-only writes**: `create_note`, `append_to_note`, `edit_section`, `patch_note`, `update_frontmatter`, `move_note` and `delete_note` only operate on `.md` files.
- **Writes go through `os.Root`**: every write, including each file `move_note` rewrites, is done through a Go `os.Root` opened on the vault, so a path or symlink cannot make a write land outside it.
- **Move destinations**: `move_note` validates the destination before any write and again under the write lock, never overwrites a file, and refuses a symlinked source and a destination whose folders include a symlink. Known residual: a local process that replaces a vault folder with a relative symlink into `.obsidian` between that last check and the write can still redirect the moved note there; the write stays inside the vault.
- **Symlinked notes**: a note that is a symlink is written through to its target, which must be a `.md` file inside the vault. `delete_note` on such a note deletes the target file and leaves the link in place, now dangling.
- **Canvas reads**: `get_canvas` reads `.canvas` files only (the symlink target too), and only regular files, so a FIFO cannot block it.
- **Safe tag renames**: `rename_tag` also renames nested tags (`#a/b`), skips code blocks, and reports per-file failures.
- **No code execution**: pure file system operations.

See [SECURITY.md](SECURITY.md) for the threat model and how to report vulnerabilities.

## Performance

- **In-memory index**: links, note metadata and the search corpus live in memory and are rebuilt from the notes, which stay the only source of truth. Every query refreshes it first with one stat walk of the vault; only changed notes are re-read, and the server's own writes update it in place. The note text is not kept: snippets re-read the note.
- **Bounded work**: no tool does work that grows with the square of the vault, of a note or of a note's links. Graph walks are iterative with visit and scan limits, and hostile input (a 5 MB note, a 1 MB word, a note with 100,000 links, a hub with 10,000 backlinks, a cursor of 1 MB, a list of 10,000 seeds) is covered by tests.

Measured on 10,000 generated notes (100 folders, bilingual vocabulary, 40% of the notes with frontmatter), Apple M5 Pro, `go test`, median of 15 runs (3 for the cold build). "Engine" is the work after the stat walk, which every query pays (about 45 ms at 10,000 notes). The gate is what `TestBudgets10k` asserts on CI (ten times looser under the race detector, three times on Windows); the target is what the design aims at.

| Operation | Measured | Target | Gate |
| --- | --- | --- | --- |
| Cold index build, with the search corpus | 0.83 s | 1.2 s | 6 s |
| Refresh, nothing changed (the stat walk) | 43 ms | 50 ms | 250 ms |
| Update of one note | 9 ms | 15 ms | 75 ms |
| `search_notes`, 3 words, limit 10, engine | 0.15 ms | 5 ms | 50 ms |
| `search_notes`, 16 common words, engine | 0.28 ms | 10 ms | 100 ms |
| `search_notes`, end to end with snippets | 45 ms | 80 ms | 300 ms |
| `query_graph`, 5 seeds, depth 2, 2,000 tokens, engine | 2.6 ms | 15 ms | 100 ms |
| `query_graph`, end to end | 45 ms | 90 ms | 400 ms |
| `get_neighbors`, depth 2, engine | 2.2 ms | 5 ms | 50 ms |
| `find_path`, `max_depth` 6, engine | 0.7 ms | 10 ms | 75 ms |
| `get_vault_overview`, engine | 8.6 ms | 10 ms | 75 ms |
| `get_orphaned_notes`, one page, engine | 0.07 ms | 10 ms | 75 ms |
| `list_unresolved_links`, one page, engine | 1.9 ms | 10 ms | 75 ms |
| `get_link_graph`, one page, engine | 0.06 ms | 10 ms | 75 ms |
| Heap retained by the whole index after a GC | 70 MB | 70 MB | 150 MB |

The v1 server re-read the whole vault on every call: at 5,000 notes a search took about 120 ms and the orphan scan about 8 minutes. Run `make bench` for the full table (`go test -bench` over `internal/...`).

## Compatibility

- **Frontmatter**: YAML between `---` delimiters
- **Links**: `[[Page]]`, `[[Page|Alias]]`, `[[Page#Section]]`, `![[embed]]` and `[text](Page.md)`; see [How links are resolved](#how-links-are-resolved)
- **Tags**: Inline (`#tag`) and frontmatter (`tags: [tag1, tag2]`)
- **Canvas**: JSON format (`.canvas` files)

## Development

### Requirements

- Go 1.26.1+
- Make (optional)

CI runs `go vet`, `gofmt` and race tests on pull requests (`.github/workflows/ci.yml`).

### Build

```bash
make build
```

### Test

```bash
make test
```

### Coverage

```bash
make coverage
```

### Release

Releases are created automatically by pushing a version tag to `master`:

```bash
git tag v1.0.0
git push origin v1.0.0
```

GitHub Actions will run goreleaser and publish binaries for all platforms.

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
