package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
	"github.com/nemesis312/obsidian-mcp/v2/internal/search"
	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// plural returns the count and the noun form that goes with it: "1 note",
// "2 notes".
func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

// notePathDesc describes the "path" argument of every tool that takes an
// existing note.
const notePathDesc = `Note path (with or without .md) or bare note name, e.g. "projects/x/Note.md" or "Note". A leading "/" means the vault root.`

// Limits of the bounded read tools. The schema shows the same numbers (the
// parameter declarations use them).
const (
	// get_note: bytes of note text per call.
	getNoteDefaultBytes = 64 * 1024
	getNoteMaxBytes     = 90000
	getNoteMinBytes     = 16
	// getNoteMaxOffset is the largest offset accepted: no note this server
	// reads is longer (vault.MaxNoteBytes), so every next_offset is accepted.
	getNoteMaxOffset = vault.MaxNoteBytes

	searchVaultDefaultLimit = 50
	searchVaultMaxLimit     = vault.MaxSearchVaultResults

	listFilesDefaultLimit = 200
	listFilesMaxLimit     = 1000

	// maxFrontmatterBytes is the longest frontmatter (as compact JSON) that
	// get_frontmatter returns.
	maxFrontmatterBytes = 90000

	// metaListMax is how many outgoing links and how many backlinks
	// get_note_metadata lists.
	metaListMax = 50
	// metaListBudget is the wire bytes each of those two lists may take, and
	// metaFrontmatterBudget the wire bytes the frontmatter may take there, so
	// the three together and the rest of the response stay under HardCapBytes.
	metaListBudget        = 16 * 1024
	metaFrontmatterBudget = HardCapBytes - 40*1024

	// listBodyBudget is the wire bytes of the path list of list_vault_files and
	// search_vault; the rest of HardCapBytes is left for the other members.
	listBodyBudget = HardCapBytes - 12*1024
)

// RegisterReadTools registers all read-only tools
func RegisterReadTools(s *server.MCPServer, v *vault.Vault) {
	registerListVaultFiles(s, v)
	registerGetNote(s, v)
	registerSearchVault(s, v)
	registerGetFrontmatter(s, v)
	registerGetNoteMetadata(s, v)
}

// prefixed is toolError with the text the v1 tool put in front of a vault
// error ("failed to read note: "), kept so a client that matches on it still
// works. A cancellation is not a failure of the note and gets no prefix.
func prefixed(v *vault.Vault, prefix string, err error) *mcp.CallToolResult {
	res := toolError(v, err)
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return res
	}
	return errorResult(prefix + text0(res))
}

// pathItems applies the display limit of a path to each item. A path that is
// too long to return is shown cut and counted, so the response can say so (a
// bare string has no room for a path_too_long flag, so the count is a member
// of the response and a note names it).
func pathItems(c *clipper, in []string) []string {
	out := make([]string, 0, len(in))
	for _, p := range in {
		s, _ := c.path(p)
		out = append(out, s)
	}
	return out
}

// addPathNotes adds the notes of c for a response whose items are bare path
// strings, and returns how many paths were too long to return in full.
func addPathNotes(c *clipper, n *Notes) (tooLong int) {
	tooLong = c.longPath
	c.longPath = 0 // clipper.addNotes would say "path_too_long is true on them"
	c.addNotes(n)
	if tooLong > 0 {
		n.Addf("%d paths are longer than %d bytes and are shown cut, ending in …. A cut path cannot be passed to another tool. Find such a note with search_notes and a folder filter, or rename it.", tooLong, maxPathBytes)
	}
	return tooLong
}

// ---------------------------------------------------------------------------
// list_vault_files

type listFilesResponse struct {
	Files        []string `json:"files"`
	Count        int      `json:"count"`
	Total        int      `json:"total"`
	Truncated    bool     `json:"truncated"`
	NextCursor   string   `json:"next_cursor,omitempty"`
	PathsTooLong int      `json:"paths_too_long,omitempty"`
	Notes        Notes    `json:"notes"`
}

func registerListVaultFiles(s *server.MCPServer, v *vault.Vault) {
	params := append(filterParams("folder"), limitParam(listFilesDefaultLimit, listFilesMaxLimit), cursorParam())
	newReadTool("list_vault_files",
		"List the markdown notes of the vault as vault-relative paths, sorted by path. "+
			"Returns at most 200 paths by default and 1,000 at most (limit). "+
			"folder limits the list to one folder and its subfolders. "+
			"The response has files, count (paths in this response), total (all paths that match) and truncated. "+
			"Paging: when next_cursor is present, call again with the same arguments and cursor set to next_cursor, unchanged; repeat until next_cursor is absent. "+
			"A path may be passed to get_note. "+
			"To find notes by words, use search_notes. For counts and a map of the vault, use get_vault_overview.",
		params...,
	).add(s, func(ctx context.Context, a *args) *mcp.CallToolResult {
		cur, err := a.Cursor()
		if err != nil {
			return errorResult(err.Error())
		}
		f := a.Filter()
		paths, total, next, err := v.ListNotesPage(f, cur.After, a.Int("limit"))
		if err != nil {
			return toolError(v, err)
		}
		gen := v.IndexGeneration()
		n := a.Notes()
		var c clipper
		files := pathItems(&c, paths)
		files, dropped := fitItems(files, listBodyBudget, nil)
		more := next != ""
		if dropped > 0 {
			more = true
			next = paths[len(files)-1]
			n.Addf("%d paths were left out to keep the response under the size limit. The next page starts with them.", dropped)
		}
		if cur.Set && cur.Total != total {
			n.Addf("The number of notes changed since the previous page (%d then, %d now). Pages continue after the last path returned, so no path is repeated; a note added before that path is not in this listing.", cur.Total, total)
		}
		if total == 0 && f.Folder != "" {
			n.Add("No notes found in this folder. The folder is relative to the vault root, for example projects/api. Call list_vault_files without folder to see the vault.")
		}
		nextCursor := ""
		if more {
			files, nextCursor = keysetPage(a, &n, paths, files, next, total, gen)
		}
		tooLong := addPathNotes(&c, &n)
		if nextCursor != "" {
			n.Add("More paths follow: call list_vault_files again with the same arguments and cursor set to next_cursor, unchanged.")
		}
		return jsonResult(listFilesResponse{
			Files: files, Count: len(files), Total: total, Truncated: more, NextCursor: nextCursor,
			PathsTooLong: tooLong, Notes: n,
		})
	})
}

// keysetPage issues the cursor that continues after the last of files, a page
// of the sorted list paths (files is paths, possibly cut short for size and
// with long paths clipped for display); next is the key of its last path. When
// that key is too long to fit in a cursor (a path longer than any note the
// tools address), the page gives up its last path, so the cursor points at the
// one before it and the page that follows starts with the long path. A page that
// cannot shrink further says exactly how to read the rest. It returns the files
// to send and the cursor ("" only when no cursor can be made).
func keysetPage(a *args, n *Notes, paths, files []string, next string, total int, gen uint64) ([]string, string) {
	dropped := 0
	for {
		s, err := encodeCursor(a.def.name, a.fingerprint(), cursor{After: next, Total: total, Gen: gen})
		if err == nil {
			if dropped > 0 {
				n.Addf("%s of this page were left for the next page, because their paths are too long to continue from.", plural(dropped, "path", "paths"))
			}
			return files, s
		}
		if len(files) <= 1 {
			n.Add("There are more paths, but the one returned is too long (over about 3,000 bytes) for a cursor to continue after it. To list the rest, call list_vault_files with folder set to each other folder of the vault (get_vault_overview lists them), or rename the note.")
			return files, ""
		}
		files = files[:len(files)-1]
		next = paths[len(files)-1]
		dropped++
	}
}

// ---------------------------------------------------------------------------
// get_note

// noteResult is the response of get_note. path, version and content are the
// members of v1.x; the others say where in the note this part is.
type noteResult struct {
	Path             string `json:"path"`
	PathTooLong      bool   `json:"path_too_long,omitempty"`
	Version          string `json:"version"`
	Content          string `json:"content"`
	Size             int    `json:"size"` // the same number as total_bytes: the key the plan names
	TotalBytes       int    `json:"total_bytes"`
	ReturnedBytes    int    `json:"returned_bytes"`
	Offset           int    `json:"offset"`
	Truncated        bool   `json:"truncated"`
	NextOffset       int    `json:"next_offset,omitempty"`
	InvalidUTF8Bytes int    `json:"invalid_utf8_bytes,omitempty"`
	Notes            Notes  `json:"notes"`
}

// Wire cost of the characters of note text, in the units of the cap guard. The
// content is a string inside the JSON of the result (escaped once, without the
// HTML escapes), and that JSON is a string inside the JSON-RPC response (escaped
// again, with them), so a byte costs what the two escapes make of it. The
// table is built with the real encoders (see wireLen and jsonResult), so it
// cannot drift from them; a test compares it to the size of real responses.
var (
	asciiWireCost [utf8.RuneSelf]int
	invalidCost   int // one byte of invalid UTF-8: written as �
	separatorCost int // U+2028 and U+2029: always written as
)

func init() {
	cost := func(s string) int {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(s)
		text := strings.TrimSuffix(buf.String(), "\n")
		return wireLen(text[1 : len(text)-1])
	}
	for b := 0; b < utf8.RuneSelf; b++ {
		asciiWireCost[b] = cost(string(rune(b)))
	}
	invalidCost = cost("\xff")
	separatorCost = cost(" ")
}

// cutByWire returns how many leading bytes of s fit in budget wire bytes, cut
// at a character boundary (an invalid byte counts as one character), and how
// many invalid bytes that prefix holds. It always takes at least one character
// of a non-empty s, so a reader that continues after it always advances.
func cutByWire(s string, budget int) (n, invalid int) {
	used := 0
	for n < len(s) {
		cost, w, bad := 0, 1, false
		if c := s[n]; c < utf8.RuneSelf {
			cost = asciiWireCost[c]
		} else {
			r, size := utf8.DecodeRuneInString(s[n:])
			w = size
			switch {
			case r == utf8.RuneError && size <= 1:
				cost, bad = invalidCost, true
			case r == 0x2028 || r == 0x2029:
				cost = separatorCost
			default:
				cost = size
			}
		}
		if used+cost > budget && n > 0 {
			break
		}
		if bad {
			invalid++
		}
		used += cost
		n += w
	}
	return n, invalid
}

func registerGetNote(s *server.MCPServer, v *vault.Vault) {
	newReadTool("get_note",
		"Read one note. Returns path, version, content, size (the whole note in bytes; total_bytes has the same value), returned_bytes, offset, truncated and notes. "+
			"The content is at most 65,536 bytes by default (max_bytes; 90,000 at most), and fewer when the text has many quotes, line breaks or < > & characters, which take more room in the response. "+
			"A short note comes back whole. "+
			"For a longer one, truncated is true and next_offset is where the next part starts: call get_note again with the same path and offset set to next_offset, and repeat until truncated is false (next_offset is then absent). "+
			"The parts do not overlap and, for a note that is valid UTF-8, join into the exact note. "+
			"Bytes that are not valid UTF-8 are shown as the replacement character U+FFFD and counted in invalid_utf8_bytes, so the parts of such a note do not reproduce it exactly; offsets still count the original bytes. "+
			"offset counts bytes, not characters: send only 0 or a next_offset value. "+
			"version is the version of the whole note, the same on every part; it is computed over the whole note on every call. If it changes between parts, the note was edited: start again from offset 0. "+
			"Notes up to 64 MiB (67,108,864 bytes) can be read. A larger note is refused with an error that gives its size, because the version of the whole note is computed on each call; use get_frontmatter for its frontmatter and get_outgoing_links and get_backlinks for its links. "+
			"Pass the version of the first part as expected_version on the next parts to get an error when that happens. "+
			"Pass version as expected_version when you replace or delete the note. "+
			"To find a passage in a long note without reading it all, use search_notes. To read only the frontmatter, use get_frontmatter.",
		reqStrParam("path", notePathDesc),
		intParam("offset", "Byte offset where this part starts. Use 0 for the start of the note, or the next_offset of the previous response. Bytes, not characters.", 0, 0, getNoteMaxOffset),
		intParam("max_bytes", "Most bytes of note text to return in this call. The response can hold fewer when the text is costly to escape.", getNoteDefaultBytes, getNoteMinBytes, getNoteMaxBytes),
		strParam("expected_version", "Optional. The version returned with the first part. When the note no longer has it, the call fails instead of returning a part of a changed note."),
	).add(s, func(ctx context.Context, a *args) *mcp.CallToolResult {
		offset := a.Int("offset")
		snap, size, _, err := v.ReadNoteRange(ctx, a.Str("path"), offset, a.Int("max_bytes"))
		if err != nil {
			return prefixed(v, "failed to read note: ", err)
		}
		if exp := a.Str("expected_version"); exp != "" && exp != snap.Version {
			return errorResult(fmt.Sprintf("version conflict: the note changed since its first part was read (expected_version differs from the current version %s). Call get_note again from offset 0 without expected_version, and read all parts again.", snap.Version))
		}

		var c clipper
		path, long := c.path(snap.Path)
		n := a.Notes()
		c.addNotes(&n)
		res := noteResult{
			Path: path, PathTooLong: long, Version: snap.Version, Size: size, TotalBytes: size, Offset: offset, Notes: n,
		}

		// The room for content is what is left of the cap after everything
		// else in the response, measured with the largest numbers the response
		// can hold and every note it can carry, so the real response is never
		// bigger. The final size is checked, and the room reduced, below.
		worst := res
		worst.ReturnedBytes, worst.NextOffset, worst.Truncated, worst.InvalidUTF8Bytes = size, size, true, size
		worst.Notes = n.Copy()
		noteContinue(&worst.Notes, offset, size, size, snap.Version)
		noteWireCut(&worst.Notes, size, size)
		noteInvalid(&worst.Notes, size)
		budget := HardCapBytes - wireSize(jsonResult(worst)) - 16
		if budget < 1024 {
			budget = 1024 // unreachable: the notes and the path are bounded
		}

		for attempt := 0; attempt < 6; attempt++ {
			cut, invalid := cutByWire(snap.Content, budget)
			out := res
			out.Notes = n.Copy()
			out.Content = snap.Content[:cut]
			out.ReturnedBytes = cut
			out.Truncated = offset+cut < size
			if out.Truncated {
				out.NextOffset = offset + cut
				noteContinue(&out.Notes, offset, cut, size, snap.Version)
				if cut < len(snap.Content) {
					noteWireCut(&out.Notes, cut, a.Int("max_bytes"))
				}
			}
			if invalid > 0 {
				out.InvalidUTF8Bytes = invalid
				noteInvalid(&out.Notes, invalid)
			}
			r := jsonResult(out)
			if over := wireSize(r) - HardCapBytes; over > 0 {
				budget -= over + 16
				continue
			}
			return r
		}
		return errorResult("get_note could not fit this part of the note in a response. Call again with a smaller max_bytes.")
	})
}

// noteContinue says exactly what to send to read on.
func noteContinue(n *Notes, offset, returned, size int, version string) {
	n.Addf("This is bytes %d to %d of %d. To read on, call get_note again with the same path, offset=%d and expected_version=%s. Stop when truncated is false. If the version in a later part differs, the note changed: start again from offset 0.",
		offset, offset+returned, size, offset+returned, version)
}

// noteWireCut explains why a part is shorter than the max_bytes asked for.
func noteWireCut(n *Notes, returned, requested int) {
	n.Addf("This part holds %d of the %d bytes requested, because quotes, line breaks and < > & characters take more room in the response than their size. Nothing is lost: the next part starts exactly where this one stops.", returned, requested)
}

// noteInvalid says that bytes of the text could not be shown.
func noteInvalid(n *Notes, invalid int) {
	if invalid == 1 {
		n.Add("1 byte of this part is not valid UTF-8 text. It is shown as the replacement character (U+FFFD), so this text does not reproduce it. offset and next_offset still count the original bytes.")
		return
	}
	n.Addf("%d bytes of this part are not valid UTF-8 text. They are shown as the replacement character (U+FFFD), so this text does not reproduce them. offset and next_offset still count the original bytes.", invalid)
}

// ---------------------------------------------------------------------------
// search_vault

type searchVaultResponse struct {
	Matches      []string `json:"matches"`
	Count        int      `json:"count"`
	Total        int      `json:"total"`
	Truncated    bool     `json:"truncated"`
	NextCursor   string   `json:"next_cursor,omitempty"`
	Terms        []string `json:"terms"`
	PathsTooLong int      `json:"paths_too_long,omitempty"`
	Notes        Notes    `json:"notes"`
}

// noWordsMessage says why a query has no searchable words, from what the query
// holds (it does not repeat the query). Words are runs of letters or digits of
// at least 2 characters; each Han, Hiragana or Katakana character is one.
func noWordsMessage(query string) string {
	hasAlnum := false
	for _, r := range query {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			hasAlnum = true
			break
		}
	}
	var why string
	switch {
	case strings.TrimSpace(query) == "":
		why = "The query is empty or only spaces."
	case !hasAlnum:
		why = "The query holds only symbols or punctuation, which are ignored."
	default:
		why = "Every word in the query is a single letter or digit, or too long to search (over 64 bytes), and those are ignored."
	}
	return why + " Search needs words of at least 2 letters or digits (each Chinese or Japanese character also counts as a word). Send plain words, for example query=\"refresh token\". To list notes without words, use list_vault_files."
}

func registerSearchVault(s *server.MCPServer, v *vault.Vault) {
	newReadTool("search_vault",
		"Find notes that contain every word of a query, best match first. This is the simple search: it returns note paths only. "+
			"Matching is by whole word, ignoring case and accents (apagon finds apagón). Every word must appear in the note. "+
			"There is no stemming, so authen does not find authentication. "+
			"A word is a run of letters or digits of at least 2 characters; punctuation, symbols and one-letter words are ignored, so C++ is not searchable. Each Chinese or Japanese character (Han, Hiragana, Katakana) counts as a word by itself. "+
			"Returns at most 50 paths by default and 200 at most (limit). "+
			"The response has matches (paths, best first), count (paths in this response), total (all notes that match), truncated and terms (the words searched). "+
			"Paging: when next_cursor is present, call again with the same arguments and cursor set to next_cursor, unchanged; when it is absent there is nothing more to page. "+
			"Only the first 1,000 matches can be paged to: if truncated is true and next_cursor is absent, more than 1,000 notes match, and the notes say to narrow the query or use search_notes with filters (folder, tags, dates). "+
			"A path may be passed to get_note. "+
			"For snippets, filters (folder, tags, dates) or notes that match only some of the words, use search_notes.",
		reqStrParam("query", "Words to search for, for example: refresh token. Up to 16 distinct words and 512 bytes are used."),
		limitParam(searchVaultDefaultLimit, searchVaultMaxLimit),
		cursorParam(),
	).add(s, func(ctx context.Context, a *args) *mcp.CallToolResult {
		cur, err := a.Cursor()
		if err != nil {
			return errorResult(err.Error())
		}
		if cur.Off > index.MaxSearchDepth {
			return errorResult(fmt.Sprintf("cursor points past the first %d matches, which is as far as results can be paged. Use more specific words, then call again without cursor.", index.MaxSearchDepth))
		}
		query := a.Str("query")
		if q, _ := search.ParseQuery(query, true); len(q.Terms) == 0 {
			return errorResult(noWordsMessage(query))
		}
		page, err := v.Search(ctx, vault.SearchRequest{
			Query: query, All: true, Limit: a.Int("limit"), Offset: cur.Off, NoSnippets: true,
		})
		if err != nil {
			return toolError(v, err)
		}

		n := a.Notes()
		var c clipper
		paths := make([]string, 0, len(page.Hits))
		for _, h := range page.Hits {
			paths = append(paths, h.Path)
		}
		matches, dropped := fitItems(pathItems(&c, paths), listBodyBudget, nil)
		next, more := page.NextOffset, page.HasMore
		if dropped > 0 {
			next, more = page.Offset+len(matches), true
			n.Addf("%d paths were left out to keep the response under the size limit. The next page starts with them.", dropped)
		}
		if more && next <= cur.Off {
			return errorResult("The search could not continue from here. Use more specific words.") // a cursor must always advance
		}
		if cur.changed(page.Total, page.Generation) {
			n.noteIfChanged(cur, page.Total, page.Generation)
		}
		if page.DroppedTerms > 0 {
			n.Addf("The query has %d more distinct words than the 16 that are used. The extra words were ignored. Use fewer, more specific words.", page.DroppedTerms)
		}
		if page.QueryTruncated {
			n.Add("The query is longer than 512 bytes, so its end was ignored. Shorten it.")
		}
		if page.PagingLimited {
			n.Addf("More than %d notes match, and only the first %d can be paged to. Use more specific words, or use search_notes with filters such as folder, tags or since.", index.MaxSearchDepth, index.MaxSearchDepth)
		}
		if page.PartialDocs > 0 {
			if page.PartialDocs == 1 {
				n.Add("1 note in the vault is very large and only partly searched, so a search can miss words in it.")
			} else {
				n.Addf("%d notes in the vault are very large and only partly searched, so a search can miss words in them.", page.PartialDocs)
			}
		}
		if page.Total == 0 {
			n.Add("No note contains every word. Words are matched whole, with no stemming: try other word forms or fewer words, or use search_notes with match=any.")
		}
		tooLong := addPathNotes(&c, &n)
		nextCursor := ""
		if more {
			// No After key: a path in the cursor could make it too long to issue.
			nextCursor = a.NextCursor(&n, cursor{Off: next, Total: page.Total, Gen: page.Generation})
			if nextCursor != "" {
				n.Add("Pass next_cursor as cursor, with the same other arguments, to get the next results.")
			}
		}
		terms := page.Terms
		if terms == nil {
			terms = []string{}
		}
		return jsonResult(searchVaultResponse{
			Matches: matches, Count: len(matches), Total: page.Total, Truncated: more || page.PagingLimited,
			NextCursor: nextCursor, Terms: terms, PathsTooLong: tooLong, Notes: n,
		})
	})
}

// ---------------------------------------------------------------------------
// get_frontmatter and get_note_metadata

// frontmatterJSON is the frontmatter as the compact JSON the tools return, or
// the reason it cannot be returned: it cannot be written as JSON (err), or its
// text is over limitBytes or takes more than limitWire bytes on the wire (tooLarge
// holds a sentence that names the limit that was exceeded and its size).
func frontmatterJSON(fm map[string]any, limitBytes, limitWire int) (text string, tooLarge string, err error) {
	res := jsonResult(fm)
	if res.IsError {
		return "", "", errors.New("the frontmatter holds a value that cannot be written as JSON")
	}
	text = text0(res)
	// The wire limit is checked first: it is the smaller one wherever it applies,
	// so the sentence names the limit that actually stopped the frontmatter.
	if w := wireLen(text); w > limitWire {
		return text, fmt.Sprintf("it is %s bytes as JSON and takes %s bytes in the response once quotes, line breaks and < > & characters are escaped, over the %s bytes that fit", commaInt(len(text)), commaInt(w), commaInt(limitWire)), nil
	}
	if len(text) > limitBytes {
		return text, fmt.Sprintf("it is %s bytes as JSON, over the %s bytes that are returned", commaInt(len(text)), commaInt(limitBytes)), nil
	}
	return text, "", nil
}

// commaInt writes n with thousands separators, as the descriptions do.
func commaInt(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func registerGetFrontmatter(s *server.MCPServer, v *vault.Vault) {
	newReadTool("get_frontmatter",
		"Read the YAML frontmatter of a note as one JSON object, with the keys the note has. "+
			"A note without frontmatter returns {}. "+
			"Only the start of the note is read, however long the note is. "+
			"The frontmatter is returned when it is at most 90,000 bytes as JSON and fits in the response (about 100 KB once quotes, line breaks and < > & characters are escaped); otherwise the call is an error that says which limit was exceeded, and the note can still be read with get_note. "+
			"To read the whole note, use get_note. For links and tags as well, use get_note_metadata.",
		reqStrParam("path", notePathDesc),
	).add(s, func(ctx context.Context, a *args) *mcp.CallToolResult {
		fm, err := v.GetFrontmatter(a.Str("path"))
		if err != nil {
			return prefixed(v, "failed to get frontmatter: ", err)
		}
		text, tooLarge, err := frontmatterJSON(fm, maxFrontmatterBytes, HardCapBytes-256)
		switch {
		case err != nil:
			return errorResult("get_frontmatter cannot return this note's frontmatter: " + err.Error() + ". Read the note with get_note to see the text.")
		case tooLarge != "":
			return errorResult("get_frontmatter cannot return this note's frontmatter: " + tooLarge + ". Read the start of the note with get_note: the frontmatter is the text between the first two --- lines.")
		}
		return mcp.NewToolResultText(text)
	})
}

type metadataResult struct {
	Path                string   `json:"path"`
	PathTooLong         bool     `json:"path_too_long,omitempty"`
	Version             string   `json:"version"`
	Frontmatter         any      `json:"frontmatter,omitempty"`
	FrontmatterTooLarge bool     `json:"frontmatter_too_large,omitempty"`
	Outgoing            []string `json:"outgoing"`
	OutgoingTotal       int      `json:"outgoing_total"`
	OutgoingTruncated   bool     `json:"outgoing_truncated"`
	Backlinks           []string `json:"backlinks"`
	BacklinksTotal      int      `json:"backlinks_total"`
	BacklinksTruncated  bool     `json:"backlinks_truncated"`
	PathsTooLong        int      `json:"paths_too_long,omitempty"`
	Notes               Notes    `json:"notes"`
}

// distinctLimited returns the distinct values of in (first seen first), how
// many there are, and the first metaListMax of them.
func distinctLimited(in []string) (first []string, total int) {
	seen := make(map[string]struct{}, len(in))
	for _, p := range in {
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		total++
		if len(first) < metaListMax {
			first = append(first, p)
		}
	}
	return first, total
}

func registerGetNoteMetadata(s *server.MCPServer, v *vault.Vault) {
	newReadTool("get_note_metadata",
		"Get the metadata of one note: path, version, frontmatter, outgoing (paths the note links to) and backlinks (paths of notes that link to it). "+
			"Each list holds distinct paths, at most 50 by default and always (a link to a missing note shows its name). "+
			"outgoing_total and backlinks_total give the full counts, and outgoing_truncated and backlinks_truncated are true when a list was cut. "+
			"For the full lists in pages, use get_outgoing_links and get_backlinks. "+
			fmt.Sprintf("The frontmatter is included when it fits beside the two link lists: its JSON may take at most %s bytes in the response, measured after escaping (quotes, backslashes, line breaks and < > & characters take 2 to 6 bytes each, so a plain-text frontmatter of about 60,000 bytes fits and one full of quotes or < > & does not). ", commaInt(metaFrontmatterBudget))+
			"A larger frontmatter is left out and frontmatter_too_large is true: read it with get_frontmatter, which returns it when it fits a response (up to 90,000 bytes as JSON, about 100 KB after escaping), and only if that also refuses, with get_note. "+
			fmt.Sprintf("A note over %s bytes (64 MiB) is refused, because the version is computed over the whole note; use get_frontmatter, get_outgoing_links and get_backlinks for it. ", commaInt(vault.MaxNoteBytes))+
			"It does not return the note text: use get_note for that.",
		reqStrParam("path", notePathDesc),
	).add(s, func(ctx context.Context, a *args) *mcp.CallToolResult {
		// One stat walk addresses the note and reads both edge lists.
		rel, outEdges, backEdges, err := v.NoteLinkEdges(a.Str("path"))
		if err != nil {
			return prefixed(v, "failed to get metadata: ", err)
		}
		// One bounded pass gives the version of the whole note and the head that
		// holds the frontmatter; memory does not depend on the size of the note.
		snap, _, headCut, err := v.ReadNoteRange(ctx, rel, 0, vault.FrontmatterHeadBytes)
		if err != nil {
			return prefixed(v, "failed to get metadata: ", err)
		}
		fm, err := vault.ParseFrontmatterHead(snap.Content, headCut)
		if err != nil {
			return prefixed(v, "failed to get metadata: ", err)
		}

		n := a.Notes()
		var c clipper
		res := metadataResult{Version: snap.Version}
		res.Path, res.PathTooLong = c.path(rel)

		tos := make([]string, len(outEdges))
		for i, e := range outEdges {
			tos[i] = e.To
		}
		froms := make([]string, len(backEdges))
		for i, e := range backEdges {
			froms[i] = e.From
		}
		fit := func(name, tool string, all []string) (items []string, total int, cut bool) {
			first, total := distinctLimited(all)
			items, dropped := fitItems(pathItems(&c, first), metaListBudget, nil)
			cut = total > len(items)
			if cut {
				why := fmt.Sprintf("only the first %d of %d are listed", len(items), total)
				if dropped > 0 {
					why += " (the response size limit cut it further)"
				}
				n.Addf("%s: %s. Call %s with this note's path for all of them, in pages.", name, why, tool)
			}
			return items, total, cut
		}
		res.Outgoing, res.OutgoingTotal, res.OutgoingTruncated = fit("outgoing", "get_outgoing_links", tos)
		res.Backlinks, res.BacklinksTotal, res.BacklinksTruncated = fit("backlinks", "get_backlinks", froms)

		switch text, tooLarge, err := frontmatterJSON(fm, maxFrontmatterBytes, metaFrontmatterBudget); {
		case err != nil:
			n.Add("The frontmatter could not be written as JSON, so it is left out. Read the note with get_note to see the text.")
		case tooLarge != "":
			res.FrontmatterTooLarge = true
			n.Addf("The frontmatter is left out of this response because %s. Use get_frontmatter for the full frontmatter: it returns it when it fits a response. Only if that also refuses, read the start of the note with get_note: the frontmatter is the text between the first two --- lines.", tooLarge)
		default:
			res.Frontmatter = json.RawMessage(text)
		}
		res.PathsTooLong = addPathNotes(&c, &n)
		res.Notes = n
		return jsonResult(res)
	})
}
