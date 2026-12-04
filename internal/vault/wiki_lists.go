package vault

import (
	"sort"
	"strings"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
)

// The two lint lists of the LLM wiki workflow. Both answer from the index
// after ONE refresh (one stat walk) and read no file.

// StaleItem is a note whose date is older than the cutoff. Date is the note's
// date in UTC (RFC 3339); Source says where it came from: "updated" (the
// frontmatter value) or "modified" (the file modification time).
type StaleItem struct {
	Path, Title, Project, Type, Date string
	Source                           string
	// Key is the keyset position of this item (the After of a page that ends
	// on it), exact to the nanosecond. A caller that trims a page uses the
	// last item it kept to continue from.
	Key string
}

// StalePage is one page of the stale list, oldest first. Total counts every
// stale note in scope, Next is the After of the next page (empty on the last)
// and Before is the cutoff used: a note is stale when its date is before it.
type StalePage struct {
	Items  []StaleItem
	Total  int
	Next   string
	Before time.Time
}

// Date sources of a StaleItem.
const (
	StaleFromUpdated  = "updated"
	StaleFromModified = "modified"
)

const staleAfterSep = "|"

// staleKey encodes a keyset position: the date (UTC, RFC 3339 with
// nanoseconds) and the path.
func staleKey(d time.Time, path string) string {
	return d.UTC().Format(time.RFC3339Nano) + staleAfterSep + path
}

func parseStaleKey(after string) (time.Time, string, error) {
	ds, p, ok := strings.Cut(after, staleAfterSep)
	if !ok {
		return time.Time{}, "", argErrorf("invalid cursor position")
	}
	d, err := time.Parse(time.RFC3339Nano, ds)
	if err != nil {
		return time.Time{}, "", argErrorf("invalid cursor position")
	}
	return d, p, nil
}

// StaleNotes lists, oldest first, the notes in f whose date (frontmatter
// "updated", else the file modification time) is before `before`. The
// read-only folders are left out: raw sources are not wiki pages to review.
// after is the keyset of the previous page's Next ("" for the first), on
// (date, path), so a note edited between two pages neither repeats nor skips
// another. limit defaults to 100 and is at most MaxListPage. One stat walk.
func (v *Vault) StaleNotes(f index.Filter, before time.Time, after string, limit int) (StalePage, error) {
	limit, err := listLimit(limit)
	if err != nil {
		return StalePage{}, err
	}
	if before.IsZero() {
		return StalePage{}, argErrorf("before must be a date")
	}
	var afterDate time.Time
	var afterPath string
	if after != "" {
		if afterDate, afterPath, err = parseStaleKey(after); err != nil {
			return StalePage{}, err
		}
	}
	f.Until = before.Add(-time.Nanosecond)
	f.ExcludeFolders = append(append([]string(nil), f.ExcludeFolders...), v.ReadOnlyFolders()...)
	scope, err := scopeOf(f)
	if err != nil {
		return StalePage{}, err
	}
	ix, err := v.freshIndex()
	if err != nil {
		return StalePage{}, err
	}
	paths, total := ix.ListNotes(scope, false, 0, 1<<30)
	type dated struct {
		path string
		when time.Time
		meta index.Meta
		upd  bool
	}
	all := make([]dated, 0, len(paths))
	for _, p := range paths {
		m, d, ok := ix.NoteMeta(p)
		if !ok {
			continue // removed since the listing
		}
		all = append(all, dated{p, d, m, !m.Updated.IsZero()})
	}
	sort.Slice(all, func(i, j int) bool {
		if !all[i].when.Equal(all[j].when) {
			return all[i].when.Before(all[j].when)
		}
		return all[i].path < all[j].path
	})
	start := 0
	if after != "" {
		start = sort.Search(len(all), func(i int) bool {
			if !all[i].when.Equal(afterDate) {
				return all[i].when.After(afterDate)
			}
			return all[i].path > afterPath
		})
	}
	rest := all[start:]
	page := StalePage{Total: total, Before: before}
	if len(rest) > limit {
		rest = rest[:limit]
		last := rest[len(rest)-1]
		page.Next = staleKey(last.when, last.path)
	}
	for _, d := range rest {
		src := StaleFromModified
		if d.upd {
			src = StaleFromUpdated
		}
		page.Items = append(page.Items, StaleItem{
			Path: d.path, Title: d.meta.Title, Project: d.meta.Project, Type: d.meta.Type,
			Date: d.when.UTC().Format(time.RFC3339), Source: src,
			Key: staleKey(d.when, d.path),
		})
	}
	return page, nil
}

// SourceItem is a file in a read-only folder that no note outside the
// read-only folders links to. Note is true for a .md note.
type SourceItem struct {
	Path string
	Note bool
	Size int64
}

// SourcePage is one page of the un-ingested list, by path. Folders are the
// read-only folders the list covers, Total counts every un-ingested file, Next
// is the After of the next page and Note explains an empty answer caused by
// the setting.
type SourcePage struct {
	Items   []SourceItem
	Total   int
	Next    string
	Folders []string
	Note    string
	// Files counts every file under Folders, linked or not, so an empty list
	// can be told from a list of files that are all linked.
	Files int
}

// UningestedSources lists the files under the read-only folders that no note
// outside them links to (a link, an embed, a markdown link or a typed
// relation such as derived_from). folder narrows the list to one read-only
// folder, or a folder inside one; any other value is an error that names the
// configured folders. An ambiguous link counts for every file it may mean, so
// the list errs toward leaving a file out. A .canvas file is not an indexed
// file and is never listed. With no read-only folder configured the page is
// empty and says so. after is the last path of the previous page. One stat
// walk; no file is read.
func (v *Vault) UningestedSources(folder, after string, limit int) (SourcePage, error) {
	limit, err := listLimit(limit)
	if err != nil {
		return SourcePage{}, err
	}
	roFolders := v.ReadOnlyFolders()
	page := SourcePage{Folders: roFolders}
	if len(roFolders) == 0 {
		page.Note = "no read-only folders are configured, so there are no raw sources to list; set --readonly-folders or OBSIDIAN_READONLY_FOLDERS"
		return page, nil
	}
	m := v.NewReadOnlyMatcher()
	roots := roFolders
	if strings.TrimSpace(folder) != "" {
		narrow, err := v.narrowToReadOnly(m, folder)
		if err != nil {
			return SourcePage{}, err
		}
		roots = []string{narrow}
	}
	ix, err := v.freshIndex()
	if err != nil {
		return SourcePage{}, err
	}
	page.Folders = roots
	var items []SourceItem
	all := ix.FilesIn(roots, nil)
	page.Files = len(all)
	for _, fe := range all {
		if ix.LinkedFromOutside(fe.Path, roFolders) {
			continue
		}
		items = append(items, SourceItem{Path: fe.Path, Note: fe.Note, Size: fe.Size})
	}
	page.Total = len(items)
	start := 0
	if after != "" {
		start = sort.Search(len(items), func(i int) bool { return items[i].Path > after })
	}
	rest := items[start:]
	if len(rest) > limit {
		rest = rest[:limit]
		page.Next = rest[len(rest)-1].Path
	}
	page.Items = rest
	return page, nil
}

// narrowToReadOnly checks that folder is a read-only folder or lies inside
// one and returns it cleaned. The error lists the configured folders and
// names no absolute path.
func (v *Vault) narrowToReadOnly(m *ReadOnlyMatcher, folder string) (string, error) {
	bad := func() error {
		return argErrorf("folder %s is not a read-only folder or inside one; the read-only folders are: %s",
			quoted(folder), strings.Join(errTexts(v.ReadOnlyFolders()), ", "))
	}
	scope, err := scopeOf(index.Filter{Folder: folder})
	if err != nil {
		return "", bad()
	}
	norm := scope.Filter().Folder
	if norm == "" {
		return "", bad()
	}
	// Folder stats the path on a lexical miss: accepted, because it is what
	// detects a symlink alias of a read-only folder.
	hit := m.Folder(norm)
	if hit == "" {
		return "", bad()
	}
	// The listing selects by name, so the folder must be spelled under the
	// configured one; a different spelling of the same directory (a symlink)
	// would select nothing and look like an empty list.
	for i := range v.readOnly {
		if v.readOnly[i].name == hit && !hasKeyPrefix(segKeys(strings.Split(norm, "/")), v.readOnly[i].fold) {
			return "", argErrorf("folder %s reaches read-only folder %s by another name; use the configured spelling",
				quoted(folder), quoted(hit))
		}
	}
	return norm, nil
}
