package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
	"github.com/nemesis312/obsidian-mcp/v2/internal/memory"
	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

func init() {
	register(registerSaveMemory, registerSearchMemory, registerGetSessionContext, registerMaterializeLessons)
}

const (
	// savedListBudget is the wire bytes each of the two lists of a
	// save_memory result (superseded, not_superseded) may take.
	savedListBudget = 24 << 10
	// lessonsBlockBudget is the wire bytes the block of a materialize_lessons
	// result may take. The block can hold 50 lessons of 500 bytes of angle
	// brackets, 150 KB once each is escaped, so it is cut by wire size.
	lessonsBlockBudget = 56 << 10
	// contextWireBudget is the wire size the session context is cut to if the
	// vault's own bound left it larger (it does not, by design).
	contextWireBudget = HardCapBytes - 2048
)

// ---------------------------------------------------------------------------
// save_memory

type saveMemoryResponse struct {
	Success       bool                  `json:"success"`
	Action        string                `json:"action"`
	ID            string                `json:"id"`
	Path          string                `json:"path"`
	Link          string                `json:"link"`
	Version       string                `json:"version"`
	Superseded    []string              `json:"superseded"`
	NotSuperseded []vault.NotSuperseded `json:"not_superseded"`
	Notes         Notes                 `json:"notes"`
}

func registerSaveMemory(s *server.MCPServer, v *vault.Vault) {
	newWriteTool("save_memory",
		"Save a memory as a note under the memory folder: a decision, a bug, a session summary, a lesson, a plain note, or a page of the LLM wiki (source, entity, concept, synthesis). "+
			"project and title are required; the note's place and name come from them, so send neither a path nor a date. "+
			"Identity: a memory is found by its id when you send one, otherwise by project and title: a title is unique within a project whatever the type, so saving a different type under an existing title is refused (give the page a distinct title or an id of its own). Saving again with the same identity updates the same note and never makes a copy, even when a second process saves at the same moment. "+
			"A new note is created with the frontmatter project, type, status (a bug starts open, everything else active), tags, outcome, correction, relations and dates. "+
			"An update is additive: content is appended as a dated entry under ## Updates, tags and relations are added to the existing ones, and every field you send replaces its old value (status, outcome, correction). Fields you leave out stay as they are. "+
			"Sending content that repeats the latest entry reports unchanged and writes nothing, so a retry is safe. "+
			"To remove or rewrite text, send replace_body true with the full new content and expected_version (the version from get_note or an earlier save_memory result); without expected_version it is refused with nothing changed. Changing the type or the project of an existing id is refused. "+
			"content is at most 65,536 bytes (64 KiB), tags at most 20, and each of related, supersedes and derived_from at most 50 entries. "+
			"related, supersedes and derived_from take the file name of a note or its vault path (memory/app/decision/old.md or old), not a title. related is written as links in a ## Related section of the body, and derived_from as a Derived from line; a name that matches no note is kept as written (a ghost link) and said in notes. A supersedes name that matches no note, or more than one, is reported in not_superseded. A target that belongs to another project is still marked, and a note in notes names its path and project. "+
			"supersedes marks each target memory status superseded in the same call; the new note is written first, so repeating the call finishes a marking that was interrupted. "+
			"Links in content are plain [[name]] links: never put them inside backticks or code fences, where they do not count as links. "+
			"Returns success, action (created, updated or unchanged), id, path (pass it to get_note), link (the ready-to-paste wikilink to this note, for example [[acme-corp]]: use it, or the file name in path, to link to the note, never its title), version (pass it as expected_version to a later write), superseded (paths marked), not_superseded (each with path and reason) and notes. "+
			"Unknown or misspelt parameters are refused with nothing changed. "+
			"Before saving, find existing memories with search_memory; at the start of a task call get_session_context; to turn corrections into a lessons file call materialize_lessons.",
		true,
		reqStrParam("project", "Project the memory belongs to, for example billing-api. Required. Notes of one project share a folder."),
		reqStrParam("title", "Short title of the memory. Required. With project it identifies the memory, so saving the same title again updates it. A title is unique within a project whatever the type."),
		strParam("type", "Kind of memory: decision, session, bug, note, lesson, source, entity, concept or synthesis. Any other text is accepted and kept, with a note in the result. Required for a new memory."),
		strParam("content", "Text of the memory (Markdown). At most 65,536 bytes. On an update it is added as a dated entry; with replace_body it replaces the whole body.").rawText().maxLen(memory.MaxContentBytes),
		strParam("id", "Stable identity of the memory, for example a ticket key. Optional: without it the identity is project and title. At most 128 bytes, no / or \\ characters."),
		strParam("status", "Status of the memory, for example open, active, resolved. Default: open for a bug, active for anything else. Only a status you send changes an existing one."),
		listParam("tags", "Tags to add, without the # sign. Array of strings, or one comma-separated string.", memory.MaxTags),
		strParam("outcome", "How the work turned out: useful, dead_end or corrected. dead_end and corrected memories become lessons. Another text is kept as sent, with a note in the result, and never becomes a lesson."),
		strParam("correction", "For a corrected or dead_end outcome: what to do instead, in one or two sentences. It is the text of the lesson."),
		listParam("related", "Notes this memory relates to: file names or vault paths of existing notes, not titles. Written as links under a ## Related section of the note body.", memory.MaxLinks),
		listParam("supersedes", "Memories this one replaces: file names or vault paths, not titles. Each found memory is marked status superseded.", memory.MaxLinks),
		listParam("derived_from", "Notes this memory was derived from (a raw source, for example): file names or vault paths, not titles.", memory.MaxLinks),
		boolParam("replace_body", "When true, content replaces the whole body instead of being added as an entry. Needs expected_version.", false),
		versionParam(versionDesc+"Required with replace_body; optional otherwise, where a different version is refused with nothing changed."),
	).add(s, v, func(ctx context.Context, a *args) *mcp.CallToolResult {
		req := memory.Save{
			Project: a.Str("project"), Title: a.Str("title"), Type: a.Str("type"), ID: a.Str("id"),
			Status: a.Str("status"), Outcome: a.Str("outcome"), Correction: a.Str("correction"), Content: a.Str("content"),
			Tags: a.List("tags"), Related: a.List("related"), Supersedes: a.List("supersedes"), DerivedFrom: a.List("derived_from"),
			ReplaceBody: a.Bool("replace_body"),
		}
		res, err := v.SaveMemory(ctx, req, a.Str("expected_version"))
		if err != nil {
			return toolError(v, err)
		}
		n := a.Notes()
		if bad := invalidBytes(req.Content); bad > 0 {
			n.Addf("content had %d invalid bytes (NUL or invalid UTF-8); they were removed.", bad)
		}
		for _, note := range res.Notes {
			n.Add(note)
		}
		if o := req.Outcome; o != "" && !memory.KnownOutcome(o) {
			n.Addf("outcome %s is not one of useful, dead_end, corrected. It was kept as sent, and a memory with it is never counted as a lesson.", quote(o))
		}
		var c clipper
		c.odd(res.Path)
		superseded, dropped := fitItems(res.Superseded, savedListBudget, nil)
		if dropped > 0 {
			n.Addf("%d more superseded paths are not listed to keep the response small; search_memory with status superseded finds them.", dropped)
		}
		not, dropped := fitItems(res.NotSuperseded, savedListBudget, nil)
		if dropped > 0 {
			n.Addf("%d more targets that were not marked are not listed to keep the response small.", dropped)
		}
		c.addNotes(&n)
		return jsonResult(saveMemoryResponse{
			Success: true, Action: res.Action, ID: res.ID, Path: res.Path, Link: res.Link, Version: res.Version,
			Superseded: nonNil(superseded), NotSuperseded: nonNilNS(not), Notes: n,
		})
	})
}

// invalidBytes counts the NUL bytes and the bytes of invalid UTF-8 in s.
func invalidBytes(s string) int {
	n := 0
	for i := 0; i < len(s); {
		r, w := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && w == 1 || r == 0 {
			n++
		}
		i += w
	}
	return n
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func nonNilNS(s []vault.NotSuperseded) []vault.NotSuperseded {
	if s == nil {
		return []vault.NotSuperseded{}
	}
	return s
}

// ---------------------------------------------------------------------------
// search_memory

func registerSearchMemory(s *server.MCPServer, v *vault.Vault) {
	newReadTool("search_memory",
		"Search the memory notes saved with save_memory (decisions, bugs, sessions, lessons and wiki pages) and return the best matches first, each with a short snippet. "+
			"It works like search_notes but looks only at memories: notes with both a project and a type in their frontmatter. index.md, log.md and lessons.md files and ordinary notes are never returned. "+
			"Returns at most 10 results by default and 50 at most (limit). "+
			"Words are matched whole, ignoring case and accents, with no stemming; try other word forms or fewer words when nothing is found. "+
			"Filters, all optional and combined with AND: folder, project, type, status, tags, since, until. "+
			"Superseded and resolved memories are returned too, with their status, so filter by status to leave them out. "+
			"Leave query and filters empty to list the newest memories. "+
			"Each result has path (pass it to get_note), title, score, matched_in, snippet, snippet_from, tags, project, type, status and updated. "+
			"The response has total (all matches), count (results in this response), truncated and notes. "+
			"Paging: when next_cursor is present, call again with the same arguments and cursor set to next_cursor, unchanged. A cursor of search_notes does not work here, nor the reverse. At most the first 1,000 matches can be paged to. "+
			"notes lists in plain words anything that was cut, ignored or may be out of date. "+
			"To see what matters at the start of a task, use get_session_context. To search all notes, use search_notes; to get the notes around a question and the notes they link to, use query_graph.",
		searchParams()...,
	).memoryScope().add(s, v, searchHandler(v, true))
}

// ---------------------------------------------------------------------------
// get_session_context

type contextResponse struct {
	Project         string                 `json:"project,omitempty"`
	Sections        []vault.ContextSection `json:"sections"`
	Projects        []string               `json:"projects,omitempty"`
	IndexPath       string                 `json:"index_path,omitempty"`
	LessonsPath     string                 `json:"lessons_path,omitempty"`
	EstimatedTokens int                    `json:"estimated_tokens"`
	MaxTokens       int                    `json:"max_tokens"`
	Truncated       bool                   `json:"truncated"`
	Next            []string               `json:"next,omitempty"`
	Notes           Notes                  `json:"notes"`
}

func registerGetSessionContext(s *server.MCPServer, v *vault.Vault) {
	newReadTool("get_session_context",
		"Get what to know before working on a project: its open bugs, active decisions, lessons and best-connected notes, newest first, trimmed to a token budget. Call it at the start of a task. "+
			"Returns sections in priority order: open_bugs (type bug, status open), active_decisions (type decision, status active), lessons (memories with outcome corrected or dead_end, each with its correction) and hubs (the most linked memories). "+
			"Each section has items (path, title, type, status, date, summary), total (all notes that belong in it) and omitted (how many items were left out). "+
			"Resolved and superseded memories are left out unless include_closed is true; lessons never include superseded notes. Wiki pages (source, entity, concept, synthesis) appear only in hubs. "+
			"max_tokens is the budget for the items, default 4,000 and at most 16,000 (about 4 bytes of text per token); a section always keeps its first item, even when that is over budget. "+
			"The response also has estimated_tokens, truncated, index_path and lessons_path (the project's index.md and lessons.md when they exist), and next: when truncated is true, what to call to get more. "+
			"With no project, or one that has no memories, it lists projects with their memory counts instead. "+
			"Read an item with get_note, passing its path. To search the memories, use search_memory. To save a memory, use save_memory.",
		strParam("project", "Project to describe, as used in save_memory. Leave empty to list the projects that have memories."),
		intParam("max_tokens", "Token budget of the items, estimated as one token per 4 bytes of text.", vault.DefaultContextTokens, 1, vault.MaxContextTokens),
		boolParam("include_closed", "When true, also list resolved bugs, superseded or resolved decisions and their notes. Default false.", false),
	).add(s, v, func(ctx context.Context, a *args) *mcp.CallToolResult {
		res, err := v.SessionContext(ctx, vault.ContextRequest{
			Project: a.Str("project"), MaxTokens: a.Int("max_tokens"), IncludeClosed: a.Bool("include_closed"),
		})
		if err != nil {
			return toolError(v, err)
		}
		n := a.Notes()
		for _, note := range res.Notes {
			n.Add(note)
		}
		var c clipper
		resp := contextResponse{
			Project: c.name(res.Project), Sections: res.Sections, Projects: res.Projects,
			IndexPath: res.IndexPath, LessonsPath: res.LessonsPath,
			EstimatedTokens: res.EstimatedTokens, MaxTokens: res.MaxTokens, Truncated: res.Truncated, Next: res.Next,
		}
		if resp.Sections == nil {
			resp.Sections = []vault.ContextSection{}
		}
		resp.Notes = n
		if cutItems := fitContext(&resp); cutItems > 0 {
			resp.Notes.Addf("%d items were left out to keep the response under the size limit; use search_memory for them.", cutItems)
			if len(resp.Next) == 0 {
				resp.Next = []string{"use search_memory with project and type to page through the rest of a section"}
			}
		}
		c.addNotes(&resp.Notes)
		return jsonResult(resp)
	})
}

// fitContext drops items from the end of resp, from the lowest-priority
// section up, until the response is under the size limit, and returns how many
// it dropped. The vault already bounds the items by wire size, so this is the
// guard behind that bound, not the usual path.
func fitContext(resp *contextResponse) (dropped int) {
	size := func() int { return wireSize(jsonResult(*resp)) }
	for size() > contextWireBudget {
		cut := false
		for min := 1; min >= 0 && !cut; min-- {
			for i := len(resp.Sections) - 1; i >= 0 && !cut; i-- {
				sec := &resp.Sections[i]
				if len(sec.Items) > min {
					sec.Items = sec.Items[:len(sec.Items)-1]
					sec.Omitted++
					cut = true
				}
			}
		}
		if !cut {
			return dropped
		}
		dropped++
		resp.Truncated = true
	}
	return dropped
}

// ---------------------------------------------------------------------------
// materialize_lessons

type materializeResponse struct {
	Success        bool   `json:"success"`
	Path           string `json:"path"`
	Version        string `json:"version"`
	Action         string `json:"action"`
	Lessons        int    `json:"lessons"`
	Total          int    `json:"total"`
	DryRun         bool   `json:"dry_run"`
	Block          string `json:"block"`
	BlockTruncated bool   `json:"block_truncated,omitempty"`
	Notes          Notes  `json:"notes"`
}

func registerMaterializeLessons(s *server.MCPServer, v *vault.Vault) {
	newWriteTool("materialize_lessons",
		"Write the lessons of a project into its lessons.md file (memory/<project>/lessons.md) so they can be read without a search. "+
			"A lesson is a memory with outcome corrected or dead_end, newest first; superseded memories and wiki pages are not lessons. "+
			"Only the generated block between the marker lines is written: the file is created with the block, or the block is replaced, or appended when the file has no markers, and every byte outside the markers is kept. A file whose markers are unbalanced, repeated or inside a code fence is refused with nothing changed. "+
			"Run it after saving corrected or dead_end memories; running it again with nothing new reports unchanged and writes nothing. "+
			"max_lessons is how many lessons the block lists: default 20, at most 50. "+
			"dry_run true shows what would happen and writes nothing; sent empty it is refused, never read as false. "+
			"Returns success, path, version (of the file after the write), action (created, updated, unchanged, would_create or would_update), lessons (listed in the block), total (all the project has), dry_run and block (the generated block). "+
			"block is cut, with block_truncated true and a note, when it would not fit in the response; the file on disk always has the whole block, so read it with get_note. "+
			"Unknown or misspelt parameters are refused with nothing changed. "+
			"To see lessons without writing, call get_session_context. To record a lesson, use save_memory with outcome corrected or dead_end.",
		false,
		reqStrParam("project", "Project whose lessons to write, as used in save_memory. Required."),
		intParam("max_lessons", "Most lessons the block lists.", vault.DefaultLessons, 1, index.MaxLessons),
		boolParam("dry_run", "When true, show the action and the block and write nothing. Sent empty or null it is refused, never read as false.", false).guard(),
	).add(s, v, func(ctx context.Context, a *args) *mcp.CallToolResult {
		res, err := v.MaterializeLessons(ctx, a.Str("project"), a.Int("max_lessons"), a.Bool("dry_run"))
		if err != nil {
			return toolError(v, err)
		}
		n := a.Notes()
		var c clipper
		c.odd(res.Path)
		if page, err := v.SearchMemory(ctx, vault.SearchRequest{Filter: index.Filter{Project: a.Str("project")}, Limit: 1}); err == nil && page.Total == 0 {
			n.Add("The project has no memories, so the block lists nothing. If the name is a typo, find the right one with get_session_context (it lists projects).")
		}
		block, cut := fitBlock(res.Block, lessonsBlockBudget)
		if cut {
			if res.DryRun {
				n.Add("block is cut to fit the response; it is the start of the block that would be written. Run again without dry_run, then read the whole block from lessons.md with get_note.")
			} else {
				n.Add("block is cut to fit the response. lessons.md has the whole block; read it with get_note.")
			}
		}
		c.addNotes(&n)
		return jsonResult(materializeResponse{
			Success: true, Path: res.Path, Version: res.Version, Action: res.Action,
			Lessons: res.Lessons, Total: res.Total, DryRun: res.DryRun,
			Block: block, BlockTruncated: cut, Notes: n,
		})
	})
}

// fitBlock keeps the leading lines of block whose size on the wire (see
// wireLen) is within budget, and reports whether it cut. It cuts at a line
// end. A line is measured as the text of a result is: JSON-escaped once into
// the result's text, and that escaped again on the wire.
func fitBlock(block string, budget int) (string, bool) {
	if blockWire(block) <= budget {
		return block, false
	}
	var out strings.Builder
	used := 0
	for _, line := range strings.SplitAfter(block, "\n") {
		w := blockWire(line)
		if used+w > budget {
			break
		}
		used += w
		out.WriteString(line)
	}
	return out.String(), true
}

// blockWire is the wire size of s as a member of the result's JSON.
func blockWire(s string) int {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		return len(s) * 6
	}
	b := bytes.TrimRight(buf.Bytes(), "\n")
	if len(b) >= 2 {
		b = b[1 : len(b)-1] // the quotes are not part of the text
	}
	return wireLen(string(b))
}
