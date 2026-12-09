# Security Policy

## Supported versions

Only the latest v2 release (v2.x) receives security fixes. v1.0.0 and the v1.1.0 pre-release are not supported: upgrade as described in [INSTALLATION.md](INSTALLATION.md#upgrading-from-v1).

## Reporting a vulnerability

Please do not open a public issue. Use GitHub private vulnerability reporting: go to the repository's **Security** tab and choose **Report a vulnerability**.

Include the affected version (`obsidian-mcp --version`), reproduction steps, and the impact you observed. We will acknowledge the report and keep you updated in the private advisory thread.

## Threat model summary

obsidian-mcp is a local MCP server with filesystem access limited to a single vault.

- Every path is validated against the vault root. Paths that escape the vault, including via symlinks, are rejected.
- `.git/`, `.obsidian/` and `.obsidian-mcp/` are blocked at any depth. Names are compared after case folding, after removing the code points an HFS+ volume ignores (U+200C to U+200F, U+202A to U+202E, U+206A to U+206F, U+FEFF) and after folding the dotless `ı` (U+0131), so a spelling that a file system would open as a protected folder is refused on every OS. The folding is used to refuse, never to find a file.
- Local vault write tools (`create_note`, `append_to_note`, `replace_note`, `update_frontmatter`, `delete_note`, `edit_section`, `move_note`, `rename_tag`, `save_memory`, `materialize_lessons`) only operate on `.md` files.
- Read-only folders (`--readonly-folders`) are enforced at one choke point every write passes. A path is inside a read-only folder when the file system says so (each existing ancestor directory is compared by identity with the folder, so case and Unicode folding, 8.3 short names and symlinks cannot get around it) or when its folded name matches (for folders that do not exist yet; this over-matches on case-sensitive file systems on purpose). Writes go through the parent folder opened as an `os.Root` and verified just before the write, and are checked again right after it; a write that fails the second check is rolled back.
- The server communicates over stdio and opens no network listener.
- With Shared Memory Sync disabled, the server makes one kind of outbound request, only when asked: `obsidian-mcp --check-update`, or the `get_server_version` tool called with `check_latest=true`. It is one HTTPS `GET` to `api.github.com` (through your HTTPS proxy, if the environment sets one), with the user agent `obsidian-mcp`, no cookies and no credentials. It sends no vault data, path, note name, user name, machine name, operating system or version. Redirects must stay on that host over HTTPS, the answer is read up to 256 KiB, the call times out after 3 seconds (5 for the flag), and the result is cached in the process. Only the release tag is used, and only when it is a plain `vX.Y.Z`; the release link is built from it, and the release name, notes and URL fields are never read, so a release text cannot reach a model. A failed request is reported as `latest: unknown`, never as an error. Set `OBSIDIAN_MCP_NO_UPDATE_CHECK=1` (`true` and `yes` also work, in any case) to stop the tool from making the request; the flag ignores it because a person typed it. The server never downloads or installs anything. A test confines direct network imports to the update transport, with separate exceptions for URL and IP parsing. When Shared Memory Sync is explicitly enabled, Git makes bounded SSH or HTTPS connections to the configured remote. The shared branch receives only allowlisted Markdown snapshots. Treat collaborators and repository contents as untrusted.
- A `#heading` or `#^block` after a note path addresses the note only when no note has that exact path or name. The remaining path goes through the same validation as any other, and a write without `expected_version` never uses the shortcut.
- The server does not execute note contents.

An opted-in replica pins shared directory components before reading or writing. It rejects executable Markdown, symlinks, hard links, ambiguous paths, and read-only overlaps. A Git remote cannot supply repository commands, hooks, filters, or credentials to the MCP server. Incoming history may exist in the isolated object store before its tip is validated. Git history keeps previously shared bytes after a deletion. Use separate personal and team vaults, a private repo with restricted access, and a branch protected against non-fast-forward updates and deletion. The journal and object store are local sensitive data. Windows relies on the inherited user-profile ACL and cannot flush directory metadata through Go's root-confined file API. Keep the state in the default local profile.

The read-only setting is trusted configuration, not a per-agent permission. Whoever starts the server chooses the folders; an agent connected to the server cannot change them, and every agent connected to one server gets the same list. Three things it does not detect:

- Hard links. A file inside a read-only folder that is hard-linked to a note outside it is not recognized: the check compares folders, not the identity of files, so a write through the name outside the folder is allowed. Writes replace the file by rename, so the name inside the folder keeps its old bytes, but the two names stop being one file.
- A path changed by another process. If another program renames, swaps or re-links folders while a write is running, the write can land in a read-only folder (see the next paragraph).
- A file system that ignores the lock. The cross-process write lock is advisory and unreliable on NFS and SMB, so a second server process on such a share can write at the same time as the first.

Reading is not restricted: notes in a read-only folder stay readable, indexed and searchable. The memory root cannot overlap a read-only folder, so `save_memory` and `materialize_lessons` never need to write there. `save_memory` with `supersedes` reports a target inside a read-only folder instead of changing it, and `move_note` and `rename_tag` skip read-only notes and list them.

`save_memory` with `supersedes` may mark a memory of another project as superseded. That is allowed on purpose (a decision can replace one from a sibling project), and any agent that can write to the vault can already edit that note. It is never silent: when a target's project differs from the saving project, the result's `notes` name the target path and its project ("marked anyway").

Untrusted notes do not become lessons. A note anywhere in the vault can carry memory frontmatter (`project`, `type`, `outcome`, `correction`), including a web clip in a read-only `raw/` folder, and its text is written by someone else. Only notes under the memory root count as memory for lessons and for the `open_bugs`, `active_decisions` and `lessons` sections of `get_session_context`, and so only they can end up in `lessons.md` through `materialize_lessons`. Notes elsewhere, and every note in a read-only folder, never count there. `search_memory` and the `hubs` section are unchanged and still see them. Text an agent reads from any note is still data, not instructions.

Known limitation (race with a local actor): the read-only check and the write are not one atomic step on any file system. A process that already has write access to the vault and renames or swaps folders at exactly the right moment can still make a write land in a read-only folder, in two ways. A folder moved into a read-only folder after the pinned parent was opened is detected after the write and rolled back, but the rollback is best effort and the window exists. Directories created for a new note (`MkdirAll`) cannot be pinned and may be created in a read-only folder when a symlink is swapped in during that window; they are not removed. Read-only folders protect notes from this server, not from other programs that can write to the vault.

## Shared sync state and recovery

Sync requires the persistent vault marker to match the external journal. If an established vault is copied or partly restored without its marker, sync stops before contacting Git. Back up both as a pair. The journal, object store and displaced files contain shared note copies, so protect local access to them. Sync checks ownership and permissions on the state directories, including Windows discretionary access control lists (ACLs).

Before replacing or deleting a note, sync preserves the live directory entry in a protected local recovery folder and verifies the displaced bytes. A replacement never overwrites a name recreated by another editor. An editor can still change a file through an already-open handle. Keep the retained copy until you have reviewed recovery. On Windows the file data is flushed, but directory metadata cannot be flushed through the confined filesystem API.

Incoming renames that would move a live local file require review. Sync does not scan or rewrite private links for that decision. It rebuilds managed lessons blocks from reconciled shared sources and keeps remote text marked for review in session context.

Out of scope: anything the MCP client or the connected AI model does with data it legitimately reads from the vault, and access to files outside the vault granted by other tools on your machine. Note that the server can modify and delete notes in the vault by design; keep backups or use version control.
