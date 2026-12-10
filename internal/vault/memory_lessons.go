package vault

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
	"github.com/nemesis312/obsidian-mcp/v2/internal/memory"
)

// MaterializeResult is what MaterializeLessons did. Action is created,
// updated, unchanged, would_create or would_update. Lessons is how many
// lessons the block lists and Total how many the project has (before the
// cap). Block is the generated block as it is (or would be) written.
type MaterializeResult struct {
	Path    string `json:"path"`
	Version string `json:"version"`
	Action  string `json:"action"`
	Lessons int    `json:"lessons"`
	Total   int    `json:"total"`
	DryRun  bool   `json:"dry_run"`
	Block   string `json:"block"`
}

// DefaultLessons is how many lessons MaterializeLessons lists when the caller
// gives no limit; index.MaxLessons is the cap.
const DefaultLessons = 20

// MaterializeLessons writes the lessons of project into the marker-bounded
// block of its lessons.md (memory.LessonsPath under the memory root). The
// lessons are the project's memories with outcome corrected or dead_end,
// without superseded notes and without wiki pages, newest first, at most
// maxLessons (0 or less means DefaultLessons; more than index.MaxLessons
// means index.MaxLessons).
//
// The file is created with the block, or the block is replaced in place, or
// appended when the file has no markers. Every byte outside the markers is
// kept. A file whose markers are unbalanced, repeated, nested or inside code
// is refused with nothing changed. When the new content equals the file's,
// nothing is written ("unchanged"). A dry run reads and decides but never
// writes. No version token is needed: only the generated block is replaced,
// under the write guard, on content read under it.
func (v *Vault) MaterializeLessons(ctx context.Context, project string, maxLessons int, dryRun bool) (MaterializeResult, error) {
	res := MaterializeResult{DryRun: dryRun}
	if err := ctx.Err(); err != nil {
		return res, err
	}
	if strings.TrimSpace(project) == "" {
		return res, errors.New("project is required")
	}
	if maxLessons <= 0 {
		maxLessons = DefaultLessons
	}
	if maxLessons > index.MaxLessons {
		maxLessons = index.MaxLessons
	}
	norm, err := NormalizeNotePath(memory.LessonsPath(v.memRoot, project))
	if err != nil {
		return res, err
	}
	rel, ok := v.noteRel(norm)
	if !ok {
		return res, errInvalid
	}
	res.Path = rel
	if scope := v.contextSyncScope.Load(); scope != nil && scope.AllowsMarkdown(rel, 0o644) {
		return res, errors.New("sync: shared lessons are derived by the sync worker from shared notes")
	}
	// Refused before any lock or file system call; checked again by the
	// write itself under the guard.
	if err := v.checkWritable(rel); err != nil {
		return res, err
	}

	if writeLockHook != nil {
		writeLockHook()
	}
	if err := ctx.Err(); err != nil {
		return res, err
	}
	unlock, err := v.guard.lock()
	if err != nil {
		return res, err
	}
	wrote, err := v.materializeLocked(project, maxLessons, norm, rel, &res)
	unlock()
	if wrote {
		v.indexUpdate(rel)
	}
	return res, err
}

// materializeLocked is MaterializeLessons under the guard. wrote says whether
// the file changed on disk.
func (v *Vault) materializeLocked(project string, maxLessons int, norm, rel string, res *MaterializeResult) (wrote bool, err error) {
	ix, err := v.freshIndex()
	if err != nil {
		return false, err
	}
	if other, err := sharedSlugProject(ix, project, rel); err != nil {
		return false, err
	} else if other != "" {
		return false, fmt.Errorf("the projects %q and %q share one lessons file (%s), so each run would overwrite the other's block; rename one of them so the two names have distinct slugs",
			errText(cutEcho(project)), errText(cutEcho(other)), rel)
	}
	items, total := ix.LessonsIn(project, maxLessons, wikiTypes, v.memRoot)
	lessons := make([]memory.Lesson, len(items))
	for i, it := range items {
		lessons[i] = memory.Lesson{Path: it.Path, Title: it.Title, Text: it.Text, Outcome: it.Outcome, Date: it.Date}
	}
	res.Lessons, res.Total = len(lessons), total
	res.Block = memory.RenderLessons(lessons)

	current, err := v.ReadNote(rel)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		content, rerr := memory.ReplaceBlock("", res.Block)
		if rerr != nil {
			return false, rerr
		}
		res.Version = VersionOf([]byte(content))
		res.Action = "would_create"
		if res.DryRun {
			return false, nil
		}
		if err := v.createNoteLocked(norm, rel, content); err != nil {
			return false, err
		}
		res.Action = "created"
		return true, nil
	case err != nil:
		return false, err
	}

	updated, err := memory.ReplaceBlock(current, res.Block)
	if err != nil {
		return false, fmt.Errorf("%s: %w", rel, err)
	}
	if updated == current {
		res.Action, res.Version = "unchanged", VersionOf([]byte(current))
		return false, nil
	}
	if res.DryRun {
		res.Action, res.Version = "would_update", VersionOf([]byte(updated))
		return false, nil
	}
	snap, unchanged, err := v.modifyNoteLocked(rel, rel, "", func(string) (string, error) { return updated, nil })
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

// slugPage is how many notes sharedSlugProject reads from the index at a time.
const slugPage = 1000

// sharedSlugProject returns the name of a project other than project whose
// memories live in the folder of the lessons file rel (the layout puts every
// memory of a slug there), or "" when there is none. Two names with one slug
// ("My App", "my-app") would share the file. It reads the index only.
func sharedSlugProject(ix *index.Index, project, rel string) (string, error) {
	dir := ""
	if i := strings.LastIndexByte(rel, '/'); i >= 0 {
		dir = rel[:i]
	}
	scope, err := index.Filter{Folder: dir, Memory: true}.Normalize()
	if err != nil {
		return "", err
	}
	want := markdown.Key(index.CleanProject(project))
	for off := 0; ; off += slugPage {
		paths, total := ix.ListNotes(scope, false, off, slugPage)
		for _, p := range paths {
			if meta, _, ok := ix.NoteMeta(p); ok && markdown.Key(index.CleanProject(meta.Project)) != want {
				return meta.Project, nil
			}
		}
		if len(paths) == 0 || off+slugPage >= total {
			return "", nil
		}
	}
}
