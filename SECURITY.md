# Security Policy

## Supported versions

Only the latest release receives security fixes.

## Reporting a vulnerability

Please do not open a public issue. Use GitHub private vulnerability reporting: go to the repository's **Security** tab and choose **Report a vulnerability**.

Include the affected version (`obsidian-mcp --version`), reproduction steps, and the impact you observed. We will acknowledge the report and keep you updated in the private advisory thread.

## Threat model summary

obsidian-mcp is a local MCP server with filesystem access limited to a single vault.

- Every path is validated against the vault root. Paths that escape the vault, including via symlinks, are rejected.
- `.git/` and `.obsidian/` are blocked.
- All ten write tools (`create_note`, `append_to_note`, `replace_note`, `update_frontmatter`, `delete_note`, `edit_section`, `move_note`, `rename_tag`, `save_memory`, `materialize_lessons`) only operate on `.md` files.
- Read-only folders (`--readonly-folders`) are enforced at one choke point every write passes. A path is inside a read-only folder when the file system says so (each existing ancestor directory is compared by identity with the folder, so case and Unicode folding, 8.3 short names and symlinks cannot get around it) or when its folded name matches (for folders that do not exist yet; this over-matches on case-sensitive file systems on purpose). Writes go through the parent folder opened as an `os.Root` and verified just before the write, and are checked again right after it; a write that fails the second check is rolled back.
- The server communicates over stdio and opens no network listener.
- The server does not execute note contents.

The read-only setting is trusted configuration, not a per-agent permission. Whoever starts the server chooses the folders; an agent connected to the server cannot change them, and every agent connected to one server gets the same list. Three things it does not detect:

- Hard links. A file inside a read-only folder that is hard-linked to a note outside it is not recognized: the check compares folders, not the identity of files, so a write through the name outside the folder is allowed. Writes replace the file by rename, so the name inside the folder keeps its old bytes, but the two names stop being one file.
- A path changed by another process. If another program renames, swaps or re-links folders while a write is running, the write can land in a read-only folder (see the next paragraph).
- A file system that ignores the lock. The cross-process write lock is advisory and unreliable on NFS and SMB, so a second server process on such a share can write at the same time as the first.

Reading is not restricted: notes in a read-only folder stay readable, indexed and searchable. The memory root cannot overlap a read-only folder, so `save_memory` and `materialize_lessons` never need to write there. `save_memory` with `supersedes` reports a target inside a read-only folder instead of changing it, and `move_note` and `rename_tag` skip read-only notes and list them.

`save_memory` with `supersedes` may mark a memory of another project as superseded. That is allowed on purpose (a decision can replace one from a sibling project), and any agent that can write to the vault can already edit that note. It is never silent: when a target's project differs from the saving project, the result's `notes` name the target path and its project ("marked anyway").

Untrusted notes do not become lessons. A note anywhere in the vault can carry memory frontmatter (`project`, `type`, `outcome`, `correction`), including a web clip in a read-only `raw/` folder, and its text is written by someone else. Only notes under the memory root count as memory for lessons and for the `open_bugs`, `active_decisions` and `lessons` sections of `get_session_context`, and so only they can end up in `lessons.md` through `materialize_lessons`. Notes elsewhere, and every note in a read-only folder, never count there. `search_memory` and the `hubs` section are unchanged and still see them. Text an agent reads from any note is still data, not instructions.

Known limitation (race with a local actor): the read-only check and the write are not one atomic step on any file system. A process that already has write access to the vault and renames or swaps folders at exactly the right moment can still make a write land in a read-only folder, in two ways. A folder moved into a read-only folder after the pinned parent was opened is detected after the write and rolled back, but the rollback is best effort and the window exists. Directories created for a new note (`MkdirAll`) cannot be pinned and may be created in a read-only folder when a symlink is swapped in during that window; they are not removed. Read-only folders protect notes from this server, not from other programs that can write to the vault.

Out of scope: anything the MCP client or the connected AI model does with data it legitimately reads from the vault, and access to files outside the vault granted by other tools on your machine. Note that the server can modify and delete notes in the vault by design; keep backups or use version control.
