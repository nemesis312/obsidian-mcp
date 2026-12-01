package guide

import "strings"

// The server instructions are built from these constants. They are sent in the
// initialize response; not every client shows them, so nothing in the server
// depends on an agent having read them, and every rule here is also in the
// template that get_agent_guide returns. They name no vendor, no client file
// and no path, and they hold no placeholder: they are the same for every
// vault. Keep the total between InstructionsMin and InstructionsMax characters
// (a test checks it).
const (
	instrIntro = "This server gives you a vault of Markdown notes for long-term memory and a wiki."

	instrLoop = "Loop for every task:\n" +
		"1. Start: call get_session_context with the project name. Before you decide something, call search_memory.\n" +
		"2. Work: read notes with get_note, find them with search_notes, and link the notes you write with [[note name]].\n" +
		"3. Finish: call save_memory with project, title, type and content. Saving the same project and title again adds a dated entry to the same note, never a copy. For a mistake or a dead end, also send outcome (corrected or dead_end) and correction."

	instrRules = "The three rules that matter most:\n" +
		"- Links: write [[file-name]] as plain text, taken from the link save_memory returns or from a path, never a title. In backticks or code fences it is not a link.\n" +
		"- Versions: replacing or deleting existing text needs expected_version, the version string from get_note or your last write of that note. Without it the call is refused.\n" +
		"- Folders that are read-only hold raw sources, and no write tool can change them. get_vault_overview lists them in read_only_folders. Read a file that is not a note with your own file access."

	instrGuide = "For note types, wiki workflows (ingest, query, lint) and the index.md and log.md formats, call get_agent_guide. If get_vault_overview says conventions.read_with is get_note, read the vault's own AGENTS.md with get_note instead."

	instrNotes = "Read the notes in each result: they say what was cut or ignored. If next_cursor is present, call again with the same arguments and that cursor."
)

// Instructions length limits, in characters (decided 2026-12-01: not every
// client shows them and each session pays their tokens).
const (
	InstructionsMin = 1200
	InstructionsMax = 1500
)

// Instructions returns the text of the server instructions.
func Instructions() string {
	return strings.Join([]string{instrIntro, instrLoop, instrRules, instrGuide, instrNotes}, "\n\n")
}
