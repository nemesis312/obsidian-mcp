# Performance report, v2.0.0

This report gives the measured cost of the server on a generated 10,000-note vault: the index, every read tool, the write tools, the stdio round trip and the binary size. Every number was measured with the commands in [Reproduce](#reproduce).

## Method

**Machine.** Apple M5 Pro (18 cores, 64 GB RAM), macOS 26, Go 1.26.3 (`darwin/arm64`), local SSD. Nothing else was meant to run, but the machine is a developer laptop with other processes: treat differences under about 15% as noise. CI numbers from a Linux runner are listed in [CI run](#ci-run).

**Vault.** `testvault.Generate` with `Notes: 10000, Folders: 100, Seed: 1, Linked: true` (the move-planning rows use 5,000 notes). The generator writes:

- three levels of folders, a bilingual vocabulary with a Zipf word distribution and a Zipf pool of 200 tags (one in ten nested, one in ten with accents);
- frontmatter in 40% of the notes, typed relations, aliases, inline tags, code fences and attachments;
- ghost links, and hubs with 500 or more distinct linking notes.

The memory rows add 1,000 memories of one project (50 of them lessons) and 10,000 files in a read-only folder (`testvault.AddMemories`).

**What is timed.**

- **Engine** is the work of one query after the stat walk of the vault, which every query pays (about 40 ms at 10,000 notes, see the first rows). The benchmark runs the call, then a refresh with no change, and subtracts the refresh.
- **End to end** is the whole tool call: the stat walk, the engine, and for search the snippet reads. Over stdio it also includes JSON-RPC encoding and the pipe.
- Each number is the **median of 15 runs** (3 for the cold build).

**Gates.** `TestBudgets10k` and `TestMemoryBudgets10k` fail when a median goes over its gate. The gate is not the target: the target is what the design aims at, the gate is what a shared runner tolerates. Both tests skip themselves under `-short`, so CI does not run them; they run in the local full suite (`make test-heavy`). Every time gate is multiplied by 15 under the race detector and by 5 on Windows (`testvault.Factor`), and by 20 more under `-short`. The heap gate is not scaled. A quadratic regression misses a gate by orders of magnitude, not by these factors.

**Not covered.** Cold-cache disk reads (the vault was in the page cache), network file systems, and vaults of other shapes than the generator's.

## Index

| Operation | Median | Target | Gate |
| --- | --- | --- | --- |
| Cold build, with the search corpus | 749 ms | 1.2 s | 6 s |
| Refresh, nothing changed (the stat walk) | 37 ms | 50 ms | 250 ms |
| Update of one note | 8.5 ms | 15 ms | 75 ms |
| Heap retained by the index after a GC | 75.5 MB | 70 MB | 150 MB |
| Heap with 1,000 memories added | 81.9 MB | 75 MB | 150 MB |

The retained heap is 8% over its target. It was 75.5 MB at the end of phase 5 on this machine too (measured from the phase 5 source today), so it is not a v2 regression: the target in the phase 4 table was set from an earlier, smaller index. The gate has 2x headroom.

`make bench` (single runs, `go test -bench`): index build 398 ms at 5,000 notes and 804 ms at 10,000; refresh with no change 19 ms and 40 ms; update of a hub note (500 or more backlinks) 8.3 ms.

## Read tools

All rows are on 10,000 notes. "Engine" rows are from `TestBudgets10k` and `TestMemoryBudgets10k`; "end to end" rows are in-process (`internal/vault`) unless the table says stdio.

| Tool | Case | Median | Target | Gate |
| --- | --- | --- | --- | --- |
| `search_notes` | 3 words, limit 10, engine | 0.14 ms | 5 ms | 50 ms |
| `search_notes` | 16 common words, engine | 0.28 ms | 10 ms | 100 ms |
| `search_notes` | 3 words, end to end with snippets | 41 ms | 80 ms | 300 ms |
| `query_graph` | 5 seeds, depth 2, 2,000 tokens, engine | 2.1 ms | 15 ms | 100 ms |
| `query_graph` | end to end | 42 ms | 90 ms | 400 ms |
| `get_neighbors` | depth 2, engine | 2.1 ms | 5 ms | 50 ms |
| `get_neighbors` | depth 1, biggest hub, end to end over stdio | 40 ms | n/a | n/a |
| `find_path` | `max_depth` 6, engine | 0.65 ms | 10 ms | 75 ms |
| `get_vault_overview` | engine | 8.2 ms | 10 ms | 75 ms |
| `get_orphaned_notes` | one page, engine | 0.06 ms | 10 ms | 75 ms |
| `list_unresolved_links` | one page, engine | 2.0 ms | 10 ms | 75 ms |
| `get_link_graph` | one page, engine | 0.06 ms | 10 ms | 75 ms |
| `list_vault_files` | `tags` filter, one page, end to end over stdio | 42 ms | n/a | n/a |
| `get_note_metadata` | biggest hub, end to end over stdio | 39 ms | n/a | n/a |
| `get_session_context` | engine | 1.7 ms | 5 ms | 50 ms |
| `search_memory` | 3 words, engine | 1.9 ms | 5 ms | 50 ms |
| `list_stale_notes` | one page, engine | 4.3 ms | 10 ms | 75 ms |
| `list_uningested_sources` | one page, 10,000 files, engine | 3.0 ms | 10 ms | 75 ms |
| memory `ByID` lookup | | under 1 µs | 10 µs | 1 ms |

The depth-1 `get_neighbors` and the `tags` filter of `list_vault_files` have no engine gate of their own: they are the stat walk plus a lookup, and their cost is the walk (about 40 ms). The two stdio rows are from the end-to-end run below.

## Write tools

| Tool | Case | Median | Target | Gate |
| --- | --- | --- | --- | --- |
| `save_memory` | existing id, additive update, 10,000 notes and 1,000 memories | 99 ms | 90 ms | 400 ms |
| `save_memory` | new memory, same vault | 125 ms | 90 ms | 400 ms |
| `edit_section` | append, 10,000 notes, over stdio | 13 ms | n/a | n/a |
| `move_note` | plan only (`dry_run`), 5,000 notes, 50 linking notes | 27 ms | n/a | n/a |
| `move_note` | plan only, link chain of depth 4 | 5.2 ms | n/a | n/a |
| `move_note` | plan only, link chain of depth 400 | 99 ms | n/a | n/a |
| `materialize_lessons` | 50 lessons, end to end | 110 ms | 90 ms | 400 ms |

`save_memory` and `materialize_lessons` are 10% to 40% over their targets and well inside their gates. They write files, and the same rows were 95 ms, 124 ms and 115 ms when the phase 5 source was measured on this machine today: no change since phase 5. `edit_section` is cheap because it touches one note. `move_note` planning rewrites links in memory only; a real move adds one write per linking note.

## End to end over stdio

`cmd/obsidian-mcp/e2e_test.go` builds the binary, starts it on the 10,000-note vault and talks JSON-RPC on its stdin and stdout. It is skipped unless `OBSIDIAN_MCP_E2E=1`.

| Step | Time |
| --- | --- |
| Process start to the first `tools/list` response (includes `initialize`) | about 220 ms |
| First tool call of the process (`search_notes`), which builds the index | about 800 ms |

The first row is the whole process start, `initialize` and `tools/list`; the index is not built until the first query that needs it, which is why that call is the slow one. The first row was not split into its parts.

| Tool (median of 15) | Over stdio | Response |
| --- | --- | --- |
| `search_notes`, 3 words, limit 10 | 41 ms | 5 KB |
| `query_graph`, depth 2, 2,000 tokens | 42 ms | 8.5 KB |
| `get_neighbors`, depth 1, biggest hub | 40 ms | 10 KB |
| `get_neighbors`, depth 2, biggest hub | 44 ms | 10 KB |
| `list_vault_files`, `tags` filter | 42 ms | 5.8 KB |
| `get_note_metadata`, biggest hub | 39 ms | 2 KB |
| `get_vault_overview` | 55 ms | 3 KB |
| `get_orphaned_notes` | 39 ms | 3 KB |
| `edit_section`, append | 13 ms | 0.2 KB |
| `save_memory`, new memory | 85 ms | 0.3 KB |

Every response is far under the 102,400-byte hard cap (the test fails on one over it). The stat walk accounts for about 37 of the 40 ms of every read.

### `tools/list` size

The whole `tools/list` response, as the client receives it, is what every session pays in context before its first call.

| Version | Tools | `result` bytes |
| --- | --- | --- |
| Phase 5 (before the consolidation) | 35 | 81,013 |
| This report (after the description audit) | 32 | 77,766 |

The consolidation removed four tools (`search_vault`, `get_backlinks`, `get_outgoing_links` and `get_notes_by_tag`, absorbed by `search_notes`, `get_neighbors` and `list_vault_files`) and added `get_server_version`, so 35 became 32. The schema is 3,247 bytes (4%) smaller even though the surviving tools took over the old ones' parameters. The figure is final: it was measured after the description audit, which added the response keys, the link rule and the fragment rule to descriptions and trimmed the longest ones to at most 2,500 characters. A test (`TestDescriptionSizes`) fails when the result grows past the phase 5 value.

## Binary size

CGO is off, one static binary. Built with the release flags (`-trimpath`, `-ldflags "-s -w"`); the goreleaser snapshot was not available on the machine that produced this report, so these are plain `go build` results, which are what goreleaser builds. The archive column is the binary compressed with `gzip -9`.

| Platform | Binary | Compressed |
| --- | --- | --- |
| linux/amd64 | 10.2 MB | 4.1 MB |
| linux/arm64 | 9.4 MB | 3.7 MB |
| darwin/amd64 | 10.4 MB | 4.2 MB |
| darwin/arm64 | 9.6 MB | 3.8 MB |
| darwin universal (the shipped one, `lipo` of the two) | 20.0 MB | 8.0 MB |
| windows/amd64 | 10.5 MB | 4.2 MB |
| windows/arm64 | 9.5 MB | 3.7 MB |

## Comparison with v1.0.0

On a 5,000-note vault, v1.0.0 re-read the whole vault on every call. Phase 1 recorded about 120 ms for a search and about 8 minutes for the orphan scan.

| | v1.0.0 | v2.0.0 |
| --- | --- | --- |
| Orphan scan, 5,000 notes | about 8 minutes | 19 ms (all of it the stat walk; the scan itself is under 0.1 ms) |
| Search, 5,000 notes | about 120 ms | 41 ms measured on 10,000 notes; the 5,000-note floor is the 19 ms stat walk |
| Cold start | none (no index) | 400 ms at 5,000 notes, once per process |

The orphan scan is about 25,000 times faster. Search at 5,000 notes was not measured end to end in v2; the 10,000-note figure is the conservative one, and the stat walk is the only cost that grows with the vault.

## Regressions against the earlier baselines

Measured against the phase 4 README table and against the phase 5 source built and measured on the same machine, in the same session.

| Row | Phase 4 or 5 | Now | Change |
| --- | --- | --- | --- |
| `query_graph`, engine | 1.45 ms (phase 5, same machine) | 2.1 ms | +45%, still 7x under its target |
| `query_graph`, end to end | 37.7 ms (phase 5, same machine) | 41.5 ms | +10% |
| Everything else in both tables | | | within 10% either way, or noise |

The `query_graph` engine is the only row that moved more than noise. It stays far inside its target and its gate. It is not investigated further here, because no budget is at risk. No gate was missed.

## CI run

Not yet recorded. CI runs `-short`, which skips these tests, so this needs a manual run (not in the CI workflow). The run is `go test -run 'Budgets10k' -v ./internal/vault/` on an `ubuntu-latest` runner, after the branch is pushed and the CI workflow has run; its table goes here. Under `-race` the gates are 15 times looser, so the numbers of that run are for comparison with the gates, not with the table above.

## Reproduce

```sh
# gates and tables of the index and the read and memory tools
go test -run 'Budgets10k' -v ./internal/vault/

# every benchmark
make bench

# end to end over stdio
OBSIDIAN_MCP_E2E=1 go test -run TestE2EStdio -v ./cmd/obsidian-mcp
```
