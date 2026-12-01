# v2 Phase 4: Ranked Search, Agent Graph Tools, Typed Relations, Bounded Outputs (Implementation Plan)

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:**
- An agent can search the vault with BM25 ranking, get snippets and the fields that matched, filter by folder, project, type, status, tags and date, and page through the results. A search for `apagon` finds `apagón`.
- An agent can ask one question and get a connected, budgeted answer: `query_graph` seeds from a keyword query (or from seeds the caller supplies), expands over links, and trims the result to a token budget, saying why each note is in it.
- An agent can walk the graph: neighbors in, out or both, filtered by relation type and paged; the shortest path between two notes; an overview with counts, hubs and top tags.
- Frontmatter `relations:` become typed edges that resolve with the same resolver as every other link.
- Orphans and unresolved links are paginated lists that take a folder filter, so the phase 5 wiki lint can reuse them. The full graph dump is paginated.
- Every tool has a default limit and a hard cap, and no response is over 100 KB. Ten thousand notes meet the spec §8 budgets, measured by tests that fail when they are missed.

**Architecture:**
- `internal/search` is new and pure (no I/O, no index import). It folds and tokenizes text, builds a posting-list corpus with BM25 scoring, extracts snippets and estimates tokens.
- `internal/index` owns one `search.Corpus` and keeps it in step with its notes. The same `parse` that extracts links now also builds each note's metadata (title, summary, tags, project, type, status, date) and the prepared search document. It runs outside the index lock. The index gains `Search`, `ListNotes`, `Neighbors`, `ShortestPath`, `Expand`, `Overview`, `OrphansIn`, `UnresolvedTargets` and `GraphPage`. None of them refreshes: the caller refreshes once.
- `internal/vault` runs one refresh per call, addresses note arguments without refreshing again, reads snippets from disk through the validated, bounded read path and runs the budgeted `QueryGraph`.
- `internal/tools` adds the new tools through one `addTool` helper that guards every response against the hard cap, plus shared argument, cursor and schema helpers. Existing tools are bounded and paginated in place; none is removed.
- `internal/testvault` is new. It generates the deterministic 10,000-note vault and the adversarial vault used by the tests and benchmarks of several packages.

**Tech Stack:** Go 1.26.1, `mark3labs/mcp-go` v1.5.0, `golang.org/x/text/unicode/norm`, `gopkg.in/yaml.v3`. No new dependencies.

**Spec:** `docs/superpowers/specs/2026-10-30-memory-graph-design.md` §7.4 (agent graph tools), §7.6 (viewer seam), §7.9 (model and client independence), §8 (quality bar), §9 (left to the builder); §7.8 for the lists phase 5 reuses. Roadmap: `docs/superpowers/plans/2026-10-30-v2-roadmap.md`, phase 4. Previous phase: `docs/superpowers/plans/2026-11-02-v2-phase3-sections-move.md`.

Markers:
- `**[Qn]**` is a choice the spec leaves open or a change of behavior the maintainer should confirm. The behavior written inline is the maintainer's confirmed decision (see "Decided questions" at the end). The plan was approved on 2026-11-30.
- `*(planner's call)*` is a minor choice settled here.

## Global Constraints

- `CGO_ENABLED=0`, one static binary, no new dependencies. Markdown files stay the only source of truth: the search corpus, the metadata and the typed edges are rebuilt from the notes (§5). Deleting the index loses nothing.
- Phase 4 adds no write path. No new tool writes, locks or touches the filesystem except to read notes. A filter argument (`folder`, `cursor`, `seeds`) is only ever compared with index strings; it never reaches a filesystem call.
- Every v1.x, phase 2 and phase 3 security property stays: no absolute path in any output or error, containment before any FS call, reads through the validated, root-scoped open. A note that is a symlink to a file outside the vault is never indexed or snippeted (`ReadNote` already refuses it; a test pins it for search).
- Bounded outputs (§3.3, §8): every tool has a default limit and a hard cap, and the response stays under `HardCapBytes` (100 KB = 102,400 bytes) whatever the arguments or the vault. An argument above its cap is clamped, and the response says so in `notes`. It is never an error.
- Model- and client-agnostic (§7.9):
  - A description says what the tool returns, its default limit and hard cap, how to address notes and how to get the next page. It uses short imperative sentences and no client-specific wording.
  - Parameters are plain JSON Schema: strings, integers, booleans, enums, and arrays of strings. No nested objects, no `oneOf`/`anyOf`. A list argument is also accepted as a comma-separated string.
  - A result is compact JSON text. Every list result carries `total`, the number returned, whether it was truncated and why, and `next_cursor` when there is more.
  - Read-only tools carry `readOnlyHint` and `idempotentHint` annotations and `destructiveHint: false`.
- Existing tool names do not change and none is removed (renames are phase 6). Where a result must change shape to be bounded, the change is listed under "Breaking changes to record for the phase 6 migration table".
- Paths in output use `/` and are vault-relative. Tests do not hardcode Unix paths or separators. Timing assertions scale their limit under `-race` (a build-tag constant, as `internal/vault/race_on_test.go` does) and are generous on CI; the real numbers are recorded in the PR.
- No regex on user input. No recursion over graph depth (BFS is iterative). No work grows with the square of the vault, of a note or of a node's degree.
- CI runs on ubuntu, macos and windows: tidy check, vet, gofmt and `go test -race` (no `-race` on Windows).

## Review Focus

1. **Hostile and huge input to search.** A 5 MB note of distinct tokens, a 1 MB token with no separator, a combining-mark flood, a note with 100,000 headings, a query of 400 terms or one repeated common term, a cursor of 1 MB, a `seeds` list of 10,000 names. None may take more than a second or grow memory without a bound. (Tests in Tasks 2, 3, 4 and 12.)
2. **Hubs, chains, cliques and cycles in the graph tools.** A note with 50,000 backlinks, a chain of 10,000 notes, a clique of 300 notes, a self-link and a two-note cycle. `query_graph`, `get_neighbors` and `find_path` stay bounded and iterative, and the output says what was left out. (Tasks 5, 6 and 12.)
3. **The index and the corpus drift apart.** After any mix of `Update`, `Remove`, external edits and moves, `search` returns exactly what a fresh `Build` would. (Task 4.)
4. **Typed relations change the graph.** The set of (from, to) pairs must equal the pre-phase-4 one (Obsidian parity, §3.1). A move still rewrites links inside `relations`. A body link and a typed link to the same note are two edges, not one lost. (Task 3.)
5. **A response over the cap.** Long paths, 500 results at the cap, a note whose edges are all capped: every tool is called at its default and at its maximum on the 10k vault, and the text never passes the cap. (Tasks 7 and 12.)
6. **Accents and Unicode forms.** `apagon`/`apagón`/NFD `apagón`, `ñ`, Turkish and German letters that do not decompose, CJK. (Task 2.)

---

## Decisions that bind several tasks

### Search design (**[Q5]**, **[Q10]** at the end)

| Topic | Decision |
|---|---|
| Package | `internal/search` (pure). The index owns the corpus; the vault reads snippets; tools format. A phase 5 memory search is `Index.Search` with a `Filter`, not a second engine. |
| Fields and weights | Title (frontmatter `title`, else first H1, else file name, plus the file name when it differs) and aliases: 5. Tags (frontmatter and inline): 3. Headings: 2. Body: 1. A posting stores the weighted term frequency and a 4-bit mask of the fields that matched (`matched_in`). |
| Tokenization | A term is a run of letters and digits (`unicode.IsLetter`, `IsDigit`); combining marks continue a term and are dropped. Terms are lowercased and have diacritics removed (below). A camelCase term (`refreshToken`) is indexed whole and as its parts. Han, Hiragana and Katakana letters are one term each (no spaces in those scripts). Terms shorter than 2 runes are dropped (not CJK). A raw run over 256 bytes is dropped before any normalization, and a term over 64 bytes is dropped. |
| Folding rule | Lowercase, `norm.NFD`, remove `unicode.Mn`, recompose with `norm.NFC`. ASCII terms take a fast path. `apagon`, `apagón` and the decomposed form fold to `apagon`; `año` folds to `ano` **[Q5]**. Letters that do not decompose (`ß`, `ł`, `ø`, `æ`) stay as written. Cost, measured in a scratch prototype: 0.22 µs per non-ASCII term and 0.005 µs per ASCII term, about +100 ms of build time on a 10,000-note Spanish vault. Queries are folded by the same function. |
| Stopwords | None. BM25 with the non-negative IDF `ln(1 + (N - df + 0.5) / (df + 0.5))` already gives a word found in most notes almost no weight, and this works for Spanish and English without a list. |
| Stemming and prefixes | None in v2 (parked). The description tells the agent to try other word forms. |
| BM25 | `k1 = 1.2`, `b = 0.75`, document length is the token count of the indexed text. Scores are `float64`, shown with 2 decimals. Ties break by path, so order is deterministic. |
| Query | Up to 512 bytes and 16 distinct folded terms; more are dropped and reported. `match=any` (default) scores the sum; `match=all` keeps notes that have every term. No operators, quotes or wildcards; punctuation separates words. With an empty query and at least one filter, results are the filtered notes ordered by date, newest first (`order: "date"`); phase 5 session context uses this. |
| Index layout | `map[term][]posting{doc uint32, tf uint16, mask uint8}` sorted by doc, a per-document list of term ids for removal, and a free list of document ids. `Put` removes the old posting set, then inserts; ids are reused, and insertion into a sorted list is a binary search plus a copy. A global term cap (1,000,000) and per-document caps (1 MiB of body tokenized, 20,000 distinct terms) bound memory. Notes over a cap are indexed in part and counted in the overview. |
| Memory at 10,000 notes | Scratch prototype: 17.5 MB of text, 30,000 distinct terms, 2.06 M postings, **28.7 MB retained heap**, build 350 ms. The 10k test gate is 120 MB total retained heap for the whole index. Notes also keep a title and a 200-byte summary (about 3 MB). The note body is not stored: snippets re-read the file. |
| Query cost | Prototype at 10,000 notes: rare 3 terms 0.02 ms, three head terms 1.4 ms, sixteen head terms 2.3 ms (map accumulator; a `[]float32` indexed by document id is cheaper and the implementation should use it). Removal of 100 notes: 6 ms. |
| Snippets | Re-read the first 256 KiB of the note, strip frontmatter, find the window of at most 200 runes that holds the most distinct query terms (linear two-pointer over match positions), cut on rune and word boundaries, collapse whitespace, mark matches with `**…**`. Fenced code is searchable and may appear in a snippet. When the match was only in the title, tags or headings, or lies past 256 KiB, the snippet is the note's summary and `matched_in` says why. At most `limit` files are read per call. |
| Pagination | One opaque `cursor`: URL-safe base64 of a small JSON (`v`, request fingerprint, and either an offset or an `after` key), at most 512 bytes. Ranked results use an offset (deep paging stops at 1,000; the response says to narrow the query). Lists sorted by a key (orphans, backlinks, files, tags, graph pages, unresolved targets) use `after`, so a note added or removed between pages never shifts the page. A cursor from a different request (fingerprint) or malformed is an error that says to repeat the first call. If the vault changed between pages, ranked results may overlap or skip, and the response says so. |

### Typed relations

- Accepted shapes, under a top-level `relations:` key: a mapping from a name to a string or to a list of strings, in block or flow style. A string may hold wikilinks, embeds or markdown links (`"[[Old decision]]"`, `"[[a]] and [[b]]"`, `"[x](Old.md)"`). A bare string with no link syntax is **not** a target **[Q9]**, as in Obsidian. A number, a boolean, `null`, a nested map or a list of lists is ignored and recorded as an issue.
- The name is normalized: trimmed, lowercased, spaces and `-` become `_`, at most 64 bytes. `links_to` is reserved for plain links; a relation with that name is an issue. Limits: 64 names and 256 targets per note; the rest is ignored and counted as an issue.
- Targets resolve with the same `links.Resolver` as every other link, from the note that declares them, so name-only, path-qualified, aliased and ghost targets behave alike. A typed edge to a missing note is a ghost edge and shows in the unresolved list.
- `Edge` gains `Rel string` (empty is a plain link, shown as `links_to`). Edges dedupe by `(ToKind, To, Rel)`. A body link and a typed link to the same note are two edges. A plain link that appears only inside frontmatter, to a note that is also a typed target of the same note, is dropped: the typed edge replaces it. So the set of (from, to) pairs is the one a plain-link resolver gives.
- `entry.refs` stays the complete list of references: the move planner (`RefSets`) needs every link, including those inside `relations`, to rewrite them. `RefSets` still returns one ref per distinct `(kind, normalized target)`.
- The relations value span is found with a second, cheap `yaml.Node` parse, run only when the frontmatter text contains `relations`. Frontmatter over 256 KiB is not parsed for metadata or relations (it still yields links).
- Outputs show the relation in a `relation` field, omitted when empty. Existing result keys keep their meaning.

### Graph tools

- `query_graph`: seeds are the caller's `seeds` (names or paths, at most 20; unresolved or ambiguous ones are reported in `unresolved_seeds`, with no spelling suggestions, which keeps a 10,000-name list cheap), or the top 5 notes of a BM25 search for `query` (filters apply to seeding only). Then iterative BFS to `depth` (default 2, cap 3), in both directions, over all link kinds, optionally restricted to one relation. Each node expands at most `fanout` neighbors (default 20, cap 50), chosen by query score, then by in-degree, then by path; the rest is counted in the node's `more`. At most 2,000 nodes are visited. Shared-tag hops are off by default **[Q3]**; with `include_tags=true`, a note also reaches up to 3 notes that share a tag held by at most 25 notes, and `why` says so.
- Order and budget: seeds first (by score), then by depth, then by score, then by path. A node's score is its parent's score times 0.6 for a typed edge or 0.5 for a plain one, per hop. The response is cut when the estimated tokens of the JSON reach `max_tokens` (default 2,000, cap 8,000). `truncated`, `omitted_nodes` and a `next` hint (raise `max_tokens`, lower `depth`, pass narrower `seeds`, or call `get_neighbors` on a path) say what was dropped. Edges are only those between returned nodes.
- Token estimate (no tokenizer dependency): an ASCII byte counts 0.25 token and any other rune counts 1, rounded up, applied to the serialized text. So bytes never exceed 4 × tokens, and a budget of 8,000 tokens is at most 32 KB. It over-counts accented and CJK text on purpose.
- `why` is one plain sentence per node: `seed: text match (score 8.41, in title and body)`, `seed: given by the caller`, `links out from <via>`, `linked from <via>`, `supersedes <via>` (typed, either direction named), `shares tag #jwt with <via>`. Each node also has `depth`, `via` and `relation`.
- `get_neighbors`: one note, `direction` out, in or both (default both), `depth` 1 to 3 (default 1), optional `relation`, `limit` 50 (cap 200) and `cursor`. BFS order is depth, then path. Plain notes are expanded; ghosts and attachments appear at depth 1 only, marked by `kind`. At most 10,000 nodes are visited (`visit_capped`). A neighbor reached by several edges lists all its relations.
- `find_path`: BFS, undirected by default (`direction=any`) or following links forward (`out`), optional `relation`, `max_depth` 6 (cap 10), at most 20,000 nodes visited. It returns one path, the first in path-sorted BFS order, with each step's relation and whether the link was followed forwards. `found:false` carries a `reason`: `no_path_within_depth`, `disconnected` (the search was exhausted) or `search_limit_reached`. Names resolve like every other note argument: an ambiguous name is an error that lists the candidates; a missing one suggests close names. A ghost or an attachment is not a note and cannot be an endpoint; the error says which.
- `get_vault_overview`: note, attachment, link, typed-link, unresolved-target and orphan counts; top hubs (distinct neighbors in plus out, self and ghosts ignored); top tags, relations, projects and types; the number of partly indexed notes; `hints` naming the next tool to call. `folder` and `project` scope the note counts and the lists; degree is always measured on the whole graph. Phase 5 adds the pointer to the conventions text.
- Orphans keep their definition (no outgoing edge of any kind and no edge from another note). With a folder filter, only the listing is scoped: a note in the folder that is linked from outside the folder is not an orphan.
- Unresolved links are grouped by target, because lint wants "concepts mentioned without a page": `{target, links, example, sources (up to 5), sources_total}`, sorted by links (most first), then target. The folder filter applies to the source notes. `target` is the normalized key and `example` is the first raw spelling, so the agent knows what to write.
- `get_link_graph` pages over source notes (keyset on path). A page has up to `limit` notes, each with at most 100 outgoing edges (`edges_truncated` on the note otherwise), and stops early at its size budget. `nodes` holds the page's notes (with `project` and `type` when set) and the ghost and attachment targets the page's edges mention. The result carries `format: "obsidian-mcp-graph/1"`. That is the documented export format for the later viewer (§7.6): a consumer concatenates the pages.

### Bounds (default / hard cap), and what happens to each existing tool

| Tool | New or changed | Default / hard cap | Notes |
|---|---|---|---|
| `search_notes` | new | limit 10 / 50 | ranked, snippets, filters, cursor |
| `query_graph` | new | max_tokens 2,000 / 8,000; depth 2 / 3; fanout 20 / 50; seeds 20 | no cursor; `next` hint |
| `get_neighbors` | new | limit 50 / 200; depth 1 / 3 | cursor |
| `find_path` | new | max_depth 6 / 10 | one path |
| `get_vault_overview` | new | top 10 / 25 | small, about 6 KB |
| `list_unresolved_links` | new | limit 50 / 100 | cursor, folder |
| `get_orphaned_notes` | changed | limit 100 / 500 | adds `folder`, `limit`, `cursor`, `total`, `next_cursor` |
| `get_backlinks`, `get_outgoing_links` | changed | limit 100 / 500 | add `limit`, `cursor`, `total`, `next_cursor`, `relation` |
| `get_link_graph` | changed | limit 100 notes / 500 | paginated, see above |
| `get_linked_mentions` | changed | limit 20 / 100, scan cap 400 candidate notes | now unlinked mentions only (**[Q8]**); cursor |
| `search_vault` | kept, bounded | limit 50 / 200 | same keys, ranked on the new engine (**[Q1]**); description points to `search_notes` |
| `list_vault_files` | changed | limit 200 / 1,000 | adds `folder`, `limit`, `cursor`, `total` |
| `list_all_tags` | changed | limit 200 / 1,000 | sorted; from the index; cursor |
| `get_notes_by_tag` | changed | limit 100 / 500 | from the index; cursor |
| `get_note` | changed | max_bytes 65,536 / 90,000 | adds `offset`, `max_bytes`, `truncated`, `size`, `next_offset` (**[Q2]**) |
| `get_frontmatter` | changed | refuses over 90,000 bytes | error says to use `get_note` |
| `get_note_metadata` | changed | 50 outgoing and 50 backlinks | adds `outgoing_total`, `backlinks_total`, `*_truncated`; lists are deduped by path |
| `list_canvases` | changed | limit 200 / 1,000 | cursor |
| `get_canvas` | changed | limit 100 nodes / 300 | cursor; a node's text is cut at 500 characters (`text_truncated`) |
| `rename_tag` | changed | reported file lists 100 each | exact counts stay (`notes_updated`, `failed_total`) |
| `move_note` | changed | `updated`, `failed`, `warnings` 100 each | exact counts added |
| `create_note`, `append_to_note`, `patch_note`, `update_frontmatter`, `delete_note`, `edit_section` | unchanged | result is `{success, path, version}` | already tiny |

The final tool count is 28 (22 plus six). `get_neighbors` at depth 1 overlaps `get_backlinks` and `get_outgoing_links`, and `search_notes` overlaps `search_vault`; phase 6 merges them and records it in the migration table.

### Breaking changes to record for the phase 6 migration table

1. `search_vault`: matching changes from substring to whole-word (folded) terms, and results are ranked and capped (50 by default, 200 at most). Keys stay: `matches`, `count`, plus `total`, `truncated`, `next_cursor`.
2. `get_linked_mentions`: the old tool matched any substring of the note name, wikilinks included. The new one returns whole-word mentions in notes that do not link to the target.
3. `get_link_graph`: no longer the whole graph. It is a page. `nodes` holds the page's notes and the ghosts and attachments its edges reach, not every node. `node_count` and `edge_count` count the page.
4. `get_note`: a note over 65,536 bytes is returned in part by default (`truncated: true`, with `next_offset`), unless `max_bytes` is raised (cap 90,000).
5. `list_vault_files`, `get_orphaned_notes`, `get_backlinks`, `get_outgoing_links`, `list_all_tags`, `get_notes_by_tag`, `list_canvases`, `get_canvas`: capped at their default limit. `count` is the number returned; `total` is the full count. Under the default limit nothing changes.
6. `list_all_tags` is sorted, and the tag tools now follow the same tag rules as `rename_tag`: tags inside code are ignored, and tags with non-ASCII letters (`#acción`) are found (**[Q6]**).
7. `get_note_metadata`: `outgoing` and `backlinks` hold up to 50 distinct paths each.
8. `rename_tag` and `move_note` reports are capped at 100 entries per list, with exact counts added.
9. Outputs gain a `relation` field on edges (additive).

---

## File Structure

| File | Responsibility |
|---|---|
| `internal/testvault/gen.go`, `adversarial.go`, `race_on.go`, `race_off.go` (new) | Deterministic 10k-note vault, the adversarial vault, and the race-detector constant for tests of every package. |
| `internal/search/fold.go`, `analyze.go`, `corpus.go`, `snippet.go`, `tokens.go` (new) | `Fold`, `Tokenize`, `Analyze`, `ParseQuery`, `Corpus` (BM25), `Snippet`, `EstimateTokens`. |
| `internal/markdown/relations.go` (new) | `ParseRelations`, `NormalizeRelationName`. |
| `internal/markdown/tags.go` (modify) | `NoteTags`: code-masked, Unicode tags, the rules of `rename_tag`. |
| `internal/index/index.go` (modify) | `Edge.Rel`, `entry` metadata and prepared document, parse outside the lock, corpus upkeep, bounded read, refresh-free query siblings. |
| `internal/index/meta.go`, `filter.go`, `search.go` (new) | `Meta`, `Filter`, `SearchOptions`, `Search`, `ListNotes`, tag queries. |
| `internal/index/traverse.go`, `overview.go`, `lists.go`, `graphpage.go` (new) | `Neighbors`, `ShortestPath`, `Expand`, `Overview`, `OrphansIn`, `UnresolvedTargets`, `GraphPage`. |
| `internal/index/testdata/relvault/**` (new) | Fixture with typed relations in every accepted and rejected shape. |
| `internal/vault/query.go`, `graphquery.go`, `mentions.go` (new) | `Search`, `Neighbors`, `ShortestPath`, `Overview`, lists, `QueryGraph`, `Mentions`; one refresh per call. |
| `internal/vault/graph.go`, `address.go`, `io.go`, `tags.go` (modify) | Single refresh, `addressNote` without refresh, bounded head read, tags from the index. |
| `internal/tools/respond.go`, `params.go`, `cursor.go`, `schema.go` (new) | `addTool` guard, caps, argument helpers, cursor, schema and annotation helpers. |
| `internal/tools/agent_tools.go`, `agent_graph_tools.go` (new) | The six new tools. |
| `internal/tools/graph_tools.go`, `read_tools.go`, `tag_tools.go`, `write_tools.go` (modify) | Bounded and paginated existing tools. |
| `internal/tools/sweep_test.go` (modify) | 28 tools; array arguments are swept; every tool at default and maximum arguments stays under the cap. |
| `Makefile`, `README.md`, `cmd/obsidian-mcp/main.go` (modify) | `bench` target, tool docs and limits, `WithRecovery`, tool count. |

---

### Task 1: Synthetic vault generator and 10k baseline

**Files:**
- Create: `internal/testvault/gen.go`, `adversarial.go`, `race_on.go`, `race_off.go`, `gen_test.go`
- Modify: `internal/index/bench_test.go` (use the generator; add the 10k benchmarks), `Makefile` (`bench` target)

**Interfaces:**
- Produces:
```go
type Options struct{ Notes, Folders int; Seed uint64; Linked bool } // Linked false: no links, no frontmatter
type Stats struct{ Notes, Links, Ghosts int; Bytes int64; Hubs []string } // Hubs: paths with 500+ backlinks
func Generate(tb testing.TB, root string, o Options) Stats
type Case struct{ Name, Path, What string }
func Adversarial(tb testing.TB, root string) []Case
const RaceEnabled bool // race_on.go / race_off.go, build-tagged
```
- `Generate` is deterministic (`math/rand/v2` PCG with `Seed`). A note is 0.5 to 3 KB of a bilingual vocabulary: about 400 embedded English and Spanish words (many with accents: `apagón`, `decisión`, `año`) drawn with a Zipf law, plus generated rare terms to reach about 30,000 distinct terms. 12% of notes have frontmatter (`project` from 20 values, `type` from 6, `status`, `updated` spread over two years, 1 to 4 `tags` from 200 Zipf-drawn, `title`); 3% also have `relations`. Each note has 3 to 10 wikilinks chosen by preferential attachment, so a few hubs have hundreds of backlinks; 2% of links are to names that do not exist (ghosts, from a pool of 300) and 1% to attachments.
- `Adversarial` writes, each in its own folder: a 5 MB note of distinct tokens; a 1 MB single token; a combining-mark flood; a note with 100,000 headings; a note with 100,000 distinct `[[x]]` links; 10,000 notes linking one hub; a chain of 2,000 notes; a clique of 300 notes; a self-linking note and a two-note cycle; a note of 50,000 tags; NFD file names; a symlink to a file outside the vault.

- [ ] **Step 1: Write the failing tests** in `internal/testvault/gen_test.go`
  - `TestGenerateDeterministic`: two runs into two roots give byte-identical trees (compare a hash of every path and content).
  - `TestGenerateShape` (10,000 notes, skipped with `-short`): about 12% have frontmatter, at least 20 distinct projects, Spanish accented words appear, and `Stats.Hubs` is not empty.
  - `TestAdversarialWrites`: every `Case` path exists; the 5 MB note is at least 5 MB; no case writes outside `root`.
- [ ] **Step 2:** `go test ./internal/testvault -v`. Expected: FAIL (undefined).
- [ ] **Step 3:** Implement. Rewrite `genVault` in `internal/index/bench_test.go` to call `testvault.Generate` with the existing seed and sizes, so `BenchmarkBuild5k`, `BenchmarkRefreshNoChange5k` and `BenchmarkOrphans5k` keep their meaning, and add `BenchmarkBuild10k`, `BenchmarkRefreshNoChange10k`, `BenchmarkOrphans10k` and `BenchmarkUpdate10k`. Add the Makefile target `bench`: `go test -run '^$' -bench . -benchmem ./internal/...`.
- [ ] **Step 4:** `go test -race ./...` and `GOOS=windows go vet ./...` pass.
- [ ] **Step 5:** Record the baseline in the commit message. The existing harness, bumped to 10,000 notes in a scratch copy on an Apple M5 Pro, gave: Build 553 ms, RefreshNoChange 46 ms (a stat walk, paid by every query), Orphans 55 ms (it refreshes), Update of one note 12 ms (the `in` map is rebuilt on every `Update`). Commit: `test: deterministic 10k-note and adversarial vault generators, 10k benchmarks`

---

### Task 2: `internal/search` (fold, tokenize, BM25 corpus, snippets, token estimate)

**Files:**
- Create: `internal/search/fold.go`, `analyze.go`, `corpus.go`, `snippet.go`, `tokens.go`, and `fold_test.go`, `analyze_test.go`, `corpus_test.go`, `snippet_test.go`, `tokens_test.go`

**Interfaces:**
- Produces:
```go
func Fold(s string) string                          // lowercase, NFD, drop Mn, NFC
func Tokenize(text string, emit func(term string))  // the rules in "Search design"
const (MaxQueryBytes = 512; MaxQueryTerms = 16; MaxBodyBytes = 1 << 20; MaxTermsPerDoc = 20000)
type Field uint8 // FieldTitle, FieldTags, FieldHeadings, FieldBody
type Fields struct{ Title string; Aliases, Tags, Headings []string; Body string }
type Prepared struct{ /* weighted term frequencies, field masks, length; opaque */ Partial bool }
func Analyze(f Fields) Prepared                     // pure; applies the per-document caps
func ExtractHeadings(body string) []string          // linear ATX scanner over markdown.MaskCode
type Query struct{ Terms []string; All bool }
type QueryInfo struct{ Dropped int; Truncated bool }
func ParseQuery(q string, all bool) (Query, QueryInfo)
type Limits struct{ MaxTerms int }                  // default 1,000,000
type Corpus struct{ /* not safe for concurrent use: the Index holds its lock */ }
func NewCorpus(l Limits) *Corpus
func (c *Corpus) Put(key string, p Prepared)        // replaces key
func (c *Corpus) Delete(key string)
type Hit struct{ Key string; Score float64; Fields uint8 }
func (c *Corpus) Search(q Query, accept func(key string) bool, top int) (hits []Hit, total int)
type Stats struct{ Docs, Terms, Postings, DroppedTerms int }
func (c *Corpus) Stats() Stats
func Snippet(body string, terms []string, maxRunes int) (text string, matched bool)
func EstimateTokens(s string) int
```
- `ExtractHeadings` does not use `markdown.Headings`: that parser has a quadratic section-end scan (parked from phase 3) that a hostile note with 100,000 headings would turn into a stall in the indexer.
- `Search` returns the top `top` hits by score (ties by key) and the exact count of accepted notes that matched.

- [ ] **Step 1: Write the failing tests.**
  - `TestFold`: `Apagón`, the NFD spelling, `ÉCOLE`, `año` give `apagon`, `apagon`, `ecole`, `ano`; `Straße`, `Łódź` keep `ß` and `ł`; an ASCII term is returned unchanged.
  - `TestTokenize`: Spanish with `¿`, `¡` and `.`; `refreshToken` gives `refreshtoken`, `refresh`, `token`; `snake_case_name` and `kebab-name` split; `v1.2` gives `v1` (the `2` is too short); URLs split on punctuation; Han text gives one term per character; an emoji separates words; invalid UTF-8 never panics and splits words.
  - `TestTokenizeLimits`: a 300-byte run is dropped, a 70-byte term is dropped, a combining-mark flood of 1 MB costs under 200 ms and gives no term over the limits.
  - `TestAnalyzeCaps`: 5 MB of distinct tokens gives at most `MaxTermsPerDoc` terms and `Partial` true, in under 1 s (limit scaled by `testvault.RaceEnabled`); a body past `MaxBodyBytes` is cut on a rune boundary.
  - `TestBM25`: a title hit beats a body hit with the same count; a tag hit beats a heading hit beats a body hit; a rarer term outweighs a common one; a shorter note beats a longer one with the same count; a term in every note scores more than 0 and less than a rare one; ties resolve by key; `Fields` mask lists the fields that matched.
  - `TestSearchAnyAll`: `all` needs every term; `any` ranks notes with more terms higher; an unknown term in `all` gives zero hits.
  - `TestParseQuery`: 400 words give 16 terms and `Dropped > 0`; a query over 512 bytes is cut on a rune boundary; empty, punctuation-only and invalid UTF-8 queries give no terms and no panic.
  - `TestCorpusIncrementalEqualsRebuild`: for 200 random sequences of `Put`, `Delete` and re-`Put` of 50 documents, `Search` of 20 queries gives the same hits and totals as a corpus built fresh from the final documents, and `Stats().Postings` is equal. Document ids are reused.
  - `TestCorpusTermCap`: with `MaxTerms` set to 1,000, unseen terms past it are not indexed and `DroppedTerms` counts them.
  - `TestSearchCommonTermCost`: 10,000 documents that all hold the 16 query terms; `Search` takes under 100 ms (scaled for race), and a `top` of 10 allocates no more than a small constant per document.
  - `TestSnippet`: the window holds the most distinct terms; a cut never splits a multi-byte rune or a word; matches are wrapped in `**`; whitespace and CRLF collapse; a body of 20 MB is handled in linear time (under 200 ms); no match gives `matched=false`.
  - `TestEstimateTokens`: empty is 0; 4 ASCII bytes are 1; a Spanish sentence with accents is at least `len/4` and at most `len`; 8,000 tokens' worth of any text is at most 32,000 bytes (the property `bytes <= 4*tokens`).
  - `FuzzTokenize`, `FuzzParseQuery`, `FuzzSnippet`: never panic; every term is valid UTF-8 within the length limits; a snippet is valid UTF-8 and within `maxRunes` plus the marker bytes.
- [ ] **Step 2:** `go test ./internal/search -v`. Expected: FAIL (undefined).
- [ ] **Step 3:** Implement. Use a slice accumulator indexed by document id for scoring, and a bounded heap for the top hits.
- [ ] **Step 4:** `go test -race ./internal/search` passes; run each fuzz target for 30 s locally and commit the seed corpora; `go vet ./...` and `GOOS=windows go vet ./...` clean.
- [ ] **Step 5:** Commit: `feat(search): fold, tokenize and rank notes with BM25, with bounded snippets`

---

### Task 3: Typed `relations` edges

**Files:**
- Create: `internal/markdown/relations.go`, `internal/markdown/relations_test.go`, `internal/index/testdata/relvault/**`
- Modify: `internal/index/index.go` (+ `index_test.go`), `internal/tools/graph_tools.go` (+ `graph_tools_test.go`: the `relation` field only)

**Interfaces:**
- Produces:
```go
// markdown
type Relation struct{ Name, Value string } // one string under relations:, Name normalized
type RelationIssue struct{ Key, Reason string }
func NormalizeRelationName(s string) (string, bool)
func ParseRelations(content string) (rels []Relation, span [2]int, issues []RelationIssue) // span: byte range of the relations value in content, [0,0] when none
// index
type Edge struct{ /* existing fields */ Rel string }       // "" is a plain link
```
- `parse` also runs `markdown.ParseRelations`, runs `links.Extract` on each relation value to get its refs (with the offsets of the value inside the content), and keeps each ref with its `Rel`. The dedupe key becomes `(kind, normalized target, self, rel)`. `resolve` dedupes edges by `(ToKind, To, Rel)` and drops a plain edge whose every occurrence is inside frontmatter and whose target is also a typed target of the same note. `RefSets` collapses to one ref per `(kind, normalized target)`, as its documentation promises.
- Frontmatter over 256 KiB (`maxFrontmatterBytes`) is not parsed for `Frontmatter` or relations.
- `graph_tools.go`: `backlinkJSON`, `outLinkJSON` and `edgeJSON` get `Relation string `json:"relation,omitempty"``. Nothing else changes in this task.

- [ ] **Step 1: Write the failing tests.**
  - `markdown`: `TestParseRelationsShapes` (block list, flow list, flow map on one line, scalar, scalar with two links, markdown-link value, nested map, number, bool, `null`, empty list, a duplicate key, a value with no link) with the exact `Relation` and `RelationIssue` lists; `TestNormalizeRelationName` (`Caused By`, `caused-by`, `CAUSED_BY` give `caused_by`; `links_to` and an empty or 65-byte name are rejected); `TestRelationsSpan` (block and flow styles, CRLF, BOM-prefixed note); `TestRelationsLimits` (65 names and 300 targets keep 64 and 256 and add one issue); `TestRelationsYAMLAliasBomb` (nested anchors and aliases return an error or issues in under 100 ms, never a hang).
  - `index`: `TestTypedEdgeResolves` over `relvault` (name-only, path-qualified, aliased `[[X|a]]`, markdown-link and ghost targets, each resolved from the declaring note's folder); `TestTypedAndBodyLinkCoexist` (two edges to one note, `Rel` `supersedes` and empty); `TestTypedSubsumesFrontmatterOnlyPlainLink` (a `related: "[[X]]"` property and `supersedes: [[X]]` give one typed edge; add a body `[[X]]` and the plain edge returns); `TestPairSetUnchangedByRelations` (the set of `(From, To)` pairs of every `relvault` note equals the pair set computed with relations ignored, and over the existing `linkvault` the full edge list is identical to before, ghosts and ambiguity included); `TestTypedBacklinks` (`Backlinks` lists the typed edge with its `Rel`); `TestTypedSelfRelation` (a self-typed edge is not a backlink); `TestRelationNoteNotOrphan`; `TestRefSetsKeepsContract` (one ref per kind and target, relation links included); `TestOversizedFrontmatterSkipped`.
  - `vault`: `TestMoveRewritesRelationLinks` in `move_test.go`: after `MoveNote` of the target, the link inside `relations` is rewritten and the typed edge still exists.
  - `tools`: `TestRelationFieldInOutgoingAndBacklinks`.
- [ ] **Step 2:** Run the new tests. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** `go test -race ./...` passes, `TestMoveFixtureRoundTrip` included.
- [ ] **Step 5:** Commit: `feat(index): typed edges from frontmatter relations`

---

### Task 4: Note metadata, search corpus and filters in the index

**Files:**
- Create: `internal/index/meta.go`, `filter.go`, `search.go`, `search_test.go`
- Modify: `internal/index/index.go`, `internal/markdown/tags.go` (+ `tags_test.go`), `internal/vault/io.go` (head read, `statWalkHook`)

**Interfaces:**
- Consumes: Task 2 (`search`), Task 3 (`Rel`, parse changes).
- Produces:
```go
// markdown
func NoteTags(content string, fm map[string]any) []string // code masked; the tag rules of rename_tag; frontmatter tags and tag
// index
type Meta struct{ Title, Summary, Project, Type, Status string; Tags []string; Updated time.Time; Partial bool }
type Filter struct{ Folder, Project, Type, Status string; Tags []string; Since, Until time.Time }
func (f Filter) Normalize() (Filter, error)            // trims, rejects "..", at most 10 tags
type SearchOptions struct{ Query string; All bool; Filter Filter; Limit, Offset int }
type SearchHit struct{ Path string; Score float64; Fields []string; Meta Meta; Date time.Time }
type SearchResult struct{ Hits []SearchHit; Total int; Terms []string; DroppedTerms int; Order string } // Order "relevance" or "date"
func (ix *Index) Search(o SearchOptions) SearchResult  // does not refresh
func (ix *Index) ListNotes(f Filter, newestFirst bool, offset, limit int) (paths []string, total int)
func (ix *Index) NoteMeta(path string) (Meta, time.Time, bool)   // the time is Updated, else the file modification time
func (ix *Index) TagCounts(f Filter) []TagCount        // sorted by tag
func (ix *Index) NotesByTag(tag string) []string       // sorted, exact tag
type BoundedSource interface{ ReadNoteHead(path string, max int) (content string, partial bool, err error) }
```
- `Meta` rules: title is frontmatter `title`, else the first H1 outside code, else the file name without `.md`. The summary is the first 200 bytes of the body after frontmatter, headings and blank lines skipped, cut on a rune boundary. Project, type and status are frontmatter strings (trimmed). `Updated` is frontmatter `updated`, as a string in RFC 3339 or `2006-01-02` or as the `time.Time` that YAML produces; anything else is zero. The folder filter is a prefix match on whole segments, using `markdown.Key` (case-insensitive, NFC), so `Memory/API` matches `memory/api/x.md` and not `memory/api2/x.md`. A tag filter is case-insensitive and `a` also matches `a/b`. `Since` and `Until` are inclusive; a date-only value covers its whole UTC day.
- `parse` is split in two: `prepare(path, content)` is pure and runs outside `ix.mu`; only the map and corpus updates run under it, in `apply`, `Update` and `Remove`. When the source implements `BoundedSource`, the index reads at most 8 MiB per note and marks the note `Partial`; `vault.Vault` implements it with the same root-scoped open as `readValidated`. A test hook `statWalkHook` in `StatNotes` counts walks.
- A tag index (`tag -> paths`) is rebuilt in `reindex`, which already walks every note.

- [ ] **Step 1: Write the failing tests** (`index` uses `newFake` and `build`; `markdown` table tests).
  - `TestSearchFoldsAccents`: `apagon` finds a note with `apagón`, and the reverse; a note whose text is NFD matches both.
  - `TestSearchFieldWeights`: a note with the term in its title ranks above one with it in the body; tags and headings in between.
  - `TestSearchFilters`: a table over folder (case, NFC, `memory/api2` not matching `memory/api`, trailing slash), project, type, status, tags (hierarchical, case-insensitive, two tags are an AND), `since` and `until` (frontmatter `updated` as string, as YAML timestamp, and the file modification time as fallback), and filters combined with an empty query (`Order` is `date`).
  - `TestSearchIncrementalEqualsRebuild`: after a random mix of `Update`, `Remove` and external edits followed by `Refresh`, 30 queries give the same hits, scores and totals as `Build` on the final state (property test, 100 sequences).
  - `TestSearchAfterMoveAndDelete`: the old path is gone from the results, the new one is found.
  - `TestUnreadableNoteIsSearchableByName`: an unreadable note is indexed as empty, so its title is still its file name.
  - `TestMetaTitleOrder` (frontmatter, H1, name; an H1 inside a fence is ignored); `TestMetaSummary` (skips frontmatter and headings; rune-safe); `TestMetaDateForms`.
  - `TestPartialNoteIsFlagged`: with a source that implements `BoundedSource`, a note over 8 MiB is indexed from its first 8 MiB, `Partial` is true, and its links before the cut still resolve.
  - `TestParseOutsideLock` (race): while a `Refresh` indexes 2,000 new notes, 8 goroutines call `Search` and `Outgoing`; the longest lock hold is under 100 ms.
  - `markdown`: `TestNoteTags` (inline tags in code and fences are ignored; `#acción`; `#a/b`; `#123` is kept as `rename_tag` does; frontmatter `tags` as list, string and `tag`); `TestNoteTagsMatchRenamer` (every tag `NoteTags` returns for the `linkvault` and tags fixtures is one `RenameNote` would rename).
  - `TestTagCountsAndNotesByTag`, `TestFilterNormalizeRejects` (`..`, absolute-looking folder, 11 tags, bad date order).
- [ ] **Step 2:** Run the tests. Expected: FAIL.
- [ ] **Step 3:** Implement. Existing query methods (`Outgoing`, `Backlinks`, `Orphans`, `Graph`) keep refreshing and delegate to refresh-free `...Locked` bodies that the new methods share.
- [ ] **Step 4:** `go test -race ./...` passes; the phase 1 benchmarks show Build within 2x of Task 1's baseline (the search corpus adds about 350 ms at 10k).
- [ ] **Step 5:** Commit: `feat(index): note metadata, BM25 corpus and filtered search, kept in step with every update`

---

### Task 5: Graph queries in the index

**Files:**
- Create: `internal/index/traverse.go`, `overview.go`, `lists.go`, `graphpage.go`, and `traverse_test.go`, `overview_test.go`, `lists_test.go`, `graphpage_test.go`

**Interfaces:**
- Consumes: Tasks 3 and 4 (`Edge.Rel`, `Filter`, `Meta`, the tag index).
- Produces:
```go
type Direction int // DirOut, DirIn, DirBoth
type NeighborOptions struct{ Direction Direction; Depth int; Relation string; MaxVisit int }
type Neighbor struct{ Path string; Kind NodeKind; Depth int; Via string; Relations []string; Forward bool }
func (ix *Index) Neighbors(path string, o NeighborOptions) (items []Neighbor, visitCapped bool)
type PathOptions struct{ Directed bool; Relation string; MaxDepth, MaxVisit int }
type PathStep struct{ From, To, Relation string; Forward bool }
type PathResult struct{ Found bool; Steps []PathStep; Reason string; Visited int }
func (ix *Index) ShortestPath(from, to string, o PathOptions) PathResult
type Seed struct{ Path string; Score float64 }
type ExpandOptions struct{ Direction Direction; Depth, FanOut, MaxVisit int; Relation string; IncludeTags bool; Score func(path string) float64 }
type Reached struct{ Path string; Depth int; Score float64; Via, Relation string; Forward, ViaTag bool; More int }
func (ix *Index) Expand(seeds []Seed, o ExpandOptions) (nodes []Reached, edges []Edge, visited int)
type OverviewOptions struct{ Filter Filter; Top int }
type Overview struct{ /* counts, Hubs, TopTags, Relations, Projects, Types, Partial */ }
func (ix *Index) Overview(o OverviewOptions) Overview
func (ix *Index) OrphansIn(f Filter) []string          // sorted; Orphans() is OrphansIn(Filter{})
type Unresolved struct{ Target, Example string; Links int; Sources []string; SourcesTotal int }
func (ix *Index) UnresolvedTargets(f Filter) []Unresolved // sorted by Links desc, then Target
type GraphPage struct{ Notes []PageNote; Nodes []GraphNode; Edges []Edge; TotalNotes int; Next string }
func (ix *Index) GraphPage(f Filter, after string, limit, maxEdgesPerNote int) GraphPage
```
- None of these refreshes. `Neighbors`, `ShortestPath` and `Expand` are iterative (a slice queue, a visited map), never recursive. A hub's neighbors are selected with a bounded heap, so a node of degree 50,000 costs `O(degree log fanout)`.
- `ShortestPath` takes the lexicographically smallest predecessor among those at the same depth, so the same input always gives the same path.

- [ ] **Step 1: Write the failing tests** (a `fakeSource` graph builder and the `relvault` fixture).
  - `TestNeighborsDepthAndDirection` (out, in, both; depth 1 to 3; BFS order depth then path; `Via` is the nearest parent); `TestNeighborsRelationFilter` (`links_to` selects plain edges, `supersedes` typed ones); `TestNeighborsMultipleRelations`; `TestNeighborsCycleAndSelfLink` (each note once, never itself); `TestNeighborsGhostAndAttachmentAtDepthOne`; `TestNeighborsHubBounded` (50,000 backlinks, `MaxVisit` 10,000: `visitCapped` true, under 200 ms).
  - `TestShortestPath`: directed and undirected; no path (`disconnected`); `no_path_within_depth`; `search_limit_reached`; `from == to` is found with no steps; ties give the same path on 20 runs; relation filter; a 10,000-note chain at `MaxDepth` 10,000 internally returns without recursion (guard `MaxDepth` at the tool layer).
  - `TestExpandBudgetOrderInputs`: seeds always come first; scores decay by 0.6 and 0.5 per hop; `More` counts the neighbors cut by `FanOut`; a 300-note clique with `FanOut` 20 visits at most 300 nodes and returns bounded edges; `IncludeTags` reaches only tags held by at most 25 notes and at most 3 notes per seed.
  - `TestOverviewMatchesBruteForce`: on the `linkvault` and `relvault` fixtures, every count equals a count computed by a straightforward loop in the test; `TestHubsIgnoreSelfAndGhosts`; `TestOverviewScopedByFolderAndProject`.
  - `TestOrphansInFolder` (a note in the folder linked from outside is not an orphan; the unfiltered list equals `Orphans()`); `TestUnresolvedGroupsByTarget` (one entry for `[[Ghost]]` and `[[ghost.md]]`, `Example` is the first spelling, at most 5 sources, `SourcesTotal` exact); `TestUnresolvedFolderFilterIsSourceFolder`; `TestUnresolvedIncludesTypedGhosts`.
  - `TestGraphPageConcatenationEqualsGraph`: following `Next` until empty yields every note and every edge of `Graph()`, except edges cut by `maxEdgesPerNote` (flagged on the note); `TestGraphPageStableUnderInsertion` (a note added between pages neither repeats nor skips one); `TestGraphPageNodesHaveProjectAndType`.
- [ ] **Step 2:** Run the tests. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** `go test -race ./...` passes. Add `BenchmarkNeighbors10k`, `BenchmarkShortestPath10k`, `BenchmarkOverview10k`, `BenchmarkUnresolved10k` and `BenchmarkGraphPage10k` to `internal/index/bench_test.go`; record the numbers in the commit message.
- [ ] **Step 5:** Commit: `feat(index): neighbors, shortest path, bounded expansion, overview and paginated lists`

---

### Task 6: Vault layer: one refresh per call, search, query_graph, mentions

**Files:**
- Create: `internal/vault/query.go`, `graphquery.go`, `mentions.go`, and `query_test.go`, `graphquery_test.go`, `mentions_test.go`
- Modify: `internal/vault/graph.go`, `address.go`, `io.go`

**Interfaces:**
- Consumes: Tasks 4 and 5.
- Produces:
```go
type SearchRequest struct{ Query string; All bool; Filter index.Filter; Limit, Offset int }
type SearchPage struct{ Hits []SearchHitOut; Total int; Terms []string; DroppedTerms int; Order string }
type SearchHitOut struct{ index.SearchHit; Snippet string; SnippetFrom string } // SnippetFrom: "body" or "summary"
func (v *Vault) Search(ctx context.Context, r SearchRequest) (SearchPage, error)

type GraphQueryRequest struct {
    Query string; Seeds []string; Filter index.Filter
    Depth, FanOut, MaxTokens int; Relation string; IncludeTags bool
}
type QueryNode struct{ Path, Title, Why, Via, Relation, Snippet string; Depth int; Score float64; More int; Tags []string }
type QueryEdge struct{ From, To, Relation string }
type GraphQueryResult struct {
    Seeds []string; SeedProblems []SeedProblem; Nodes []QueryNode; Edges []QueryEdge
    Visited, EstimatedTokens, OmittedNodes int; Truncated bool; Notes []string
}
func (v *Vault) QueryGraph(ctx context.Context, r GraphQueryRequest) (GraphQueryResult, error)

func (v *Vault) Neighbors(arg string, o index.NeighborOptions) (string, []index.Neighbor, bool, error) // canonical path first
func (v *Vault) ShortestPath(from, to string, o index.PathOptions) (index.PathResult, error)
func (v *Vault) Overview(f index.Filter, top int) (index.Overview, error)
func (v *Vault) OrphansIn(f index.Filter) ([]string, error)
func (v *Vault) UnresolvedTargets(f index.Filter) ([]index.Unresolved, error)
func (v *Vault) GraphPage(f index.Filter, after string, limit, maxEdges int) (index.GraphPage, error)
func (v *Vault) ListNotesPage(f index.Filter, after string, limit int) (paths []string, total int, next string, err error)
type Mention struct{ Path, Snippet string }
func (v *Vault) Mentions(ctx context.Context, arg string, offset, limit int) (self string, items []Mention, nextOffset, candidates, scanned int, err error)
func (v *Vault) ReadNoteHead(path string, max int) (string, bool, error) // validated, root-scoped, at most max bytes
```
- One refresh per call: each method calls `ix.Refresh()` once, then addresses its note arguments with `addressNote(arg, false)` (the refactor of `AddressNote`, which keeps its own refresh) and uses the refresh-free index queries. `GetOrphanedNotes` and `BuildLinkGraph` lose their duplicate `Refresh` calls (deferred since phase 1: they stat-walked twice).
- `Search` reads at most `Limit` files, each through `ReadNoteHead(path, 256 KiB)`, and checks `ctx` between reads.
- `QueryGraph` seeds from `r.Seeds` through `ix.Address` (no suggestions: a caller with 10,000 bad names must not trigger 10,000 spelling searches), or from `Search`. Explicit seeds are capped at 20. It expands with `Expand` (visit cap 2,000), then fills the budget in order, reading a snippet only for nodes that still fit: seeds get a query snippet, others use their summary, so a non-seed costs no file read. The budget is measured with `search.EstimateTokens` on each node's and edge's JSON. At least the first seed is always returned.
- `Mentions`: take the folded terms of the note's file name, intersect the posting lists of those terms through the corpus (rarest first), drop the note itself and every note with an edge to it, order by score, then verify candidates by reading each (`ReadNoteHead`) and checking the terms occur as consecutive words. It stops at `limit` verified notes or 400 scanned candidates, and returns the offset to continue from.

- [ ] **Step 1: Write the failing tests.**
  - `TestOneStatWalkPerCall`: with `statWalkHook` counting walks, every method above and `NoteBacklinks`, `NoteOutgoingLinks`, `GetOrphanedNotes` and `BuildLinkGraph` perform exactly one walk of the notes.
  - `TestVaultSearchSnippet` (marks, window, summary fallback when the match is in the title only), `TestVaultSearchPagesCoverAll` (pages by offset concatenate to one big page), `TestVaultSearchSkipsOutsideSymlink` (the sweep's `out.md`, a symlink to a file outside the vault holding `secret`: a search for `secret` finds nothing and no result contains it), `TestSearchSnippetReadIsBounded` (a 30 MB note: the snippet read returns at most 256 KiB, in under 100 ms), `TestSearchCancelled`.
  - `TestQueryGraphSeedsFromQuery` and `...ExplicitSeeds` (names, paths, an ambiguous name and a missing one reported in `SeedProblems` without suggestions, none valid is an error); `TestQueryGraphWhy` (each of the sentences in "Graph tools"); `TestQueryGraphBudget` (for `MaxTokens` 200, 2,000 and 8,000: `EstimatedTokens <= MaxTokens`, seeds first, `Truncated` and `OmittedNodes` set when cut, the first seed always present); `TestQueryGraphHubFanOut` (a seed with 5,000 links returns 20 neighbors and `More` 4,980); `TestQueryGraphRelationAndDepth`; `TestQueryGraphIncludeTags`; `TestQueryGraphNoFileReadsForNonSeeds` (count `readNoteHook` calls: at most the seed count).
  - `TestMentionsUnlinkedOnly` (a note that links to the target is excluded; a note that says the name in other case or with other accents is found; a name inside a longer word is not); `TestMentionsScanCapReported`; `TestMentionsPaginate`.
  - `TestNeighborsAmbiguousName` (error lists candidates), `TestShortestPathGhostEndpoint` (the error names it as an unresolved target), `TestOverviewNoReads` (zero `ReadNote` calls after the index is built).
- [ ] **Step 2:** Run the tests. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** `go test -race ./...` passes.
- [ ] **Step 5:** Commit: `feat(vault): search, budgeted graph query and unlinked mentions, one refresh per call`

---

### Task 7: Tool foundations, `search_notes`, `get_vault_overview`

**Files:**
- Create: `internal/tools/respond.go`, `params.go`, `cursor.go`, `schema.go`, `agent_tools.go`, and `respond_test.go`, `params_test.go`, `cursor_test.go`, `agent_tools_test.go`
- Modify: `internal/tools/graph_tools.go`, `read_tools.go`, `write_tools.go`, `tag_tools.go` (mechanical: `s.AddTool` becomes `addTool`; annotations on read tools), `internal/tools/sweep_test.go`, `cmd/obsidian-mcp/main.go` (`server.WithRecovery()`)

**Interfaces:**
- Produces:
```go
const HardCapBytes = 100 * 1024
func addTool(s *server.MCPServer, t mcp.Tool, h server.ToolHandlerFunc) // wraps h: a result over HardCapBytes becomes an error result
func readOnly(t mcp.Tool) mcp.Tool                                      // readOnlyHint, idempotentHint, destructiveHint false, openWorldHint false
type cursor struct{ Fp string; Off int; After string }
func encodeCursor(c cursor) string
func decodeCursor(s, fp string) (cursor, error)   // at most 512 bytes; the fingerprint must match
func fingerprint(parts ...string) string
func limitArg(req mcp.CallToolRequest, key string, def, max int) (n int, note string)
func stringsArg(req mcp.CallToolRequest, key string) []string // array, comma-separated string or JSON-array string
func enumArg(req mcp.CallToolRequest, key, def string, allowed ...string) (string, error)
func dateArg(req mcp.CallToolRequest, key string) (time.Time, error) // 2006-01-02 or RFC 3339
func folderArg(v *vault.Vault, req mcp.CallToolRequest) (string, error) // vault-relative; absolute or ".." refused without echoing the vault root
```
- `search_notes` arguments: `query`, `match` (`any` or `all`), `folder`, `project`, `type`, `status`, `tags` (array of strings), `since`, `until`, `limit` (default 10, cap 50), `cursor`. The result is `{query, terms, order, total, returned, limit, results:[{path, title, score, matched_in, snippet, snippet_from, tags, project, type, status, updated}], truncated, next_cursor, notes}`. `notes` carries clamps, dropped query terms and the stale-cursor warning. A call with no query and no filter is an error that says what to pass. Tags shown per result are cut at 10.
- `get_vault_overview` arguments: `folder`, `project`, `top`. The result is the `Overview` as JSON plus `hints`.
- Descriptions follow §7.9 and name their limits, for example: "Search notes by keywords. Returns at most 10 results by default and 50 at most, best first, each with a snippet. Words are matched ignoring case and accents. Pass `cursor` from `next_cursor` to get the next page. Filters: ...".

- [ ] **Step 1: Write the failing tests.**
  - `TestAddToolGuard` (a handler that returns 200 KB gets an error result that names the size and how to narrow it; one that returns 90 KB passes).
  - `TestCursorRoundTrip`, `TestCursorRejects` (wrong fingerprint, 1 MB string, bad base64, negative offset, offset over 1,000, JSON with extra fields), `TestLimitArgClamps` (0, negative, 9999, a float `10.0`, a string `"10"`), `TestStringsArgForms`, `TestEnumArgListsAllowed`, `TestDateArg`, `TestFolderArgHostile` (the sweep's hostile values: none leaks the root).
  - `TestSearchNotesTool`: accent folding, snippet with `**`, `matched_in`, a cursor chain that visits every match exactly once, `limit` 9999 clamped to 50 with a note, the stale-cursor note after a write between pages, an invalid `since`, an unknown `match` value lists the allowed ones, no query and no filter.
  - `TestSearchNotesFilterOnly` (empty query, `project` set: newest first).
  - `TestVaultOverviewTool` (counts, hubs, hints; `top` clamped).
  - `TestToolSchemasFlat`: for every registered tool, every property has a description; no property is an object; arrays have `items` of type string; no `oneOf`, `anyOf` or `$ref`; every enum is non-empty; every `required` name is a property; integers declare `minimum` and `maximum`, and the maximum equals the cap the handler clamps to (read from one `toolLimits` table that both use).
  - `TestReadToolsAreAnnotated` (the 20 read-only tools carry the hints; the 8 tools that write do not claim read-only); `TestDescriptionsStateLimits` (every tool with a `limit` or `max_*` parameter names its default and cap in its description).
  - The sweep: add `search_notes` and `get_vault_overview`; sweep array properties with a hostile value as a single element (and as a comma-separated string); assert no result contains the root or `secret`.
- [ ] **Step 2:** Run the tests. Expected: FAIL.
- [ ] **Step 3:** Implement. Convert every existing registration to `addTool` and add the read-only annotations to the existing read tools in the same commit, so the guard and the schema tests cover all tools from here on. Add `server.WithRecovery()` in `main.go`: a panic in a handler must not end the stdio server.
- [ ] **Step 4:** `go test -race ./...` passes; the sweep counts 24 tools.
- [ ] **Step 5:** Commit: `feat(tools): response cap guard, cursors, schema helpers, search_notes and get_vault_overview`

---

### Task 8: `query_graph`, `get_neighbors`, `find_path`

**Files:**
- Create: `internal/tools/agent_graph_tools.go`, `agent_graph_tools_test.go`
- Modify: `internal/tools/sweep_test.go` (adds the three names)

**Interfaces:**
- Consumes: Tasks 6 and 7.
- `query_graph`: `query`, `seeds` (array), `folder`, `project`, `type`, `tags`, `depth` (default 2, cap 3), `relation`, `include_tags` (default false), `max_tokens` (default 2,000, cap 8,000), `fanout` (default 20, cap 50). Result: `{seeds, unresolved_seeds, nodes:[{path, title, depth, score, why, via, relation, snippet, more, tags}], edges:[{from, to, relation}], visited, estimated_tokens, max_tokens, truncated, omitted_nodes, next, notes}`.
- `get_neighbors`: `path`, `direction` (`out`, `in`, `both`; default `both`), `depth` (default 1, cap 3), `relation`, `limit` (default 50, cap 200), `cursor`. Result: `{path, direction, depth, total, returned, visit_capped, neighbors:[{path, kind, depth, via, relations, forward}], truncated, next_cursor, notes}`.
- `find_path`: `from`, `to`, `direction` (`any` or `out`; default `any`), `relation`, `max_depth` (default 6, cap 10). Result: `{from, to, found, length, path:[paths], steps:[{from, to, relation, forward}], reason, visited, notes}`.

- [ ] **Step 1: Write the failing tests.**
  - `TestQueryGraphTool` (seeded by query; seeded by `seeds`; both given: `seeds` wins and `query` only picks snippets; neither is an error; every node has a non-empty `why`; typed edges named in `why`); `TestQueryGraphToolBudget` (at 200, 2,000 and 8,000 tokens the estimate is within the budget and the JSON is at most 4 times the budget in bytes; a truncated result has `next` naming the three ways to get more); `TestQueryGraphToolCaps` (`depth` 9 gives 3 and a note; 40 seeds keep 20; `fanout` 500 gives 50); `TestQueryGraphToolUnresolvedSeeds` (reported, no suggestions, all bad is an error naming them); `TestQueryGraphToolRelationFilter`; `TestQueryGraphToolIncludeTags`.
  - `TestGetNeighborsTool` (out, in, both; depth 2; cursor chain covers `total` exactly once; a ghost at depth 1; relation filter; `limit` clamp; an ambiguous name lists candidates; a missing one suggests names; no error contains the root).
  - `TestFindPathTool` (found; direction `out` finds none where `any` does; `no_path_within_depth`; `disconnected`; `from == to`; ambiguous endpoints list candidates; a ghost endpoint is refused with the explanation; `max_depth` 99 gives 10 and a note).
  - Sweep: the three names, with hostile values in `query`, `seeds`, `path`, `from`, `to`, `relation`, `folder`.
- [ ] **Step 2:** Run the tests. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** `go test -race ./...` passes.
- [ ] **Step 5:** Commit: `feat(tools): query_graph, get_neighbors and find_path`

---

### Task 9: Bounded graph tools, `list_unresolved_links`

**Files:**
- Modify: `internal/tools/graph_tools.go`, `graph_tools_test.go`, `internal/tools/sweep_test.go` (adds `list_unresolved_links`)

**Interfaces:**
- Consumes: Tasks 6 and 7.
- `get_orphaned_notes`: adds `folder`, `limit` (default 100, cap 500), `cursor` (keyset on path). Result: `{orphans, count, total, folder, truncated, next_cursor, notes}`.
- `get_backlinks`, `get_outgoing_links`: add `limit` (default 100, cap 500) and `cursor` (keyset on the existing sort key). The result keeps `path`, `backlinks` or `links`, `count`, and adds `total`, `truncated`, `next_cursor`.
- `get_link_graph`: adds `folder`, `limit` (default 100 notes, cap 500) and `cursor`. Result: `{format:"obsidian-mcp-graph/1", nodes:[{id, kind, project?, type?}], edges:[{from, to, to_kind, kind, ambiguous, relation?}], node_count, edge_count, total_notes, truncated, next_cursor, notes}`; a note with more than 100 edges is listed with `edges_truncated: true`. The page also stops at 48 KB.
- `get_linked_mentions`: adds `limit` (default 20, cap 100) and `cursor`. Result: `{path, mentions:[{path, snippet}], count, scanned, candidates, truncated, next_cursor, notes}`. Breaking, see the list above.
- `list_unresolved_links` (new): `folder`, `limit` (default 50, cap 100), `cursor` (keyset on `(links, target)`). Result: `{unresolved:[{target, links, example, sources, sources_total}], count, total, truncated, next_cursor, notes}`. The description says it lists concepts that notes mention but that have no page.

- [ ] **Step 1: Write the failing tests.**
  - `TestOrphansToolFolderAndPages` (the folder filter; a cursor chain covers `total` once; a note added between pages does not shift the next page); `TestOrphansToolStillSorted`.
  - `TestBacklinksToolPaginates` and `TestOutgoingToolPaginates` (300 links: three pages of 100; `total` 300; typed `relation` shown).
  - `TestLinkGraphToolPages` (concatenated pages give every note and every edge of the small fixture; a hub note shows `edges_truncated`; each page under 48 KB on a 2,000-note vault; the `format` field; project and type on nodes).
  - `TestUnresolvedLinksTool` (grouped by target; sorted; `example` keeps the author's spelling; the folder filter; 5 sources max; a typed ghost appears; cursor chain).
  - `TestLinkedMentionsTool` (the new semantics; pagination; `scanned` and `candidates` reported).
  - Existing graph tool tests keep passing, except the ones that pin `get_link_graph` returning every node and `get_linked_mentions` returning substring matches; update those and list them in the commit message.
  - Sweep: `list_unresolved_links` with hostile `folder` and `cursor` values.
- [ ] **Step 2:** Run the tests. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** `go test -race ./...` passes.
- [ ] **Step 5:** Commit: `feat(tools): paginate orphans, backlinks, links and the graph; add list_unresolved_links`

---

### Task 10: Bounded read tools (`search_vault`, `list_vault_files`, `get_note` and friends)

**Files:**
- Modify: `internal/tools/read_tools.go`, `read_tools_test.go` (create it if the tests live elsewhere), `internal/vault/io.go` (`SearchVault` over the index; `ReadNoteRange`), `internal/tools/sweep_test.go`

**Interfaces:**
- Consumes: Tasks 6 and 7.
- Produces:
```go
func (v *Vault) ReadNoteRange(arg string, offset, max int) (snap NoteSnapshot, size int, truncated bool, err error) // Content is the window; Version is of the whole file
```
- `search_vault`: adds `limit` (default 50, cap 200) and `cursor`; same `matches` and `count`, plus `total`, `truncated`, `next_cursor`. It calls the same engine as `search_notes`. The description says it is the simple form and that `search_notes` gives snippets and filters.
- `list_vault_files`: adds `folder`, `limit` (default 200, cap 1,000) and `cursor` (keyset on path), served from the index. Result `{files, count, total, truncated, next_cursor}`. Compact JSON, not indented.
- `get_note`: adds `offset` (default 0) and `max_bytes` (default 65,536, cap 90,000). The window is cut on a rune boundary. Result: `path`, `version` (of the whole file), `content`, `size`, `offset`, `truncated`, `next_offset`. The description says to pass `next_offset` to read on.
- `get_frontmatter`: a frontmatter over 90,000 bytes returns an error that names `get_note`.
- `get_note_metadata`: `outgoing` and `backlinks` are distinct paths, at most 50 each, with `outgoing_total`, `backlinks_total` and `outgoing_truncated` or `backlinks_truncated`; a frontmatter over 90,000 bytes is replaced by `frontmatter_too_large: true`.

- [ ] **Step 1: Write the failing tests.**
  - `TestSearchVaultToolKeepsShape` (`matches` is a list of paths, ranked; `count` is the number returned; `limit` 9999 gives 200 and a note; pages chain); `TestSearchVaultFoldsAccents`.
  - `TestListVaultFilesTool` (folder filter, pages cover `total` once, zero filesystem walks after the index is built, a note added between pages does not shift the next page, compact output).
  - `TestGetNoteWindow` (a 200 KB note: first window 65,536 bytes, `truncated` true, `next_offset` set; following it reassembles the file byte for byte; a window never splits a multi-byte rune; `max_bytes` 1,000,000 gives 90,000; the version equals the whole-file version; a small note is unchanged apart from the new fields).
  - `TestGetFrontmatterTooLarge`, `TestGetNoteMetadataBounded` (a hub with 500 backlinks gives 50 and a total of 500).
  - Sweep: `offset`, `max_bytes`, `folder`, `cursor` with hostile values.
- [ ] **Step 2:** Run the tests. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** `go test -race ./...` passes.
- [ ] **Step 5:** Commit: `feat(tools): bound search_vault, list_vault_files, get_note and metadata`

---

### Task 11: Tag and canvas tools from the index, bounded write reports

**Files:**
- Modify: `internal/vault/tags.go` (+ `tags_test.go`), `internal/tools/tag_tools.go`, `internal/tools/write_tools.go`, `internal/tools/tag_tools_test.go` and `write_tools_test.go` (create or extend), `internal/vault/io.go` (`ReadCanvas` bounds if needed)

**Interfaces:**
- Consumes: Task 4 (`TagCounts`, `NotesByTag`), Task 7.
- `Vault.ListAllTags`, `GetNotesByTag` and `BuildTagIndex` keep their signatures and read the index: zero file reads, sorted output. `markdown.ParseAllTags` stays for any other caller.
- `list_all_tags`: adds `limit` (default 200, cap 1,000) and `cursor` (keyset on the tag). `get_notes_by_tag`: adds `limit` (default 100, cap 500) and `cursor`. Both add `total`, `truncated`, `next_cursor`.
- `list_canvases`: `limit` (default 200, cap 1,000) and `cursor`. `get_canvas`: `limit` nodes (default 100, cap 300) and `cursor` (offset); edges are those between returned nodes; a node's text over 500 characters is cut and flagged `text_truncated`.
- `rename_tag`: `renamed_files` and `failed_files` hold at most 100 entries each; `notes_updated` stays exact and `failed_total` and `renamed_truncated` are added. `move_note`: `updated`, `failed` and `warnings` hold at most 100 each, with `updated_total`, `failed_total` and `truncated` added. Failures are listed before successes, so a cut never hides an error.

- [ ] **Step 1: Write the failing tests.**
  - `TestTagToolsReadNoFiles` (after the index is built, `list_all_tags` and `get_notes_by_tag` call `ReadNote` zero times, counted with `readNoteHook`); `TestListAllTagsSorted`; `TestTagToolsIgnoreCodeAndFindUnicode` (`#acción` found; a tag inside a fence is not); `TestTagToolsPaginate`.
  - `TestListCanvasesPaginates`, `TestGetCanvasBounded` (a canvas of 1,000 nodes with 5,000-character texts stays under the cap; edges refer only to returned nodes).
  - `TestRenameTagReportBounded` (150 notes renamed: 100 listed, `notes_updated` 150); `TestMoveNoteReportBounded` (a hub with 150 linkers: lists capped, counts exact, failures first).
  - Sweep: the new arguments with hostile values.
- [ ] **Step 2:** Run the tests. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** `go test -race ./...` passes.
- [ ] **Step 5:** Commit: `feat(tools): tag tools from the index; bound canvas and write reports`

---

### Task 12: Budgets, adversarial tests, cap sweep, docs

**Files:**
- Create: `internal/vault/bench_test.go`, `internal/vault/budget_test.go`, `internal/vault/adversarial_test.go`, `internal/tools/cap_test.go`
- Modify: `README.md`, `cmd/obsidian-mcp/main.go` (the tool-count comment: 28), `Makefile` (if the bench target needs more packages), `internal/tools/sweep_test.go` (final list of 28)

**The budgets** (10,000 notes from `testvault.Generate`, a warm index; "engine" is the work after the one refresh; "end to end" includes the refresh's stat walk, 46 ms on the baseline machine; the gate is what a test asserts, the target is what the PR records):

| Operation | Target | Gate (CI, scaled up under race and on Windows) |
|---|---|---|
| Cold `Build`, with the search corpus | 1.2 s | 6 s |
| `Refresh`, nothing changed | 50 ms | 250 ms |
| `Update` of one note | 15 ms | 75 ms |
| `search_notes`, three terms, limit 10, engine | 5 ms | 50 ms |
| `search_notes`, sixteen common terms, engine | 10 ms | 100 ms |
| `search_notes`, end to end with snippets | 80 ms | 300 ms |
| `query_graph`, 5 seeds, depth 2, 2,000 tokens, engine | 15 ms | 100 ms |
| `query_graph`, end to end | 90 ms | 400 ms |
| `get_neighbors`, depth 2, limit 50, engine | 5 ms | 50 ms |
| `find_path`, `max_depth` 6, engine | 10 ms | 75 ms |
| `get_vault_overview`, engine | 10 ms | 75 ms |
| `get_orphaned_notes` or `list_unresolved_links`, one page, engine | 10 ms | 75 ms |
| `get_link_graph`, one page, engine | 10 ms | 75 ms |
| Retained heap of the whole index after a GC | 70 MB | 150 MB |

The spec's "tens of milliseconds once warm" is met by the engine rows. The end-to-end rows include the stat walk, which every query pays (**[Q4]**).

- [ ] **Step 1: Write the tests.**
  - `BenchmarkSearch10k`, `BenchmarkSearch16Terms10k`, `BenchmarkQueryGraph10k`, `BenchmarkNeighbors10k`, `BenchmarkFindPath10k`, `BenchmarkOverview10k`, `BenchmarkOrphansPage10k`, `BenchmarkUnresolvedPage10k`, `BenchmarkGraphPage10k`, `BenchmarkBuild10k`, `BenchmarkUpdate10k` through the vault (`-benchmem`).
  - `TestBudgets10k` (skipped with `-short`): generates the vault once, takes the median of 15 runs of each row, logs a table, and fails when a median passes its gate. Limits are multiplied by 10 under `testvault.RaceEnabled` and by 3 on Windows. The heap row calls `runtime.GC()` twice and reads `HeapAlloc` before and after `Build`.
  - `TestAdversarial` over `testvault.Adversarial`: each of `Build`, a `search_notes` query that hits the 5 MB note, `query_graph` seeded on the 10,000-link hub, `get_neighbors` depth 3 on the hub, `find_path` across the 2,000-note chain and the 300-note clique, `get_vault_overview`, `list_unresolved_links` and `get_link_graph` on the 100,000-link note, a 1 MB cursor, a 10,000-name `seeds` list and a 400-word query completes in under 2 s (scaled), returns a bounded response and does not panic. Index heap after building the adversarial vault stays under 300 MB.
  - `TestEveryToolUnderCap10k` in `internal/tools`: for each of the 28 tools, call it with its default arguments and with every limit at its cap on the 10k vault and on the adversarial vault; assert the text is at most `HardCapBytes`, valid JSON where the tool returns JSON, and no absolute path or `secret`. Assert that each default-argument response is at most the tool's default budget from the `toolLimits` table.
  - `TestRepeatedPagingIsStable`: for `search_notes`, `get_neighbors`, `get_orphaned_notes`, `list_unresolved_links`, `get_link_graph` and `list_vault_files`, paging with the default limit visits every item exactly once on a vault that is not changing.
- [ ] **Step 2:** Run the tests. Expected: FAIL where a budget is missed. Fix by tuning the code of the earlier tasks, not by raising a gate, except for the CI scale factors.
- [ ] **Step 3:** Update `README.md`:
  - the tool count (28) and tables for the six new tools and the changed ones, with the limits table from this plan
  - a "Searching and the graph tools" section: how search ranks and folds, filters, the `cursor` convention, the budget of `query_graph` and what `why` and `truncated` mean, typed `relations` with examples of the accepted shapes
  - a "Breaking changes in phase 4" list (the nine above)
  - the Performance section with the measured numbers
  - the architecture tree (`internal/search`, `internal/testvault`)
- [ ] **Step 4:** `go test -race ./...`, `go vet ./...`, `GOOS=windows go vet ./...`, `gofmt -l .` (empty), `go mod tidy -diff` (empty), and `make bench` once; paste the benchmark table into the PR.
- [ ] **Step 5:** Commit: `test: 10k budgets, adversarial and cap sweeps; docs for the search and graph tools`

---

## Task order and parallelism

| Task | Layer | Depends on | Can run in parallel with |
|---|---|---|---|
| 1 | bench | none | 2, 3 |
| 2 | search | none | 1, 3 |
| 3 | index | none | 1, 2 |
| 4 | index | 2, 3 | none |
| 5 | graph | 4 | none |
| 6 | vault | 4, 5 | none |
| 7 | tools | 6 | none |
| 8 | tools | 7 | 9, 10, 11 (one-line merge in `sweepTools` with 9) |
| 9 | tools | 7 | 8, 10, 11 |
| 10 | tools | 7 | 8, 9, 11 |
| 11 | tools | 4, 7 | 8, 9, 10 |
| 12 | bench, docs | 1 to 11 | none |

Tasks 1, 2 and 3 touch disjoint files (`internal/testvault` and `index/bench_test.go`; `internal/search`; `internal/markdown/relations.go` and the parse and resolve code in `index.go`). Task 7 converts every registration call, so it runs alone before 8 to 11. Tasks 8 to 11 edit different files (`agent_graph_tools.go`; `graph_tools.go`; `read_tools.go`; `tag_tools.go` and `write_tools.go`); only `sweep_test.go` is shared by 8 and 9, and the merge is one line.

## Phase exit

- The roadmap exit criteria are met by `TestEveryToolUnderCap10k` (every tool has a default and a hard cap, none over 100 KB) and `TestBudgets10k` (the §8 budgets on 10,000 notes). Both are recorded in the PR with the benchmark table, next to the baseline numbers from Task 1.
- The wiki hooks phase 5 reuses are in place and tested: folder-scoped `OrphansIn` and `UnresolvedTargets`, the same lists as tools, `Search` with `Filter` (project, type, status, tags, dates, and the date-ordered filter-only form), `Overview` with hubs, `Index.NoteMeta` and `ListNotes` (the stale-notes list), and `QueryGraph` seeded by caller-supplied paths.
- An independent security review runs before the PR. The roadmap's per-phase rule names the phases that write, and phase 4 writes nothing, but it adds denial-of-service surface and reads user text into new places, so a fresh reviewer takes one scoped pass (**[Q11]**). Its focus:
  - resource bounds: indexing, query terms, cursors, `seeds`, BFS fan-out, snippet reads, frontmatter and YAML alias expansion
  - hostile strings in `folder`, `cursor`, `seeds`, `from`, `to` and `relation`, and leaks of the vault root in any new error
  - symlinked and outside-the-vault notes in the index and in snippets
  - the response cap guard and `WithRecovery`
  - typed-relations parsing
- Still deferred, unchanged: SR-6, SR-14, backslash names, `#fragment` stripping in addressing, and output-format unification (phase 6).

## Deferred and parked

Items from earlier phases that named phase 4, and what this plan does with each:

| Item | Decision |
|---|---|
| "The graph is unbounded (phase 4)" | Done: Tasks 5, 6 and 9. |
| `GetOrphanedNotes` and `BuildLinkGraph` stat-walk twice | Done in Task 6, with `TestOneStatWalkPerCall`. The same task removes the double walk of every addressed query (the addressing refresh plus the query refresh). |
| `get_linked_mentions` is a raw substring scan (phase 1 said phase 4 replaces it) | Done in Task 6, with a breaking change (Q8). |
| Tag tools read every file; `ListAllTags` is unsorted | Done in Task 11. |
| A `[[.]]` link becomes a ghost with id "." | Already fixed before this phase: `GhostKey` returns "" and `TestRootOnlyTargetHasNoEdge` (`internal/index/index_test.go`) pins it. No work. |
| Missing regression tests for the parse-ref dedupe and the self guard | Covered by `TestDedupeByResolvedTarget`, `TestEquivalentSpellingsBounded`, `TestEquivalentSpellingsAcrossNotesMemoized` and `TestSelfLinkNotBacklink`. Task 3 changes the dedupe key (it adds `rel`), so it adds `TestTypedAndBodyLinkCoexist`, `TestTypedSelfRelation` and `TestRefSetsKeepsContract`. |
| Phase 3 parked: `markdown.Headings` has a quadratic section-end scan | Not used by this phase. Search has its own linear `ExtractHeadings`. A hostile note with 100,000 headings is in the adversarial vault. The parser stays parked; fix it before any hot path calls it on untrusted content. |

New parked items:

- Stemming, prefix and phrase search. The description tells the agent to try other word forms. Revisit after the phase 5 two-client run shows whether recall is a problem.
- Pure-number tags (`#123`) are tags here, as in `rename_tag`. Obsidian does not treat them as tags. Fix both together later.
- No size cap on a whole-note read by `get_note`, `ReadNote` and the move planner: memory grows with the file even though the response is bounded. The index's own read is capped at 8 MiB in Task 4. Review in phase 6.
- Phase 5 adds: the stale-notes list (`ListNotes` ordered by date, read-only folders excluded), the un-ingested sources list, session context, the conventions pointer in the overview, and memory search as `Search` scoped by `Filter`. Phase 4 builds none of them.
- An incremental `in` map. `Update` rebuilds it in full (12 ms at 10,000 notes). It passes its 75 ms gate and a phase 5 ingest of 15 pages costs under 0.2 s. Make it incremental only if a benchmark shows a regression.

## Decided questions (confirmed by the maintainer, 2026-11-30)

The maintainer approved the plan on 2026-11-30 and confirmed all eleven decisions as written.

| Q | Decision | Alternative (not chosen) |
|---|---|---|
| Q1 | Keep `search_vault` with its keys, serve it from the new engine, cap it, and add `search_notes` for snippets and filters. Phase 6 merges them. | Replace `search_vault` in place with the richer output (one search tool now, but its `matches` changes from paths to objects). |
| Q2 | `get_note` returns at most 65,536 bytes by default (cap 90,000) and says how to read on. | Default equal to the cap (fewer notes cut, up to 22k tokens per read); or leave whole-note reads unbounded and exempt (breaks "every tool has a hard cap"). |
| Q3 | `query_graph` follows links only by default. `include_tags=true` adds bounded shared-tag hops. | Tags on by default, as spec §7.4 says literally ("links and shared tags"); larger and noisier results. |
| Q4 | Keep a strict stat-walk refresh on every query (a floor of about 46 ms at 10,000 notes on the baseline machine) and state the budgets as engine and end-to-end. | A freshness window (read tools skip the walk if the last one is under 1 s old): faster bursts, but another process's edit can be missed for a second, which matters when several agents share a vault. |
| Q5 | Fold every diacritic, so `año` and `ano` match each other. | Keep `ñ` distinct: more precise for Spanish, but `ano` no longer finds `año`. |
| Q6 | The tag tools use the `rename_tag` rules (Unicode tags, code ignored) and sort their output. | Leave the tag tools' old behavior and only bound them. |
| Q7 | `get_link_graph` is paginated by source note and defines the export format for the viewer. | A separate export-file tool (it writes a file, which is a new write path, so rejected for now). |
| Q8 | `get_linked_mentions` returns whole-word mentions in notes that do not already link to the target. | Keep the substring scan, bounded by a cap. Then the name `Auth` matches `author`, and linked notes still count. |
| Q9 | A `relations` value must contain link syntax (`[[…]]` or a markdown link). A bare word is not a target. | Treat a bare string as `[[string]]`: friendlier to agents, but `supersedes: none` would create a ghost. |
| Q10 | No stemming or prefix matching in v2. | A light plural fold (`s`, `es`) at index and query time: better recall, some wrong matches. |
| Q11 | One scoped independent security review before the PR. | Skip it, as the roadmap rule allows for a phase with no writes. |
