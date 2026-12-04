package vault

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
	"github.com/nemesis312/obsidian-mcp/v2/internal/links"
	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
	"github.com/nemesis312/obsidian-mcp/v2/internal/memory"
)

// SaveRequest is one save_memory call.
type SaveRequest = memory.Save

// NotSuperseded is a supersedes target that was not marked, with the reason.
// Path is the note's vault path, or the name as the caller gave it when no
// single note answers to it.
type NotSuperseded struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// SaveResult is what SaveMemory did. Action is created, updated or unchanged.
type SaveResult struct {
	Action string `json:"action"`
	ID     string `json:"id"`
	Path   string `json:"path"`
	// Link is the wikilink to paste into another note to link this one: the
	// bare file name when it names this note alone, else the path without
	// ".md".
	Link          string          `json:"link"`
	Version       string          `json:"version"`
	Superseded    []string        `json:"superseded"`
	NotSuperseded []NotSuperseded `json:"not_superseded"`
	Notes         []string        `json:"notes"`
}

// Caps on what an additive update can make a note hold. They are the caps of
// the index (markdown.MaxNoteTags tags per note; 256 relation targets and 64
// relation names per note): a note past them would be indexed in part, so the
// union that would pass them is refused, with the note untouched.
const (
	maxMemoryTags       = markdown.MaxNoteTags // 128
	maxMemoryRelTargets = 256
	maxMemoryRelNames   = 64
	// maxUpdateHeadings is the most heading lines a note may have for an
	// additive update; past it the "## Updates" search is not run.
	maxUpdateHeadings = 10000
	// maxLinkInputBytes bounds the summed text of related, supersedes and
	// derived_from in one call (64 KiB).
	maxLinkInputBytes = 64 << 10
	// maxEchoBytes is the most of a caller's name that a result or a note
	// repeats back; maxReasonBytes bounds a reason text.
	maxEchoBytes   = 256
	maxReasonBytes = 512
	// maxClashTries is how many clash paths and ids are tried for one title.
	maxClashTries = 16
)

// cutEcho cuts a name the caller sent to maxEchoBytes (on a rune boundary,
// with "..." when it was cut) so a result never repeats a whole huge name.
func cutEcho(s string) string { return cutText(s, maxEchoBytes) }

func cutReason(s string) string { return cutText(s, maxReasonBytes) }

func cutText(s string, max int) string {
	if len(s) <= max {
		return s
	}
	n := max
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "..."
}

// knownTypes are the documented memory types; any other is accepted with a
// note.
var knownTypes = map[string]bool{
	"decision": true, "session": true, "bug": true, "note": true, "lesson": true,
	"source": true, "entity": true, "concept": true, "synthesis": true,
}

// saveBetweenWritesHook, when set by a test, runs after the note was written
// and before each supersedes target is marked; an error ends the call there.
var saveBetweenWritesHook func() error

// SaveMemory saves a memory under one hold of the write guard.
//
// Inside the guard it refreshes the index (the call's one stat walk), finds
// the note by identity (the frontmatter id, else the derived id, else the
// project, type and title of a note with no id; never the path), then
// creates the note or updates it, and finally marks each supersedes target.
// The new note is written first, so a failure in between leaves a note that
// supersedes something not yet marked, and the same call again completes it.
// The guard is released once and the index is updated for every written path
// after that.
//
// An update is additive unless ReplaceBody is set (which needs expected, the
// version of the note being replaced). expected is optional for an additive
// update. A note found by id that has no id of its own is never given one,
// and an id that belongs to a note that is not a memory is never adopted.
func (v *Vault) SaveMemory(ctx context.Context, r SaveRequest, expected string) (SaveResult, error) {
	if err := ctx.Err(); err != nil {
		return SaveResult{}, err
	}
	r.Root = v.memRoot
	if err := checkSaveBounds(r); err != nil {
		return SaveResult{}, err
	}
	if r.ReplaceBody && expected == "" {
		return SaveResult{}, errors.New("expected_version is required with replace_body; read the note with get_note and pass its \"version\"")
	}
	if expected != "" {
		if err := checkVersion(expected); err != nil {
			return SaveResult{}, err
		}
	}
	// A new note's default place must be writable: refused before any file
	// system call, with nothing created. The note actually written (an
	// existing one, or a clash path) is checked again under the guard.
	if strings.TrimSpace(r.Type) != "" && strings.TrimSpace(r.Title) != "" {
		if err := v.checkWritable(memory.Layout(v.memRoot, r.Project, r.Type, r.Title, v.now())); err != nil {
			return SaveResult{}, err
		}
	}

	if writeLockHook != nil {
		writeLockHook()
	}
	if err := ctx.Err(); err != nil {
		return SaveResult{}, err
	}
	unlock, err := v.guard.lock()
	if err != nil {
		return SaveResult{}, err
	}
	res, written, err := v.saveLocked(ctx, r, expected)
	unlock()
	for _, p := range written {
		v.indexUpdate(p)
	}
	if err == nil && res.Path != "" {
		res.Link = "[[" + v.linkName(res.Path) + "]]"
	}
	return res, err
}

// linkName is the text of a link to note p: its file name without ".md" when
// that resolves to p alone, else its path without the extension.
func (v *Vault) linkName(p string) string {
	if ix := v.idx.Load(); ix != nil {
		return spellingOf(ix, p, "")
	}
	return strings.TrimSuffix(p, path.Ext(p))
}

// checkSaveBounds refuses what is plainly over a cap before any lock, walk or
// file is touched, so a hostile call costs nothing.
func checkSaveBounds(r SaveRequest) error {
	linkBytes := 0
	for _, l := range [][]string{r.Related, r.Supersedes, r.DerivedFrom} {
		for _, s := range l {
			linkBytes += len(s)
		}
	}
	switch {
	case strings.TrimSpace(r.Project) == "":
		return errors.New("project is required")
	case r.ReplaceBody && strings.TrimSpace(r.Content) == "":
		return errors.New("replace_body needs content; use delete_note to remove a note")
	case linkBytes > maxLinkInputBytes:
		return fmt.Errorf("related, supersedes and derived_from add up to %d bytes, at most 64 KiB are allowed", linkBytes)
	case titleOver(r.Title):
		n, _ := memory.TitleOverCap(r.Title)
		return fmt.Errorf("title is %d bytes, at most %d are allowed; shorten it and put the detail in content", n, memory.MaxTitleBytes)
	case len(r.Content) > memory.MaxContentBytes:
		return fmt.Errorf("content is %d bytes, at most %d are allowed", len(r.Content), memory.MaxContentBytes)
	case len(r.Tags) > memory.MaxTags:
		return fmt.Errorf("tags: %d entries, at most %d are allowed", len(r.Tags), memory.MaxTags)
	case len(r.Related) > memory.MaxLinks:
		return fmt.Errorf("related: %d entries, at most %d are allowed", len(r.Related), memory.MaxLinks)
	case len(r.Supersedes) > memory.MaxLinks:
		return fmt.Errorf("supersedes: %d entries, at most %d are allowed", len(r.Supersedes), memory.MaxLinks)
	case len(r.DerivedFrom) > memory.MaxLinks:
		return fmt.Errorf("derived_from: %d entries, at most %d are allowed", len(r.DerivedFrom), memory.MaxLinks)
	}
	return nil
}

// supTarget is one supersedes target after resolution.
type supTarget struct {
	given string // as the caller wrote it (cleaned of brackets)
	path  string // the note, when one answers to it
	why   string // why there is no single note
}

// saveLocked is SaveMemory under the guard. written lists the vault paths to
// refresh in the index, also when err is not nil.
func (v *Vault) saveLocked(ctx context.Context, r SaveRequest, expected string) (res SaveResult, written []string, err error) {
	res.Superseded, res.NotSuperseded, res.Notes = []string{}, []NotSuperseded{}, []string{}
	ix, err := v.freshIndex()
	if err != nil {
		return res, nil, err
	}
	if err := ctx.Err(); err != nil {
		return res, nil, err
	}
	now := v.now().UTC()

	match, clash, err := findMemory(ix, r)
	if err != nil {
		return res, nil, err
	}
	if match == "" && r.ReplaceBody {
		return res, nil, errors.New("replace_body changes an existing memory and none matches; save without replace_body to create it")
	}
	// The note's own path, so that a bare link name that the note itself
	// will answer to is not written (the tie-break would point the link back
	// at the note). A new note's path is planned here; a clash suffix only
	// changes its name, which the path form covers anyway.
	self := match
	if self == "" {
		self, _, _ = memory.PlanCreate(r, now)
	}
	targets := v.spellLinks(ix, &r, &res, self)

	notePath := match
	if match == "" {
		notePath, err = v.createMemory(ix, r, now, clash, &res)
		if err != nil {
			return res, nil, err
		}
		written = append(written, notePath)
		if expected != "" {
			res.Notes = append(res.Notes, "expected_version was ignored: the note did not exist and was created")
		}
	} else {
		changed, err := v.updateMemory(ix, match, r, expected, now, &res)
		if err != nil {
			return res, nil, err
		}
		if changed {
			written = append(written, match)
		}
	}
	res.Path = notePath

	// The new note is on disk: from here a failure leaves a note that
	// supersedes something not yet marked, which the same call completes.
	m := v.NewReadOnlyMatcher()
	seen := map[string]bool{} // each target is handled and listed once
	for _, t := range targets {
		if err := ctx.Err(); err != nil {
			return res, written, err
		}
		key := t.path
		if t.path == "" {
			key = "\x00" + markdown.Key(t.given)
		}
		if t.given == "" && t.path == "" || seen[key] {
			continue
		}
		seen[key] = true
		if t.path == "" {
			res.NotSuperseded = append(res.NotSuperseded, NotSuperseded{Path: cutEcho(t.given), Reason: cutReason(t.why)})
			continue
		}
		if saveBetweenWritesHook != nil {
			if err := saveBetweenWritesHook(); err != nil {
				return res, written, err
			}
		}
		wrote, why := v.markSuperseded(ix, m, t.path, notePath)
		switch {
		case why != "":
			res.NotSuperseded = append(res.NotSuperseded, NotSuperseded{Path: t.path, Reason: cutReason(why)})
		default:
			res.Superseded = append(res.Superseded, t.path)
			if wrote {
				written = append(written, t.path)
			}
			// Superseding across projects is allowed, but never silent.
			if tm, _, ok := ix.NoteMeta(t.path); ok && markdown.Key(index.CleanProject(tm.Project)) != markdown.Key(index.CleanProject(r.Project)) {
				res.Notes = append(res.Notes, fmt.Sprintf("%s belongs to project %s, not %s, and was marked superseded anyway (marked anyway)",
					quoted(t.path), quoted(tm.Project), quoted(r.Project)))
			}
		}
	}
	return res, written, nil
}

// findMemory finds the memory r names. match is "" when there is none (a new
// note is created); clash says the derived id belongs to a note with another
// title, so the new note must take a clash path.
func findMemory(ix *index.Index, r SaveRequest) (match string, clash bool, err error) {
	id, err := memory.ResolveID(r)
	if err != nil {
		return "", false, err
	}
	derived := strings.TrimSpace(r.ID) == ""
	paths := ix.ByIDMemory(id)
	if derived {
		// A clash note has the derived id plus the suffix of its clash path
		// (memory.ClashID); the title tells which one is meant.
		for n := 0; n < maxClashTries; n++ {
			paths = append(paths, ix.ByIDMemory(memory.ClashID(id, n))...)
		}
	}
	if derived && len(paths) > 0 {
		// The derived id is 16 bits of hash, not proof: the note must also
		// have the title that was sent.
		var same []string
		for _, p := range paths {
			if meta, _, ok := ix.NoteMeta(p); ok && memory.SameTitle(r.Title, meta.Title) {
				same = append(same, p)
			}
		}
		clash = len(same) == 0
		paths = same
	}
	switch {
	case len(paths) == 1:
		return paths[0], false, nil
	case len(paths) > 1:
		return "", false, fmt.Errorf("the id %q is held by %d notes (%s); a copied note has to be fixed by hand before this memory can be saved", errText(id), len(paths), listPaths(paths))
	case clash:
		return "", true, nil
	}
	if other := ix.ByIDAny(id); len(other) > 0 {
		return "", false, fmt.Errorf("the id %q belongs to a note that is not a memory: %s; choose another id", errText(id), listPaths(other))
	}
	if strings.TrimSpace(r.Type) != "" && strings.TrimSpace(r.Title) != "" {
		switch tri := ix.ByTriple(r.Project, r.Type, r.Title); len(tri) {
		case 0:
		case 1:
			return tri[0], false, nil
		default:
			return "", false, fmt.Errorf("%d notes have the project, type and title and no id (%s); give them ids by hand before this memory can be saved", len(tri), listPaths(tri))
		}
	}
	return "", false, nil
}

func listPaths(paths []string) string {
	more := ""
	if len(paths) > maxListedCandidates {
		more = fmt.Sprintf(", ... (%d more)", len(paths)-maxListedCandidates)
		paths = paths[:maxListedCandidates]
	}
	return strings.Join(errTexts(paths), ", ") + more
}

// spellLinks rewrites the link targets of r the way the server writes them
// (the bare name when one note answers to it, the path without ".md" when
// not), names ghosts in res.Notes, and returns the resolved supersedes
// targets. self is the path of the note being saved (existing or planned): a
// bare name is used only when it resolves to the target alone, counting self.
func (v *Vault) spellLinks(ix *index.Index, r *SaveRequest, res *SaveResult, self string) []supTarget {
	spell := func(list []string, name string) []supTarget {
		out := make([]supTarget, 0, len(list))
		for i, raw := range list {
			t := strings.TrimSpace(raw)
			t = strings.TrimSuffix(strings.TrimPrefix(t, "[["), "]]")
			if bar := strings.IndexByte(t, '|'); bar >= 0 {
				t = t[:bar]
			}
			t = strings.TrimSpace(t)
			st := supTarget{given: t}
			if t == "" {
				out = append(out, st)
				continue
			}
			a := ix.AddressAny(t)
			switch {
			case a.Status == links.Resolved && a.Attachment:
				// An existing file that is not a note (a raw PDF, for
				// example): a real link target, not a ghost. It is written
				// with its vault path, which is unambiguous. It cannot be
				// superseded.
				list[i] = a.Path
				st.why = "that is a file, not a memory"
			case a.Status == links.Resolved:
				st.path = a.Path
				list[i] = spellingOf(ix, a.Path, self)
			case a.Status == links.Ambiguous:
				st.why = fmt.Sprintf("the name matches %d notes (%s); pass a path", len(a.Candidates), listPaths(a.Candidates))
				list[i] = t
				res.Notes = append(res.Notes, fmt.Sprintf("%s target %q matches several notes; written as given", name, errText(cutEcho(t))))
			default:
				st.why = "no note with that name"
				list[i] = t
				res.Notes = append(res.Notes, fmt.Sprintf("%s target %q does not exist yet; written as given (a ghost link)", name, errText(cutEcho(t))))
			}
			out = append(out, st)
		}
		return out
	}
	r.Related = append([]string(nil), r.Related...)
	r.DerivedFrom = append([]string(nil), r.DerivedFrom...)
	r.Supersedes = append([]string(nil), r.Supersedes...)
	spell(r.Related, "related")
	spell(r.DerivedFrom, "derived_from")
	return spell(r.Supersedes, "supersedes")
}

// spellingOf is the link text for note p: its name when that resolves to p
// alone (the note self, which may not exist yet, counted too), else its path
// without the extension.
func spellingOf(ix *index.Index, p, self string) string {
	base := strings.TrimSuffix(path.Base(p), path.Ext(p))
	selfBase := strings.TrimSuffix(path.Base(self), path.Ext(self))
	clashesWithSelf := self != "" && self != p && markdown.Key(selfBase) == markdown.Key(base)
	if a := ix.Address(base); a.Status == links.Resolved && a.Path == p && !clashesWithSelf {
		return base
	}
	return strings.TrimSuffix(p, path.Ext(p))
}

// createMemory writes a new memory and returns its path.
func (v *Vault) createMemory(ix *index.Index, r SaveRequest, now time.Time, clash bool, res *SaveResult) (string, error) {
	p, content, err := memory.PlanCreate(r, now)
	if err != nil {
		return "", err
	}
	id, err := memory.ResolveID(r)
	if err != nil {
		return "", err
	}
	if _, taken := ix.Canonical(p); taken || clash {
		// A clash note is a new note: its path gets a suffix, and when the
		// derived id is held by another title its id gets the same suffix,
		// so the result's id finds this note again. The next attempt is
		// tried when the path or the id of this one is taken too.
		found := false
		for n := 0; n < maxClashTries && !found; n++ {
			cp, cid := memory.ClashPathN(p, id, n), id
			if clash {
				cid = memory.ClashID(id, n)
			}
			if _, taken := ix.Canonical(cp); taken || (clash && len(ix.ByIDAny(cid)) > 0) {
				continue
			}
			p, found = cp, true
			if cid != id {
				id, r.ID = cid, cid
				if _, content, err = memory.PlanCreate(r, now); err != nil {
					return "", err
				}
			}
		}
		if !found {
			return "", fmt.Errorf("the place for this memory is taken by %d other notes with the same name; give it a different title or an id of its own", maxClashTries)
		}
	}
	norm, err := NormalizeNotePath(p)
	if err != nil {
		return "", err
	}
	out, ok := v.noteRel(norm)
	if !ok {
		return "", errInvalid
	}
	if err := v.createNoteLocked(norm, out, content); err != nil {
		return "", err
	}
	res.Action, res.ID, res.Version = "created", id, VersionOf([]byte(content))
	if t := markdown.Key(strings.TrimSpace(r.Type)); !knownTypes[t] {
		res.Notes = append(res.Notes, fmt.Sprintf("type %q is not one of decision, session, bug, note, lesson, source, entity, concept, synthesis; it was kept as given", errText(strings.TrimSpace(r.Type))))
	}
	return out, nil
}

// updateMemory updates the memory at p and reports whether it wrote.
func (v *Vault) updateMemory(ix *index.Index, p string, r SaveRequest, expected string, now time.Time, res *SaveResult) (bool, error) {
	meta, _, _ := ix.NoteMeta(p)
	res.ID = meta.ID
	if meta.ID == "" {
		res.Notes = append(res.Notes, "the note has no id, so it was found by project, type and title; no id was written into it")
	}
	snap, unchanged, err := v.modifyNoteLocked(p, p, expected, func(current string) (string, error) {
		if !r.ReplaceBody && headingLines(current, maxUpdateHeadings) > maxUpdateHeadings {
			return "", fmt.Errorf("%s has over %d headings; an update cannot be added to it safely. Edit it with edit_section", errText(p), maxUpdateHeadings)
		}
		fm, _, err := markdown.ParseFrontmatter(current)
		if err != nil {
			return "", fmt.Errorf("the frontmatter of %s cannot be read: %w", errText(p), err)
		}
		if fm == nil {
			return "", fmt.Errorf("%s has no frontmatter", errText(p))
		}
		plan, err := memory.PlanUpdate(r, current, fm.Data, now)
		if err != nil {
			return "", err
		}
		if plan.Unchanged {
			return current, nil
		}
		if err := checkGrowth(plan.Frontmatter); err != nil {
			return "", err
		}
		out := current
		if len(plan.Frontmatter) > 0 {
			if out, err = markdown.UpdateFrontmatter(out, plan.Frontmatter); err != nil {
				return "", withAdvice(err, "Edit the frontmatter with replace_note")
			}
		}
		if plan.HasBody {
			_, _, end, ok := markdown.FrontmatterSpan(out)
			if !ok {
				return "", fmt.Errorf("%s has no frontmatter", errText(p))
			}
			out = out[:end] + plan.NewBody
		}
		return out, nil
	})
	if err != nil {
		return false, err
	}
	res.Version = snap.Version
	if unchanged {
		res.Action = "unchanged"
		return false, nil
	}
	res.Action = "updated"
	return true, nil
}

// checkGrowth refuses a merge that would take tags or relations past the
// caps. The merge only unions, so the new value says how big the note gets.
func checkGrowth(fm map[string]any) error {
	if tags, ok := fm["tags"].([]any); ok && len(tags) > maxMemoryTags {
		return fmt.Errorf("saving would give the note %d tags; at most %d are indexed. Remove some with update_frontmatter first", len(tags), maxMemoryTags)
	}
	if rels, ok := fm["relations"].(map[string]any); ok {
		total := 0
		for _, v := range rels {
			if l, isList := v.([]any); isList {
				total += len(l)
			} else {
				total++
			}
		}
		if total > maxMemoryRelTargets || len(rels) > maxMemoryRelNames {
			return fmt.Errorf("saving would give the note %d relation targets under %d names; at most %d targets and %d names are indexed. Remove some with update_frontmatter first", total, len(rels), maxMemoryRelTargets, maxMemoryRelNames)
		}
	}
	return nil
}

// headingLines counts the lines of s that can be a heading (they start with
// "#" after at most 3 spaces, or are a setext underline), stopping once there
// are more than limit. It is one linear pass.
func headingLines(s string, limit int) int {
	n := 0
	for pos := 0; pos < len(s) && n <= limit; {
		end := strings.IndexByte(s[pos:], '\n')
		line := s[pos:]
		if end >= 0 {
			line, pos = s[pos:pos+end], pos+end+1
		} else {
			pos = len(s)
		}
		t := strings.TrimLeft(line, " ")
		if len(line)-len(t) > 3 {
			continue
		}
		t = strings.TrimRight(t, " \t\r")
		if strings.HasPrefix(t, "#") || (t != "" && (strings.Trim(t, "=") == "" || strings.Trim(t, "-") == "")) {
			n++
		}
	}
	return n
}

// markSuperseded sets status: superseded on the memory at p, touching only
// that key. wrote says whether the file changed; why is not empty when p was
// not marked.
func (v *Vault) markSuperseded(ix *index.Index, m *ReadOnlyMatcher, p, self string) (wrote bool, why string) {
	if p == self {
		return false, "a note cannot supersede itself"
	}
	if err := v.checkWritableWith(m, p); err != nil {
		return false, err.Error()
	}
	// The guard is held while the note is read and written whole: a target
	// over the index read cap is left alone.
	if st, err := v.StatNote(p); err == nil && st.Size > index.MaxReadBytes {
		return false, fmt.Sprintf("the note is %d bytes, over the %d byte (8 MiB) limit for marking a note, so it was left as it is", st.Size, index.MaxReadBytes)
	}
	meta, _, ok := ix.NoteMeta(p)
	if !ok || !meta.Memory {
		return false, "not a memory (it has no project and type), so it was left as it is"
	}
	_, unchanged, err := v.modifyNoteLocked(p, p, "", func(cur string) (string, error) {
		return markdown.UpdateFrontmatter(cur, map[string]any{"status": memory.StatusSuperseded})
	})
	if err != nil {
		return false, "not marked: " + err.Error()
	}
	return !unchanged, ""
}

// titleOver reports whether title is over the stored cap once cleaned.
func titleOver(title string) bool {
	_, over := memory.TitleOverCap(title)
	return over
}
