# obsidian-mcp v2: Memory Graph for Agents (Design)

Status: approved by the maintainer · Roadmap phases 1-3 merged into `develop` (PRs #7/#8, #9, #10), phases 4-6 not started · Date: 2026-10-30 · Target release: v2.0.0

Revised 2026-11-30: LLM wiki scope (§7.8) and model- and client-agnostic requirement (§7.9).

## 1. Intent

The community has been asking for a way to use a folder of Obsidian-style markdown as **persistent memory for AI agents** (Claude Code, Codex, others). Agents write and organize most of the notes. Humans read them and sometimes edit them.

The agent loop mirrors a memory service like `mem_search`/`mem_save`, but every memory is a plain `.md` file:

1. **Before a task**, the agent searches memory and gets a short, relevant context block.
2. **During the task**, it saves important decisions as they happen.
3. **After the task**, it saves or updates a summary of what it did. It updates an existing note instead of creating a duplicate.

The notes form a graph through `[[wikilinks]]` and tags. Humans can browse that graph in Obsidian, and later in our own viewer.

Graphify (github.com/Graphify-Labs/graphify) is the reference the maintainer pointed to. We take its retrieval model and its memory loop, and keep markdown as the source of truth (details in §6).

### Relationship to Karpathy's LLM Wiki

Andrej Karpathy's "LLM Wiki" pattern ([gist](https://gist.github.com/karpathy/442a6bf555914893e9891c11519de94f), April 2026) has an agent maintain a wiki of markdown pages over immutable raw sources, through three operations (ingest, query, lint) and two files (`index.md`, `log.md`). This design supports that pattern (§7.8) and goes beyond it: the wiki's graph is explicit, with typed relations and graph traversal (§7.4), where the gist leaves it implicit in links and Obsidian's graph view. His note that an index-first approach works up to roughly 100 sources is why ranked search (§7.4) is a prerequisite here.

### Why now
Users report that "graphs don't look the same / lose links". A recon on 2026-10-28, run against synthetic vaults, confirmed it:

- The graph resolves links only as paths from the vault root. With normal basename links (`[[Note]]`), a 5,000-note vault had **0 edges**.
- Backlinks use a different rule (basename), so backlinks and the graph disagree with each other.
- Markdown links are ignored. Links inside code are counted. Unresolved links are dropped.
- There is no move/rename tool, so moving a note breaks every link to it.
- `get_orphaned_notes` is O(N²): an estimated ~8 minutes at 5,000 link-less notes.
- Every call re-reads the whole vault, because the cache is never read.
- `get_link_graph` returns 5.5 MB of JSON, which is unusable in an agent's context.

## 2. Users and modes

The design must support all three modes:

| Mode | Description | Requirement |
|---|---|---|
| A. With Obsidian | The vault is also opened in the Obsidian app | Anything the MCP writes must render and link correctly in Obsidian, and its graph must match Obsidian's graph view |
| B. Without Obsidian | A plain folder of Obsidian-format `.md` files | The MCP does the housekeeping the app would do (link updates on move/rename, link resolution) |
| C. Viewer (later) | Our own graph viewer | Out of scope now. The index must be able to feed it later without a rewrite |

**One central vault** holds memory for many projects. Each memory note is marked with its project, so there are no per-project vaults.

## 3. Goals

1. **The graph matches Obsidian.** Link resolution follows Obsidian's rules. The graph, backlinks, outgoing links and orphans all use one resolver and agree with each other.
2. **It scales to large vaults.** 10,000 notes stay interactive. The targets in §8 are budgets, not guarantees.
3. **Tools are built for agents.** Every response is bounded: list tools paginate, and graph and search tools take a token or size budget. Errors are actionable ("did you mean `projects/x/Note.md`?").
4. **Organizing doesn't break anything.** Move and rename update inbound links. Edits can target one section without rewriting the whole note. Notes can be referenced by name, not only by full path.
5. **Memory tools come first.** Search, save and session-start context work with a standard memory frontmatter, so agents don't need to know the vault layout.
6. **Graph retrieval in the Graphify style.** Search seeds a traversal over links, and the result is trimmed to a budget. There are also neighbors, shortest path and an overview of hub notes.
7. **Safety is preserved.** All the security properties from PR #2 stay intact: containment before any FS call, symlink-target `.md` checks, atomic writes, `.git`/`.obsidian` blocked.
8. **It works with any model and any MCP client** (§7.9), not only Claude.
9. **The LLM Wiki workflow is supported** (§7.8): ingest, query and lint over raw sources the server never modifies.

## 4. Non-goals (this release)

- A graph viewer UI (mode C). It is planned for later, so leave a seam for it (see §7.6).
- Indexing source code (functions, imports, calls). Notes may *mention* code as text, but the repo is never parsed.
- Semantic or embedding search. Keyword ranking plus graph traversal is the retrieval model, which is also what Graphify does. Leave a seam for an external ranker.
- LLM-based extraction of entities or relations, by the server. The agent writes links and relations itself, including during wiki ingest (§7.8).
- Reading or parsing non-markdown sources (PDF, images, and so on) in the server. The agent reads those from disk with its own tools.
- HTTP/SSE transport.
- Reading or writing Obsidian's `.obsidian/` config. The one possible exception: reading the attachment folder and the "new link format" setting, and only if the builder finds it necessary.

## 5. Anti-goals (failure even if it "works")

- Any data that exists only outside the markdown files (a DB, or JSON as the source of truth). Deleting the index must lose nothing, because it is rebuilt from the `.md` files.
- Writing notes that Obsidian renders or links differently from what the MCP reported.
- A silent change to human-written content: rewriting a whole note when one section changed, or reformatting frontmatter keys the tool didn't touch.
- Losing a human's concurrent edit because an agent overwrote it.
- Returning unbounded output to an agent.
- Adding runtime dependencies: Python, CGO, external services, API keys.
- A core workflow that works only with one model or one MCP client (§7.9).

## 6. Constraints and decided "how"

Decided with the maintainer:
- **Breaking changes are allowed.** Tools may be renamed, merged or changed. Ship as **v2.0.0**, with a "Breaking changes" section in the release notes and a migration table (old tool → new tool) in the README.
- **Scope is notes only** (see §4).
- **One central vault**, and every memory note carries a `project` field.
- **Several agents at once is a supported case.** Several server processes may serve the same vault at the same time, for example Claude Code in two repos plus Codex. Requirements:
  - Each process refreshes its view of a file before it writes to it.
  - Memory dedupe on save is guarded across processes, so two agents never create the same memory twice.
  - Move/rename is guarded against concurrent writers.
  - The mechanism is the builder's choice: a lockfile with stale-lock recovery, OS file locks, create-exclusive. It must work without CGO on all three OSes. A pure-Go dependency such as `golang.org/x/sys` is acceptable.
  - Lock files are never listed as notes and never count as vault content.
- **Agents may write anywhere in the vault, with protection.** The exception is the configured read-only folders (§7.8), where no write tool may write, move into or out of, or delete. Human-written notes are writable too, but only in these ways:
  - Additive operations: create, append, section append/prepend.
  - Section-scoped replace.
  - Whole-note replace, only when the call carries the version token of the content being replaced (§7.3). A whole-note replace without a token is refused.
  - Move/rename rewrites links anywhere.
  - Delete also requires the version token.
- **The LLM Wiki pattern is in scope** (decided 2026-11-30), delivered by widening phase 5 of the roadmap (§7.8).
- **The agent schema is MCP server instructions plus a vault `AGENTS.md` template** (decided 2026-11-30).
- **`index.md` and `log.md` are conventions, not server logic** (decided 2026-11-30). They are written by the agent with the existing write tools. The server does not maintain them. Accepted trade-off: the server stays thin, and a careless agent can skip the log.
- **The raw sources layer is configurable read-only folders only** (decided 2026-11-30). The server does not read or parse non-markdown sources.
- **Model- and client-agnostic** (decided 2026-11-30): see §7.9.

Decided by the designer (the maintainer can override any of these):
- **Stack:** Go with `mark3labs/mcp-go`, one static binary, CGO disabled. This is what the project already uses.
- **Source of truth:** the markdown files. The graph and search index live in memory and are rebuilt at startup.
- **Index updates:** the index refreshes incrementally when files change. Changes come from the server's own writes, and from external edits detected by stat checks or a watcher (§7.2).
- **Module path:** Go requires the `/v2` suffix for v2+ (`github.com/nemesis312/obsidian-mcp/v2`). Without it, `go install ...@latest` keeps installing 1.x.
- **Wiki file locations** (§7.8): `index.md` and `log.md` live per project, inside that project's memory folder.
- **Documentation language:** design docs, README and tool descriptions are in English, since the repo is public.

## 7. Functional design

### 7.1 Link resolution (one resolver for everything)

A single resolver module turns every link occurrence into a *target* and a *resolution status*. All graph features use it.

Links it must recognize:
- `[[Target]]`, `[[Target|Alias]]`, `[[Target#Heading]]`, `[[Target#^block]]`, and combinations of these.
- Embeds `![[...]]`.
- An escaped pipe inside tables: `[[Target\|Alias]]`.
- Markdown links `[text](Target.md)`, relative paths, URL-encoded names (`%20`) and the `<...>` form. External URLs are ignored.
- Links in frontmatter values, quoted or in lists.
- Text inside fenced code blocks and inline code is ignored, as Obsidian does.

Resolution rules, matching Obsidian as closely as possible:
1. A path-qualified link (`folder/Note`) resolves relative to the vault root. Relative markdown links resolve relative to the linking note.
2. A bare name resolves to the note with that basename anywhere in the vault.
3. If several notes share the basename, use Obsidian's tie-break. The builder must verify Obsidian's actual behavior; it is believed to prefer the shortest path, then a deterministic order. The ambiguity is recorded and exposed to tools; the resolver never silently picks one.
4. Matching ignores case. Unicode is normalized (NFC) on both sides.
5. Non-`.md` targets such as images and PDFs resolve to attachment nodes when the file exists.
6. Links that don't resolve become **unresolved ("ghost") nodes**. They appear in the graph and are flagged as such. A note whose only links are unresolved is still not an orphan, because Obsidian counts unresolved links the same way. The builder should verify this.
7. Deduplicate per note by resolved target, not by the raw link string.

Acceptance: a fixture vault covering every case above produces the same edges as Obsidian's graph view. Building that fixture is the builder's job; checking it in Obsidian by hand once is acceptable.

### 7.2 Index

At startup the server builds an in-memory index: notes, frontmatter, tags, headings and sections, resolved edges, ghost nodes, and a search index. Every read tool answers from the index.

- The index refreshes incrementally: on the server's own writes immediately, and on external edits. The detection mechanism is the builder's choice (polling mtimes, fsnotify, or a cheap stat check before queries). It must work on macOS, Linux and Windows without CGO.
- Orphans, backlinks and tag lookups must not re-read the vault (this fixes the O(N²) path).
- The existing unused `Cache` is removed or replaced.

### 7.3 Note addressing and editing

- **Addressing.** Any tool that takes a note accepts a full path with or without `.md`, or a bare note name resolved by the §7.1 rules.
  - An ambiguous name returns an error listing the candidates.
  - A name that doesn't exist returns "did you mean …" suggestions.
  - Errors never include absolute filesystem paths.
- **Section edits.** Replace, append or prepend content under a specific heading. The note's other bytes are left exactly as they were.
- **Optimistic concurrency.** Read tools return a version token (a content hash).
  - Every modifying tool accepts an expected version and refuses with a clear conflict error if the file changed since then. The error includes the current version token, so the agent can re-read and retry.
  - The token is **required** for whole-note replace, section replace and delete (§6).
  - Additive operations (create, append, section append/prepend) may omit it. They re-read the file under the write guard and apply only their addition, so nothing someone else wrote is lost.
- **Frontmatter edits.** A frontmatter update changes only the keys it touches. Other keys keep their order, comments, quoting and formatting, and an update that changes nothing leaves the file byte-identical. This follows from the §5 anti-goal about reformatting keys the tool didn't touch. (The current `update_frontmatter` re-encodes the whole YAML from a map and does not meet it; it is scheduled in phase 5 of the roadmap.)
- **Move/rename.** Move or rename a note and rewrite every inbound link: wikilinks, markdown links and frontmatter links. Rewriting preserves aliases, headings and block refs, and the link style used (`[[name]]` stays name-only when it is still unambiguous; otherwise it becomes path-qualified).
  - The tool reports every file it changed and every file it failed to update.
  - It refuses if the destination already exists.
  - A dry-run option lists what would change without writing.
  - *Designer's call:* this release moves and renames **single `.md` notes**. Folder moves and attachment renames are out of scope; they would widen the write surface beyond `.md`.

### 7.4 Agent graph tools (Graphify-inspired)

| Capability | Behavior |
|---|---|
| Graph query | Keyword query → ranked seed notes (BM25/IDF over title, aliases, tags, headings and body; title and tags weighted higher) → bounded BFS over links and shared tags → result trimmed to a token budget. Returns notes with snippets, the connecting edges, and why each note was included. Optional explicit `seeds` let an external ranker drive it later. |
| Neighbors | Linked notes in, out or both, filtered by relation type, depth 1–N, paginated. |
| Shortest path | The path between two notes over links. |
| Overview | Counts, hub ("god") notes, top tags, ghost-node count and orphan count. Small and cheap; meant for session start. |
| Search | Ranked results with snippets and match highlights, filtered by project, type, tags, folder and date. Paginated. |
| Orphans / unresolved | Paginated lists of each, optionally filtered by folder. |

The full-graph dump (`get_link_graph`) is replaced or bounded: paginated, filterable, or written as an export file rather than returned inline. The builder chooses which.

**Typed relations.** Frontmatter may declare typed links, for example:
```yaml
relations:
  supersedes: ["[[Old decision]]"]
  caused_by: ["[[Bug 123]]"]
```
These become typed edges. Plain body links are untyped `links_to` edges. The set of relation names is open: any key is allowed, and the docs recommend a small standard set.

### 7.5 Memory tools

Memories are ordinary notes with a standard frontmatter, so they work in Obsidian and in a plain folder.

```yaml
---
id: my-api-jwt-refresh  # stable identity; generated from project + title if not supplied
title: JWT refresh strategy
type: decision          # decision | session | bug | note | lesson | source | entity | concept | synthesis (open set)
project: my-api         # required for memory notes
status: active          # active | open | resolved | superseded (open set; default by type)
tags: [auth, jwt]
created: 2026-10-30T14:05:00Z
updated: 2026-10-30T14:05:00Z
outcome: useful         # optional: useful | dead_end | corrected
correction: "..."       # optional, used with outcome: corrected
relations: {}           # optional typed links (§7.4)
---
```

All of the following are designer's calls, made to answer the builder check:

- **Identity.** A memory is identified by its frontmatter `id`.
  - If the caller supplies no `id`, it is derived from `project` plus a slug of `title`. The filename is not the identity, so renaming the file never breaks dedupe.
  - Notes without an `id` that have `project`, `type` and `title` match on that triple.
- **Save memory.**
  - Creates a note from the schema, or updates the existing memory with the same identity. The tool result says which one happened.
  - **By default, an update is additive.** It appends a dated entry under an `## Updates` heading and bumps `updated`. Frontmatter changes (tags, status, relations) are merged; lists are unioned and scalars are overwritten. Keys the caller didn't send are left untouched.
  - Replacing the body of an existing memory requires the version token (§7.3).
  - Related notes passed by the caller become links, and typed relations go into `relations`. The file is placed by the layout rule below.
- **Status and lifecycle.**
  - Defaults by type: `bug` → `open`, `decision` → `active`, everything else (including the wiki types of §7.8) → `active`.
  - A `supersedes` relation marks the target `superseded`. This is applied by save under the write guard, as a frontmatter merge on the target.
  - Session context excludes `resolved` and `superseded` notes unless they are asked for.
- **Search memory.** The §7.4 search, scoped to memory notes and filtered by project, type, status, tags and date. Wiki pages (§7.8) are memory notes too, so they are searchable here; filter by `type` to narrow.
- **Session context.**
  - One call returns a bounded block (default about 2,000 tokens) for a project. In priority order: open bugs, active decisions (most recent first), the current lessons, then hub notes. Wiki pages appear only as hub notes. A wiki is read through its `index.md` (§7.8).
  - This is the "before a task" call. It never writes.
- **Lessons.**
  - Lessons are computed on the fly from `outcome`/`correction` signals, with recent items ranked higher, and are included in the session context.
  - A separate, explicit tool can also materialize them into `memory/<project>/lessons.md`. It writes **only** between generated-block markers (`<!-- obsidian-mcp:lessons:start -->` … `end`), so humans can write above and below the block.
  - Lessons never run as a hidden side effect of save.
  - Modeled on Graphify's `reflect`, but exposed through MCP.

**Layout (designer's call; the maintainer can override).** The default is `memory/<project>/<type>/<YYYY-MM-DD>-<slug>.md`; wiki types drop the date prefix (§7.8). The root folder name is configurable with a flag or env var. Any note anywhere in the vault that has `project` and `type` frontmatter counts as a memory, so humans can file notes wherever they like.

**Links the server writes (user decision, 2026-10-31).** Links the server writes into notes (wikilinks, embeds and markdown links) must never be inside inline code or code blocks: no backticks or fences around them. Obsidian and this server's own index ignore links inside code. Tool descriptions that invite agents to write links must say so.

MCP resources and prompts are optional enhancements (§7.9); the builder decides. Graphify exposes a report, stats and similar views as resources. If our client support is good, the overview and the per-project context can be exposed as resources too.

### 7.6 Viewer seam (no UI now)

The index exposes a stable, documented graph export format (nodes, edges, types, ghosts, project). A later viewer, such as a `graph.html` export with embedded JS, can consume it without touching the resolver.

### 7.7 Existing tools

All 22 current tools are re-evaluated against this design. Each one is kept, renamed, merged or removed, and the migration table records the decision. The builder decides the final tool list, with these limits:
- Fewer, clearer tools beat many overlapping ones, because LLMs pick tools from their descriptions.
- Every description says what the tool returns, its limits, and how to address notes.

### 7.8 LLM wiki support

The vault can hold a wiki maintained by an agent, following the pattern in §1. The pattern has three layers; this is how each maps onto the design.

| Layer | In this design |
|---|---|
| Raw sources | Files in configured read-only folders. Humans curate them, and the server never modifies them. |
| Wiki | Ordinary notes with the wiki types below, written and maintained by the agent with the existing write tools. |
| Schema | The MCP server `instructions` plus a vault `AGENTS.md` template (§7.9). Human and agent co-evolve the vault's copy. |

**Read-only folders (user decision, 2026-11-30).**
- A setting lists vault-relative folders. Configure it with `--readonly-folders` (comma-separated) or the `OBSIDIAN_READONLY_FOLDERS` env var, the same way `--vault` and `OBSIDIAN_VAULT_PATH` work: the flag wins over the env var. The default is empty, so upgrading changes nothing.
- No write tool may create, modify, move into, move out of, or delete anything inside a read-only folder. This covers every tool that writes, including tag rename. It is checked before any filesystem call, in the same place as the containment check.
- A write that targets one is refused with a clear error, as other refusals are: it names the vault-relative folder and the setting, never an absolute path. Example: `"raw/papers/a.pdf" is inside read-only folder "raw". Write outside it, or change --readonly-folders.`
- Where a write is only a side effect, it is reported instead of failing the whole call, using the existing per-file reporting: a move that would need to rewrite a link inside a read-only note lists that note as not updated, in a dry run too. A `supersedes` lifecycle update on a read-only target is reported, not applied.
- Read access is unchanged. Markdown files in a read-only folder are indexed and can be link targets. The server does not read or parse non-markdown sources (PDF, images, and so on).
- *Designer's call:* folder matching ignores case and uses NFC, like link resolution (§7.1), because the common filesystems are case-insensitive. An entry that does not exist yet is accepted, with a warning on stderr. A read-only folder that contains the memory root is a startup error.

**Page types.** The `type` vocabulary (§7.5, an open set) gains four wiki types. All of them require `project`, like any memory note.

| Type | Meaning |
|---|---|
| `source` | Summary of one raw source. It links to its raw file, with the typed relation `derived_from: ["[[raw/<project>/paper.pdf]]"]` and, as good practice, a body link too. |
| `entity` | A person, product, organization or other named thing. |
| `concept` | An idea, term or topic. |
| `synthesis` | Comparisons, overviews, and answers worth keeping that are filed back as pages. |

**Layout and the two special files (designer's calls; the maintainer can override).**
- A wiki is one project. Wiki pages follow the §7.5 layout, `memory/<project>/<type>/<slug>.md` (the root name stays configurable), without the date prefix, because wiki pages are updated in place and linked by name. A topic wiki simply uses the topic as its `project`.
- Raw sources live outside the memory root, by convention in `raw/<project>/`, and that folder is the one listed in the read-only setting.
- `index.md` and `log.md` live at `memory/<project>/index.md` and `memory/<project>/log.md`, so each project has its own and the central vault stays shared. They carry no `type` frontmatter, so they are not memory notes: search memory and session context never return them.
- Basenames repeat across projects (`index`, `log`), so links to them are written path-qualified: `[[memory/<project>/index]]`.
- **`index.md` format.** One `## <Category>` heading per category: `Sources`, `Entities`, `Concepts`, `Synthesis`, and `Other`. Under each one line per page: `- [[Page Name]] - one-line summary`, ideally under 160 characters. The agent adds a line on every ingest and edits the line when a page changes materially, with `edit_section` or `append_to_note`.
- **`log.md` format.** Append-only, oldest first. Each entry starts with `## [YYYY-MM-DD] <operation> | <Title>`, where operation is `ingest`, `query` or `lint` (the date is UTC). Optional bullets under it link the pages touched. The agent only appends, with `append_to_note`. The consistent prefix keeps the log searchable with plain text tools.
- Neither file is maintained by the server. The instructions and the template tell the agent to update them, and a missed update is a known limitation, not a server bug.

**Workflows** (described in the instructions and the template, executed by the agent through tools):
- **Ingest.** Read the raw source (from disk, with the agent's own tools, if it is not markdown). Write a `source` page that links to it. Create or update the affected `entity` and `concept` pages, and add cross-links. Add lines to `index.md` and an entry to `log.md`. One source may touch 10 to 15 pages.
- **Query.** Search first (§7.4), or read `index.md` on a small wiki, then drill into pages and answer with citations. File a lasting answer back as a `synthesis` page and log it. Index-first reading is fine up to roughly 100 sources. After that, use ranked search.
- **Lint.** Run the mechanical checks below, then the semantic ones. Log the pass.
- **Memory.** Save and search memory as in §7.5.

**Lint (user decision, 2026-11-30).** The server provides the mechanical checks. The semantic ones, which are contradictions between pages, claims superseded by newer sources, and data gaps, stay with the agent and are described in the instructions.

| Check | Capability |
|---|---|
| Orphans | The §7.4 orphans list. |
| Concepts mentioned without a page | The §7.4 unresolved-links list (ghost nodes). |
| Stale notes | A paginated list of notes not updated since a given date (`updated` frontmatter, else file modification time). Read-only folders are excluded. Filterable by project, type and folder. |
| Un-ingested sources | A paginated list of files inside read-only folders (any extension) that no note outside read-only folders links to. The index lists files by walking the folder, without reading their content. |

The first two reuse the §7.4 lists, which accept a folder filter so a wiki can be linted on its own; there are no duplicate tools. `index.md` and `log.md` are expected to show up as orphans unless something links them. Every list is paginated, with a default limit and a hard cap, like all outputs (§8). The Overview (§7.4) already gives the orphan and ghost counts. Tool names are left to the builder (§9).

### 7.9 Model and client independence

**Requirement (decided 2026-11-30, applies to the whole of v2).** The server works with any model and any MCP client, not only Claude. Consequences:

- **The shipped template is the vendor-neutral `AGENTS.md`.** Nothing depends on `CLAUDE.md` or on one client's features. A user can point a client-specific file at it.
- **Core workflows work through tools alone.** MCP `instructions`, prompts and resources are enhancements, because not every client shows them.
  - Every tool description is self-sufficient: what it does, what it returns, its limits, how to address notes, and the link rule of §7.5.
  - The conventions are also reachable without `instructions`: through the vault's `AGENTS.md`, readable with `get_note`, and through a read-only tool that returns the same text as the shipped template for a vault that has no `AGENTS.md` yet. The Overview points to whichever applies.
- **Tool schemas stay simple and portable.** Plain JSON Schema, flat parameters where possible, and no reliance on one model's tool-calling quirks. Outputs are bounded and explain themselves (counts, what was truncated, how to get the next page), so weaker models can follow them.
- **Plain imperative language.** The instructions, the template and tool descriptions use short imperative sentences and no model-specific phrasing.
- **Acceptance:** the ingest → query → lint flow is exercised end to end with at least two different MCP clients or models (§8).

## 8. Quality bar

- **Performance** (budgets; measure on a synthetic vault and report the numbers): on 10,000 notes, a cold index build in seconds, and graph query, search, neighbors and session context answered in tens of milliseconds once warm. No operation is O(N²) over the vault.
- **Response size:** every tool has a default limit and a hard cap. No response over about 100 KB by default.
- **Tests:**
  - A link-resolution fixture vault covering §7.1, kept in the repo as testdata.
  - Move/rename round trips.
  - Concurrency conflicts, including **two server processes** on the same vault racing save-dedupe, append and move. The test must use real separate processes, not only goroutines.
  - Index refresh after external edits.
  - Security regressions: all existing tests stay green.
  - Read-only folders: every write tool is refused inside one, and move is refused into and out of one.
  - Frontmatter edits: untouched keys keep their order, comments and formatting, and a no-op update is byte-identical.
  - The LLM wiki flow (ingest → query → lint) runs end to end with at least two different MCP clients or models, and the result is recorded.
  - CI on the three OSes.
- **An independent security review** of anything that touches path handling or writes. This step already caught real bugs in v1.x.

## 9. Left to the builder

- Package structure and the internal data structures of the index.
- The file-change detection mechanism (within the §7.2 constraints).
- The search ranking formula and tokenization, including support for non-English text.
- The final tool names and list, and the migration table.
- Whether `get_link_graph` is paginated, filtered or exported.
- Whether to expose MCP resources and prompts.
- The names of the lint and conventions tools (§7.8, §7.9), the repo location of the `AGENTS.md` template, and the exact wording of the instructions.
- How to break the work into PRs and phases, as long as each phase leaves `develop` releasable.
