package tools

// Migration is one row of the v1 to v2 migration table: a tool the v2 server no
// longer registers under that name, and what replaces it. The table is the
// single source of truth for removed and renamed tool names. The README
// migration section, the "no stale name" tests and the release notes all read
// it, and no other file may name a removed tool.
type Migration struct {
	// Old is the removed tool name; New is the tool that replaces it. New is
	// never empty: every removed tool has a successor.
	Old, New string
	// Params is the old call spelled next to the new one.
	Params string
	// Result is what changes in the answer.
	Result string
}

// Migrations lists every tool name removed or renamed in v2.
var Migrations = []Migration{
	{
		Old:    "search_vault",
		New:    "search_notes",
		Params: `search_vault(query, limit, cursor)  ->  search_notes(query, match="all", limit, cursor)`,
		Result: "matches: [path] becomes results: [{path, title, score, snippet, ...}]. The limit default and cap change from 50 / 200 to 10 / 50. For paths only, read results[].path.",
	},
	{
		Old:    "get_backlinks",
		New:    "get_neighbors",
		Params: `get_backlinks(path, limit, cursor)  ->  get_neighbors(path, direction="in", depth=1, limit, cursor)`,
		Result: "Rows {from, kind, ambiguous, relation} become {path, kind (note, attachment or unresolved), depth, via, relations, forward, link_kinds, ambiguous}: one row per linking note, not one per relation, and relations lists at most 10 names (relations_truncated says more exist; get_link_graph lists all). Sorted by path. get_neighbors also takes a relation filter, which get_backlinks did not. The limit default and cap change from 100 / 500 to 50 / 200. count in a response becomes returned. The addressed note's path_too_long is gone.",
	},
	{
		Old:    "get_outgoing_links",
		New:    "get_neighbors",
		Params: `get_outgoing_links(path, limit, cursor)  ->  get_neighbors(path, direction="out", depth=1, limit, cursor)`,
		Result: "to becomes path. to_kind: ghost becomes kind: unresolved (with example). One row per linked note, not one per relation: relations lists at most 10 names (relations_truncated says more exist; get_link_graph lists all). Sorted by path, not source order. Self-links are no longer listed. get_neighbors also takes a relation filter, which get_outgoing_links did not. The limit default and cap change from 100 / 500 to 50 / 200. count in a response becomes returned. The addressed note's path_too_long is gone.",
	},
	{
		Old:    "get_notes_by_tag",
		New:    "list_vault_files",
		Params: `get_notes_by_tag(tag, limit, cursor)  ->  list_vault_files(tags=[tag], limit, cursor), optionally with folder`,
		Result: "notes (paths) becomes files, and messages becomes notes. The tag echo is gone. The limit default and cap change from 100 / 500 to 200 / 1,000.",
	},
	{
		Old:    "patch_note",
		New:    "replace_note",
		Params: `patch_note(path, content, expected_version)  ->  replace_note(path, content, expected_version)`,
		Result: "Unchanged.",
	},
}

// RemovedNames returns the removed tool names, in table order.
func RemovedNames() []string {
	names := make([]string, 0, len(Migrations))
	for _, m := range Migrations {
		names = append(names, m.Old)
	}
	return names
}
