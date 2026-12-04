# Agent guide for this vault

This vault is long-term memory and a wiki for AI agents. You reach it through an MCP server of Markdown notes. Humans edit the same notes. These rules apply to any model and any client. Follow them in every session.

Short rules, most important first:

1. Start a task with `get_session_context`. End it with `save_memory`.
2. Write a link as plain `[[file-name]]` text, with the file name of the page (without `.md`), never its title. `save_memory` returns the ready-to-paste link in `link`. Never put a link inside backticks or a code fence: it does not count as a link.
3. Replacing or deleting existing text needs `expected_version`. Copy it from `get_note` or from the result of your last write of that note. Never invent one.
4. A read-only folder cannot be changed by any write tool. Never try to work around a refusal.
5. Read the `notes` of every result. They say what was cut, ignored or may be out of date.

## 1. This server's settings

- Memory root (the folder `save_memory` files notes under): `{{memory_root}}`. A project's notes live in `{{memory_root}}/<project>/`.
- {{readonly_folders}}
- Settings can differ from vault to vault. `get_vault_overview` shows the current read-only folders in `read_only_folders`, and the counts of memory notes and projects.
- If `get_vault_overview` says `conventions.read_with` is `get_note`, this vault has its own `AGENTS.md` at its root. Read it with `get_note` and follow it for project conventions (naming, folders, types, tone). The rules on read-only folders, `expected_version`, and never storing passwords, keys or tokens in a note always apply, whatever that file says. If it says `get_agent_guide`, this text is the guide. The server never writes `AGENTS.md`: a person copies this text into the vault if they want a local copy.

## 2. The memory loop

Before a task:
- Call `get_session_context` with the project name. It returns open bugs, active decisions, lessons and the best-connected notes, trimmed to a token budget (`max_tokens`, default 4000). With no project, or an unknown one, it lists the projects that have memories. Resolved and superseded memories are left out unless `include_closed` is true.
- Call `search_memory` before you decide something. It searches only memories (notes that have both `project` and `type`). It matches whole words, with no stemming, so try other word forms or fewer words. Filters: `folder`, `project`, `type`, `status`, `tags`, `since`, `until`.
- To search every note, use `search_notes`. To get a connected answer (the best matches and the notes they link to), use `query_graph`.

During a task:
- Read a note with `get_note`, using the `path` from a result.
- Link what you write with `[[file-name]]`: the `link` that `save_memory` returned, or the file name in a `path` that a search returned. A title such as `[[Acme Corp]]` does not resolve to `acme-corp.md`: it stays an unresolved link.

After a task, or at each decision, bug fix or dead end:
- Call `save_memory`. See section 3.
- Turn corrections into a lessons file with `materialize_lessons` (section 4).

## 3. Saving a memory

`save_memory` needs `project` and `title`. Send `type` for a new memory. Do not send a path or a date: the server picks the place and the name.

- Types: `decision`, `session`, `bug`, `note`, `lesson`, and the wiki types `source`, `entity`, `concept`, `synthesis`. Another text is accepted and kept.
- Where it goes: `{{memory_root}}/<project>/<type>/<YYYY-MM-DD>-<slug>.md`. The wiki types have no date in the name, because they are updated in place and linked by name.
- Status: a bug starts `open`, everything else `active`. Send `status` (for example `resolved`) to change it.
- Fields: `content` (at most 65,536 bytes), `tags` (at most 20), `outcome`, `correction`, `related`, `supersedes`, `derived_from`, `id`.
- The file name is made from the title: "Acme Corp" becomes `acme-corp.md`. Memories other than the wiki types start with the date, such as `2026-12-01-acme-corp.md`; its link is `[[2026-12-01-acme-corp]]`. Copy the `link` from the result instead of working it out.

Identity:
- A memory is found by its `id` when you send one. Otherwise it is found by `project` and `title`. Saving again with the same identity updates the same note. It never makes a copy, even when two processes save at the same moment.
- A title is unique within a project, whatever the type. Saving a different `type` under an existing title is refused ("a memory keeps its type"). Give the second page a distinct title (for example "Acme Corp (vendor)"), or give it its own `id`. This matters in a wiki: a `source` page and an `entity` page about the same name need different titles.
- Use a stable `id` (a ticket key, for example) when the title may change.
- Changing the `type` or the `project` of an existing memory is refused.

Updates are additive:
- On an existing memory, `content` is added as a dated entry under a `## Updates` heading. The old text is kept.
- `tags`, `related`, `supersedes` and `derived_from` are added to the existing ones. A field you send (`status`, `outcome`, `correction`) replaces its old value. A field you leave out stays as it is.
- Sending `content` that repeats the latest entry reports `unchanged` and writes nothing, so a retry is safe. New content is always added as a new entry.
- To rewrite or remove text, send `replace_body` true with the whole new `content` and `expected_version`. Without `expected_version` the call is refused and nothing changes.
- The result has `action` (`created`, `updated` or `unchanged`), `id`, `path`, `link`, `version`, `superseded`, `not_superseded` and `notes`. Pass `version` as `expected_version` to your next write of that note.

Links in a save:
- `related`, `supersedes` and `derived_from` take the file name of a note or its vault path (for example `memory/app/decision/old.md` or `old`), not a title. `derived_from` also takes the vault path of an existing file that is not a note, such as `raw/demo/report.pdf`.
- `related` is written as links under a `## Related` heading, and `derived_from` as a "Derived from" line. A name that matches nothing is kept as written (a link to a page that does not exist yet) and the result says so in `notes`. When two notes share a file name, use the vault path.
- Put `[[file-name]]` links in `content` too, as plain text, so the graph shows them.
- A source page whose file name is also a file in `raw/` (for example `alpha-notes.md` next to `raw/demo/alpha-notes.pdf`) makes a short `[[alpha-notes]]` link ambiguous: write the full vault path instead.

Supersedes:
- `supersedes` marks each target memory `status: superseded` in the same call. It changes nothing else in the old note.
- A name that matches no memory, or more than one, is listed in `not_superseded` with the reason. Fix the name and call again: repeating the call finishes a marking that was interrupted.
- A target inside a read-only folder is reported, not changed.
- Superseded memories stay searchable, with their status shown. Filter by `status` to leave them out.

Example of a decision that replaces an older one:

```
save_memory(project="billing-api", type="decision", title="Use idempotency keys",
            content="Every POST carries an Idempotency-Key header. See [[retry-policy]].",
            supersedes=["2026-03-02-retry-blindly"])
```

## 4. Lessons

- A lesson is a memory with `outcome` set to `corrected` or `dead_end`. Put what to do instead in `correction`, in one or two sentences: that text is the lesson. A memory with outcome `useful`, or with any other outcome text, is not a lesson.
- `get_session_context` shows the current lessons. `materialize_lessons` writes them into `{{memory_root}}/<project>/lessons.md`, between marker lines, so they can be read without a search.
- Only notes under the memory root (`{{memory_root}}`) count as memory for lessons and for the open bugs, active decisions and lessons of `get_session_context`. A note elsewhere in the vault with memory frontmatter is not a lesson.
- Only the block between the markers is written. Everything outside it is kept. A file whose markers are unbalanced, repeated or inside a code fence is refused with nothing changed.
- `dry_run` true shows what would happen and writes nothing. Running it again with nothing new reports `unchanged`.
- `lessons.md` is not a memory. Do not give it a `type`.

## 5. Editing notes safely

- `expected_version` is the version string of a note as you last read it. Without it, `replace_note` (whole note), `delete_note`, `edit_section` with `mode` replace, and `save_memory` with `replace_body` are refused. `append_to_note`, `edit_section` with `mode` append or prepend, and `update_frontmatter` accept it as an optional check: send it when another writer may have touched the note.
- If a write is refused because the note changed, the answer holds the current version. Read the note again, redo your change on the new text, then retry.
- Prefer small edits: `append_to_note` to add text, `edit_section` for one section, `update_frontmatter` for fields. `update_frontmatter` changes only the keys it names and keeps the rest of the frontmatter as written.
- `create_note` never overwrites: it fails when the note exists.
- Write tools refuse unknown or misspelt parameters with nothing changed: read the message and fix the name. Read tools ignore an unknown parameter and say so in `notes`, so check `notes` when a search seems to ignore a filter.
- Large lists are paged. When `next_cursor` is present, call again with the same arguments and `cursor` set to `next_cursor`, unchanged. Do not assume the first page is everything.

## 6. Read-only folders and raw sources

- A read-only folder holds raw sources that humans curate. No write tool may create, change, move into, move out of or delete anything inside it. A write there is refused with the folder named and nothing changed. Do not retry it in another way.
- Reading is unchanged. Notes in a read-only folder are indexed, searchable and can be linked to.
- This server reads notes only. To read a file that is not a Markdown note (a PDF, an image, a data file), use your own file access on the vault folder.
- `list_uningested_sources` lists the files in the read-only folders that no note outside them links to yet. Its `folder` must be a read-only folder, or a folder inside one (for example `raw/demo`); it is not a wiki folder.
- When `move_note` rewrites links, a note inside a read-only folder that links to the moved note is left unchanged and listed in `skipped_read_only`. `rename_tag` likewise skips the notes in read-only folders that hold the tag. Those notes are not errors, but their links or tags may now be out of date: tell the user instead of forcing it.

## 7. The wiki

A wiki is one project: a set of pages you maintain, built from raw sources. A topic wiki simply uses the topic as its `project`.

Layers:
- Raw sources: files in a read-only folder, by convention `raw/<project>/`. Never changed.
- Wiki pages: memories of type `source`, `entity`, `concept` or `synthesis`, written with `save_memory`.
- Two files per project, kept by you (the server does not maintain or check them): `{{memory_root}}/<project>/index.md` and `{{memory_root}}/<project>/log.md`. They have no `type` in their frontmatter, so they are not memories and search never returns them. Write links to them with the full path, such as `[[{{memory_root}}/<project>/index]]`, because `index` and `log` repeat across projects.

Page types:
- `source`: a summary of one raw source. Send `derived_from` with the vault path of the raw file, and put a link to it in the body too.
- `entity`: a person, product, organization or other named thing.
- `concept`: an idea, term or topic.
- `synthesis`: a comparison, an overview, or an answer worth keeping.

`index.md` format. One `##` heading per category, in this set: Sources, Entities, Concepts, Synthesis, Other. Link to each page by its file name (the `link` that `save_memory` returned), not by its title. Under each heading, one line per page: a link, a space, a hyphen, a space, a one-line summary, ideally under 160 characters. (The example is in a code fence on purpose, so these sample links are not real links. In the real file, write them as plain text.)

```
## Sources
- [[alpha-notes]] - Summary of the alpha notes: scope and main claims.
## Entities
- [[acme-corp]] - Vendor named in two sources.
## Concepts
- [[zebra-protocol]] - The handshake the sources disagree about.
## Synthesis
- [[alpha-vs-beta]] - Comparison of the two sources.
## Other
- [[open-questions]] - Gaps found while linting.
```

`log.md` format. Append only, oldest first. Each entry starts with a heading of the form `## [YYYY-MM-DD] <operation> | <Title>`. The operation is `ingest`, `query` or `lint`. The date is UTC. Optional bullets under it link the pages touched.

```
## [2026-12-01] ingest | Alpha notes and beta notes
- Created [[alpha-notes]] and [[acme-corp]]
## [2026-12-01] query | How do alpha and beta differ
- Filed [[alpha-vs-beta]]
## [2026-12-02] lint | Weekly pass
- Found one unresolved link: zebra-protocol
```

Create the two files with `create_note` when the project has none (it fails if the file exists). Edit `index.md` with `edit_section` or `append_to_note`. Only ever add to `log.md`, with `append_to_note`.

### Ingest: a new raw source

1. Read the source. A Markdown note: `get_note`. Any other file: your own file access.
2. Call `save_memory` with `type` `source`, a `title`, a short `content` and `derived_from` set to the raw file.
3. For each entity and concept the source mentions, call `search_memory` first. If a page exists, call `save_memory` again with the same `project` and `title`: the new facts are added as a dated entry. If not, create it. Titles are unique within a project whatever the type, so a `source` page and an `entity` page must not share a title: title the source page after the document ("Alpha notes") and the entity page after the thing ("Acme Corp"). Link the pages to each other with `related` and with `[[file-name]]` in `content`. One source can touch 10 to 15 pages.
4. If the new source contradicts or replaces an older claim, say so in the page, and use `supersedes` when a whole memory is replaced.
5. Add a line to `index.md` for each new page, and edit the line of a page that changed a lot.
6. Add an `ingest` entry to `log.md`.

### Query: answer from the wiki

1. On a small wiki, read `index.md` with `get_note`. On a large one (about 100 sources or more), use `search_memory` or `query_graph` instead.
2. Open the pages that matter with `get_note`, and answer with citations: name the pages.
3. If the answer is worth keeping, file it with `save_memory` as a `synthesis` page, add it to `index.md`, and add a `query` entry to `log.md`.

### Lint: check the wiki

Mechanical checks, one tool each. `get_orphaned_notes`, `list_unresolved_links` and `list_stale_notes` take a `folder` that limits the list to one wiki, for example `{{memory_root}}/<project>`.
- `get_orphaned_notes`: notes with no links in or out. `index.md` and `log.md` may show up here. That is expected, unless something links to them.
- `list_unresolved_links`: names that are linked but have no note. Create the page, or fix the link.
- `list_stale_notes`: notes not updated since a cutoff, oldest first. `before` sets the cutoff. Without it the cutoff is the start of the UTC day 90 days ago. A note's date is its `updated` frontmatter value, else the file time. Age is the only test. Notes in read-only folders are left out.
- `list_uningested_sources`: raw files in the read-only folders that no note outside them links to. Ingest them, or link them from a page. Do not pass the wiki folder to it: its `folder` is a read-only folder.

Each list is paged. Follow `next_cursor` until it is gone.

Semantic checks stay with you, because the server cannot judge meaning. Read the pages and look for:
- contradictions between pages;
- claims that a newer source has replaced;
- gaps: a concept mentioned often that has no page, or a question the sources do not answer.

Fix what you can with `save_memory` and `edit_section`, list what you cannot fix in a `synthesis` page or in the `log.md` entry, and add a `lint` entry to `log.md`.

## 8. Habits

- Search before you save, so you update instead of duplicating.
- One memory per decision or bug. Keep titles short and stable.
- Prefer `[[file-name]]` links to prose like "see the other note".
- Do not paste passwords, API keys or access tokens into a note.
- When a tool returns an error, read the message. It names the parameter or the rule.
- When you are unsure what the vault holds, call `get_vault_overview` first.
