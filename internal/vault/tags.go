package vault

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
)

// TagIndex maps tag names to file paths
type TagIndex map[string][]string

// Tag queries (ListAllTags, GetNotesByTag, BuildTagIndex, TagsPage,
// NotesByTagPage) read the index: no note is read, and the answer follows the
// same rules as rename_tag (the index is built with markdown.NoteTags, and a
// differential test pins "the index lists a note under a tag exactly when
// renaming the tag changes it"): a tag is exact (case matters), a tag also
// covers its children (a covers a/b), tags inside code are ignored, Unicode
// tags are found. Every call makes one stat walk (freshIndex).

// ListAllTags returns every distinct tag of the vault, sorted. It is
// unbounded; the tools page with TagsPage.
func (v *Vault) ListAllTags() ([]string, error) {
	ix, err := v.freshIndex()
	if err != nil {
		return nil, err
	}
	_, total := ix.TagCounts(index.Scope{}, 0, 0)
	tags := make([]string, 0, total)
	for off := 0; off < total; off += index.MaxTagCountsPage {
		counts, _ := ix.TagCounts(index.Scope{}, off, index.MaxTagCountsPage)
		if len(counts) == 0 {
			break
		}
		for _, c := range counts {
			tags = append(tags, c.Tag)
		}
	}
	return tags, nil
}

// GetNotesByTag returns, sorted, the notes that hold tag or one of its child
// tags: the notes rename_tag would change when it renames tag. The tag is
// checked like rename_tag's (one leading "#" is dropped).
func (v *Vault) GetNotesByTag(tag string) ([]string, error) {
	tag, err := v.checkTagArg(tag)
	if err != nil {
		return nil, err
	}
	ix, err := v.freshIndex()
	if err != nil {
		return nil, err
	}
	return ix.NotesByTag(tag), nil
}

// checkTagArg validates a tag given to a tag query with the rules of
// rename_tag (NormalizeTagName), without echoing the value. A trailing "/" or
// an empty part ("//") is refused: it names no tag the renamer could rename as
// the index would list it.
func (v *Vault) checkTagArg(tag string) (string, error) {
	if len(tag) > maxTagArgBytes {
		return "", argErrorf("tag is longer than %d bytes", maxTagArgBytes)
	}
	if err := v.rejectAbsoluteTag(tag); err != nil {
		return "", argErrorf("tag must be a tag name, not a path")
	}
	norm, err := markdown.NormalizeTagName(tag)
	if err != nil {
		return "", argErrorf("tag is not a valid tag name: it may hold letters, digits, _, - and /, with no spaces and no # except one leading #")
	}
	if strings.HasSuffix(norm, "/") || strings.Contains(norm, "//") {
		return "", argErrorf("tag must not end with / or hold an empty part (//)")
	}
	return norm, nil
}

// TagsPage is one page of the vault's tags, sorted by tag.
type TagsPage struct {
	Tags []index.TagCount
	// Start is the offset in the sorted list of Tags[0]; Total the number of
	// distinct tags.
	Start, Total int
	// PartialDocs counts notes indexed in part (a cap cut their text or their
	// tags), so the list may miss tags.
	PartialDocs int
	// Generation changes when any note does (see index.Generation).
	Generation uint64
}

// TagsPage returns up to limit tags (at most index.MaxTagCountsPage), each
// with the number of notes that hold it exactly, sorted by tag. The page starts
// after the tag after when it is not empty (a keyset: tags added or removed
// since the previous page do not shift it), else at offset off. One stat walk.
func (v *Vault) TagsPage(after string, off, limit int) (TagsPage, error) {
	ix, err := v.freshIndex()
	if err != nil {
		return TagsPage{}, err
	}
	scope := index.Scope{}
	_, total := ix.TagCounts(scope, 0, 0)
	start := max(off, 0)
	if after != "" {
		start = seekTagAfter(ix, scope, total, after, off)
	}
	out := TagsPage{Start: start, Total: total, PartialDocs: ix.SearchStats().PartialDocs, Generation: ix.Generation()}
	if limit > 0 {
		out.Tags, _ = ix.TagCounts(scope, start, limit)
	}
	return out, nil
}

// seekTagAfter returns how many tags sort at or before after: the offset of
// the first tag greater than it. off is a hint: when the tag just before off is
// after itself (nothing changed since the previous page) it is the answer at
// the cost of one query; otherwise a binary search finds it.
func seekTagAfter(ix *index.Index, scope index.Scope, total int, after string, off int) int {
	if off > 0 && off <= total {
		if c, _ := ix.TagCounts(scope, off-1, 1); len(c) == 1 && c[0].Tag == after {
			return off
		}
	}
	lo, hi := 0, total
	for lo < hi {
		mid := lo + (hi-lo)/2
		c, _ := ix.TagCounts(scope, mid, 1)
		if len(c) == 0 || c[0].Tag > after {
			hi = mid
		} else {
			lo = mid + 1
		}
	}
	return lo
}

// NotesByTagPage is one page of the notes that hold a tag.
type NotesByTagPage struct {
	// Tag is the tag as checked (without "#").
	Tag   string
	Paths []string
	// Start is the offset in the sorted list of Paths[0]; Total the number of
	// notes that hold the tag or a child tag.
	Start, Total int
	PartialDocs  int
	Generation   uint64
}

// NotesByTagPage returns up to limit notes that hold tag or a child tag,
// sorted by path, starting after the path after when it is not empty (a
// keyset), else at offset off. One stat walk.
func (v *Vault) NotesByTagPage(tag, after string, off, limit int) (NotesByTagPage, error) {
	tag, err := v.checkTagArg(tag)
	if err != nil {
		return NotesByTagPage{}, err
	}
	ix, err := v.freshIndex()
	if err != nil {
		return NotesByTagPage{}, err
	}
	all := ix.NotesByTag(tag)
	start := max(off, 0)
	if after != "" {
		start = sort.SearchStrings(all, after)
		if start < len(all) && all[start] == after {
			start++
		}
	}
	start = min(start, len(all))
	end := min(len(all), start+max(limit, 0))
	return NotesByTagPage{
		Tag: tag, Paths: append([]string{}, all[start:end]...), Start: start, Total: len(all),
		PartialDocs: ix.SearchStats().PartialDocs, Generation: ix.Generation(),
	}, nil
}

// RenameFailure describes a note that could not be processed by RenameTag.
type RenameFailure struct {
	Path  string `json:"path"`
	Error string `json:"error"`
}

// RenameResult reports which notes were rewritten and which failed.
type RenameResult struct {
	Renamed []string        `json:"renamed"`
	Failed  []RenameFailure `json:"failed"`
	// SkippedReadOnly lists (at most MaxSkippedReadOnly, sorted) the notes
	// inside a read-only folder that hold the tag and were left unchanged;
	// SkippedReadOnlyTotal is the exact count. Both are empty when no
	// read-only folder is set.
	SkippedReadOnly      []string `json:"skipped_read_only,omitempty"`
	SkippedReadOnlyTotal int      `json:"skipped_read_only_total,omitempty"`
}

// RenameTag is RenameTagContext without cancellation.
func (v *Vault) RenameTag(oldTag, newTag string) (RenameResult, error) {
	return v.RenameTagContext(context.Background(), oldTag, newTag)
}

// RenameTagContext renames a tag (and its nested children, a -> new, a/b ->
// new/b) across all notes. Both names are validated; per-note errors are
// collected in the result instead of aborting or being silently dropped.
//
// Its time is bounded: once the write guard is busy (ErrBusy), it stops
// waiting for it and reports every remaining note that has the tag as failed
// with the same reason. It checks ctx before each note and, once ctx is
// done, returns the result so far with an error wrapping ctx.Err().
func (v *Vault) RenameTagContext(ctx context.Context, oldTag, newTag string) (RenameResult, error) {
	res := RenameResult{Renamed: []string{}, Failed: []RenameFailure{}}

	// Tag names are echoed by the validation errors below: bound them first.
	if len(oldTag) > maxTagArgBytes {
		return res, fmt.Errorf("invalid old_tag: longer than %d bytes", maxTagArgBytes)
	}
	if len(newTag) > maxTagArgBytes {
		return res, fmt.Errorf("invalid new_tag: longer than %d bytes", maxTagArgBytes)
	}
	if err := v.rejectAbsoluteTag(oldTag); err != nil {
		return res, fmt.Errorf("invalid old_tag: %w", err)
	}
	if err := v.rejectAbsoluteTag(newTag); err != nil {
		return res, fmt.Errorf("invalid new_tag: %w", err)
	}
	oldTag, err := markdown.NormalizeTagName(oldTag)
	if err != nil {
		return res, fmt.Errorf("invalid old_tag: %w", err)
	}
	newTag, err = markdown.NormalizeTagName(newTag)
	if err != nil {
		return res, fmt.Errorf("invalid new_tag: %w", err)
	}
	if oldTag == newTag {
		return res, fmt.Errorf("old_tag and new_tag are identical")
	}

	files, err := v.ListFiles()
	if err != nil {
		return res, err
	}

	renamer := markdown.NewTagRenamer(oldTag, newTag) // compiled patterns are shared; built once per rename

	var roM *ReadOnlyMatcher
	if len(v.readOnly) > 0 {
		roM = v.NewReadOnlyMatcher()
	}
	var skippedRO []string
	var busy error // the first ErrBusy; no more locks are tried after it
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return res, fmt.Errorf("stopped after renaming %d notes: %w", len(res.Renamed), err)
		}
		// An unlocked read skips notes without the tag; a note that has it
		// is re-read, rewritten and written under the guard, which is held
		// for that one note only.
		content, err := v.ReadNote(file)
		if err != nil {
			res.Failed = append(res.Failed, RenameFailure{Path: file, Error: err.Error()})
			continue
		}
		_, changed, skipped, err := renamer.RenameNoteSkipping(content)
		if err != nil {
			res.Failed = append(res.Failed, RenameFailure{Path: file, Error: err.Error()})
			continue
		}
		// A note inside a read-only folder is never written: it is counted
		// when the rename would have changed it, and nothing else is said.
		if roM != nil && roM.IsReadOnly(file) {
			if changed {
				skippedRO = append(skippedRO, file)
			}
			continue
		}
		if skipped != "" {
			// The frontmatter is refused (as the index refuses it), so only the
			// inline tags of the body are renamed. Say so, whatever else happens.
			res.Failed = append(res.Failed, RenameFailure{Path: file, Error: "frontmatter skipped: " + skipped})
		}
		if !changed {
			continue
		}
		// A symlink to a note inside a read-only folder is skipped too.
		if roM != nil {
			if err := v.checkWritableWith(roM, file); isReadOnlyRefusal(err) {
				skippedRO = append(skippedRO, file)
				continue
			}
		}

		if busy != nil {
			res.Failed = append(res.Failed, RenameFailure{Path: file, Error: busy.Error()})
			continue
		}
		written, err := v.renameTagInNote(renamer, file)
		if isReadOnlyRefusal(err) { // the writer's own check caught what the plan missed
			skippedRO = append(skippedRO, file)
			continue
		}
		if err != nil {
			if errors.Is(err, ErrBusy) {
				busy = err
			}
			res.Failed = append(res.Failed, RenameFailure{Path: file, Error: err.Error()})
			continue
		}
		if written {
			v.indexUpdate(file)
			res.Renamed = append(res.Renamed, file)
		}
	}

	if n := len(skippedRO); n > 0 {
		sort.Strings(skippedRO)
		res.SkippedReadOnly = skippedRO[:min(n, MaxSkippedReadOnly)]
		res.SkippedReadOnlyTotal = n
	}
	return res, nil
}

// renameTagInNote rewrites the tag in one note under the write guard,
// re-reading it from disk first. It reports whether the note was written.
func (v *Vault) renameTagInNote(renamer *markdown.TagRenamer, file string) (bool, error) {
	unlock, err := v.guard.lock()
	if err != nil {
		return false, err
	}
	defer unlock()
	content, err := v.ReadNote(file)
	if err != nil {
		return false, err
	}
	updated, changed, _, err := renamer.RenameNoteSkipping(content)
	if err != nil || !changed {
		return false, err
	}
	if err := v.writeNoteLocked(file, updated); err != nil {
		return false, err
	}
	return true, nil
}

// BuildTagIndex maps each tag (exact: children are not folded in) to the
// sorted notes that hold it, from the index.
func (v *Vault) BuildTagIndex() (TagIndex, error) {
	ix, err := v.freshIndex()
	if err != nil {
		return nil, err
	}
	out := make(TagIndex)
	for _, p := range ix.NotePaths() {
		meta, _, ok := ix.NoteMeta(p)
		if !ok {
			continue
		}
		for _, t := range meta.Tags {
			out[t] = append(out[t], p)
		}
	}
	return out, nil
}

// rejectAbsoluteTag refuses a tag that is really an absolute path into the
// vault, so error messages and results never echo the vault location.
// maxTagArgBytes is the longest tag argument rename_tag accepts.
const maxTagArgBytes = 256

func (v *Vault) rejectAbsoluteTag(tag string) error {
	if _, err := v.relArg(tag); errors.Is(err, ErrAbsolutePath) {
		return ErrAbsolutePath
	}
	return nil
}

// isReadOnlyRefusal reports whether err is the refusal of a write inside a
// read-only folder.
func isReadOnlyRefusal(err error) bool {
	var pv *PathViolation
	return errors.As(err, &pv) && pv.Code == CodePathReadOnly
}
