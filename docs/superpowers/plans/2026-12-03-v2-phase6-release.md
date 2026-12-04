# v2 Phase 6: v2.0.0 Release — Module Path, Tool Consolidation, Version Check, Docs, Acceptance, Security Review (Implementation Plan)

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Status:** APPROVED 2026-12-03. The maintainer took the recommended option for every question in "Open decisions for the maintainer": Q1 (a), Q2 (a), Q3 (a), Q4 (a), Q5 (a), Q6 (a), Q7 (a). A task that depends on an answer still names it with a **[Qn]** marker.

**Goal:**
- The module path is `github.com/nemesis312/obsidian-mcp/v2`, so `go install github.com/nemesis312/obsidian-mcp/v2/cmd/obsidian-mcp@latest` installs v2 from the tag.
- The tool list is final. Tools that clearly overlap are merged **[Q1]** and renamed **[Q2]**. One table in code is the migration table, and the README, the tests, the template and the acceptance harness all read it.
- There is a version check that only notifies and never updates itself. `get_server_version` (tool 36) and `--check-update` are backed by `internal/update`. That package has a `debug.ReadBuildInfo` fallback, handles the `v` prefix the same way everywhere, and compares versions by semver.
- The items deferred to phase 6 are done or parked, each with a reason: pure-number tags, output-format unification, SR-6 (the phase 2 review's `onDiskName` symlink-loop cost), SR-14 (HFS+ ignorable code points), `#fragment` stripping in addressing, and backslash names.
- Every final tool description passes a §7.9 audit, enforced by tests where it can be.
- The docs are ready to release: README (install line, migration table, how to install the `AGENTS.md` template), INSTALLATION, SECURITY, release notes with a "Breaking changes" section, and a performance report.
- The two-client wiki acceptance run (Claude Code and Codex CLI) is repeated on the final tool names. An independent security review leaves no open Medium or higher finding. v2.0.0 is tagged and `go install …/v2/…@latest` is verified from a clean module cache.

**Architecture:**
- `internal/update` is new and is the only package that imports `net/http`. A test enforces that.
  - It holds a pure version resolver: ldflags first, then `debug.ReadBuildInfo`, then the `v` prefix and a semver compare.
  - It holds a small fetcher for the GitHub "latest release" endpoint: fixed URL, bounded body, short timeout, in-process cache.
- `cmd/obsidian-mcp` resolves the version once and passes it to `server.NewMCPServer`, `--version`, `--check-update` and the tools package.
- `internal/tools/migration.go` is new. It holds the old-to-new table, the one source of truth for removed and renamed names.
- Tools are removed by deleting their `register…` functions and giving their unique behavior to the tool that absorbs them. `get_neighbors` gets a keyset depth-1 path, and `list_vault_files` gets a `tag` filter.
- Release engineering stays on goreleaser and the existing two workflows. Small additions: `-trimpath`, a reproducible `mod_timestamp`, release notes from a file, and a verification workflow that runs after publishing.

**Tech Stack:** Go 1.26.1, `mark3labs/mcp-go` v1.6.0, `gopkg.in/yaml.v3`, `golang.org/x/text`, `golang.org/x/sys`, goreleaser v2. No new module dependency. The semver compare is written by hand *(planner's call: about 80 lines with a spec-derived table, which avoids adding `golang.org/x/mod`)*. No CGO.

**Spec:** `docs/superpowers/specs/2026-10-30-memory-graph-design.md` §6 (module path, breaking changes), §7.7 (existing tools), §7.9 (model and client independence), §8 (quality bar). Roadmap: `docs/superpowers/plans/2026-10-30-v2-roadmap.md`, row 6 and "Phase 6 addition: notify-only version check". Previous phase: `docs/superpowers/plans/2026-12-01-v2-phase5-memory-wiki.md` (merged, PR #16).

Markers:
- **[Qn]** points to a question in "Open decisions for the maintainer". The plan follows the recommended option.
- `*(planner's call)*` marks a minor choice settled here.

## State of the code this plan builds on (checked 2026-12-03 on `develop` at `79a8cd9`)

- `go.mod` declares `module github.com/nemesis312/obsidian-mcp`. 177 tracked files mention the path: every Go import plus `README.md:30`, `INSTALLATION.md:41`, `CONTRIBUTING.md`, `CODE_OF_CONDUCT.md`, `.github/ISSUE_TEMPLATE/config.yml` and the plans and specs. The non-Go files mostly hold repository URLs, which do not change. Only the `go install` lines change. There are no `replace` or `exclude` directives (`go install pkg@version` refuses a module that has them).
- Version: `cmd/obsidian-mcp/main.go:18-22` holds `version = "dev"`, `commit = "none"`, `date = "unknown"`, set by ldflags.
  - goreleaser sets `-X main.version={{.Version}}`, which has no `v` (`2.0.0`).
  - The Makefile uses `git describe --tags --always --dirty`, which includes it (`v2.0.0-3-gabc1234-dirty`).
  - A `go install` build gets neither and reports `dev`.
  - `-X main.…` targets the package named `main` whatever the module path, so the ldflags need no edit for `/v2`.
  - The same `version` is passed to `server.NewMCPServer` (`main.go:157`).
- Tags: `v1.0.0` (on `master`, the GitHub "Latest" release, with 20 tools) and `v1.1.0-alpha.1` (on `develop`, a pre-release, under the v1 module path). `master` is 169 commits behind `develop`. `CONTRIBUTING.md:28` says the maintainer merges `develop` into `master` for releases. `release.yml` publishes on any `v*.*.*` tag, and goreleaser has `prerelease: auto`.
- `.goreleaser.yml`:
  - its `before.hooks` run `go mod tidy`, which mutates the tree during a release, and `go test ./...`;
  - builds have no `-trimpath`, so build paths are embedded in the binaries;
  - archives ship `README.md` and `LICENSE` only.
- Tools: 35, registered through `newReadTool` / `newWriteTool` (`internal/tools/schema.go:316,344`) and `register(...)` / `RegisterAll` (`internal/tools/register.go`).
  - `sweep_test.go:84` has `minSweptTools = 35`, a minimum and not an exact count.
  - `readme_test.go` checks `**N MCP Tools**`, that every backticked tool name in the README is registered (`TestReadmeToolNamesAreRegistered`, line 194), and the flags (`TestReadmeFlagsAreDocumented`, line 243).
  - `security_doc_test.go` checks that SECURITY.md lists every write tool.
  - `guide_tools_test.go` checks the vendor-neutral word list and that every tool named in the template is registered.
- Annotations: `readOnly()` and `writes()` (`internal/tools/respond.go:294-314`) always set `OpenWorldHint: false`.
- The acceptance harness: phase 5 said "the harness takes the tool names from one table". That is only partly true.
  - `scripts/wiki-acceptance/check/check_test.go:155-253` (the scripted agent) and `internal/tools/wiki_flow_test.go` hard-code their call sequences.
  - `scripts/wiki-acceptance/clients.md` says "The server registers 35 tools".
  - None of the tools this plan removes appears in the scripted flow. The renamed `patch_note` does not either.
- Overlaps found in the code:
  - `search_vault` (`read_tools.go:429`) runs the same engine as `search_notes` with `All: true, NoSnippets: true`. `search_notes` already has `match=all` (`agent_tools.go:79-84`).
  - `get_neighbors` at depth 1 overlaps `get_backlinks` and `get_outgoing_links` (phase 4 plan, line 125). It drops each link's `kind` (wikilink, embed or markdown) and `ambiguous`. Its 10,000-node visit cap (`internal/index/traverse.go:20,298`) makes a hub with more than 10,000 backlinks impossible to page completely, where `get_backlinks` pages to the end by keyset.
  - `get_notes_by_tag` (`tag_tools.go:184`) is a path-sorted, keyset-paged list with tag-children semantics. `list_vault_files` (`read_tools.go:128-150`) already pages `ListNotesPage(f, …)` with an `index.Filter`, whose `hasTag` (`internal/index/filter.go:334`) has the same children rule.
- Output formats that differ:
  - `search_notes`, `search_memory` and `get_neighbors` report `returned` (`agent_tools.go:60`, `agent_graph_tools.go:248`). The other 15 list tools report `count`.
  - `get_notes_by_tag` names its path list `notes` and its plain-words notes `messages`.
  - `get_frontmatter` returns a bare map that cannot carry `notes`.
  - `get_note`, `get_frontmatter` and `get_note_metadata` prefix errors with `failed to …: ` (`read_tools.go:313,563,624-634`). Every other tool passes the error through.
- Deferred items, as they are today:
  - Pure-number tags: `isTagRune` and `isTagName` (`internal/markdown/tags.go:158,201`) and `tagToken` (`internal/markdown/rename.go:19`) accept `#123`. Obsidian does not treat it as a tag. `ParseInlineTags` and `ParseAllTags` (`tags.go:15-60`) have no non-test caller.
  - SR-6 (phase 2 review): `onDiskName` (`internal/vault/address.go:155-185`) reads every entry of each folder on the path, for every addressed call. A symlink `a -> .` makes `a/a/…/a/x.md` valid, and `EvalSymlinks` allows up to 255 link hops. So one call can list the largest folder 255 times. (PR #10 uses the label "SR-6" for a different, already-fixed move finding. This plan means the phase 2 one.)
  - SR-14: `hasProtectedSegment` (`internal/vault/security.go:148`) compares with `EqualFold` and trailing-dot trimming. HFS+ ignores U+200C–U+200F, U+202A–U+202E, U+206A–U+206F and U+FEFF in names, so `.obs<U+200C>idian` opens `.obsidian` on an HFS+ volume.
  - `#fragment` and backslash names: `relArg` (`address.go:53-83`) turns `\` into `/`, so a note whose name contains `\` cannot be addressed. A `path` like `Note#Heading` is "not found".
  - Unbounded whole-note reads (phase 4, parked): done in phase 5. `MaxNoteBytes = 64 MiB` is enforced by `readNoteBounded` (`internal/vault/io.go:226-242,434`) and by the move planner (`move.go:372,446`).
  - `markdown.Headings` quadratic scan: still called by `FindSection` (`internal/markdown/sections.go:275`), so by `edit_section`.

## Global Constraints

- `CGO_ENABLED=0`, one static binary. Markdown stays the only source of truth.
- The server opens **no network connection unless a caller asks for one.** The only one there is: `get_server_version` with `check_latest=true`, or the `--check-update` flag. A test fails when any package other than `internal/update` imports `net`, `net/http` or `net/url`. Tests never reach the network: the tools package installs a failing transport in `TestMain`.
- Read tools are lenient and write tools are strict, as before. Every response stays under `HardCapBytes` (102,400 bytes on the wire). Every list has a default and a hard cap, and pages with opaque cursors.
- No absolute path in any output, error, release artifact or committed file.
  - Binaries are built with `-trimpath`.
  - Acceptance transcripts are not committed. Only the checker output and the filled result sheet go into the PR, with paths replaced by `<work>`.
  - No personal data, local paths or private workflow files go into committed files. This is a public repo.
- Descriptions are self-sufficient and vendor-neutral (§7.9). The phase 5 tests still apply. Schemas stay flat.
- The migration table in code (`internal/tools/migration.go`) is the single source of truth for removed and renamed names. The README table, the "no stale name" tests and the release notes come from it.
- Tests pass on Linux, macOS and Windows with the phase 5 portability rules: no Windows-illegal fixture names; case tests in one folder; symlink tests skip where symlinks cannot be made; paths compared with `/`.
- The independent security review (Task 21) is mandatory before the release tag. This phase touches path handling (SR-6, SR-14, fragments) and adds network egress.

## Review Focus

1. **Network egress.**
   - It happens only when asked.
   - It goes to one fixed host over HTTPS.
   - Redirects stay on that host.
   - The body is bounded and the call times out.
   - Only validated fields reach the model: a semver tag and a URL with a fixed prefix. Never the release body or name, which could carry prompt injection.
   - No vault data, path, OS or user name is sent.
   - Rate limits are absorbed by a cache.
   - No goroutine outlives a call (`TestToolsStartNoGoroutines`).
   - Tasks 3 and 5.
2. **Consolidated tools keep every guard.** The tools that absorb others (`get_neighbors`, `list_vault_files`, `search_notes`) keep addressing, protected-folder, read-only and cap behavior. A removed name is unregistered and named nowhere except the migration table. Tasks 6 to 10.
3. **Depth-1 keyset paging** in `get_neighbors`: complete for a 20,000-backlink hub, resistant to cursor tampering, bounded work per page. Task 8.
4. **Path-handling fixes cannot open a bypass.** SR-6's bound falls back to the given spelling and never to a broader match. SR-14's folding is used only to refuse. Fragment stripping happens only in name lookup, after an exact path misses, and the stripped name goes through the same validation. Tasks 13 to 15.
5. **Supply chain.**
   - The module has no `replace` directive.
   - The release workflow has least-privilege `permissions`.
   - The goreleaser `before` hooks do not mutate the tree.
   - Binaries carry no build paths.
   - Checksums are published.
   - Task 17.
6. **Docs say what the code does**: the outbound request, the supported versions, the migration table. Task 19.

---

## Decisions that bind several tasks

### Current tools (35) and the final list

The current tools, read from the code:

| # | Tool | Registered at | Kind | Purpose |
|---|---|---|---|---|
| 1 | `list_vault_files` | `read_tools.go:130` | read | List `.md` notes by path, `folder`, keyset paging |
| 2 | `get_note` | `read_tools.go:292` | read | Read a note (bounded, `offset`/`max_bytes`) with its version |
| 3 | `search_vault` | `read_tools.go:429` | read | AND search, paths only (v1 legacy) |
| 4 | `get_frontmatter` | `read_tools.go:553` | read | Frontmatter as JSON, up to 90,000 bytes |
| 5 | `get_note_metadata` | `read_tools.go:610` | read | Version, frontmatter and up to 50 outgoing links and backlinks |
| 6 | `create_note` | `write_tools.go:183` | write | Create, never overwrite |
| 7 | `append_to_note` | `write_tools.go:210` | write | Append at the end |
| 8 | `patch_note` | `write_tools.go:231` | write (destructive) | Replace the whole note; needs `expected_version` |
| 9 | `update_frontmatter` | `write_tools.go:251` | write | Surgical key merge |
| 10 | `delete_note` | `write_tools.go:282` | write (destructive) | Delete; needs `expected_version` |
| 11 | `edit_section` | `write_tools.go:304` | write | Replace, append or prepend under a heading |
| 12 | `move_note` | `write_tools.go:497` | write | Move or rename, rewriting links |
| 13 | `get_backlinks` | `graph_tools.go:252` | read | Link rows into a note (`kind`, `ambiguous`, `relation`) |
| 14 | `get_outgoing_links` | `graph_tools.go:336` | read | Link rows out of a note, in source order |
| 15 | `get_orphaned_notes` | `graph_tools.go:414` | read | Orphans, `folder`, lint list |
| 16 | `get_linked_mentions` | `graph_tools.go:508` | read | Unlinked whole-word mentions |
| 17 | `get_link_graph` | `graph_tools.go:677` | read | Paged graph export `obsidian-mcp-graph/1` (viewer seam §7.6) |
| 18 | `list_unresolved_links` | `graph_tools.go:865` | read | Ghost targets, `folder`, lint list |
| 19 | `list_all_tags` | `tag_tools.go:117` | read | Tags with counts |
| 20 | `get_notes_by_tag` | `tag_tools.go:184` | read | Notes holding a tag (and its children), by path |
| 21 | `rename_tag` | `tag_tools.go:274` | write | Rename a tag vault-wide |
| 22 | `list_canvases` | `tag_tools.go:387` | read | `.canvas` paths |
| 23 | `get_canvas` | `tag_tools.go:511` | read | Canvas nodes, paged |
| 24 | `search_notes` | `agent_tools.go:89` | read | Ranked search, snippets, filters |
| 25 | `get_vault_overview` | `agent_tools.go:308` | read | Counts, hubs, tags, projects, conventions |
| 26 | `query_graph` | `agent_graph_tools.go:82` | read | Search-seeded BFS within a token budget |
| 27 | `get_neighbors` | `agent_graph_tools.go:327` | read | Notes around a note, depth 1 to 3 |
| 28 | `find_path` | `agent_graph_tools.go:512` | read | Shortest link chain |
| 29 | `save_memory` | `memory_tools.go:51` | write (destructive) | Create or update a memory by identity |
| 30 | `search_memory` | `memory_tools.go:151` | read | `search_notes` scoped to memories |
| 31 | `get_session_context` | `memory_tools.go:185` | read | Budgeted project context |
| 32 | `materialize_lessons` | `memory_tools.go:273` | write | Marker-bounded `lessons.md` |
| 33 | `list_stale_notes` | `wiki_tools.go:72` | read | Lint list by age |
| 34 | `list_uningested_sources` | `wiki_tools.go:164` | read | Lint list of read-only files no note links |
| 35 | `get_agent_guide` | `guide_tools.go:30` | read | The built-in `AGENTS.md` text |

v1.0.0 shipped 20 of these. Phase 3 added `edit_section` and `move_note` (the "22 current tools" of spec §7.7). Phases 4 and 5 added 13 more.

**Consolidation [Q1], rename [Q2]:**

| Change | Clear or judgment | Why |
|---|---|---|
| `search_vault` → `search_notes` with `match=all` | **Clear.** Phase 4 Q1 already decided "phase 6 merges them". | Same engine and same matching. `search_notes` is a superset: snippets, filters, `match`. |
| `get_backlinks` and `get_outgoing_links` → `get_neighbors` with `depth=1` | **Judgment.** Phase 4 named this merge, but `get_neighbors` must first gain what it lacks. | One tool for "notes around a note". `get_neighbors` gains, on depth-1 items, `link_kinds` (wikilink, embed, markdown) and `ambiguous`, plus a keyset depth-1 path with no visit cap, so nothing is lost. |
| `get_notes_by_tag` → `list_vault_files` with `tag` | **Judgment.** | Same keyset-by-path list. The filter machinery already has the tag-children rule. One "list notes" tool with two filters is clearer than two. |
| `patch_note` renamed `replace_note` | **Judgment [Q2].** A rename, not a merge. | "patch" suggests a partial edit, but the tool replaces the whole note. The vault method is `ReplaceNote`, and every error and description already says "whole-note replace". §7.9: a name that tells weaker models the truth. |
| Kept separate: `get_frontmatter` and `get_note_metadata` | Judgment (keep) | `get_frontmatter` is the only bounded way to read a large frontmatter. Merging needs a mode flag, which is worse for weak models. |
| Kept separate: `search_memory` and `search_notes` | Decided in phase 5 (Q12) | The memory scope is part of the cursor fingerprint. The template and the instructions teach `search_memory`. |
| Kept separate: `list_canvases` and `list_vault_files` | Judgment (keep) | Different file kind and a different follow-up tool (`get_canvas`). Low value, nonzero churn. |
| Kept: `get_orphaned_notes` (not renamed `list_orphaned_notes`) **[Q2]** | Judgment (keep) | The template uses it twice. A pure rename only makes churn. |
| Kept: `get_link_graph`, `get_linked_mentions`, `query_graph`, `find_path`, `list_unresolved_links` | Clear (keep) | Each has a distinct purpose. `get_link_graph` is the §7.6 viewer seam. |

**Count:** 35 + `get_server_version` = 36, minus 4 removed = **32 tools** (22 read, 10 write). `sweep_test.go` changes from a minimum to an exact count (`wantTools = 32`), so a tool cannot be added or lost silently. There are no deprecated aliases **[Q3]**.

**Final list (32):**
- Notes: `list_vault_files` (+`tag`), `get_note`, `get_frontmatter`, `get_note_metadata`.
- Write: `create_note`, `append_to_note`, `replace_note`, `update_frontmatter`, `delete_note`, `edit_section`, `move_note`.
- Search: `search_notes`, `search_memory`.
- Graph: `get_neighbors`, `find_path`, `query_graph`, `get_link_graph`, `get_linked_mentions`, `get_vault_overview`.
- Lint lists: `get_orphaned_notes`, `list_unresolved_links`, `list_stale_notes`, `list_uningested_sources`.
- Tags: `list_all_tags`, `rename_tag`.
- Canvas: `list_canvases`, `get_canvas`.
- Memory: `save_memory`, `get_session_context`, `materialize_lessons`.
- Server: `get_agent_guide`, `get_server_version`.

### Migration table (the content of `internal/tools/migration.go`)

| Old tool and parameters | New tool and parameters | Result changes |
|---|---|---|
| `search_vault(query, limit, cursor)` | `search_notes(query, match="all", limit, cursor)` | matches: [path] becomes results: [{path, title, score, snippet, ...}]. The limit default and cap change from 50 / 200 to 10 / 50. For paths only, read results[].path. |
| `get_backlinks(path, limit, cursor)` | `get_neighbors(path, direction="in", depth=1, limit, cursor)` | Rows {from, kind, ambiguous, relation} become {path, kind (note, attachment or unresolved), depth, via, relations, forward, link_kinds, ambiguous}: one row per linking note, not one per relation, and relations lists at most 10 names (relations_truncated says more exist; get_link_graph lists all). Sorted by path. get_neighbors also takes a relation filter, which get_backlinks did not. The limit default and cap change from 100 / 500 to 50 / 200. count and total keep their names. The addressed note's path_too_long is gone. |
| `get_outgoing_links(path, limit, cursor)` | `get_neighbors(path, direction="out", depth=1, limit, cursor)` | to becomes path. to_kind: ghost becomes kind: unresolved (with example). One row per linked note, not one per relation: relations lists at most 10 names (relations_truncated says more exist; get_link_graph lists all). Sorted by path, not source order. Self-links are no longer listed. get_neighbors also takes a relation filter, which get_outgoing_links did not. The limit default and cap change from 100 / 500 to 50 / 200. count and total keep their names. The addressed note's path_too_long is gone. |
| `get_notes_by_tag(tag, limit, cursor)` | `list_vault_files(tags=[tag], limit, cursor)`, optionally with `folder` | notes (paths) becomes files, and messages becomes notes. The tag echo is gone. The limit default and cap change from 100 / 500 to 200 / 1,000. |
| `patch_note(path, content, expected_version)` | `replace_note(path, content, expected_version)` | Unchanged. |

Every other tool keeps its name. The README migration table also lists all 31 kept tools as "kept", with the phase that last changed their output, so a v1.0.0 user sees every one of the 20 v1 tools accounted for.

### Version check design

```go
package update // the only package that imports net/http

type Info struct {
    Version, Commit, Date, GoVersion string
    Source string // "ldflags", "buildinfo" or "none"
}
// Resolve prefers ldflags (a version other than "dev"); else BuildInfo.Main.Version
// when it is not "" or "(devel)", with vcs.revision and vcs.time from Settings;
// else "dev". The version is returned canonical (see Canonical).
func Resolve(ldVersion, ldCommit, ldDate string, read func() (*debug.BuildInfo, bool)) Info
// Canonical: "2.0.0" -> "v2.0.0"; "v2.0.0" unchanged; git describe
// "v2.0.0-3-gabc1234-dirty" -> "v2.0.0+3.gabc1234.dirty" (build metadata, so it
// compares equal to v2.0.0); Go pseudo-versions unchanged; "dev" -> "dev", ok=false.
func Canonical(v string) (string, bool)
func Compare(a, b string) (int, error)  // SemVer 2.0.0 precedence; build metadata ignored
type Latest struct{ Version, URL string; Published time.Time }
type Checker struct{ /* client, url, userAgent, cache */ }
func NewChecker() *Checker              // https://api.github.com/repos/nemesis312/obsidian-mcp/releases/latest
func (c *Checker) Latest(ctx context.Context) (Latest, error)
type Report struct {
    Current Info; Latest string /* "v2.0.1" or "unknown" */
    UpdateAvailable *bool; ReleaseURL, Reason string
}
func Check(ctx context.Context, cur Info, c *Checker) Report
```

- Request: one `GET`, with `Accept: application/vnd.github+json`, `X-GitHub-Api-Version: 2022-11-28` and `User-Agent: obsidian-mcp` (generic: no version, OS or user). No cookies and no auth. It uses `http.ProxyFromEnvironment`, TLS 1.2 or later, a 3 s timeout for the tool and 5 s for the CLI.
- Redirects: at most 3, `https` only, host `api.github.com` only.
- Response: the body is read through `io.LimitReader(…, 256 KiB)` and decoded into `{tag_name, html_url, published_at, draft, prerelease}` only.
  - `tag_name` must be canonical semver and at most 64 bytes.
  - `html_url` must start with `https://github.com/nemesis312/obsidian-mcp/releases/`. Otherwise it is dropped and the README releases URL is used.
  - Any non-200 status (403 rate limit, 404 no release), a timeout, or a bad body gives `latest: "unknown"` with a short `reason` that names no host internals.
- Cache: in-process, under a mutex. A success is kept 1 h and a failure 5 min, so a model that loops does not hit the 60-requests-per-hour unauthenticated limit *(planner's call)*.
- An off switch **[Q5]**: when `OBSIDIAN_MCP_NO_UPDATE_CHECK=1` is set, the tool reports `latest: "unknown"` with `reason: "update check disabled by OBSIDIAN_MCP_NO_UPDATE_CHECK"` and makes no request. The CLI flag ignores it, because a person asked explicitly.
- `--check-update` prints two lines to stdout and exits 0, whether the version is up to date, older, or unknown. A usage error exits 1, like every other flag error (changed from 2 after the Task 2–5 review: one exit code for all usage errors):
  ```
  obsidian-mcp v2.0.0 (commit abc1234, built 2026-12-10T00:00:00Z)
  latest release: v2.0.1, update available: https://github.com/nemesis312/obsidian-mcp/releases/tag/v2.0.1
  ```

### Breaking changes to record (phase 6)

1. The module path is `github.com/nemesis312/obsidian-mcp/v2`. `go install` lines change. Importing internal packages was never supported.
2. `search_vault`, `get_backlinks`, `get_outgoing_links` and `get_notes_by_tag` are removed (see the migration table) **[Q1]**. `patch_note` is renamed `replace_note` **[Q2]**. There are no aliases **[Q3]**.
3. Output unification **[Q4]**:
   - `search_notes`, `search_memory` and `get_neighbors` report `count` (not `returned`);
   - `get_frontmatter` returns `{path, frontmatter, notes}` (not a bare map);
   - `get_note`, `get_frontmatter` and `get_note_metadata` errors lose their `failed to …: ` prefix.
4. Pure-number tags (`#123`, `#2024`) are no longer tags, as in Obsidian. `list_all_tags`, `rename_tag` and the tag filter all follow this.
5. Versions are always `v`-prefixed: `--version` prints `obsidian-mcp v2.0.0 …`, and the MCP `initialize` `serverInfo.version` is `v2.0.0`.
6. Additions: `get_server_version`, `--check-update`, `OBSIDIAN_MCP_NO_UPDATE_CHECK` **[Q5]**, the `get_neighbors` depth-1 fields `link_kinds` and `ambiguous`, the `list_vault_files` `tag` filter, and `path` values with a `#heading` or `#^block` fragment that address the note.

The release notes (Task 19) put these together with the phase 1 to 5 lists: README "Breaking changes in phase 4" and "in phase 5", and the PR #7, #9 and #10 descriptions for phases 1 to 3.

---

## File Structure

| File | Responsibility |
|---|---|
| `go.mod`, every `*.go` import, `README.md`, `INSTALLATION.md`, `CONTRIBUTING.md` (modify) | Module path `/v2` |
| `internal/update/version.go`, `semver.go`, `latest.go` (new, with tests) | Resolve, Canonical, Compare, Checker, Check |
| `internal/modcheck_test.go` or `cmd/obsidian-mcp/imports_test.go` (new) | Old import path absent; only `internal/update` imports `net/*` |
| `cmd/obsidian-mcp/main.go`, `main_test.go` (modify) | `--check-update`, resolved version everywhere |
| `internal/tools/server_tools.go` (new), `respond.go`, `schema.go` (modify) | `get_server_version`; `openWorld()` annotation; `tools.SetBuildInfo` |
| `internal/tools/migration.go`, `migration_test.go` (new) | The migration table and the stale-name tests |
| `internal/tools/read_tools.go`, `graph_tools.go`, `tag_tools.go`, `agent_graph_tools.go`, `agent_tools.go`, `write_tools.go` (modify) | Removals, absorbed behavior, rename, unification |
| `internal/index/traverse.go` (modify) | Keyset depth-1 neighbors with link kinds and ambiguity |
| `internal/markdown/tags.go`, `rename.go` (modify) | Pure-number tags; remove dead `ParseInlineTags` and `ParseAllTags` |
| `internal/vault/address.go`, `security.go`, `readonly.go`, `io.go`, `version.go`, `memory_save.go` (modify) | SR-6, SR-14, fragments, renamed tool names in messages |
| `internal/guide/agents_template.md`, `instructions.go` (modify) | Final names |
| `internal/tools/description_audit_test.go` (new) | §7.9 audit gates |
| `.goreleaser.yml`, `Makefile`, `.github/workflows/release.yml`, `ci.yml` (modify); `.github/workflows/verify-release.yml` (new) | Release engineering |
| `docs/releases/v2.0.0.md`, `docs/performance.md` (new); `README.md`, `INSTALLATION.md`, `SECURITY.md` (modify) | Release docs |
| `scripts/wiki-acceptance/clients.md`, `result-template.md` (modify) | Final names and count |

---

### Task 1: Module path `/v2`

**Layer:** release. **Points:** 2. **Depends on:** none. Runs first and alone, because it touches every Go file.

**Files:**
- Modify: `go.mod` (`module github.com/nemesis312/obsidian-mcp/v2`); every `.go` file importing `github.com/nemesis312/obsidian-mcp/…` (a mechanical rewrite with `gofmt -r` or `sed`, then `goimports`); `README.md:30`; `INSTALLATION.md:41`; `CONTRIBUTING.md` (only where it shows a module path).
- Create: `internal/modpath_test.go` *(planner's call: a package-less location is not possible, so use `cmd/obsidian-mcp/modpath_test.go`)*

- [ ] **Step 1: Write the failing tests** in `cmd/obsidian-mcp/modpath_test.go`:
  - `TestModulePathIsV2`: reads `../../go.mod` and checks the module line equals `github.com/nemesis312/obsidian-mcp/v2`, with no `replace` or `exclude` directive.
  - `TestNoV1ImportPath`: walks the repo's `.go` files, skipping `.git` and `testdata`, parses their imports with `go/parser` (imports only), and fails on any import that starts with `github.com/nemesis312/obsidian-mcp/` but not with `…/v2/`.
  - `TestInstallLinesUseV2`: every `go install github.com/nemesis312/obsidian-mcp` line in `README.md` and `INSTALLATION.md` contains `/v2/cmd/obsidian-mcp@`.
- [ ] **Step 2:** `go test ./cmd/obsidian-mcp -run 'ModulePath|V1Import|InstallLines'`. Expected: FAIL.
- [ ] **Step 3:** Rewrite. Do not edit `docs/superpowers/**`: those are historical records.
- [ ] **Step 4:** `go build ./...`, `go test -race ./...`, `go vet ./...`, `GOOS=windows go vet ./...`, `gofmt -l .` (empty), `go mod tidy -diff` (empty). `goreleaser check`. `goreleaser build --snapshot --clean --single-target`, then the built binary's `--version` prints the snapshot version. This proves `-X main.version` still lands.
- [ ] **Step 5:** Commit: `feat!: module path github.com/nemesis312/obsidian-mcp/v2`

**Acceptance:** the three tests pass. No `.go` file references the v1 path. The snapshot binary reports its version.

---

### Task 2: `internal/update`: version resolution, `v` prefix, semver compare (pure)

**Layer:** release. **Points:** 3. **Depends on:** 1.

**Files:**
- Create: `internal/update/version.go`, `semver.go`, `version_test.go`, `semver_test.go`

**Interfaces:** `Info`, `Resolve`, `Canonical`, `Compare` as in "Version check design".

- [ ] **Step 1: Write the failing tests.**
  - `TestResolveLdflagsWin`: ldflags `2.0.0` gives `v2.0.0`, source `ldflags`, even when BuildInfo says something else.
  - `TestResolveBuildInfoFallback`: ldflags `dev` with a fake `BuildInfo{Main.Version: "v2.0.0", Settings: vcs.revision, vcs.time, vcs.modified}` gives `v2.0.0`, the commit cut to 12 characters, and the RFC 3339 date. `(devel)` and `""` give `dev` with source `none`. A nil `read` is safe.
  - `TestCanonical`: `2.0.0`, `v2.0.0`, `v2.0.0-rc.1`, `2.0.0-rc.1`, describe forms (`v2.0.0-3-gabc1234`, `…-dirty`, `--always` hash-only `abc1234`), Go pseudo-versions (`v2.0.1-0.20261203120000-abcdef123456`, with `+dirty`), and garbage (`latest`, empty, 1 KB). The ok flag is true only for semver results.
  - `TestCompare`: the full precedence list from semver.org §11 (`1.0.0-alpha < 1.0.0-alpha.1 < 1.0.0-alpha.beta < 1.0.0-beta < 1.0.0-beta.2 < 1.0.0-beta.11 < 1.0.0-rc.1 < 1.0.0`); build metadata ignored; a numeric identifier with a leading zero refused; the describe form equal to its base; a pseudo-version below the next patch and above the previous release; mixed `v` and no `v`.
  - `FuzzCompare`: antisymmetry and transitivity over generated triples; never panics.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement. No `net` import in these files.
- [ ] **Step 4:** `go test -race ./internal/update`; run the fuzz target for 30 s and commit the seed corpus.
- [ ] **Step 5:** Commit: `feat(update): resolve the build version, canonical v prefix and semver compare`

**Acceptance:** a `go install` build reports its module version, never `dev`. Every input form compares correctly.

---

### Task 3: `internal/update`: latest-release check

**Layer:** release, security. **Points:** 3. **Depends on:** 2.

**Files:**
- Create: `internal/update/latest.go`, `latest_test.go`, `cmd/obsidian-mcp/netimports_test.go`

**Interfaces:** `Latest`, `Checker`, `NewChecker`, `(*Checker).Latest`, `Check`, `Report`. A test-only `newCheckerFor(url string, rt http.RoundTripper)` sits in `export_test.go`.

- [ ] **Step 1: Write the failing tests** with `httptest.NewTLSServer`:
  - `TestLatestHappyPath`: checks the headers sent (UA is exactly `obsidian-mcp`, no `Authorization`, no `Cookie`) and parses `tag_name` and `html_url`.
  - `TestLatestRejectsBadFields`: `tag_name` that is not semver, 10 KB long, or has control or bidi characters; `html_url` on another host or `http:`. Each gives `unknown` or the fallback URL.
  - `TestLatestBodyCap`: a 10 MB body is cut at 256 KiB and reported as an error, with memory bounded.
  - `TestLatestTimeout`: a hung server gives `unknown` within the timeout plus 500 ms, and honors `ctx` cancellation.
  - `TestLatestStatusCodes`: 403 with `X-RateLimit-Remaining: 0`, 404, 500, 301 to another host (refused), 302 to the same host (followed).
  - `TestLatestCache`: two calls make one request. A failure is retried only after 5 min (a fake clock).
  - `TestCheckReport`: current `dev` gives `UpdateAvailable == nil` and a reason; older gives true; equal or newer gives false; the describe form equals its base.
  - `TestCheckerConcurrent`: 50 goroutines with `-race` make one request.
  - `TestOnlyUpdateImportsNet` (in `cmd/obsidian-mcp`): parses every non-test `.go` file of the module. Any package other than `internal/update` that imports `net`, `net/http`, `net/url` or `net/netip` fails the test.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement. Build an `http.Client` with its own `Transport`; never use `http.DefaultClient`.
- [ ] **Step 4:** `go test -race ./internal/update ./cmd/obsidian-mcp`.
- [ ] **Step 5:** Commit: `feat(update): notify-only latest-release check with bounds and cache`

**Acceptance:** every failure mode gives `latest: "unknown"` with a reason, never a crash and never an unvalidated string. Exactly one package can open a connection.

---

### Task 4: `--check-update` and the resolved version in `main`

**Layer:** release. **Points:** 2. **Depends on:** 3.

**Files:**
- Modify: `cmd/obsidian-mcp/main.go`, `main_test.go`

**Behavior:**
- `parseConfig` gains `CheckUpdate bool`. Like `--version`, it returns before any other setting is read (`main.go:66-68`), so it never needs a vault.
- `main` computes `info := update.Resolve(version, commit, date, debug.ReadBuildInfo)` once. It uses it for `--version` (`obsidian-mcp v2.0.0 (commit …, built …)`), for `server.NewMCPServer("obsidian-mcp", info.Version, …)` and for `tools.SetBuildInfo(info)` (Task 5).
- `--check-update` runs `update.Check` with a 5 s context and prints the two lines to stdout.

- [ ] **Step 1: Write the failing tests.**
  - `TestParseConfigCheckUpdate`: it ignores bad `--readonly-folders` and works without a vault.
  - `TestVersionLineCanonical`: through a `versionLine(info)` helper.
  - `TestCheckUpdateOutput`: a `checkUpdate(w io.Writer, info, checker)` helper with a fake checker covers up to date, update available, unknown and dev.
  - `TestServerInfoVersion`: an in-process `initialize` reports the canonical version.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** `go test -race ./cmd/obsidian-mcp`. Run `go build`, then `--version` and `--check-update` by hand. Record their output in the PR, with the commit only and no paths.
- [ ] **Step 5:** Commit: `feat: --check-update and a canonical version everywhere`

**Acceptance:** the flag works offline (prints `unknown`) and without a vault. `--version` and `serverInfo.version` agree.

---

### Task 5: `get_server_version` tool

**Layer:** tools. **Points:** 2. **Depends on:** 4.

**Files:**
- Create: `internal/tools/server_tools.go`, `server_tools_test.go`
- Modify: `internal/tools/schema.go` (an `openWorld()` modifier on `toolDef`), `respond.go` (`readOnly` takes the open-world flag), `export_test.go` or a new `main_test.go` in tools (`TestMain` installs a failing checker), `sweep_test.go`

**Interface:**
- `get_server_version(check_latest: bool = false)` is read-only, idempotent, and `OpenWorldHint: true`.
- Result: `{name, version, commit, date, go_version, latest_checked, latest, update_available (omitted when unknown), release_url, how_to_update, notes}`.
- `how_to_update` is a fixed sentence: download from the releases page, or `go install github.com/nemesis312/obsidian-mcp/v2/cmd/obsidian-mcp@latest`.
- Description (§7.9): what it returns. That `check_latest=true` makes one HTTPS request to the GitHub Releases API, sends no vault data and changes nothing. That it should be used only when the user asks about updates or a bug may be fixed in a newer version. That offline gives `latest: "unknown"`. That the server never updates itself.

- [ ] **Step 1: Write the failing tests.**
  - `TestGetServerVersionNoNetworkByDefault`: a counting fake checker sees zero calls.
  - `TestGetServerVersionCheckLatest`: newer, equal, unknown, and disabled by env **[Q5]**.
  - `TestGetServerVersionAnnotations`: read-only and open-world.
  - `TestNoTestReachesNetwork`: the `TestMain` transport fails any request, and the full suite passes with it.
  - Sweep: hostile `check_latest` values (`"yes"`, `1`, `null`, an object) are coerced or refused like other read-tool booleans. The result is under the cap and holds no path.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement. `tools.SetBuildInfo(update.Info)` is called by `main` before `RegisterAll`. Tests that never call it see `dev`.
- [ ] **Step 4:** `go test -race ./...`; the sweep counts 36.
- [ ] **Step 5:** Commit: `feat(tools): get_server_version with an opt-in latest-release check`

**Acceptance:** the tool never touches the network unless `check_latest=true`. The suite cannot reach the network.

---

### Task 6: The migration table in code and its tests

**Layer:** tools. **Points:** 2. **Depends on:** 5.

**Files:**
- Create: `internal/tools/migration.go`, `migration_test.go`
- Modify: `internal/tools/sweep_test.go` (`minSweptTools` becomes `wantTools`, compared with `==`), `readme_test.go` (`TestReadmeToolNamesAreRegistered` skips the README section under the heading `## Migrating from v1` and checks that section against the table instead)

**Interface:**
```go
type Migration struct{ Old, New, Params, Result string } // New "" never happens: every removed tool has a successor
var Migrations = []Migration{ /* the five rows of the table above */ }
func RemovedNames() []string
```

- [ ] **Step 1: Write the tests.** They fail until Tasks 7 to 10 land, so mark them `t.Skip("enabled by Task 10")` at first *(planner's call: keeps each task's suite green; Task 10 removes the skip)*.
  - `TestRemovedToolsNotRegistered`.
  - `TestMigrationTargetsRegistered`.
  - `TestNoRemovedNameReferenced`: no removed name in any tool description, parameter description, `capHint.Needs`, `internal/guide/agents_template.md`, `instructions.go`, `internal/vault` error strings (a scan of string literals in non-test `.go` files), `SECURITY.md`, `INSTALLATION.md`, `scripts/wiki-acceptance/*.md`, or the README outside the migration section.
  - `TestReadmeMigrationTableMatches`: every row of `Migrations` appears in the README table, and the README lists every registered tool as kept or new.
  - `TestToolCountExact`: 32 **[Q1]**.
- [ ] **Step 2:** Commit: `test(tools): migration table and the stale-name checks`

**Acceptance:** the table exists. Removing a tool without a row, or leaving its name in a description, fails the build once Task 10 enables the tests.

---

### Task 7: Merge `search_vault` into `search_notes`

**Layer:** tools, search. **Points:** 3. **Depends on:** 6. **[Q1]**

**Files:**
- Modify: `internal/tools/read_tools.go` (delete `registerSearchVault` and its helpers that only it uses; keep `noWordsMessage` if `search_notes` uses it), `agent_tools.go` (the `search_notes` description gains one sentence: "With match=all a note must contain every word, which is the old search_vault behavior."), `internal/vault/io.go` (messages that name `search_vault`), `INSTALLATION.md` (mentions it)
- Tests: move the `search_vault` cases that test behavior `search_notes` must keep from `read_tools_test.go`, `read_fixes_test.go`, `read_tools_budget_test.go` and `read_tools_10k_test.go` onto `search_notes match=all`. Delete the rest.

- [ ] **Step 1: Write the failing test.** `TestSearchNotesMatchAllEqualsOldSearchVault`: on the 10k vault, for 20 queries, the path set of `search_notes match=all` (paged to the end) equals the old engine call `v.Search(…All:true)`. The order is the same.
- [ ] **Step 2:** Run (it passes against the engine). Delete the tool, then run the suite: failures point at every leftover reference.
- [ ] **Step 3:** Fix the references.
- [ ] **Step 4:** `go test -race ./...`.
- [ ] **Step 5:** Commit: `feat(tools)!: remove search_vault; search_notes with match=all replaces it`

**Acceptance:** `search_vault` is not registered. No behavior a test pinned is lost.

---

### Task 8: Merge `get_backlinks` and `get_outgoing_links` into `get_neighbors`

**Layer:** graph, index, tools. **Points:** 8. **Depends on:** 6. **[Q1]**

**Files:**
- Modify: `internal/index/traverse.go` (a keyset depth-1 path), `internal/vault/query.go` (the `Neighbors` request takes `After`), `internal/tools/agent_graph_tools.go` (`get_neighbors` schema, item fields, description), `graph_tools.go` (delete the two tools), `read_tools.go` (the `get_note_metadata` description points to `get_neighbors`), `internal/vault/io.go` (messages)
- Tests: port the behavior cases from `graph_tools_test.go`, `graph_lists_test.go`, `graph_fit_test.go`, `graph_review_test.go`, `graph_page_test.go`, `addressing_test.go`, `hardening_test.go` and `cap_test.go` to `get_neighbors depth=1`.

**Behavior:**
- With `depth=1` and `direction` `in` or `out`, the vault serves the list from the index's edge list for that note, sorted by path, with a keyset cursor (`After` = last path), so there is no visit cap. `total` is exact.
- `direction=both` at depth 1 merges the two sorted lists by path; the cursor holds the last path.
- Depth 2 and 3 keep today's BFS and caps.
- Each depth-1 item gains `link_kinds` (sorted distinct `wikilink`, `embed`, `markdown`; frontmatter relations stay in `relations`) and `ambiguous` (true when any link between the pair was resolved by tie-break). Both are additive.

- [ ] **Step 1: Write the failing tests.**
  - `TestNeighborsDepth1EqualsOldBacklinks` and `…OldOutgoing`: on the link fixture vault (`internal/index/testdata/linkvault`) and the 10k vault, the set of (path, kinds, ambiguous, relations) equals what the removed tools returned. Pin the expected values from the old handler before deleting it: a golden file is generated once in this step and committed.
  - `TestNeighborsDepth1HubPagesCompletely`: a hub with 20,000 backlinks, paged at limit 200, gives every linker exactly once, with no `visit_capped`.
  - `TestNeighborsDepth1KeysetStable`: a note added or removed between pages neither repeats nor skips another.
  - `TestNeighborsDepth1CursorTamper`: a cursor from depth 2, or from another `path` or `direction`, is refused.
  - `TestNeighborsDepth1Budget`: one page, engine time under 10 ms at 10k (scaled).
  - The existing `TestEveryToolUnderCap10k` covers the new fields at maximum arguments.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement, then delete the two tools.
- [ ] **Step 4:** `go test -race ./...`; the phase 4 benchmarks stay within 1.15x.
- [ ] **Step 5:** Commit: `feat(tools)!: get_neighbors depth 1 replaces get_backlinks and get_outgoing_links`

**Acceptance:** for every note, the depth-1 lists hold everything the two removed tools returned, page to the end, and stay under the cap.

---

### Task 9: Merge `get_notes_by_tag` into `list_vault_files`

**Layer:** tools. **Points:** 3. **Depends on:** 6. **[Q1]**

**Files:**
- Modify: `internal/tools/read_tools.go` (`list_vault_files` takes `filterParams("folder", "tags")` *(planner's call: the existing `tags` filter, an array, ANDed, the same as `search_notes`, rather than a new singular `tag`)* and states the tag rules from the old description: children are included, case matters, code is ignored), `tag_tools.go` (delete `get_notes_by_tag`; the `list_all_tags` description points to `list_vault_files`), `agent_tools.go` (references), `internal/vault/tags.go` (delete `NotesByTagPage` if it is now unused)
- Tests: port from `tag_tools_test.go`, `hardening_internal_test.go` and `cap_test.go`.

- [ ] **Step 1: Write the failing tests.**
  - `TestListVaultFilesByTagEqualsOld`: the golden set from the old tool on the fixture and the 10k vault, including children (`a` lists `a/b`), case sensitivity, code ignored, and the 128-tag-per-note index limit stated in the description.
  - `TestListVaultFilesTagAndFolder`.
  - `TestListVaultFilesTagCursorFingerprint`: a cursor from another tag set is refused.
  - An invalid tag (spaces, symbols) is refused with the old message.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement, then delete the tool.
- [ ] **Step 4:** `go test -race ./...`.
- [ ] **Step 5:** Commit: `feat(tools)!: list_vault_files filters by tags; get_notes_by_tag removed`

---

### Task 10: Rename `patch_note` to `replace_note`; enable the migration tests

**Layer:** tools. **Points:** 2. **Depends on:** 7, 8, 9. **[Q2]**

**Files:**
- Modify: `internal/tools/write_tools.go`; `internal/vault/version.go` and `memory_save.go` (messages that name `patch_note`); `internal/guide/agents_template.md`; `SECURITY.md` (the ten write tools); `README.md`; the tests that name it (`schema_helpers_test.go`, `write_strict_test.go`, `write_tools_test.go`, `addressing_test.go`, `cap_test.go`, `readonly_test.go`, `internal/markdown/frontmatter_review_test.go`, `internal/vault/noop_readonly_test.go`); `internal/tools/migration_test.go` (remove the skips)

- [ ] **Step 1:** Remove the `t.Skip` lines from Task 6. Run them: they FAIL on `patch_note`.
- [ ] **Step 2:** Rename. The `update_frontmatter` refusal message ("use patch_note") becomes "use replace_note".
- [ ] **Step 3:** `go test -race ./...`: the migration tests, `TestSecurityDocListsEveryWriteTool`, `TestTemplateMentionsOnlyRealTools` and the readme tests all pass, with exactly 32 tools.
- [ ] **Step 4:** Commit: `feat(tools)!: rename patch_note to replace_note`

**Acceptance:** 32 tools, exact. No stale name anywhere outside the migration table.

---

### Task 11: Output-format unification

**Layer:** tools. **Points:** 5. **Depends on:** 10. **[Q4]**

**Files:**
- Modify: `internal/tools/agent_tools.go` (`searchResult.Returned` becomes `Count`, json `count`), `agent_graph_tools.go` (the same for neighbors), `memory_tools.go` (through `searchHandler`), `read_tools.go` (`get_frontmatter` returns `{path, frontmatter, notes}`; `prefixed(…, "failed to …: ")` becomes `toolError`), the descriptions that name these keys, `README.md` examples
- Create: `internal/tools/shape_test.go`

**Rule written down in `respond.go` *(planner's call)*:**
- Every list response has `count` (items in this response) and `total` (all matches), plus `truncated` and `next_cursor` when paged, and `notes`. Path lists keep their content names (`files`, `orphans`, `canvases`).
- Every single-note read response has `path`.
- Errors are the vault's message with no tool-specific prefix.

- [ ] **Step 1: Write the failing test.** `TestEveryListResponseHasCountAndTotal`: calls every list tool on the fixture vault and checks the keys. `returned` and `messages` are absent everywhere. `get_frontmatter` has `path`. The error texts of `get_note`, `get_frontmatter` and `get_note_metadata` on an unknown name equal the text of `get_neighbors` on the same name.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement. Update the tests that pinned the old keys, and list them in the commit message.
- [ ] **Step 4:** `go test -race ./...`; `TestDescriptionsStateLimits` and the description tests pass with the new key names.
- [ ] **Step 5:** Commit: `feat(tools)!: one output shape for lists, frontmatter and errors`

---

### Task 12: Pure-number tags

**Layer:** markdown, index. **Points:** 3. **Depends on:** 10 (shares tag tool tests).

**Files:**
- Modify: `internal/markdown/tags.go` (`isTagName` requires a rune that is not a Unicode number; delete the dead `ParseInlineTags`, `ParseAllTags`, `inlineTagRegex`), `rename.go` (`tagToken` matches the same set; `TagRenamer` skips pure-number tokens), `internal/index/filter.go` (a `tags` filter value that is pure-number is refused with a message), the tag descriptions
- Tests: `internal/markdown/tags_test.go`, `rename_test.go`, `internal/index/tagrules_test.go`

**Rule:** a tag must contain at least one character that is not a number. `#1984` is not a tag. `#y1984`, `#1984_` and `#2024/q1` are tags. Builder's check: verify in Obsidian by hand, once, for `#1984`, `#1/2`, `#1_0`, `#1-0` and `#١٢٣` (Arabic-Indic digits), and record the result in the PR. If Obsidian treats `/`, `_` or `-` differently from this rule, follow Obsidian.

- [ ] **Step 1: Write the failing tests.**
  - `TestPureNumberIsNotATag`: inline, frontmatter, nested.
  - `TestRenameTagSkipsPureNumber`: `rename_tag` from `123` is refused; renaming `a` to `123` is refused.
  - `TestNoteTagsAndRenamerAgree`: a property test over generated text; the two sets are always equal.
  - `TestIncrementalEqualsRebuild` still passes.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** `go test -race ./...`.
- [ ] **Step 5:** Commit: `fix(markdown)!: a tag needs a character that is not a digit, as in Obsidian`

---

### Task 13: SR-6 (phase 2 review): bound `onDiskName`

**Layer:** vault, security. **Points:** 2. **Depends on:** 1.

**Files:**
- Modify: `internal/vault/address.go` (`onDiskName`), `move.go:276-290` (its caller)
- Tests: `internal/vault/address_test.go`

**Behavior:**
- `onDiskName` keeps one listing per directory, keyed by the directory path it opened, for the call.
- It stops canonicalizing, and keeps the rest of the path as given, once it has listed 64 directories or read 200,000 names *(planner's call)*.
- The given spelling is still validated by `ValidatePath` before this runs, so the fallback can only show a less canonical spelling, never reach another file.

- [ ] **Step 1: Write the failing test.** `TestOnDiskNameSymlinkLoopBounded`: a vault root with 20,000 files and a symlink `a -> .`, and a path of 250 `a/` segments ending in an existing note. `get_note` finishes under 200 ms (scaled) and returns the note. Skip where symlinks cannot be made. Also `TestOnDiskNameStillCanonicalizes`: the existing case and NFD cases still give the on-disk spelling.
- [ ] **Step 2:** Run. Expected: FAIL (seconds).
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** `go test -race ./internal/vault`.
- [ ] **Step 5:** Commit: `fix(security): bound onDiskName work on symlink loops (SR-6)`

---

### Task 14: SR-14: HFS+ ignorable code points in protected and read-only names

**Layer:** security. **Points:** 3. **Depends on:** 1.

**Files:**
- Modify: `internal/vault/security.go` (`hasProtectedSegment`, `isProtectedShortName`), `readonly.go` (the folded-name match used for folders that do not exist yet)
- Tests: `internal/vault/security_test.go`, `readonly_test.go`

**Behavior:**
- A helper, `stripHFSIgnorable(s)`, removes U+200C–U+200F, U+202A–U+202E, U+206A–U+206F and U+FEFF. The list comes from Apple TN1150.
- It is applied **only on the refusal side**: a segment is protected when it or its stripped form matches, and a path is read-only when it or its stripped form matches.
- Names with ZWJ, such as emoji sequences, keep working everywhere else. *(planner's call: strip and compare, not refuse every ignorable, so `👨‍👩‍👧 family.md` stays addressable)*

- [ ] **Step 1: Write the failing tests.**
  - `TestProtectedSegmentIgnorable`: `.obs\u200Cidian/x.md`, `.git\uFEFF/x.md` and `\u202E.obsidian/x.md` are refused on every OS.
  - `TestReadOnlyIgnorableNotYetExisting`: `ra\u200Dw/new.md` with `raw` configured but absent is refused.
  - `TestEmojiZWJNoteStillWorks`: create, read and move a note whose name contains U+200D.
  - Optional, macOS only, behind `OBSIDIAN_MCP_HFS_TEST=1`: on an HFS+ disk image (`hdiutil create -fs HFS+`), the real filesystem resolves the spelling to `.obsidian` and the server refuses it. The maintainer runs it once and records the result in the PR.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** `go test -race ./internal/vault`; `GOOS=windows go vet ./...`.
- [ ] **Step 5:** Commit: `fix(security): fold HFS+ ignorable code points before the protected and read-only checks (SR-14)`

---

### Task 15: `#fragment` in addressed paths

**Layer:** vault. **Points:** 2. **Depends on:** 13, 14. *(planner's call: do it. It helps weaker models that pass link text such as `Note#Heading` as `path` (§7.9).)*

**Files:**
- Modify: `internal/vault/address.go` (`addressNote`)
- Tests: `internal/vault/address_test.go`, `internal/tools/addressing_test.go`

**Behavior:**
- When the exact path and the exact name both miss, and `arg` contains `#`, the part from the first `#` is dropped (`Note#Heading`, `Note#^block`, `Note#`), and the lookup runs again through the same `relArg` and `ValidatePath`.
- The result's `notes` say the fragment was ignored.
- A note whose real name contains `#` still wins by the exact match.
- `create_note` is unchanged (`path` is a path, not a name).
- Backslash names: parked (see "Deferred and parked").

- [ ] **Step 1: Write the failing tests.**
  - `TestAddressFragmentStripped`: `get_note`, `edit_section`, `append_to_note` and `get_neighbors` all work with a fragment.
  - `TestAddressFragmentExactWins`.
  - `TestAddressFragmentNoBypass`: `.obsidian/x#y`, `raw/a#b` to a write tool, and `../x#y` keep their refusals; no absolute path appears in the error.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** `go test -race ./...`.
- [ ] **Step 5:** Commit: `feat(vault): a #heading or #^block fragment in a note path addresses the note`

---

### Task 16: §7.9 description audit

**Layer:** tools, docs. **Points:** 5. **Depends on:** 5 to 15 (names and shapes final).

**Files:**
- Create: `internal/tools/description_audit_test.go`
- Modify: any description that fails; `internal/guide/agents_template.md` and `instructions.go` if their names or claims drift

**Gates** (each a test over every registered tool):
- **Says what it returns:** every top-level key of a real response on the fixture vault (collected by calling the tool) is named in the description, except `notes`, which the shared sentence covers.
- **States limits:** extends `TestDescriptionsStateLimits`. Every integer parameter with a maximum has its default and its maximum in the description, in the same form as the schema.
- **Addressing:** every tool with a `path`, `from`, `to` or `seeds` parameter says "vault path or note name" (or the agreed wording).
- **Paging:** every tool with `cursor` has the shared paging sentence (`TestPagedToolDescriptionsSayHowToPage`).
- **Link rule:** every tool whose content can carry links (`create_note`, `append_to_note`, `replace_note`, `edit_section`, `save_memory`) states the never-in-code rule.
- **Cross-references:** every snake_case token in a description that looks like a tool name is registered.
- **Vendor-neutral** (the existing phase 5 test) and **no absolute paths** (`TestNoAbsolutePathsInDescriptions`).
- **Size:** each description is at most 2,500 characters. The whole `tools/list` response is recorded, and is gated at or below the phase 5 value, which is measured in this step before any edit. That way the consolidation shows up as a smaller schema budget for every session.
- **Manual pass:** a fresh reviewer reads every description as a weak model would. For each one: can the next call be made from this text alone? The findings are fixed and listed in the PR.

- [ ] **Step 1:** Write the gates. Run them. Expected: FAIL where a description lacks something.
- [ ] **Step 2:** Fix the descriptions (not the gates).
- [ ] **Step 3:** Manual pass; fix.
- [ ] **Step 4:** `go test -race ./...`.
- [ ] **Step 5:** Commit: `docs(tools): every description passes the §7.9 audit`

**Acceptance:** all gates pass. The `tools/list` size is recorded in the PR (phase 5 compared with final).

---

### Task 17: Release engineering

**Layer:** release. **Points:** 3. **Depends on:** 1.

**Files:**
- Modify: `.goreleaser.yml`, `Makefile`, `.github/workflows/release.yml`, `.github/workflows/ci.yml`
- Create: `.github/workflows/verify-release.yml`

**Changes:**
- goreleaser:
  - `flags: [-trimpath]`, `mod_timestamp: "{{ .CommitTimestamp }}"`;
  - `before.hooks` become `go mod tidy -diff` (fails instead of mutating) and `go test ./...`;
  - archives add `src: internal/guide/agents_template.md`, `dst: AGENTS.template.md` *(planner's call: the template in every download, for users who do not install from source)*;
  - `release.prerelease: auto` is kept.
- Makefile: `-trimpath` in `build` and `install`; `install` documents `go install` with the `/v2` path; a `release-notes` target that prints the path of the notes file for a tag.
- `release.yml`: a step that chooses `docs/releases/<tag>.md`, else `docs/releases/<base version>.md` (so `v2.0.0-rc.1` uses `v2.0.0.md`), and passes `--release-notes <file>` when one exists. It keeps `permissions: contents: write` and nothing more.
- `verify-release.yml`: on `release: published`, on ubuntu, macOS and windows:
  - `go install github.com/nemesis312/obsidian-mcp/v2/cmd/obsidian-mcp@<tag>` with a fresh `GOPATH` and `GOFLAGS=-modcacherw`;
  - the binary's `--version` contains the tag;
  - `--check-update` exits 0;
  - for a non-prerelease tag, `@latest` resolves to the tag. It retries for 10 minutes for proxy propagation.
  - It downloads the archive for the runner's OS, checks `checksums.txt`, and the archived binary's `--version` contains the tag.
- `ci.yml`: a `goreleaser build --snapshot --single-target` job that runs `--version` on the result. Pinning actions by SHA is recommended in the security review (Task 21) but not required here.

- [ ] **Step 1:** `goreleaser check`; `goreleaser release --snapshot --clean`; `strings` on a snapshot binary shows no build path (`-trimpath`); the archive holds `AGENTS.template.md`.
- [ ] **Step 2:** `actionlint` (if available) on the workflows.
- [ ] **Step 3:** Commit: `ci: trimpath, reproducible timestamps, release notes from a file, and post-release verification`

---

### Task 18: Performance report

**Layer:** bench, docs. **Points:** 3. **Depends on:** 10, 11, 12 (final tool set).

**Files:**
- Create: `docs/performance.md`, `cmd/obsidian-mcp/e2e_test.go` (skipped unless `OBSIDIAN_MCP_E2E=1`)
- Modify: `README.md` "Performance" (a summary table and a link)

**Content:**
- Method:
  - the generator parameters (`testvault.Generate`, 10,000 notes);
  - the machine class, Go version, OS, and a median of 15 runs;
  - "engine" and "end to end" as defined in phase 4;
  - the gates and their CI scale factors.
- Tables:
  - Index: cold build, refresh, one-note update, heap.
  - Every read tool of the final list, engine and end to end, from `TestBudgets10k` and `TestMemoryBudgets10k` plus the depth-1 `get_neighbors` and `list_vault_files` tag numbers.
  - Write tools: `save_memory`, `edit_section`, `move_note` planning on 5k notes.
  - End to end over stdio (`e2e_test.go` starts the built binary, runs `initialize` and `tools/list`, and calls 10 representative tools on a 10k vault): process start to first `tools/list`, and the size of `tools/list` before and after consolidation.
  - Binary size per platform from the goreleaser snapshot.
- Comparison with v1.0.0 on the same 5k vault: search about 120 ms, orphan scan about 8 minutes (recorded in phase 1), against v2.
- Run once on CI (ubuntu runner, `go test -run 'Budgets10k' -v`), so a reader has numbers from a machine anyone can reproduce.

- [ ] **Step 1:** Write `e2e_test.go` and run it locally.
- [ ] **Step 2:** Run the budgets and `make bench`; fill the report. Numbers only, no paths.
- [ ] **Step 3:** Commit: `docs: v2.0.0 performance report`

**Acceptance:** every §8 budget has a measured number. No gate is missed, and any miss blocks the release.

---

### Task 19: README, INSTALLATION, SECURITY, release notes

**Layer:** docs. **Points:** 5. **Depends on:** 10 to 18.

**Files:**
- Create: `docs/releases/v2.0.0.md`
- Modify: `README.md`, `INSTALLATION.md`, `SECURITY.md`, `CONTRIBUTING.md` (release flow **[Q7]**)

- [ ] **Step 1: README.**
  - `**32 MCP Tools**` and the tool sections regrouped to the final list. The two "Breaking changes in phase N" sections are replaced by one link to the release notes.
  - `## Migrating from v1`: the migration table (from `Migrations`) and every kept tool.
  - `### Install the AGENTS.md template`:
    - (a) ask the agent to call `get_agent_guide` and save the text as `AGENTS.md` at the vault root with `create_note`;
    - (b) or copy `AGENTS.template.md` from the release archive and fill `{{memory_root}}` and `{{readonly_folders}}`;
    - (c) a client that reads its own file can point that file at the vault's `AGENTS.md`. Client names are allowed in the README; the vendor-neutral test covers the template and the descriptions only.
    - It also says that a vault `AGENTS.md` cannot override the safety rules (phase 5 fix `e037955`).
  - `### Version and updates`: `--version`, `--check-update`, `get_server_version`, the off switch **[Q5]**. The server never updates itself.
  - The install line with `/v2`.
  - "Release" in Development says what CONTRIBUTING says **[Q7]**.
  - Performance summary from Task 18.
- [ ] **Step 2: INSTALLATION.**
  - Option B uses `go install …/v2/cmd/obsidian-mcp@latest`.
  - `## Upgrading from v1`: the binary name and flags are unchanged; tool names changed (link to the table); update any prompt or `AGENTS.md` that names an old tool; `@latest` on the v1 path stays on v1.0.0 forever.
  - The flags table gains `--check-update` and the environment variable **[Q5]**.
  - `## Other MCP clients`: a generic stdio block, plus the Codex CLI `config.toml` block verified in `scripts/wiki-acceptance/clients.md`.
  - Security Notes gain "one outbound HTTPS request to api.github.com, only when asked".
- [ ] **Step 3: SECURITY.**
  - Supported versions: v2.x only once v2.0.0 ships.
  - Threat model: "no network listener; one outbound request only on `--check-update` or `get_server_version` with `check_latest=true`, to a fixed host, with a generic User-Agent and no vault data; disable with … **[Q5]**".
  - The write tool list uses `replace_note`.
- [ ] **Step 4: Release notes** `docs/releases/v2.0.0.md`:
  - Highlights.
  - **Breaking changes**: the phase 6 list above, plus phases 1 to 5, collected from README sections and the PR #7, #8, #9, #10, #15 and #16 descriptions. Every item cites its PR, and nothing is invented.
  - Migration table.
  - New tools and flags; Security (the reviews per phase and their outcomes, in a sentence each); Performance; Upgrading.
  - No personal data.
- [ ] **Step 5:** Tests:
  - `TestReadmeFlagsAreDocumented` gains `--check-update` and `OBSIDIAN_MCP_NO_UPDATE_CHECK`;
  - a new `TestReleaseNotesHaveBreakingChanges` (the heading exists, and every `Migrations` row and every phase 6 item appears);
  - the readme example tests pass.
- [ ] **Step 6:** Commit: `docs: v2.0.0 README, installation, security and release notes`

---

### Task 20: Re-run the two-client acceptance on the final names

**Layer:** acceptance. **Points:** 5. **Depends on:** 19. Run by the maintainer with Claude Code and Codex CLI, as in phase 5 (Q11).

**Files:**
- Modify: `scripts/wiki-acceptance/clients.md` ("registers 32 tools"; the memory and wiki names are unchanged), `result-template.md` (adds `tools/list` count and the server version from `get_server_version`, called without `check_latest`)
- `scripts/wiki-acceptance/check/check_test.go` and `internal/tools/wiki_flow_test.go`: no change is expected (neither uses a removed or renamed tool). `TestNoRemovedNameReferenced` covers them.

- [ ] **Step 1:** Build the binary from the release candidate commit. With an rc tag **[Q6]**, install it with `go install …/v2/cmd/obsidian-mcp@v2.0.0-rc.1`, so the run also proves the module path.
- [ ] **Step 2:** For each client: `prepare`, then the four prompts verbatim, export the transcript, and run the checker (phase 5 Task 15, Steps 1 to 4).
- [ ] **Step 3:** Fill the result sheet for each client. Paste both, plus the checker output with `<work>` in place of real paths, into the PR. **Do not commit transcripts.**
- [ ] **Step 4:** A failure in either client blocks the release. Fix the description or the template, not the checker, and re-run both.

---

### Task 21: Independent security review and fixes

**Layer:** security. **Points:** 5. **Depends on:** 1 to 20. A fresh reviewer, not the implementer of Tasks 3, 5, 8, 13, 14 or 15.

Scope, in order:
1. The version check (Review Focus 1): egress only on request; host, redirect and proxy behavior; TLS; body cap and timeouts; validation of every field that reaches the model; the cache under concurrency; the off switch; no vault data in the request; the CLI path never opens the vault.
2. The consolidation (Review Focus 2 and 3): the absorbing tools keep their guards; depth-1 keyset cursors; removed tools absent from `tools/list` and refused on `tools/call`.
3. SR-6, SR-14 and fragment stripping (Review Focus 4): try to reach `.obsidian`, `.git` and a read-only folder through every addressing path with ignorable code points, fragments, case, NFD, 8.3 names and symlinks.
4. Supply chain (Review Focus 5): `go.mod` and `go.sum`; workflow permissions; `-trimpath`; goreleaser hooks; checksums; whether to pin actions by SHA (a recommendation, filed as Low).
5. Docs against behavior (Review Focus 6).
6. A pass over the parked items: `markdown.Headings` through `edit_section`, and backslash names. Rate them, and re-park only if Low.

Each finding is fixed with a failing test first, in its own commit, and listed in the PR with its severity. **No Medium or higher finding stays open at the tag** (roadmap exit criterion).

- [ ] **Step 1:** Run the reviewer. **Step 2:** Fix findings test-first. **Step 3:** `go test -race ./...` and the phase 5 race test 50 times. **Step 4:** Commit: `fix(security): <finding>` for each.

---

### Task 22: Release

**Layer:** release. **Points:** 2. **Depends on:** 21. **[Q6] [Q7]**

- [ ] **Step 1:** Open the phase 6 PR into `develop`. Include the acceptance records, the review findings, the performance report link, the `tools/list` sizes and the tool count (32). CI must be green on 3 OSes, and the merge must have the maintainer's approval.
- [ ] **Step 2:** **[Q7]** Open the release PR `develop` into `master`, with a merge commit and no squash, so the tag's history is the `develop` history.
- [ ] **Step 3:** **[Q6]** Tag `v2.0.0-rc.1` on `master`. `release.yml` publishes a pre-release, and `verify-release.yml` must pass. Run Task 20 against it if that was not done already. Check `--check-update` from the rc: the API "latest" is still v1.0.0, the rc is newer, so the result is "up to date" (no false alarm).
- [ ] **Step 4:** Tag `v2.0.0` on `master`. `verify-release.yml` must pass, including `go install github.com/nemesis312/obsidian-mcp/v2/cmd/obsidian-mcp@latest`, which resolves to `v2.0.0` and prints `v2.0.0` from `--version`. From the installed binary, `get_server_version check_latest=true` reports `update_available: false`.
- [ ] **Step 5:** Merge `master` back into `develop` if the release PR created a merge commit that `develop` lacks.
- [ ] **Step 6:** A module proxy caches a tag forever. If v2.0.0 turns out broken, release v2.0.1 with a `retract v2.0.0` line in `go.mod`. Never move a tag.

**Acceptance (roadmap exit):** the security review has no open Medium or higher finding, and `go install github.com/nemesis312/obsidian-mcp/v2/cmd/obsidian-mcp@latest` works from the tag, verified by CI on three OSes.

---

## Task order and parallelism

| Task | Title | Points | Layer | Depends on | Can run in parallel with |
|---|---|---|---|---|---|
| 1 | Module path `/v2` | 2 | release | none | none (touches every file) |
| 2 | `internal/update`: resolve, prefix, semver | 3 | release | 1 | 13, 14, 17 |
| 3 | `internal/update`: latest check | 3 | release, security | 2 | 13, 14, 17 |
| 4 | `--check-update`, resolved version | 2 | release | 3 | 13, 14 |
| 5 | `get_server_version` | 2 | tools | 4 | 13, 14 |
| 6 | Migration table and tests | 2 | tools | 5 | 13, 14 |
| 7 | `search_vault` into `search_notes` | 3 | tools, search | 6 | 8, 9 (different files; one-line merges in tests) |
| 8 | Backlinks and outgoing into `get_neighbors` | 8 | graph, index, tools | 6 | 7, 9 |
| 9 | `get_notes_by_tag` into `list_vault_files` | 3 | tools | 6 | 7, 8 |
| 10 | `patch_note` to `replace_note`; enable migration tests | 2 | tools | 7, 8, 9 | none |
| 11 | Output-format unification | 5 | tools | 10 | 12 |
| 12 | Pure-number tags | 3 | markdown, index | 10 | 11 |
| 13 | SR-6 `onDiskName` bound | 2 | vault, security | 1 | 2 to 9 |
| 14 | SR-14 HFS+ ignorables | 3 | security | 1 | 2 to 9 |
| 15 | `#fragment` addressing | 2 | vault | 13, 14 | 11, 12 |
| 16 | §7.9 description audit | 5 | tools, docs | 5 to 15 | 17, 18 |
| 17 | Release engineering | 3 | release | 1 | 2 to 16 |
| 18 | Performance report | 3 | bench, docs | 10, 11, 12 | 16, 17 |
| 19 | Docs and release notes | 5 | docs | 10 to 18 | none |
| 20 | Two-client acceptance re-run | 5 | acceptance | 19 | none |
| 21 | Independent security review and fixes | 5 | security | 1 to 20 | none |
| 22 | Release | 2 | release | 21 | none |

Total: 73 points.

For a one-at-a-time subagent run, use the numeric order. It respects every dependency, and each task leaves `go test -race ./...` green, because Task 6's tests stay skipped until Task 10.

## Phase exit

- Roadmap exit criteria and their proofs:
  - no open Medium+ security finding: Task 21, listed in the PR;
  - `go install …/v2/cmd/obsidian-mcp@latest` works from the tag: `verify-release.yml` (Task 17) on the v2.0.0 tag (Task 22).
- Roadmap row 6 items:
  - module path: Task 1;
  - consolidation and migration table: Tasks 6 to 10;
  - README with the template install, INSTALLATION, and release notes with "Breaking changes": Task 19;
  - security review: Task 21;
  - performance report: Task 18;
  - §7.9 audit: Task 16;
  - two-client re-run on final names: Task 20.
- Version check prerequisites (roadmap block):
  - `ReadBuildInfo` fallback, the `v` prefix and the semver compare: Task 2;
  - the outbound request in SECURITY and INSTALLATION: Task 19;
  - the tool count: 35 + 1, then the consolidation, gives 32 (the roadmap's "28 to 29" predates phase 5).

## Deferred and parked

| Item | Decision |
|---|---|
| Pure-number tags (phase 4) | **Do**: Task 12. Goal 1 (match Obsidian). Tags and `rename_tag` fixed together, as phase 4 asked. |
| Output-format unification (phases 2 to 5) | **Do**, scoped **[Q4]**: Task 11. `count` everywhere, `get_frontmatter` wrapped, read-tool error prefixes dropped. Key renames beyond these (`results` and `items` and so on) are parked: content-named lists are clear and stable. |
| SR-6, phase 2 review: `onDiskName` symlink-loop cost | **Do**: Task 13. (The PR #10 "SR-6" is a different, fixed finding.) |
| SR-14: HFS+ ignorable code points | **Do**: Task 14. String-level fix on every OS; optional HFS+ image check by the maintainer. |
| `#fragment` stripping in addressing | **Do**: Task 15 *(planner's call)*. |
| Backslash names (a note named with `\`) | **Park.** Windows cannot hold them, `\` is a separator in every addressing path, and Obsidian sync strips them. Documented in the README as a limitation. Revisit if a user reports one. |
| Unbounded whole-note reads (phase 4) | **Already done** in phase 5 (`MaxNoteBytes`, `io.go:226-242`). The security review re-checks it. |
| `markdown.Headings` quadratic scan through `edit_section` | **Park** unless Task 21 rates it Medium or higher. The caller chooses the note; `edit_section_cost_test.go` bounds today's cost. |
| MCP resources and prompts | **Park.** The phase 5 acceptance run showed both clients worked through tools alone. |
| Stemming and prefix search | **Park.** No recall problem was seen in the phase 5 runs. Revisit after real use. |
| Signing artifacts (cosign) and SLSA provenance | **Park.** Checksums and `-trimpath` ship now. Revisit with a security-focused release. |
| A final v1.x release pointing users to `/v2` | **Park.** `master` becomes the v2 module at the release merge; the release notes and the v2 README explain the path change. |
| Deprecated aliases for removed names | **Not done** **[Q3]**. |

---

## Open decisions for the maintainer

**Q1. Which tools to consolidate?**
- (a) **Recommended.** Remove `search_vault`, `get_backlinks`, `get_outgoing_links` and `get_notes_by_tag`, which leaves 32 tools. `get_neighbors` gains complete depth-1 paging, `link_kinds` and `ambiguous`; `list_vault_files` gains `tags`. Every removed tool had a v2 superset or a near-superset.
- (b) Remove only `search_vault` (the merge phase 4 already decided), which leaves 35 tools. Task 8 (8 pts) and Task 9 (3 pts) drop out.
- (c) Option (a), plus `get_frontmatter` into `get_note_metadata` and `list_canvases` into `list_vault_files`, which leaves 30 tools. It needs mode flags, which go against the flat schemas of §7.9.

**Q2. Renames without a merge.**
- (a) **Recommended.** Rename `patch_note` to `replace_note` only.
- (b) No renames.
- (c) Option (a), plus `get_orphaned_notes` to `list_orphaned_notes`, so all four lint lists start with `list_`.

**Q3. Deprecated aliases for the old names.**
- (a) **Recommended: none.** v2 is a major release with a migration table. Clients discover tools at runtime, and aliases would add names to `tools/list` that compete with the real ones.
- (b) An opt-in `--legacy-tool-names` flag that registers the old names as thin forwards with a deprecation note in `notes`, removed in v3. About 3 points, plus review surface.
- (c) Aliases on by default for one minor release.

**Q4. Scope of the output-format unification.**
- (a) **Recommended.** `count` everywhere, `get_frontmatter` wrapped, error prefixes dropped (Task 11).
- (b) Only `returned` becomes `count`. Keep `get_frontmatter` bare and the prefixes.
- (c) Park it all. Then v3 needs another breaking pass.

**Q5. An off switch for the update check.**
- (a) **Recommended.** The environment variable `OBSIDIAN_MCP_NO_UPDATE_CHECK=1` stops the tool from reaching the network. The CLI flag still works when a person runs it.
- (b) No switch. The tool reaches the network only when `check_latest=true`.
- (c) Both a flag `--no-update-check` and the variable.

**Q6. Release tag sequence.**
- (a) **Recommended.** `v2.0.0-rc.1` first, verified by `verify-release.yml` and the acceptance run, then `v2.0.0`. A module proxy caches tags forever, so a broken `v2.0.0` can only be retracted, never fixed in place.
- (b) Tag `v2.0.0` directly.

**Q7. Branch flow for the release.**
- (a) **Recommended.** A PR from `develop` into `master` with a merge commit, and the tags on `master`. This is the flow `CONTRIBUTING.md:28` and the README already document.
- (b) Tag on `develop`, and fast-forward `master` afterwards.
- (c) Retire `master`: make `develop` the default branch and tag there. CONTRIBUTING and the README change.

### Critical Files for Implementation
- cmd/obsidian-mcp/main.go
- internal/tools/agent_graph_tools.go
- internal/tools/schema.go
- internal/vault/address.go
- .goreleaser.yml

---

## Changes during implementation

This plan is a record of what shipped. Where the code differs from the text above, the code (and `internal/tools/migration.go`) is right. The deviations:

- **`tags`, not `tag`.** `list_vault_files` uses its existing `tags` array filter (every tag must be held; a tag covers its children), not a new singular `tag`. A `tags` value with an empty or blank item, a NUL byte or invalid UTF-8 is refused. The migration row for `get_notes_by_tag` reads `list_vault_files(tags=[tag], ...)`. Task 9 and every mention of "`tag` filter" above mean `tags`.
- **`--check-update` usage errors exit 1** (the plan first said 2), like every other flag error.
- **No tool prefixes errors with `failed to ...:`.** Task 11 first dropped the prefix from `get_note`, `get_frontmatter` and `get_note_metadata`; a later fix (`cce7405`) dropped it from every tool, so each one passes the vault's message through unchanged.
- **`get_neighbors` depth 1** does not list the note itself, caps `relations` at 10 names per pair (`relations_truncated`; `get_link_graph` lists all), and `link_kinds` lists every syntax of the pair. The migration rows say so. `get_neighbors` takes a `relation` filter that the two old tools did not have. The depth-1 limit default and cap are 50 / 200, not the old 100 / 500.
- **Fragments.** `#heading` and `#^block` after a note path address the note for reads and for writes that send `expected_version`. Unversioned writes (`append_to_note`, `update_frontmatter`, `edit_section` with `append` or `prepend`, `move_note`) refuse and name the note the part before the `#` addresses (`8485d93`), so `proj#2024/plan` cannot append to `proj.md`. The fallback runs only when the exact path is plainly absent, not when it was refused.
- **Protected names** also fold the dotless `ı` (U+0131), besides the HFS+ ignorable code points (`8485d93`). Task 14's fold is used only to refuse.
- **`onDiskName` (SR-6)** stops after 64 folders or 200,000 names read and keeps the rest of the path as given; it substitutes an entry only when it is the same file as the given spelling.
- **Pure-number tags.** `rename_tag` and the `tags` filter also refuse a digits-only name. The dead `ParseInlineTags` and `ParseAllTags` were removed.
- **The update check builds the release link from the validated tag** (`ReleasesURL + "/tag/" + tag`), and never reads `html_url`. Only a plain `vX.Y.Z` tag counts as the latest release (no pre-release, no build part); drafts and pre-releases give "no release found".
- **Release engineering.** Archives include `AGENTS.template.md` (from `internal/guide/agents_template.md`). Release notes come from `docs/releases/<tag>.md`, else `docs/releases/<base version>.md`, else goreleaser's changelog. `verify-release.yml` runs when a release is published. The goreleaser `before` hook is `go mod tidy -diff`.
- **Docs.** `docs/performance.md` is linked from the README. README, INSTALLATION, SECURITY, CONTRIBUTING and `scripts/wiki-acceptance` use the final names and the count of 32. `TestReleaseNotesHaveBreakingChanges` checks the release notes against `Migrations`.
