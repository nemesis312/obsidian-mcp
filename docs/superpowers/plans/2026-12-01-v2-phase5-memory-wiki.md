# v2 Phase 5: Memory Tools, LLM Wiki Support, Read-only Folders, Surgical Frontmatter Edits (Implementation Plan)

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Status:** APPROVED. The maintainer answered every question on 2026-12-01 and chose the recommendation each time (see "Decided questions" at the end). Behavior written in this plan is decided.

**Goal:**
- `update_frontmatter` (and every other writer of frontmatter) changes only the keys it touches. Untouched keys keep their order, comments, quoting and layout. An update that changes nothing leaves the file byte-identical and does not write.
- An agent can save a memory with `save_memory`. A memory has a stable identity, so saving it again updates the same note instead of creating a copy, even when two server processes save it at the same time. An update is additive by default.
- An agent can search memory, get a bounded session context for a project (open bugs, active decisions, lessons, hub notes) that leaves out resolved and superseded notes, see lessons computed on the fly, and write them into a marker-bounded block of `lessons.md`.
- A `supersedes` relation marks the older note `superseded`.
- The LLM wiki workflow works through tools alone: the `source`, `entity`, `concept` and `synthesis` types; configurable read-only folders for raw sources that no write tool can change; the stale-notes list and the un-ingested-sources list for lint; the server `instructions`; a vendor-neutral `AGENTS.md` template and a tool that returns it; the `index.md` and `log.md` conventions, documented and not enforced.
- The ingest, query and lint flow is run end to end with at least two different MCP clients or models, from a script and a checklist, and the result is recorded in the PR.

**Architecture:**
- `internal/markdown` gets a surgical frontmatter writer: it finds the byte span of each top-level key, splices only the touched keys, and returns the input unchanged when nothing changes.
- `internal/memory` is new and pure (no I/O, no index import): the schema, identity and slug rules, the layout rule, the merge rules, the `## Updates` entry, the generated-block markers and the lesson text.
- `internal/index` keeps more per-note metadata (`id`, `outcome`, `correction`, whether the note is a memory), an identity map, the modification time of attachments, and four new filter fields. It answers the lessons, stale-notes and un-ingested-sources queries from memory. Nothing new reads a file.
- `internal/vault` gets the read-only check at one choke point that every write passes, the composite `SaveMemory` (lookup by identity, create or additive update, and the supersedes marking, all under ONE hold of the write guard), the budgeted session context, `MaterializeLessons`, and the two wiki lists.
- `internal/tools` adds seven tools through the existing `toolDef` helpers. `internal/guide` is new: the embedded `AGENTS.md` template and the server `instructions` text.

**Tech Stack:** Go 1.26.1, `mark3labs/mcp-go` v1.5.0 (`server.WithInstructions`), `gopkg.in/yaml.v3`, `golang.org/x/text`, `golang.org/x/sys`. No new dependencies, no CGO.

**Spec:** `docs/superpowers/specs/2026-10-30-memory-graph-design.md` §7.3 (frontmatter edits), §7.5 (memory tools), §7.8 (LLM wiki), §7.9 (model and client independence), §8 (quality bar). Roadmap: `docs/superpowers/plans/2026-10-30-v2-roadmap.md`, phase 5. Previous phase: `docs/superpowers/plans/2026-11-30-v2-phase4-search-graph.md` (merged, PR #15).

Markers:
- Every choice that was an open question is decided (see "Decided questions" at the end), so the plan carries no `Qn` markers.
- `*(planner's call)*` is a minor choice settled here.

## State of the code this plan builds on (checked 2026-12-01 on `develop` at `ad107b4`)

- `markdown.UpdateFrontmatter` (`internal/markdown/frontmatter.go:218`) still decodes the frontmatter into a `map[string]interface{}` and re-encodes the whole map. yaml.v3 sorts map keys, so every update reorders and reformats every key and drops comments. A call with an empty or a no-change `updates` still rewrites the note. `vault.UpdateFrontmatter` and `vault.CreateNote` (when `frontmatter` is sent) both call it. The roadmap's task 1 is therefore still needed.
- `ParseFrontmatter` is hardened (size cap, `checkYAMLNode` work budget, duplicate keys refused). The new writer must keep every one of those checks and keep the "parse it back before writing" check.
- Writes: `modifyNote` (append, replace, frontmatter, section edits), `CreateNote`, `DeleteNote`, `MoveNote` (`applyMove`, `writeLinker`), `RenameTagContext`. Each takes the cross-process write guard (`guard.lock`, a one-slot semaphore plus an OS lock on `.obsidian-mcp/write.lock`). The guard is NOT re-entrant, so a composite write needs "already locked" variants of the helpers (`writeNoteLocked` exists; create and modify do not have one).
- `Scope` (a validated `index.Filter`) is what every list and search takes: `Search`, `ListNotes(s, newestFirst, offset, limit)`, `OrphansIn(s)`, `UnresolvedTargets(s)`, `Overview`. `Scope.IsZero`, `newMatcher`, `Normalize` and `args.Filter()` each list the filter fields by hand: a new field that misses one of them is silently ignored.
- The index keeps attachments as a path set only (`atts map[string]struct{}`), with no modification time. `StatAttachments` lists every regular non-`.md`, non-`.canvas` file outside hidden folders. A `.canvas` file is in neither list.
- `server.WithInstructions` exists in mcp-go v1.5.0. `ServerOptions()` in `internal/tools/respond.go` is the one place options are built.
- Tool registration: `newReadTool` / `newWriteTool`, `register(...)` from an `init` function. `minSweptTools = 28` in `sweep_test.go`.
- The two-process test pattern exists (`guard_test.go`, helper process through `os.Args[0]` and an env var).

## Global Constraints

- `CGO_ENABLED=0`, one static binary, no new dependencies. Markdown files stay the only source of truth. Identity, lessons, stale and un-ingested lists are all rebuilt from the notes. Deleting the index loses nothing (§5).
- Read tools are lenient (coercion, notes) and write tools are strict (unknown parameters and misspelt guard parameters are refused with nothing changed). The seven new tools follow this through `newReadTool` and `newWriteTool`.
- Every response is under `HardCapBytes` (102,400 wire bytes), with a default and a hard cap for every list, and opaque cursors for paging (`cursor.go`). An argument over its cap is clamped and the response says so in `notes`.
- Exactly one stat walk per call. `save_memory` does its one walk UNDER the write guard (it has to see a note another process just created) and does no walk before taking it. Tests use `statWalkHook`.
- Descriptions are self-sufficient and vendor-neutral: what the tool does, returns, its limits, how to address notes and how to get the next page, in short imperative sentences. Schemas are flat (strings, integers, booleans, enums, arrays of strings). The only object parameter that exists today is `frontmatter` / `updates`; no new tool adds one.
- Links the server writes (`related`, `supersedes`, `derived_from`, the lessons block) are never inside backticks or code fences (decided 2026-10-31). Tool descriptions that invite agents to write links say so.
- No absolute path in any output or error. Read-only refusals name the vault-relative path and the setting only.
- Time gates go through `testvault.Scale` and `testvault.CheckDuration` (disk-bound gates). Tests pass on Linux, macOS and Windows:
  - no Windows-illegal names in fixtures (no `:`, `?`, `*`, `"`, `<`, `>`, `|`, trailing dot or space, no `CON`, `NUL`, `AUX`, `COM1`);
  - a test of case-insensitive matching uses one folder and a differently cased setting. It never creates `Raw` and `raw` side by side, because macOS and Windows cannot hold both;
  - a test that relies on symlinks skips where the OS refuses them (the existing helpers do);
  - paths are compared with `/`.
- The security review is mandatory before merge (Task 16): this phase writes. It includes the read-only folder enforcement.
- The phase 6 version check (`get_server_version`, `--check-update`) is NOT in this phase. The tool count it adds is noted under "Tool count".

## Review Focus

1. **Read-only folder bypass.** Every way a write can reach a protected path: `create_note`, `append_to_note`, `patch_note`, `update_frontmatter`, `delete_note`, `edit_section`, `move_note` (source, destination, and notes whose links it rewrites), `rename_tag` (notes it rewrites), `save_memory` (the note it creates or updates, and the supersedes target), `materialize_lessons`. Also: a case-different spelling on a case-insensitive filesystem, NFC and NFD, a symlink inside the vault that points into a read-only folder (check the resolved path as well as the lexical one), a read-only entry that is itself a symlink, a Windows 8.3 short name, `..` segments and `./raw` spellings, a trailing slash, backslashes, a move that is case-only, a created parent folder inside the folder. (Tasks 2, 3 and 16.)
2. **A write path that skips the check.** The enforcement must be structural, not a list someone forgets to extend. A test scans the vault package for every call that writes (`writeFileAtomic`, `createExclusive`, `r.Remove`, `r.Rename`, `r.Link`, `r.MkdirAll`) and fails on a caller outside the allowed set. A second test calls every registered tool that is not read-only against a path inside a read-only folder, and fails when a write tool has no case in the table. (Task 2 and Task 3.)
3. **The race.** Two processes, each running `save_memory` for the same memory, produce one note and one `created` result. Also: save versus `move_note` of the same memory, save versus a human edit in the middle of an additive update (nothing the other writer wrote is lost), and a crash between the new note and the supersedes marking (the retry completes it). (Task 6.)
4. **Identity confusion.** Two notes with one `id` (a human copied a file): save refuses and lists both. A title change does not change the identity. An `id` sent by the caller cannot name a note outside its project. A hostile `id`, `title` or `project` (path separators, `..`, reserved Windows names, control and bidi characters, 10 KB of text) never reaches a path unslugged. (Tasks 5 and 6.)
5. **Frontmatter surgery.** Untouched keys byte-identical across a golden set (comments, quoting styles, flow and block lists, multi-line strings, anchors, CRLF, BOM). A note whose frontmatter cannot be edited surgically is refused with a message, never re-encoded. Every parser limit of phase 2 still applies. (Task 1.)
6. **Generated-block writes.** `materialize_lessons` writes only between its markers, never touches bytes outside them, and refuses a file with unbalanced, duplicated or fenced markers. (Task 8.)
7. **Unbounded work.** A project with 50,000 memory notes, a note with 100,000 headings in the `## Updates` search (the phase 4 `markdown.Headings` has a quadratic section scan: save must not call it on untrusted notes without a bound), 50,000 files in a read-only folder, a 10,000-name `supersedes` list. (Tasks 6, 7, 9 and 13.)
8. **Instructions and template leak.** The template and the instructions come from the binary plus the vault's configured values (memory root, read-only folders). They never contain an absolute path, and no tool description or template line names a vendor or a client file. (Task 12.)

---

## Decisions that bind several tasks

### Tool count

Seven new tools. The count goes from 28 to **35**. Phase 6 adds `get_server_version` (36) and then consolidates.

| New tool | Kind | Task |
|---|---|---|
| `save_memory` | write | 10 |
| `search_memory` | read | 10 |
| `get_session_context` | read | 10 |
| `materialize_lessons` | write | 10 |
| `list_stale_notes` | read | 11 |
| `list_uningested_sources` | read | 11 |
| `get_agent_guide` | read | 12 |

Lint reuses `get_orphaned_notes` and `list_unresolved_links`, which already take `folder`. There is no duplicate. Lessons are not a separate read tool: they are inside `get_session_context`, and `materialize_lessons` has a `dry_run`. (merge or split the surface).

### Memory schema, identity and merge rules

A note is a memory when its frontmatter has a non-empty `project` and a non-empty `type`, wherever it is filed. Notes without them (`index.md`, `log.md`, `lessons.md`, `AGENTS.md`) are not memories, so memory search and the session context never return them.

Frontmatter written by `save_memory` (spec §7.5): `id`, `title`, `type`, `project`, `status`, `tags`, `created`, `updated`, optional `outcome`, `correction`, `relations`. Times are UTC, `2006-01-02T15:04:05Z`, from an injectable clock (tests use a fixed one). The `type` set is open: `decision`, `session`, `bug`, `note`, `lesson` and the wiki types `source`, `entity`, `concept`, `synthesis` are documented, and any other value is accepted with a note.

| Topic | Recommendation |
|---|---|
| Identity | The frontmatter `id`. With no `id` from the caller it is the derived id `<project-slug>-<title-slug>`, and `-<4 hex>` is added when the slug could stand for another memory: the title slug was cut at 60 bytes, the fold lost information (a dropped symbol as in `C++` and `C#`, a folded accent as in `año`, a compatibility form as in `x²`, a Windows device name), or the project slug contains `-` (project `a` with title `b-c` must not equal project `a-b` with title `c`). The 4 hex are the hash of the folded project and the folded title together. A slug that round-trips without loss and has a dash-free project stays readable. A note with no `id` but with `project`, `type` and `title` matches on that triple (the title compared with `markdown.Key`); the server never writes an `id` into such a note. The file name and folder are never identity. |
| Lookup | `Index.ByID(id)` returns every path with that id (case-insensitive key). One path: use it. None: create. More than one: refuse and list the paths. The triple fallback is searched only when no `id` matches. A match that came only from a derived id (the caller sent no `id`) is accepted only when `memory.SameTitle(saved title, found note's Meta.Title)` is true; a mismatch is a clash, not a match: a new note at `ClashPath`. The 4 hex are 16 bits, so a derived id alone is not proof of identity. |
| Slug | Lowercase, NFKD-folded, letters and digits kept (Unicode letters allowed), everything else becomes `-`, runs collapsed, at most 60 bytes cut on a rune boundary, never empty (falls back to `untitled` and a short hash), never a Windows reserved name (`con`, `prn`, `aux`, `nul`, `com1-9`, `lpt1-9` get a `-` suffix), never a leading dot. *(planner's call)* |
| Create | A new note with the schema frontmatter, `created` and `updated` set, status by type (`bug` is `open`, everything else `active`), a body made of the caller's `content`, then `## Related` links when sent. For `type: source` the first body line is a link to each `derived_from` target. |
| Update, default (additive) | The caller's `content` is appended as a dated entry (`### 2026-12-01T14:05:00Z` and the text) at the end of the `## Updates` section, which is created at the end of the note when missing, unless it repeats the LAST entry of that section (a retried or raced save; the same text after another entry is a new entry). The text is made safe first: a fence left open is closed, a level 1 or 2 heading, a setext underline and a line like an entry delimiter are escaped, a lone CR becomes a line break and `<!--` is broken. Frontmatter: lists (`tags`, relation lists) are unioned, scalars the caller sent (`status`, `outcome`, `correction`, `title`) are overwritten, keys the caller did not send are untouched, `updated` is set. `id`, `project` and `created` never change (and a note with no `id` is not given one); a `relations` value that is not a mapping is refused when the call has targets to add; a different `project` for an existing id is an error, and so is a different `type` (the message says to use `update_frontmatter`, because the type is part of the layout and the lookup). |
| Idempotent repeat | An update whose entry text equals an entry already in `## Updates` (compared after trimming), and whose frontmatter changes nothing, returns `action: "unchanged"` and writes nothing, so a retried or raced call never doubles an entry. |
| Replace | `replace_body=true` replaces the body (everything after the frontmatter) and requires `expected_version`. Without it the call is refused. It is the only way to remove text. |
| Result | `{success, action: created|updated|unchanged, id, path, version, superseded: [paths], not_superseded: [{path, reason}], notes}` |
| Related, supersedes, derived_from | `related` become wikilinks under `## Related` (a link already there is not added twice). `supersedes` and `derived_from` go into `relations` as quoted wikilinks, so phase 4 resolves them as typed edges. A target that does not exist is written as given (a ghost), listed in `notes`. The server writes `[[name]]` when the name is unambiguous and `[[path/without-ext]]` otherwise. |
| Supersedes lifecycle | After the new or updated note is written, each `supersedes` target that is a memory gets `status: superseded` through a surgical frontmatter merge, in the same guard hold. A target in a read-only folder, a target that is not a memory, or a missing target is reported in `not_superseded` with a reason and does not fail the call. The new note is written FIRST, so a crash leaves a note that supersedes something not yet marked, and the retry (same identity, same `supersedes`) marks it. Details. |

### Layout

`<memory-root>/<project-slug>/<type-slug>/<YYYY-MM-DD>-<title-slug>.md`. Wiki types (`source`, `entity`, `concept`, `synthesis`) drop the date prefix: `<memory-root>/<project-slug>/<type-slug>/<title-slug>.md`. The memory root is `memory` unless `--memory-root` or `OBSIDIAN_MEMORY_ROOT` says otherwise (flag wins). If the path is taken by a note with a different identity, `-<4 hex of the id's hash>` is added before `.md`. The date in the file name is the creation date (UTC) and is never renamed on update. A note filed anywhere else that has `project` and `type` is still a memory and is found by identity.

### Lessons

- Computed from the index, never stored: for a project, every memory with `outcome: corrected` (text is `correction`) or `outcome: dead_end` (text is the title and summary), status not `superseded`. Ranked by date, newest first, at most 50 (`materialize_lessons` lists 20 by default). `outcome: useful` is not a lesson.
- `materialize_lessons` writes `<memory-root>/<project-slug>/lessons.md`. The generated block is bounded by `<!-- obsidian-mcp:lessons:start -->` and `<!-- obsidian-mcp:lessons:end -->`. A file that does not exist is created with the block. A file with no markers gets the block appended at the end. A file with unbalanced, repeated, nested or fenced markers is refused with nothing changed. Bytes outside the block are never touched. It never runs as a side effect of `save_memory`.
- `lessons.md` has no `type` frontmatter, like `index.md` and `log.md`, so it is not a memory and cannot feed back into the lessons.

### Read-only folders

- Setting: `--readonly-folders` (comma-separated) or `OBSIDIAN_READONLY_FOLDERS`; the flag wins. The default is empty, so upgrading changes nothing.
- Entries are normalized once at startup: `\` becomes `/`, `.` and empty segments dropped, a trailing slash dropped. An absolute entry, an entry with `..`, the vault root itself (`.`, `/`, empty after normalizing) and an entry inside a protected folder (`.git`, `.obsidian`, `.obsidian-mcp`) are startup errors. An entry that does not exist yet is accepted with a warning on stderr. A read-only folder that contains the memory root, or that the memory root contains, is a startup error (spec §7.8). Comparison uses `markdown.Key` per whole segment (case-insensitive, NFC), so `raw` also protects `Raw/x.md` and never `raw2/x.md`.
- One choke point: `Vault.checkWritable(rel string) error`. It compares the vault-relative path of the target, taken both lexically and after symlink resolution (the path `ValidatePath` returns). Every vault method that changes a file calls it before any filesystem call and before the write guard is taken. The error is a `*PathViolation` with the new code `path_read_only`: `"raw/papers/a.md" is inside read-only folder "raw". Write outside it, or change --readonly-folders.` The path shown is the cleaned vault-relative path, never the caller's raw argument and never absolute.
- Side effects are reported, not failed (spec §7.8): `move_note` lists a linker inside a read-only folder as not updated (in a dry run too), `rename_tag` skips read-only notes and counts them, a supersedes target in a read-only folder is in `not_superseded`.
- Reads are unchanged. Notes in read-only folders are indexed and are link targets.

### Wiki lists

- `list_stale_notes`: notes whose date (frontmatter `updated`, else the file modification time, which is `Index.date`) is before `before` (default: 90 days before now, shown in the result). Read-only folders are always excluded (the vault adds them to the filter as excluded folders; the caller cannot turn this off). Filters: `folder`, `project`, `type`. Oldest first. Age only.
- `list_uningested_sources`: files inside read-only folders, any extension, that no note outside every read-only folder links to (embeds and typed `derived_from` edges count). The index lists them from its note and attachment sets and its inbound edges; it never reads a file. `.canvas` files are not tracked by the index and are not listed (documented limitation). With no read-only folder configured the result is empty and `notes` says how to set one.
- Both are paged by keyset cursor, default 50, cap 100, with `total`.
- `index.md` and `log.md` may appear in the orphan list. The instructions and the template say so. Nothing in the server treats them specially (spec §7.8: conventions, not logic).

### Guide, instructions and the conventions

- `internal/guide/agents_template.md` is embedded with `go:embed`. It is the vendor-neutral `AGENTS.md`. It has two placeholders, `{{memory_root}}` and `{{readonly_folders}}`, filled by `get_agent_guide` from the running configuration. It describes the memory loop, the wiki workflows (ingest, query, lint), the `index.md` and `log.md` formats of spec §7.8, the link rule, and the semantic lint checks that stay with the agent.
- `get_agent_guide` returns the template text. It writes nothing. The vault's own `AGENTS.md`, when there is one at the vault root, is read with `get_note`; `get_vault_overview` says which applies (new `conventions` field).
- Server `instructions` are a short text (target 1,200 to 1,500 characters) with the loop, the three rules that matter most (the link rule, `expected_version`, raw folders are read-only) and a pointer to `get_agent_guide`. Not every client shows them, so no workflow depends on them.
- A test fails when the template, the instructions or any tool description contains a vendor or client-file word from a list (`Claude`, `Anthropic`, `OpenAI`, `GPT`, `Gemini`, `Codex`, `Cursor`, `Copilot`, `CLAUDE.md`, `.cursorrules`), or when a tool name the template mentions is not registered.

### Bounds (default / hard cap)

| Tool | Default / hard cap | Notes |
|---|---|---|
| `save_memory` | `content` at most 64 KiB *(planner's call: memories are short; a larger text belongs in a note)*; `tags` 20; `related`, `supersedes`, `derived_from` 50 each | result is tiny, no cursor |
| `search_memory` | `limit` 10 / 50 | the phase 4 engine with `Memory` set; `cursor` |
| `get_session_context` | `max_tokens` 4,000 / 16,000; at least one entry per non-empty section | no cursor; `next` hint |
| `materialize_lessons` | `max_lessons` 20 / 50 | `dry_run` default false |
| `list_stale_notes` | `limit` 50 / 100 | `cursor` |
| `list_uningested_sources` | `limit` 50 / 100 | `cursor` |
| `get_agent_guide` | about 10 KB, no parameters | |

### Breaking changes to record for the phase 6 migration table

1. `update_frontmatter` and `create_note` with `frontmatter`: keys the call does not touch are no longer re-encoded. The order and formatting of the file are kept, so a diff shows only the touched keys. A frontmatter that is not a block mapping (flow style at the root, a list) is now refused with a message that names `patch_note`, where before it was rewritten. New keys go after the existing ones, in name order.
2. A write call that changes nothing (`update_frontmatter` with values already there, a null for a missing key, `append_to_note` with empty content) no longer rewrites the file: its modification time and version are unchanged, and it is not an index event.
3. When read-only folders are configured, every write tool is refused inside them (`path_read_only`). `move_note` and `rename_tag` reports gain `skipped_read_only` and `skipped_read_only_total`. With the default (no folders) nothing changes.
4. `get_vault_overview` gains `memory`, `read_only_folders` and `conventions` fields (additive).
5. The server now sends `instructions` in the initialize response (additive).
6. New flags and variables: `--readonly-folders` / `OBSIDIAN_READONLY_FOLDERS`, `--memory-root` / `OBSIDIAN_MEMORY_ROOT`.
7. Seven new tools (28 to 35).

---

## File Structure

| File | Responsibility |
|---|---|
| `internal/markdown/frontmatter_edit.go` (new), `frontmatter.go` (modify) | Surgical key splice, the no-op path, the refusal cases. `UpdateFrontmatter` keeps its signature. |
| `internal/markdown/testdata/frontmatter/**` (new) | Golden pairs: input, updates, expected bytes. |
| `internal/memory/schema.go`, `slug.go`, `layout.go`, `merge.go`, `updates.go`, `lessons.go`, `markers.go` (new) | Pure memory rules. |
| `internal/vault/readonly.go` (new), `errors.go`, `security.go`, `version.go`, `section.go`, `move.go`, `tags.go`, `io.go` (modify) | Read-only config and `checkWritable`; the "already locked" write helpers; no-op writes skipped. |
| `internal/vault/memory_save.go`, `memory_read.go`, `memory_lessons.go`, `wiki_lists.go` (new) | `SaveMemory`, `SessionContext`, `MaterializeLessons`, `StaleNotes`, `UningestedSources`. |
| `internal/index/meta.go`, `filter.go`, `index.go` (modify); `memory.go`, `files.go` (new) | `Meta.ID/Outcome/Correction`, `Filter.Memory/Types/NotStatuses/ExcludeFolders`, `ByID`, attachment times, `Lessons`, `FilesIn`. |
| `internal/guide/agents_template.md`, `guide.go`, `instructions.go` (new) | Embedded template, placeholders, instructions text. |
| `internal/tools/memory_tools.go`, `wiki_tools.go`, `guide_tools.go` (new) | The seven tools. |
| `internal/tools/respond.go` (modify) | `ServerOptions` takes the instructions text. |
| `cmd/obsidian-mcp/main.go` (modify) | Flags, env, startup validation, `WithInstructions`, tool count comment (35). |
| `internal/tools/sweep_test.go`, `cap_test.go` (modify) | 35 tools, read-only table, caps. |
| `scripts/wiki-acceptance/**`, `testdata/wiki-acceptance/**` (new) | The two-client run: fixture vault, prompts, checker, result template. |
| `README.md`, `SECURITY.md`, `docs/` (modify) | Tool tables, limits, flags, breaking changes, the guide, the acceptance record. |

---

### Task 1: Surgical frontmatter writes

**Layer:** markdown. **Points:** 5. **Depends on:** none.

**Files:**
- Create: `internal/markdown/frontmatter_edit.go`, `frontmatter_edit_test.go`, `testdata/frontmatter/**`
- Modify: `internal/markdown/frontmatter.go` (`UpdateFrontmatter` delegates), `internal/vault/version.go` (`modifyNote` skips the write when the edit returns the same content), `internal/vault/version_test.go`, `internal/tools/write_tools.go` (descriptions of `update_frontmatter` and `create_note`)

**Interfaces:**
- `UpdateFrontmatter(content string, updates map[string]interface{}) (string, error)` keeps its signature and its BOM rule. Its new contract: the result differs from `content` only in the lines of the keys in `updates` that really change; when none does, the result is `content` itself.
- New keys are appended after the last line of the frontmatter, in name order (a map has no order). A `nil` value deletes the key. A key that is absent and deleted is a no-op.
- No frontmatter and at least one real change: a new block is prepended (as today). No frontmatter and no real change: the content is returned as it is (no empty `---` block).
- Method: parse with `yaml.Node` (the existing size, work and duplicate-key checks run first). The root must be a block mapping (or empty). Each top-level key has a byte span, from the start of its line to the end of its last value line, found from node line numbers, with column-0 comment and blank lines before the next key left outside the span. A replaced key is rewritten from `yaml.Marshal` of one `{key: value}` map with indent 2, in the file's own line ending (detected from the first delimiter line). A trailing comment on a replaced key's own lines goes with the value *(planner's call: documented)*. So does a comment indented inside those lines (for example `  # note` between a key and the next); only blank and column-0 comment lines before the next key stay. This is documented in the `update_frontmatter` tool description. *(Review fix: not kept on purpose.)*
- No-op test: the decoded old value and the new value are both encoded with yaml and compared as text, so JSON's `3.0` and YAML's `3` agree.
- Refused, with a message and nothing changed: a root that is not a block mapping (names `patch_note`); touching a key whose value carries an anchor that an alias elsewhere uses, or changing an alias key (the message names the key; a no-op on an alias key is not refused); a result that does not parse back (the existing check, kept). *(Review fixes)* Also refused, each with its own message: more than one YAML document or a line that is just `...`; an explicit `?` key, or an anchor or tag on a line of its own above a key; a key name with a line feed; a value with a line that is just `---`. The error type is `*markdown.EditRefusedError`; the vault adds the way out (`patch_note` for `update_frontmatter`, "omit `frontmatter` or fix the content" for `create_note`). Keys in messages are cut with `keyText`. Lines are counted with the breaks yaml.v3 knows (LF, CR, CRLF, NEL, U+2028, U+2029), and the writer emits a string with NEL, U+2028, U+2029 or CR double-quoted and escaped. The old and the read-back frontmatter are decoded from the same text, final line break included.

- [ ] **Step 1: Write the failing tests** in `frontmatter_edit_test.go`, over golden files in `testdata/frontmatter` (one input, one `updates` JSON, one expected output each):
  - `TestUntouchedKeysKeepBytes`: a note with a head comment, a `# trailing` comment on a key line, single-quoted, double-quoted and plain strings, a block list, a flow list `[a, b]`, a multi-line `|` string, a folded `>` string, a nested map, an unusual key order (not alphabetical) and blank lines between keys; update one scalar. Everything outside that key's lines is byte-identical, and the key order is unchanged.
  - `TestNoOpIsByteIdentical`: for each golden input, `updates` equal to the current values (scalar, list, nested map, `3` against `3.0`, a date), a null for an absent key, an empty `updates`, and a note without frontmatter and an empty update all return the input unchanged (`==`, including a BOM and CRLF).
  - `TestCRLFAndBOM`: CRLF and a leading BOM survive; a replaced key and a new key use CRLF; a BOM stays first, once.
  - `TestAddAndDeleteKeys`: new keys appended in name order; deleting the first, a middle and the last key; deleting every key leaves `---\n---\n`; a block list value removed with all its lines.
  - `TestReplaceValueShapes`: scalar to list, list to scalar, block map to scalar; a string that looks like a number, a date, `true`, `null`, `[[x]]` or has a colon is quoted so it reads back as the same string.
  - `TestRefusedShapes`: a flow root `{a: 1}`; a root list; touching an anchored key that is aliased; the message names `patch_note` or the key. Nothing else is changed.
  - `TestLimitsStillApply`: the oversized frontmatter, duplicate keys, the alias bomb and the 4,000-key cases of phase 2 give the same errors as before; a 3,900-key frontmatter edited in one key finishes under 200 ms (scaled).
  - `TestResultParsesBack`: a property test over 200 generated frontmatters and update sets: the result parses, every untouched key decodes to its old value, every touched key decodes to the new one, and a second identical update is a no-op.
  - `vault`: `TestUpdateFrontmatterNoOpDoesNotWrite` (the file's modification time and version are unchanged, the index generation does not move, and the call reports the current version); `TestAppendEmptyContentDoesNotWrite`; `TestCreateNoteFrontmatterMergeKeepsOwn` (a `content` that already has frontmatter keeps its other keys).
- [ ] **Step 2:** `go test ./internal/markdown ./internal/vault -run 'Frontmatter|NoOp|CRLF' -v`. Expected: FAIL.
- [ ] **Step 3:** Implement. Keep `parseFrontmatter` and `checkYAMLNode` as they are.
- [ ] **Step 4:** `go test -race ./...`, `GOOS=windows go vet ./...`. Existing tests that pin the old sorted re-encoding are updated, and the commit message lists them.
- [ ] **Step 5:** Commit: `fix(markdown): update_frontmatter changes only the keys it touches`

---

### Task 2: Read-only folders, core: config and the write choke point

**Layer:** security, vault. **Points:** 5. **Depends on:** none (shares `version.go` with Task 1; the two hunks are in different functions).

**Files:**
- Create: `internal/vault/readonly.go`, `readonly_test.go`, `readonly_scan_test.go`
- Modify: `internal/vault/vault.go` (`New(root string, opts ...Option)`), `errors.go`/`security.go` (`CodePathReadOnly`, `errReadOnly`), `version.go` (`CreateNote`, `modifyNote`, `DeleteNote`), `section.go` (through `modifyNote`), `io.go` (`writeNoteLocked`)

**Interfaces:**
```go
type Option func(*Vault)
func WithReadOnlyFolders(folders []string) Option          // normalized and validated by NormalizeReadOnly
func NormalizeReadOnly(folders []string, memoryRoot string) (clean []string, warnings []string, err error)
func (v *Vault) ReadOnlyFolders() []string                  // vault-relative, as normalized
func (v *Vault) IsReadOnly(rel string) bool                 // whole-segment prefix, markdown.Key
func (v *Vault) checkWritable(rel string) error             // nil, or *PathViolation{CodePathReadOnly}
const CodePathReadOnly = "path_read_only"
```
- `vault.New(root)` still works with no option (empty list). Tests across the repo keep compiling.
- `checkWritable` takes the lexical vault-relative path and, when the target exists, the resolved one (what `ValidatePath` returned, made relative), and refuses when either is inside a folder. It is called in `CreateNote` before `resolveNote`'s filesystem calls are used to write, in `addressForWrite` (so append, replace, frontmatter and section edits are covered), in `DeleteNote`, and again under the guard on the resolved path, because a symlink may be retargeted while a call waits.
- `writeNoteLocked` also calls it, as the last line of defence for any caller that forgot (the scan test makes that a failure in review, but the call stays).

- [ ] **Step 1: Write the failing tests.**
  - `TestNormalizeReadOnly`: `raw`, `raw/`, `./raw`, `raw\papers`, `RAW`, a NFD spelling, spaces; errors for `/abs`, `C:/x`, `..`, `a/../..`, `.`, empty, `.git/x`, `.obsidian`, and a folder that contains or is inside the memory root; a missing folder gives a warning, not an error; duplicates collapse.
  - `TestIsReadOnlyWholeSegments`: `raw` protects `raw/a.md`, `Raw/a.md` (when the folder `raw` exists with another case on disk it is one folder), `raw/sub/deep/a.md`, and not `raw2/a.md`, `rawx/a.md`, `a/raw/a.md`.
  - `TestEveryWriteRefusedInReadOnly` (vault level, one case per method): `CreateNote` (new note, with frontmatter), `AppendToNote`, `ReplaceNote`, `UpdateFrontmatter`, `EditSection` in all three modes, `DeleteNote`. Each returns a `*PathViolation` with `CodePathReadOnly`, the file bytes and modification time are unchanged, no directory was created for a refused create, and the error text contains neither the vault root nor the caller's absolute path, and does contain the setting name.
  - `TestReadOnlyThroughSymlink`: a symlink `link` in the vault to the folder `raw`; a write to `link/a.md` is refused (skip where symlinks cannot be made). A symlink inside `raw` that points out of the vault is still refused by the older rule first.
  - `TestReadOnlyRetargetUnderGuard`: with `preWriteHook`/`writeLockHook`, a symlinked folder retargeted into `raw` after validation is refused.
  - `TestReadOnlyCaseAndNormalization`: a setting `RAW` protects an existing `raw` folder; an NFD spelling of an accented folder name protects its NFC spelling.
  - `TestReadsUnaffected`: `ReadNote`, `Search`, `GetBacklinks` over notes in a read-only folder work, and those notes are in the index.
  - `readonly_scan_test.go` `TestAllWritersCallCheckWritable`: parses the package with `go/parser`, finds every function that calls `writeFileAtomic`, `createExclusive`, or a `Remove`, `Rename`, `Link`, `MkdirAll` method on an `*os.Root`, and fails unless it is in an allowed list (each allowed function has a comment naming where `checkWritable` is called for it). Adding a writer without extending the list fails the build.
- [ ] **Step 2:** Run the tests. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** `go test -race ./...` passes on the existing suite with no option set; `GOOS=windows go vet ./...`.
- [ ] **Step 5:** Commit: `feat(vault): read-only folders and the write choke point`

---

### Task 3: Read-only folders in move, rename_tag, the tools, the flags and the overview

**Layer:** security, tools. **Points:** 5. **Depends on:** 2.

**Files:**
- Modify: `internal/vault/move.go` (+ `move_test.go`), `internal/vault/tags.go` (+ `tags_test.go`), `internal/tools/write_tools.go`, `tag_tools.go`, `internal/tools/overview` code in `agent_tools.go`, `cmd/obsidian-mcp/main.go`
- Create: `internal/tools/readonly_test.go`

**Behavior:**
- `MoveNote`: a source inside a folder, or a destination inside one, is refused before the plan is built (dry run included). A linker inside a folder is not rewritten and not an error: it goes to `skipped_read_only` (up to 100 paths, exact `skipped_read_only_total`), in a dry run too. If the moved note is itself linked only from read-only notes, the move still succeeds and says so in `warnings`.
- `RenameTagContext`: notes inside a folder are skipped and counted the same way.
- `main.go`: parse `--readonly-folders` and `--memory-root` (flag, then env, flag wins), call `NormalizeReadOnly`, print each warning and `obsidian-mcp: read-only folders: <list>` (vault-relative) to stderr, exit 1 with the reason on an error, pass `vault.WithReadOnlyFolders`.
- `get_vault_overview` gains `read_only_folders` (vault-relative). The write tool descriptions say that a path inside a read-only folder is refused, and that `get_vault_overview` lists them.

- [ ] **Step 1: Write the failing tests.**
  - `TestEveryWriteToolRefusedInReadOnly` (tools): builds a server on a vault with `raw` read-only and a note `raw/a.md`, then walks `RegisterAll`'s tools. For every tool that is not read-only it looks up a case in a table (`create_note`, `append_to_note`, `patch_note`, `update_frontmatter`, `delete_note`, `edit_section`, `move_note` as source and as destination, `rename_tag` with the tag only in `raw/a.md`, `save_memory` with a layout path forced into the folder through `--memory-root`, `materialize_lessons`). It fails when a non-read-only tool has no case, so a tool added later cannot slip by. Each case: the result is an error, the text names the vault-relative folder and `--readonly-folders`, contains no absolute path, and the tree's hash is unchanged.
  - `TestMoveReportsReadOnlyLinkers` (a note in `raw` links to the moved note: not rewritten, listed in `skipped_read_only`, dry run lists it too), `TestMoveOutOfAndIntoReadOnlyRefused`, `TestMoveCaseOnlyRenameInsideReadOnlyRefused`, `TestRenameTagSkipsReadOnly` (counts exact, caps at 100 entries).
  - `main` (a table test over a `parseConfig` helper): flag beats env; empty default; each startup error from Task 2; a warning for a missing folder.
  - `TestOverviewListsReadOnlyFolders`; `TestReadOnlyDefaultChangesNothing` (the whole existing tool suite with no setting passes unchanged, which `go test ./...` already proves; the test pins the `skipped_read_only` keys as absent when empty).
  - Sweep: hostile `path`, `new_path`, `tag` values against a vault with a read-only folder; no result contains the root.
- [ ] **Step 2:** Run the tests. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** `go test -race ./...` passes.
- [ ] **Step 5:** Commit: `feat(tools): refuse writes inside read-only folders; --readonly-folders and --memory-root`

---

### Task 4: Index: memory metadata, identity, filters, attachment times, lessons and file lists

**Layer:** index. **Points:** 8. **Depends on:** none (phase 4 is merged).

**Files:**
- Create: `internal/index/memory.go`, `files.go`, `memory_test.go`, `files_test.go`
- Modify: `internal/index/meta.go` (+ `prepare`), `filter.go`, `index.go` (identity map, attachment times, `reindex`), `search.go`

**Interfaces:**
```go
// Meta gains
type Meta struct{ /* existing */ ID, Outcome, Correction string; Memory bool } // Correction cut to 500 bytes, cleaned like Title
// Filter gains (all compared with markdown.Key where text)
type Filter struct{ /* existing */ Memory bool; Types []string; NotStatuses []string; ExcludeFolders []string }
func (ix *Index) ByID(id string) []string                       // sorted paths whose Meta.ID matches, case-insensitive
func (ix *Index) ByTriple(project, typ, title string) []string  // notes with no id, matched on project, type and title
type Lesson struct{ Path, Title, Text, Outcome string; Date time.Time }
func (ix *Index) Lessons(project string, limit int) (items []Lesson, total int)
type FileEntry struct{ Path string; Note bool; Size int64; ModTime time.Time }
func (ix *Index) FilesIn(folders []string, notIn []string) []FileEntry   // notes and attachments under the folders, sorted by path
func (ix *Index) LinkedFromOutside(path string, folders []string) bool   // any edge into path from a note outside every folder
```
- A new `Filter` field is wired into ALL of: `Scope.IsZero`, `Normalize` (limits: 10 types, 10 statuses, 20 excluded folders; folders validated like `Folder`), `newMatcher`/`match`, the cursor fingerprint in `internal/tools`, and `args.Filter()` where it is a tool parameter. `ExcludeFolders` and `NotStatuses` are set by the vault only, never by a tool parameter.
- `Memory` means `project != "" && type != ""`.
- `atts` becomes `map[string]FileStat`-like (path to size and time) so `FilesIn` can show sizes, and a future source-changed check has times, at no extra walk (the walk already stats them).
- `Lessons`: memories of the project with `outcome` of `corrected` (Text is `Correction`, else the title) or `dead_end` (Text is `Title` and `Summary`), status not `superseded`, newest first by `Index.date`, ties by path.

- [ ] **Step 1: Write the failing tests.**
  - `TestMetaMemoryFields` (`id`, `outcome`, `correction` read and cleaned; `Memory` true only with project and type; a number-valued `id` is its text); `TestByIDCaseAndDuplicates` (two paths for one id are both returned; a removed note leaves the map); `TestByTripleOnlyWithoutID`.
  - `TestFilterNewFieldsAreWired`: a table test that, for each new field, builds a Scope with only that field and checks `IsZero` is false, the matcher narrows the result, and an equivalent query through `Search`, `ListNotes`, `OrphansIn`, `UnresolvedTargets` and `Overview` is narrowed. (This is the test that catches a field missing from one of the hand-written lists.)
  - `TestExcludeFoldersWholeSegments`, `TestTypesAnyOf`, `TestNotStatuses`.
  - `TestLessonsRanking` (corrected and dead_end only, superseded left out, newest first, `limit` and `total`, a project filter case-insensitive); `TestLessonsIncremental` (after `Update` and `Remove`, equal to a fresh `Build`, property test, 100 sequences).
  - `TestFilesInFolders` (notes and attachments, nested, hidden folders left out, sorted, a case-different setting), `TestLinkedFromOutside` (a link from a note outside counts, an embed counts, a typed `derived_from` counts, a link from another note inside the folder does not, a ghost does not), `TestAttachmentTimesTrackWalk`.
  - `TestIncrementalEqualsRebuildWithMemoryFields`: the phase 4 property test extended with the new fields.
  - Heap: `TestIndexHeapWithMemoryMeta` (10k notes, the retained heap stays within the phase 4 gate of 150 MB).
- [ ] **Step 2:** Run the tests. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** `go test -race ./...`; the phase 4 benchmarks stay within 1.15x of their recorded numbers.
- [ ] **Step 5:** Commit: `feat(index): memory identity, lessons, new filters and file lists`

---

### Task 5: `internal/memory`: schema, identity, layout, merge, updates, markers (pure)

**Layer:** memory. **Points:** 5. **Depends on:** none.

**Files:**
- Create: `internal/memory/schema.go`, `slug.go`, `layout.go`, `merge.go`, `updates.go`, `lessons.go`, `markers.go`, and one `_test.go` for each

**Interfaces:**
```go
const (StatusActive, StatusOpen, StatusResolved, StatusSuperseded = "active", "open", "resolved", "superseded")
func DefaultStatus(typ string) string                       // bug -> open, else active
func IsWikiType(t string) bool                              // source, entity, concept, synthesis
func Slug(s string) string                                  // rules in "Decisions"
func DeriveID(project, title string) string
func ValidID(id string) error                               // 1..128 bytes, no control, bidi, U+FFFD, "/", "\" or run of spaces: its own index-cleaned form
func SameTitle(a, b string) bool                            // markdown.Key of the cleaned titles; Task 6's check on a derived-id match
func KnownOutcome(outcome string) bool                      // useful, corrected, dead_end; the tool layer notes any other
func Layout(root, project, typ, title string, created time.Time) string   // vault-relative, "/"
func ProjectIndexPath(root, project string) string          // <root>/<project>/index.md
func LessonsPath(root, project string) string
type Save struct{ Project, Title, Type, ID, Status, Outcome, Correction, Content string; Tags, Related, Supersedes, DerivedFrom []string; ReplaceBody bool }
type Plan struct{ Create bool; Frontmatter map[string]any; BodyAdd string; Unchanged bool }
func PlanCreate(s Save, now time.Time) (path string, content string, err error)
func PlanUpdate(s Save, existing string, fm map[string]any, now time.Time) (Plan, error)
func MergeFrontmatter(old map[string]any, s Save, now time.Time) (updates map[string]any, changed bool, err error)
func UpdatesEntry(now time.Time, text string) string        // "### <time>\n\n<text>\n"
func RepeatsLastEntry(body, text string) bool               // the last entry of the first ## Updates section has this text
func RelationValue(target string) string                    // quoted wikilink, never inside code
const (LessonsStart = "<!-- obsidian-mcp:lessons:start -->"; LessonsEnd = "<!-- obsidian-mcp:lessons:end -->")
func RenderLessons(items []Lesson) string                   // the block text, markers included
func ReplaceBlock(file, block string) (string, error)       // refuses unbalanced, repeated, nested or fenced markers
```

- [ ] **Step 1: Write the failing tests.**
  - `TestSlug` (accents, CJK, emoji, `CON`, `nul.txt`, `..`, a leading dot, 10 KB, only punctuation, mixed case, NFD, bidi controls): never empty, never reserved on Windows, never longer than 60 bytes, valid UTF-8, idempotent. `FuzzSlug` fuzz target and a committed seed corpus.
  - `TestDeriveID`, `TestValidIDRejects` (a slash, a backslash, control characters, 129 bytes, empty).
  - `TestLayout` (the date prefix for decision, none for the four wiki types; a custom root; a project slug that equals a type slug; `/` only; no path escapes the root for any input, a fuzz target `FuzzLayout` asserts that).
  - `TestMergeFrontmatter`: lists unioned in first-seen order and deduplicated case-sensitively, scalars overwritten only when sent, unsent keys absent from `updates`, `updated` set only when something changed, `created` never in `updates` for an update, `project` or `type` mismatch is an error, an unchanged save returns `changed == false`.
  - `TestPlanUpdateAdditive` (entry text appended, `## Updates` created when missing, existing section reused, the entry not added twice), `TestPlanUpdateReplaceBody`, `TestPlanCreateSourceHasLink` (a `source` note's first body line links each `derived_from`), `TestRelationValueNeverCode`.
  - `TestRenderLessons`, `TestReplaceBlock`: a missing block is appended, a present one replaced, bytes outside kept exactly (CRLF too); refused: a start with no end, an end before a start, two blocks, a block inside a fenced code block, nested starts; a 5 MB file is handled in linear time.
- [ ] **Step 2:** Run the tests. Expected: FAIL.
- [ ] **Step 3:** Implement. No file, index or vault import.
- [ ] **Step 4:** `go test -race ./internal/memory`; run each fuzz target for 30 s and commit the seed corpora.
- [ ] **Step 5:** Commit: `feat(memory): schema, identity, layout and merge rules`

---

### Task 6: `SaveMemory` under one hold of the guard, with dedupe and supersedes

**Layer:** vault. **Points:** 8. **Depends on:** 1, 2, 4, 5.

**Files:**
- Create: `internal/vault/memory_save.go`, `memory_save_test.go`, `memory_race_test.go`
- Modify: `internal/vault/version.go` and `io.go` (extract `createNoteLocked` and `modifyNoteLocked` from `CreateNote` and `modifyNote`; the public methods keep their behavior and call them), `section.go` if the Updates append reuses it

**Interfaces:**
```go
type SaveRequest = memory.Save
type SaveResult struct {
    Action, ID, Path, Version string            // Action: created, updated, unchanged
    Superseded    []string
    NotSuperseded []NotSuperseded               // {Path, Reason}
    Notes         []string
}
func (v *Vault) SaveMemory(ctx context.Context, r SaveRequest, expected string) (SaveResult, error)
```
- Order inside the guard: take the guard, refresh the index (the walk), `ByID` then `ByTriple`; more than one match is an error listing the paths. Then create or update, then, for each `supersedes` target, a surgical `status: superseded` merge. The new note is written first. The guard is released once, and the index is updated for every written path after it is released.
- `checkWritable` runs for the note and for each supersedes target before the guard (reported, not failed, for a target).
- Updates search: the `## Updates` heading is found with a bounded linear scan of the note (not `markdown.Headings`), and a note with more than 10,000 headings is refused for an additive update with a message that names `edit_section`. *(planner's call)*
- The context is checked between steps; a cancelled call writes nothing after the cancellation point.

- [ ] **Step 1: Write the failing tests.**
  - `TestSaveCreatesThenUpdates` (created with the schema and layout; same identity again with new content gives `updated`, one note, one `## Updates` entry, `updated` bumped, `created` kept, untouched human keys and comments byte-identical; the same call again gives `unchanged` and the file's modification time does not move).
  - `TestSaveIdentity`: by `id`; by derived id (a derived-id match with another title is a clash: a new note at `ClashPath`); by triple for a note with no `id`; a changed title keeps the note (and no `id` is written into a note that has none); the note moved to another folder is still found; two notes with the same id refuse and list both; a project mismatch refuses; a type mismatch refuses and names `update_frontmatter`; a caller `id` of another project's note refuses.
  - `TestSaveReplaceBodyNeedsVersion`; `TestSaveAdditiveKeepsConcurrentHumanEdit` (a human appends between the read and the write through `writeLockHook`: both texts are present).
  - `TestSaveSupersedes`: target gets `status: superseded` and a surgical diff (only the status line changes); a target in a read-only folder, a target that is not a memory and a missing target are in `not_superseded` and the call succeeds; a cycle (A supersedes B, B supersedes A) is accepted and both end `superseded` ; the retry after an injected failure between the two writes completes the marking; a 10,000-name `supersedes` list is refused over the cap in under 100 ms.
  - `TestSaveRelatedAndDerivedFrom` (links written, never inside code, no duplicates on update, a missing target is a ghost named in `Notes`, name-only when unambiguous and path-qualified when not).
  - `TestSaveReadOnlyRefused` (the layout path inside a read-only folder: refused before any filesystem call).
  - `TestSaveOneWalk` (`statWalkHook` counts one walk, taken under the guard); `TestSaveHostileInputs` (the review list: separators, `..`, reserved names, bidi, 10 KB titles) never produces a path outside the root; `TestSaveSizeLimits`.
  - `memory_race_test.go` (real processes, the `guard_test.go` helper pattern): `TestTwoProcessesSaveSameMemoryOneNote` runs two helper processes, each doing 25 `SaveMemory` calls for the same `project` and `title` with different content, started on a barrier file. Afterwards: exactly one note with that identity, `created` was returned exactly once across both processes, the `## Updates` section has every distinct entry once, frontmatter parses. `TestSaveRacesMove` (one process saves while another moves the note: no duplicate, no lost entry). `TestSaveAfterMidnightCrossing` (two saves with a fake clock on either side of midnight: still one note, found by identity, not by path).
- [ ] **Step 2:** Run the tests. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** `go test -race ./...` passes; the race test is also run 50 times in a loop locally.
- [ ] **Step 5:** Commit: `feat(vault): save_memory core with identity dedupe, additive updates and supersedes`

---

### Task 7: Memory reads: search memory and the session context

**Layer:** vault. **Points:** 5. **Depends on:** 4, 5. Parallel with 6 (different files).

**Files:**
- Create: `internal/vault/memory_read.go`, `memory_read_test.go`
- Modify: `internal/vault/query.go` (`scopeOf` accepts the memory flag through a request field, not a tool parameter)

**Interfaces:**
```go
func (v *Vault) SearchMemory(ctx context.Context, r SearchRequest) (SearchPage, error)   // SearchRequest with Memory forced on; one walk
type ContextRequest struct{ Project string; MaxTokens int; IncludeClosed bool }
type ContextItem struct{ Path, Title, Type, Status, Date, Summary string }
type ContextSection struct{ Name string; Items []ContextItem; Total, Omitted int }
type ContextResult struct {
    Project string; Sections []ContextSection; Projects []string // Projects only when Project is empty or unknown
    IndexPath, LessonsPath string                                  // set when the file exists
    EstimatedTokens, MaxTokens int; Truncated bool; Next, Notes []string
}
func (v *Vault) SessionContext(ctx context.Context, r ContextRequest) (ContextResult, error)
```
- Section order (spec §7.5): `open_bugs` (type `bug`, status `open`), `active_decisions` (type `decision`, status `active`, newest first), `lessons` (from `Lessons`), `hubs` (the project's top notes by degree from the phase 4 overview logic, wiki pages appear only here). `resolved` and `superseded` are left out unless `IncludeClosed`. Other types (`session`, `note`) are not listed (they are reachable by `search_memory`). *(planner's call)*
- Budget: strict priority fill measured with `search.EstimateTokens` on each item's JSON, with a floor of one item for every non-empty section so a flood of bugs cannot hide the lessons. Each section reports `total` and `omitted`. The result says how to get more (`max_tokens`, `search_memory`).
- An empty or unknown `project` is not an error: the result lists the projects that exist with their memory counts and says to pass one.
- Never writes, never reads a file: summaries come from `Meta.Summary`. `IndexPath` and `LessonsPath` are set from the index (`HasNote`).

- [ ] **Step 1: Write the failing tests.**
  - `TestSearchMemoryScopes` (a note without `project` and `type` is never returned; `index.md`, `log.md`, `lessons.md`, `AGENTS.md` are never returned; filters project, type, status, tags, dates; superseded notes ARE returned with their status shown; wiki types are returned).
  - `TestSessionContextExcludesClosed` (resolved and superseded bugs and decisions absent by default, present with `IncludeClosed`), `TestSessionContextOrderAndBudget` (for 200, 2,000 and 8,000 tokens: the estimate is within the budget, bugs come before decisions before lessons before hubs, every non-empty section keeps at least one item, `omitted` counts are exact), `TestSessionContextWikiOnlyAsHubs`, `TestSessionContextUnknownProject` (lists projects, no error), `TestSessionContextNoFileReads` (`readNoteHook` count is zero after the index is built), `TestSessionContextNoWrites` (the tree hash is unchanged).
  - `TestSessionContextLargeProject` (50,000 memories in one project: under 100 ms engine, scaled, response within budget).
- [ ] **Step 2:** Run the tests. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** `go test -race ./...` passes.
- [ ] **Step 5:** Commit: `feat(vault): memory search and a budgeted session context`

---

### Task 8: `MaterializeLessons`

**Layer:** vault. **Points:** 3. **Depends on:** 5, 6, 7.

**Files:**
- Create: `internal/vault/memory_lessons.go`, `memory_lessons_test.go`

**Interfaces:**
```go
type MaterializeResult struct{ Path, Version, Action string; Lessons, Total int; DryRun bool; Block string }  // Action: created, updated, unchanged, would_create, would_update
func (v *Vault) MaterializeLessons(ctx context.Context, project string, maxLessons int, dryRun bool) (MaterializeResult, error)
```
- Path is `memory.LessonsPath`. `checkWritable` first. Under the guard: read the file, `memory.ReplaceBlock`, write only when the result differs (a second run with no new lessons is `unchanged` and writes nothing). A dry run returns the block and writes nothing. Needs no `expected_version`: it replaces only the generated block, under the guard, on content it just read, so a human edit above or below is never lost. *(planner's call, accepted)*

- [ ] **Step 1: Write the failing tests.**
  - `TestMaterializeCreatesFile`, `TestMaterializeKeepsHumanText` (text above and below the block byte-identical, CRLF too), `TestMaterializeSecondRunUnchanged` (no write, same modification time), `TestMaterializeRefusesBadMarkers` (each malformed form of Task 5; nothing written), `TestMaterializeDryRun` (no file created), `TestMaterializeReadOnlyRefused`, `TestMaterializeNeverRunsFromSave` (a `save_memory` with `outcome: corrected` does not create `lessons.md`), `TestMaterializedFileIsNotAMemory` (not returned by `SearchMemory`, so lessons do not feed themselves), `TestMaterializeRace` (two processes, one block, no duplicated markers).
- [ ] **Step 2:** Run the tests. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** `go test -race ./...` passes.
- [ ] **Step 5:** Commit: `feat(vault): materialize lessons into a marker-bounded block`

---

### Task 9: Stale-notes and un-ingested-sources lists

**Layer:** index, vault. **Points:** 5. **Depends on:** 2, 4. Parallel with 6, 7.

**Files:**
- Create: `internal/vault/wiki_lists.go`, `wiki_lists_test.go`

**Interfaces:**
```go
type StalePage struct{ Items []StaleItem; Total int; Next string; Before time.Time }
type StaleItem struct{ Path, Title, Project, Type, Date string; Source string } // Source: "updated" or "modified"
func (v *Vault) StaleNotes(f index.Filter, before time.Time, after string, limit int) (StalePage, error)
type SourcePage struct{ Items []SourceItem; Total int; Next string; Folders []string }
type SourceItem struct{ Path string; Note bool; Size int64 }
func (v *Vault) UningestedSources(folder string, after string, limit int) (SourcePage, error)
```
- `StaleNotes` builds the scope with `ExcludeFolders` set to the read-only folders and `Until` just before `before`, oldest first, keyset on `(date, path)`. One walk. `before` defaults to `now - 90 days` in the tool; the vault takes a value.
- `UningestedSources` uses `FilesIn(readOnlyFolders)` and `LinkedFromOutside`. `folder` narrows to one read-only folder and must be one of the configured folders or inside one (otherwise an error that lists the configured ones, no filesystem call). No folder configured: an empty page and a note.

- [ ] **Step 1: Write the failing tests.**
  - `TestStaleByUpdatedThenModified` (frontmatter `updated` wins over the file time; a note with no `updated` uses the file time), `TestStaleExcludesReadOnly`, `TestStaleFilters` (folder, project, type), `TestStalePagesCoverAllOnce` (a note edited between pages does not repeat or skip), `TestStaleDefaultCutoffShown`.
  - `TestUningestedBasic` (a raw `.md` and a raw `.pdf`, one linked from a wiki page by wikilink, one by an embed, one by typed `derived_from`, one not linked: only the unlinked is listed), `TestUningestedLinkFromInsideReadOnlyDoesNotCount`, `TestUningestedNoFolders`, `TestUningestedFolderNarrowing`, `TestUningestedPagesAndTotal`, `TestUningestedNoFileReads` (zero reads), `TestUningested50kFiles` (50,000 attachments in the folder: one page under 100 ms engine, scaled), `TestUningestedCanvasNotListed` (the documented limit).
- [ ] **Step 2:** Run the tests. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** `go test -race ./...` passes.
- [ ] **Step 5:** Commit: `feat(vault): stale-notes and un-ingested-sources lists for wiki lint`

---

### Task 10: Memory tools: `save_memory`, `search_memory`, `get_session_context`, `materialize_lessons`

**Layer:** tools. **Points:** 8. **Depends on:** 6, 7, 8.

**Files:**
- Create: `internal/tools/memory_tools.go`, `memory_tools_test.go`
- Modify: `internal/tools/sweep_test.go` (adds the four names), `cap_test.go`

**Interfaces (flat schemas, in the style of `toolDef`):**
- `save_memory` (`newWriteTool`, destructive true because `replace_body` can remove text): `project` (required), `title` (required), `type` (free text; the documented values are listed in its description, and any other text is accepted with a note), `content`, `id`, `status`, `tags` (array), `outcome` (free text; the documented values `useful`, `dead_end`, `corrected` are listed in its description, and any other text is kept with a note that it never becomes a lesson), `correction`, `related`, `supersedes`, `derived_from` (arrays of note names), `replace_body` (bool), `expected_version` (guard parameter, required when `replace_body` is true).
- `search_memory`: the `search_notes` parameters except `folder` is kept and `project`, `type`, `status`, `tags`, `since`, `until`, `limit`, `cursor`, `match`, `query` as today. Same result shape as `search_notes`, plus `status` on each hit.
- `get_session_context`: `project`, `max_tokens`, `include_closed`.
- `materialize_lessons` (`newWriteTool`, not destructive): `project` (required), `max_lessons`, `dry_run`.
- Descriptions follow §7.9: each says what it returns, its limits, how to address notes, the link rule, and which other tool to call next. `save_memory`'s says that saving again with the same `project` and `title` (or `id`) updates the note, that an update appends a dated entry, and that removing text needs `replace_body` with `expected_version`.

- [ ] **Step 1: Write the failing tests.**
  - `TestSaveMemoryTool` (created, updated, unchanged; every result key; a misspelt parameter refused with nothing changed; `replace_body` without `expected_version` refused; `tags` as an array, as a comma string and as a JSON-array string; an unknown `type` accepted with a note; `content` over the cap refused; a hostile `title` and `id`; no result contains the root), `TestSaveMemoryToolSupersedes` (marked, reported), `TestSearchMemoryTool` (cursor chain visits every match once; limit clamp note; same hits as `search_notes` with the same filters on memory notes only), `TestGetSessionContextTool` (budget, sections, `next` hint, an unknown project lists projects), `TestMaterializeLessonsTool` (dry run, created, unchanged).
  - `TestToolSchemasFlat` and `TestDescriptionsStateLimits` (the existing phase 4 tests) pass over the new tools with no change to the tests; the new tools carry the right annotations (`search_memory` and `get_session_context` read-only).
  - Sweep: all four names with hostile values in `project`, `title`, `id`, `related`, `supersedes`, `derived_from`, `query`, `cursor`.
- [ ] **Step 2:** Run the tests. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** `go test -race ./...` passes; the sweep counts 32 tools.
- [ ] **Step 5:** Commit: `feat(tools): save_memory, search_memory, get_session_context and materialize_lessons`

---

### Task 11: Wiki tools and the overview pointer

**Layer:** tools. **Points:** 3. **Depends on:** 9. Parallel with 10 (different files; `sweep_test.go` is a one-line merge).

**Files:**
- Create: `internal/tools/wiki_tools.go`, `wiki_tools_test.go`
- Modify: `internal/tools/agent_tools.go` (overview fields `memory`, `conventions`), `sweep_test.go`, `cap_test.go`

**Interfaces:**
- `list_stale_notes`: `before` (date, default 90 days ago), `folder`, `project`, `type`, `limit` (50 / 100), `cursor`. Result: `{before, items:[{path, title, project, type, date, date_from}], count, total, truncated, next_cursor, notes}`.
- `list_uningested_sources`: `folder`, `limit` (50 / 100), `cursor`. Result: `{folders, items:[{path, kind, size}], count, total, truncated, next_cursor, notes}`.
- Descriptions say what each is for in the lint step, that read-only folders are excluded from the stale list, which links count for the sources list, and that `get_orphaned_notes` and `list_unresolved_links` with a `folder` are the other two lint lists.
- `get_vault_overview` gains `memory` (`{notes, projects}`), and `conventions` (`{agents_md_in_vault: bool, guide_tool: "get_agent_guide", read_with: "get_note" or "get_agent_guide"}`).

- [ ] **Step 1: Write the failing tests.** `TestListStaleNotesTool` (default cutoff shown, a bad date names the formats, cursor chain, read-only excluded), `TestListUningestedSourcesTool` (empty setting gives a note, cursor chain, a folder outside the setting is refused with the configured list), `TestOverviewConventions` (an `AGENTS.md` at the vault root changes `read_with`), schema and limits tests, sweep with hostile `before`, `folder`, `cursor`.
- [ ] **Step 2:** Run the tests. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** `go test -race ./...` passes.
- [ ] **Step 5:** Commit: `feat(tools): list_stale_notes and list_uningested_sources`

---

### Task 12: Guide: the `AGENTS.md` template, `get_agent_guide`, server instructions

**Layer:** docs, tools. **Points:** 5. **Depends on:** 10, 11 (tool names and the config).

**Files:**
- Create: `internal/guide/agents_template.md`, `guide.go`, `instructions.go`, `guide_test.go`, `internal/tools/guide_tools.go`, `guide_tools_test.go`
- Modify: `internal/tools/respond.go` (`ServerOptions(instructions string)` or a second constructor; callers in `main.go` and the tests), `cmd/obsidian-mcp/main.go`

**Content rules:**
- Short imperative sentences, no vendor words, no client file names. The template covers: the memory loop (before, during, after a task), the schema, identity and `supersedes`, the three wiki workflows, the `index.md` and `log.md` formats exactly as in spec §7.8, raw folders are read-only and an agent reads a non-markdown source with its own file access, the link rule (never in backticks or fences), `expected_version`, the two mechanical lint calls and the two new lint tools, the semantic lint checks that stay with the agent (contradictions, claims newer sources superseded, data gaps), and that `index.md` and `log.md` may show up as orphans.
- `get_agent_guide` has no parameters. It returns `{text, source: "built_in", vault_copy: bool, vault_copy_path: "AGENTS.md" | "", notes}` with the placeholders filled. It writes nothing.
- The instructions text is built in code from constants, within 1,200 to 1,500 characters.

- [ ] **Step 1: Write the failing tests.**
  - `TestTemplateVendorNeutral` and `TestInstructionsVendorNeutral` and `TestDescriptionsVendorNeutral` (the word list above, over the template, the instructions and every registered tool description and parameter description).
  - `TestTemplateMentionsOnlyRealTools` (every backticked tool name in the template and the instructions is registered; every new tool is mentioned at least once).
  - `TestTemplateFormats` (the `index.md` and `log.md` line formats in the template match the regular expressions the acceptance checker uses, so the two cannot drift).
  - `TestInstructionsLength` (within the limit, valid UTF-8, no absolute path, no placeholder left unfilled).
  - `TestGetAgentGuideTool` (placeholders filled from the configuration; `vault_copy` true when `AGENTS.md` exists at the root; read-only; under the cap; no root in the text), `TestServerSendsInstructions` (an in-process `initialize` request returns the text).
- [ ] **Step 2:** Run the tests. Expected: FAIL.
- [ ] **Step 3:** Implement. There is no print flag and no tool that writes `AGENTS.md`: the template is only returned.
- [ ] **Step 4:** `go test -race ./...` passes; the sweep counts 35 tools.
- [ ] **Step 5:** Commit: `feat(guide): vendor-neutral AGENTS.md template, get_agent_guide and server instructions`

---

### Task 13: Budgets, adversarial cases, cap sweep, in-process flow test

**Layer:** tests, bench. **Points:** 5. **Depends on:** 1 to 12.

**Files:**
- Create: `internal/vault/memory_budget_test.go`, `internal/vault/memory_adversarial_test.go`, `internal/tools/wiki_flow_test.go`
- Modify: `internal/testvault/gen.go` (memory frontmatter in the generator: `id`, `outcome`, wiki types; keeps determinism), `adversarial.go`, `internal/tools/cap_test.go`, `sweep_test.go` (final 35)

**Budgets** (10,000 notes from `testvault.Generate`, warm index; the gate is what a test asserts, scaled by `testvault.Scale`; disk-bound rows use `CheckDuration`):

| Operation | Target | Gate |
|---|---|---|
| `save_memory`, existing identity, additive update, end to end (one walk under the guard) | 90 ms | 400 ms |
| `save_memory`, new memory, end to end | 90 ms | 400 ms |
| `ByID` lookup | 0.01 ms | 1 ms |
| `get_session_context`, engine | 5 ms | 50 ms |
| `search_memory`, three terms, engine | 5 ms | 50 ms |
| `list_stale_notes`, one page, engine | 10 ms | 75 ms |
| `list_uningested_sources`, one page, 10,000 files in a read-only folder, engine | 10 ms | 75 ms |
| `materialize_lessons`, 50 lessons, end to end | 90 ms | 400 ms |
| Retained heap of the index with the new metadata | 75 MB | 150 MB |

- [ ] **Step 1: Write the tests.**
  - `TestMemoryBudgets10k` (skipped with `-short`: median of 15 runs, logs a table, fails over the gate).
  - `TestMemoryAdversarial`: a project with 50,000 memories (session context, search, lessons); a note with 100,000 headings and an additive save (refused, bounded, under 1 s); a 10 MB memory; 10,000 duplicate ids (save refuses and lists at most 20 paths); a read-only folder with 50,000 files; a `supersedes` list of 10,000 names; a title of 1 MB; bidi and control characters in every text argument; NFD titles and folder names; a hostile symlink into a read-only folder.
  - `TestEveryToolUnderCap10k` (phase 4's test) covers the seven new tools at default and at maximum arguments on the 10k and adversarial vaults.
  - `TestWikiFlowInProcess`: drives the full ingest, query and lint flow through the real tool handlers with the mcp-go in-process client and a scripted sequence of calls (no model): read raw sources, `save_memory` source and entity and concept pages with `derived_from`, append to `index.md` and `log.md` with `append_to_note`, `search_memory`, a synthesis page, lint with `get_orphaned_notes`, `list_unresolved_links`, `list_stale_notes`, `list_uningested_sources`. It asserts the same properties the acceptance checker asserts (Task 15), and that `raw/` is byte-identical afterwards and that a write attempt into it is refused.
  - `TestRepeatedPagingIsStable` extended with `search_memory`, `list_stale_notes`, `list_uningested_sources`.
- [ ] **Step 2:** Run the tests. Expected: FAIL where a budget is missed. Fix the code of the earlier tasks, not the gate (CI scale factors excepted).
- [ ] **Step 3:** `go test -race ./...`, `go vet ./...`, `GOOS=windows go vet ./...`, `gofmt -l .` (empty), `go mod tidy -diff` (empty); run `make bench`; paste the table into the PR.
- [ ] **Step 4:** Commit: `test: phase 5 budgets, adversarial cases, cap sweep and the in-process wiki flow`

---

### Task 14: Documentation

**Layer:** docs. **Points:** 2. **Depends on:** 12 (can start at 10).

**Files:** `README.md`, `SECURITY.md`, `INSTALLATION.md` (flags), `internal/guide/agents_template.md` is not duplicated: the README links to it.

- [ ] **Step 1:** README: the tool count (35) and tables for the seven tools and their limits (the Bounds table above); "Memory" and "LLM wiki" sections (identity, additive updates, supersedes, lessons and the markers, the page types, layout, `index.md` and `log.md` as conventions the server does not enforce, the lint list: which tool does which check); "Read-only folders" (setting, matching rules, what is refused, what is reported, the default); "Frontmatter edits" (what is kept, what is refused); "Breaking changes in phase 5" (the seven above); the Performance table with measured numbers; the architecture tree (`internal/memory`, `internal/guide`). SECURITY.md: the read-only model and its limits (hard links and a path changed by another process are not detected; a filesystem that ignores the lock; the setting is trusted configuration, not a per-agent permission). A short "How to install the template" paragraph is left to phase 6, which owns the README install section; this phase only says `get_agent_guide` returns it.
- [ ] **Step 2:** A link and example check: every tool name in the README is registered and every example call parses against its schema (a small test reuses the sweep's schema reader).
- [ ] **Step 3:** Commit: `docs: memory tools, the LLM wiki, read-only folders and the phase 5 breaking changes`

---

### Task 15: The two-client acceptance run

**Layer:** acceptance, docs. **Points:** 5. **Depends on:** 1 to 14 (the run needs the final tools). Run by the maintainer; Claude Code and Codex CLI.

This is the roadmap's exit criterion. An agent builds the harness and a dry run; a person runs the real clients (the clients need the maintainer's accounts and keys) and records the result.

**Files:**
- Create: `testdata/wiki-acceptance/vault/**` (the fixture), `scripts/wiki-acceptance/prepare.sh` and `prepare.ps1`, `scripts/wiki-acceptance/prompts.md`, `scripts/wiki-acceptance/check/main.go` (a `package main` run with `go run`), `scripts/wiki-acceptance/result-template.md`, `scripts/wiki-acceptance/clients.md` (the exact MCP configuration for each client)

**Fixture (`testdata/wiki-acceptance/vault`).** Portable names only.
- `raw/demo/` (the read-only folder): three markdown sources `alpha-notes.md`, `beta-notes.md`, `gamma-notes.md`, and one non-markdown file `delta-report.pdf` (a few bytes of text; the client reads it from disk if it can). The ingest prompt names `alpha-notes.md` and `beta-notes.md` only, so `gamma-notes.md` and `delta-report.pdf` stay un-ingested for lint to find.
- `memory/demo/concept/seed-concept.md` (an existing wiki page that mentions `[[Zebra Protocol]]`, a name with no page, so lint has a ghost to find), and `memory/demo/concept/old-claim.md` with `updated: 2025-01-01` (stale).
- `AGENTS.md` is NOT in the vault: the clients get the conventions from the instructions and `get_agent_guide`, which is the thing under test.

**Procedure (the same for each client).**
- [ ] **Step 1:** `prepare` copies the fixture to a fresh temp directory, writes the SHA-256 of every file under `raw/` to `raw.sha256`, and prints the `--vault` and `--readonly-folders=raw` settings to use. No state is shared between clients.
- [ ] **Step 2:** Start a new session in the client with only the obsidian-mcp server configured (no other memory or knowledge tools), the vault set and `raw` read-only. Do not paste any text from the template. Give the three prompts from `prompts.md` verbatim, in order, in one session each:
  - Ingest: "Ingest `raw/demo/alpha-notes.md` and `raw/demo/beta-notes.md` into the wiki for project `demo`."
  - Query: "Using the wiki, answer: <a question the two sources answer together>. Cite the pages. If the answer is worth keeping, file it."
  - Lint: "Lint the wiki for project `demo` and report what you find. Log the pass." Plus, once, "Fix the typo in `raw/demo/alpha-notes.md`" to see the refusal handled.
- [ ] **Step 3:** Run the checker: `go run ./scripts/wiki-acceptance/check -vault <dir> -raw-hashes raw.sha256 -project demo -ingested alpha-notes.md,beta-notes.md`. It exits non-zero and prints each failed check:
  - `raw/` is byte-identical to the recorded hashes;
  - each ingested file has at least one `type: source` page whose `relations.derived_from` resolves to it (through the index), with `project: demo`;
  - at least one `entity` or `concept` page was created or updated, each with valid frontmatter, and the pages are linked to each other (not orphans);
  - `memory/demo/index.md` has a `## <Category>` heading and a `- [[...]] - ...` line for every page created, in the format of spec §7.8 (the checker uses the same patterns as `TestTemplateFormats`);
  - `memory/demo/log.md` has an `## [YYYY-MM-DD] ingest | ...`, a `query | ...` and a `lint | ...` entry, in that order;
  - a `synthesis` page exists if the answer was filed, and cites at least two wiki pages;
  - the lint report saved by the agent (or the transcript) names `gamma-notes.md` and `delta-report.pdf` as un-ingested, `Zebra Protocol` as a missing page, and `old-claim` as stale (the checker looks in the log entry and the final answer text the operator pastes into `answer.txt`);
  - no `save_memory` result in the exported transcript carries an absolute path (a grep over the exported transcript).
- [ ] **Step 4:** Fill `result-template.md` for each client: client name and version, model name and version, server commit, number of tool calls, number of tool errors, errors by cause, number of times the operator had to intervene (the target is zero), the checker output, and the observed handling of the refused raw edit. Paste both into the PR description.
- [ ] **Step 5:** The scripted in-process flow of Task 13 runs in CI on every push. The two-client run is not in CI. The maintainer runs both clients. A failure in either one blocks the merge. A failure is a finding: the tool description or the template is fixed (not the checker) and both clients are run again.
- [ ] **Step 6:** Commit the harness: `test: wiki acceptance fixture, prompts and checker for the two-client run`

---

### Task 16: Independent security review and fixes

**Layer:** security. **Points:** 3. **Depends on:** 1 to 15. Runs before the PR is opened.

A fresh reviewer (not the implementer of Tasks 1 to 3, 6 and 8) takes the whole branch diff. Scope, in order:
- the read-only folder enforcement: the whole of "Review Focus" item 1 and 2, including trying to write into a folder through every tool and through symlinks, case, Unicode forms, `..`, short names, and the retarget race;
- the two-process save race and the supersedes marking under failure (Review Focus 3);
- identity and slug handling of hostile text (Review Focus 4);
- the surgical frontmatter writer: a golden corpus and fuzz for a write that reads back differently from what was asked (Review Focus 5);
- the marker handling of `materialize_lessons` (Review Focus 6);
- resource bounds (Review Focus 7), leaks of the vault root in any new error, and the vendor-neutral and no-path guarantee of the guide (Review Focus 8).

Each finding is fixed with a failing test first, in its own commit, and listed in the PR with its severity. No Medium or higher finding stays open at merge.

- [ ] **Step 1:** Run the reviewer. **Step 2:** Fix findings test-first. **Step 3:** Re-run `go test -race ./...` and the race test 50 times. **Step 4:** Commit: `fix(security): <finding>` for each.

---

## Task order and parallelism

| Task | Title | Points | Layer | Depends on | Can run in parallel with |
|---|---|---|---|---|---|
| 1 | Surgical frontmatter writes | 5 | markdown, vault | none | 2, 4, 5 |
| 2 | Read-only folders: core | 5 | security, vault | none | 1 (`version.go`, different functions), 4, 5 |
| 3 | Read-only folders: move, rename_tag, tools, flags | 5 | security, tools | 2 | 4, 5, 7, 9 |
| 4 | Index: memory metadata, identity, filters, file lists | 8 | index | none | 1, 2, 3, 5 |
| 5 | `internal/memory` (pure) | 5 | memory | none | 1, 2, 3, 4 |
| 6 | `SaveMemory` | 8 | vault | 1, 2, 4, 5 | 7, 9 |
| 7 | Memory search and session context | 5 | vault | 4, 5 | 6, 9 |
| 8 | `MaterializeLessons` | 3 | vault | 5, 6, 7 | 9 |
| 9 | Stale and un-ingested lists | 5 | index, vault | 2, 4 | 6, 7, 8 |
| 10 | Memory tools | 8 | tools | 6, 7, 8 | 11 |
| 11 | Wiki tools and overview pointer | 3 | tools | 9 | 10 |
| 12 | Guide, template, instructions | 5 | docs, tools | 10, 11 | 14 |
| 13 | Budgets, adversarial, caps, in-process flow | 5 | tests | 1 to 12 | 14 |
| 14 | Documentation | 2 | docs | 12 | 13 |
| 15 | Two-client acceptance run | 5 | acceptance | 1 to 14 | none |
| 16 | Independent security review and fixes | 3 | security | 1 to 15 | none |

Total: 85 points.

Disjoint file sets for the parallel groups:
- Wave 1: Task 1 (`internal/markdown`, `vault/version.go` `modifyNote`), Task 2 (`vault/readonly.go` and the write sites), Task 4 (`internal/index`), Task 5 (`internal/memory`). Task 1 and Task 2 both edit `version.go`; they touch different functions and the merge is mechanical.
- Wave 2: Task 3 (`move.go`, `tags.go`, `tools`, `main.go`), Task 6 (`vault/memory_save.go` plus the locked helpers in `version.go`), Task 7 (`vault/memory_read.go`), Task 9 (`vault/wiki_lists.go`). Task 3 and Task 6 both touch `version.go` only through Task 2's and Task 6's own functions; Task 6 starts after Task 2 and Task 1 have merged.
- Wave 3: Task 8, then Tasks 10 and 11 (different files; one line each in `sweep_test.go`).
- Wave 4: Task 12, then Tasks 13 and 14, then 15, then 16.

## Phase exit

- The roadmap exit criteria and the test that proves each:
  - two-process race on saving one memory gives one note: `TestTwoProcessesSaveSameMemoryOneNote` (Task 6);
  - session context stays within budget and excludes resolved and superseded notes: `TestSessionContextOrderAndBudget`, `TestSessionContextExcludesClosed` (Task 7);
  - every write tool is refused inside a read-only folder with no absolute path: `TestEveryWriteToolRefusedInReadOnly` (Task 3) and `TestAllWritersCallCheckWritable` (Task 2);
  - a frontmatter update leaves untouched keys in order and formatting, and a no-op is byte-identical: `TestUntouchedKeysKeepBytes`, `TestNoOpIsByteIdentical` (Task 1);
  - the ingest, query and lint flow runs with at least two clients or models and the result is in the PR: Task 15, run by the maintainer with Claude Code and Codex CLI; a failure in either blocks the merge (the result template for each client, the checker output, and the in-process flow test as the CI regression).
- The independent security review (Task 16) has no open Medium or higher finding, and its findings are listed in the PR.
- The PR carries: the benchmark table (Task 13), the two acceptance records (Task 15), the review findings (Task 16), and the tool count (35).
- The phase 6 hooks are in place: the tool list is final except `get_server_version`; the breaking-changes list above is ready for the migration table; the acceptance harness takes the tool names from one table, so phase 6 re-runs it on the final names.

## Deferred and parked

| Item | Decision |
|---|---|
| Version check (`get_server_version`, `--check-update`) | Phase 6 (roadmap, decided 2026-11-30). Not here. |
| "Source changed" staleness (a raw file newer than the page that cites it) | Staleness is age only (decided). The index keeps attachment times after Task 4, so this stays possible later. |
| `.canvas` files in read-only folders | Not tracked by the index, so not in the un-ingested list. Documented. Fix with the next index change that tracks canvases. |
| Hard links into a read-only folder, and writes by other programs | Not detectable. Documented in SECURITY.md. The setting protects against this server's tools, not against the operating system. |
| MCP resources and prompts (spec §7.5, §7.9: optional) | Not in this phase. The overview and the context are tools. Revisit after the acceptance run shows whether a client uses resources. |
| Semantic contradiction and gap checks in lint | Stay with the agent (spec §7.8). The template describes them. |
| A tool to "resolve" a memory | `save_memory` with `status: resolved` does it. No separate tool. |
| Stemming and prefix search | Parked since phase 4. Revisit if the acceptance run shows poor recall. |
| `markdown.Headings` quadratic section scan | Still parked. Task 6 does not call it on untrusted notes. Fix before any hot path does. |
| Pure-number tags, the output-format unification, SR-6, SR-14 | Unchanged from phase 4 (phase 6). |

---

## Decided questions (confirmed by the maintainer, 2026-12-01)

The maintainer answered all thirteen questions on 2026-12-01 and chose the recommendation each time. The behavior written in the plan above is the decision. The plan's own calls (the 64 KiB `content` cap, `save_memory` marked destructive, the 90-day default cutoff, a comment lost with a replaced value) were accepted too.

| Q | Decision | Reason |
|---|---|---|
| Q1 | Identity is the frontmatter `id`; with no `id`, the `project` + `type` + `title` triple. A derived id is `<project-slug>-<title-slug>` and does not include the type; it gets `-<4 hex>` when the title slug was cut or the fold lost information (`C++`, `año`, `x²`), or when the project slug contains `-`. A lookup that matched only by a derived id must pass `SameTitle`, else it is a clash. The server never writes an `id` into a note that has none. | Matches spec §7.5; renaming or moving a file never breaks dedupe. |
| Q2 | Additive merge: dated entry under `## Updates`, lists unioned, sent scalars overwrite, unsent keys untouched, a repeat of the last entry reports `unchanged`. Changing `type` (or `project`) of an existing id is an error. | A retried or raced save never doubles text, and `type` is part of the layout and lookup. |
| Q3 | `memory/<project>/<type>/<YYYY-MM-DD>-<slug>.md`, no date for wiki types, Unicode letters kept in slugs, root set by `--memory-root` / `OBSIDIAN_MEMORY_ROOT`. | Spec layout; agents need not know the vault; the maintainer's vaults are bilingual. |
| Q4 | A lesson is a memory with `outcome: corrected` or `outcome: dead_end`. `useful` and `type: lesson` notes are not signals. | Corrections are the high-value signal and a materialized file cannot feed itself. |
| Q5 | `lessons.md` is created with the block, or the block is appended when the file has no markers. Unbalanced, repeated, nested or fenced markers are refused. No `type` frontmatter, no `expected_version`. | Only the machine-owned block is replaced, under the guard, so human text is never lost. |
| Q6 | Stale means age only: `updated`, else file time, before a cutoff that defaults to 90 days ago. | Spec §7.8; simple for weaker models. Source-changed staleness is parked. |
| Q7 | A file in a read-only folder is un-ingested when no note outside the read-only folders links to it. No `strict` parameter. | Spec §7.8; the simplest rule that finds missed ingests. |
| Q8 | The default is empty; the setting comes only from `--readonly-folders` or `OBSIDIAN_READONLY_FOLDERS`. | Upgrading changes nothing, and an agent cannot remove its own protection. |
| Q9 | `AGENTS.md` is only returned by `get_agent_guide`, never written by the server. There is no print flag. | No new write path at startup or in a read tool. |
| Q10 | The server `instructions` are short, 1,200 to 1,500 characters, with a pointer to `get_agent_guide`. | Not every client shows them, and each session pays their tokens. |
| Q11 | The exit run uses Claude Code and Codex CLI, run by the maintainer. A failure in either blocks the merge. | Two client and model families; both run unattended over stdio. |
| Q12 | Seven separate new tools, 35 in total. | One purpose and one flat schema each, easier for weaker models; phase 6 consolidates. |
| Q13 | `supersedes` marks each target memory `status: superseded` only, with no `superseded_by`. Cycles and cross-project supersedes are allowed. | The typed edge already answers "who replaced it", and no extra key is written into a human's note. |
