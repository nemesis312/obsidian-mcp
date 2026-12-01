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
- Write tools (`create_note`, `append_to_note`, `patch_note`, `update_frontmatter`, `delete_note`) only operate on `.md` files.
- Read-only folders (`--readonly-folders`) are enforced at one choke point every write passes. A path is inside a read-only folder when the file system says so (each existing ancestor directory is compared by identity with the folder, so case and Unicode folding, 8.3 short names and symlinks cannot get around it) or when its folded name matches (for folders that do not exist yet; this over-matches on case-sensitive file systems on purpose). Writes go through the parent folder opened as an `os.Root` and verified just before the write, and are checked again right after it; a write that fails the second check is rolled back.
- The server communicates over stdio and opens no network listener.
- The server does not execute note contents.

Known limitation (race with a local actor): the read-only check and the write are not one atomic step on any file system. A process that already has write access to the vault and renames or swaps folders at exactly the right moment can still make a write land in a read-only folder, in two ways. A folder moved into a read-only folder after the pinned parent was opened is detected after the write and rolled back, but the rollback is best effort and the window exists. Directories created for a new note (`MkdirAll`) cannot be pinned and may be created in a read-only folder when a symlink is swapped in during that window; they are not removed. Read-only folders protect notes from this server, not from other programs that can write to the vault.

Out of scope: anything the MCP client or the connected AI model does with data it legitimately reads from the vault, and access to files outside the vault granted by other tools on your machine. Note that the server can modify and delete notes in the vault by design; keep backups or use version control.
