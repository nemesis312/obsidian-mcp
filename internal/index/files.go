package index

import (
	"sort"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
)

// FileEntry is a file the index knows: a note or an attachment, with the size
// and modification time the last stat walk saw.
type FileEntry struct {
	Path    string
	Note    bool // a .md note; false for an attachment
	Size    int64
	ModTime time.Time
}

// FilesIn returns, sorted by path, the notes and the attachments that lie under
// any of folders and under none of notIn. A folder is a prefix of whole path
// segments compared with markdown.Key (case-insensitive, NFC), as Filter.Folder
// is; a backslash is a separator. A blank entry, the vault root, an absolute
// one and one with ".." select nothing. Files in hidden folders are not in the
// index, so they are not listed. A file under two folders is listed once. It
// does not refresh and reads no file.
//
// A note's size and time are the ones its last read saw; a note that could not
// be read has size 0.
func (ix *Index) FilesIn(folders, notIn []string) []FileEntry {
	in, out := folderKeys(folders), folderKeys(notIn)
	if len(in) == 0 {
		return nil
	}
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	var res []FileEntry
	for p, e := range ix.notes {
		if underAny(e.keys.path, in) && !underAny(e.keys.path, out) {
			res = append(res, FileEntry{Path: p, Note: true, Size: e.stat.Size, ModTime: e.mtime})
		}
	}
	for p, a := range ix.atts {
		k := markdown.Key(p)
		if underAny(k, in) && !underAny(k, out) {
			res = append(res, FileEntry{Path: p, Size: a.size, ModTime: a.mod})
		}
	}
	sort.Slice(res, func(i, j int) bool { return res[i].Path < res[j].Path })
	return res
}

// LinkedFromOutside reports whether any edge points to path from a note that
// lies under none of folders: a link, an embed, a markdown link or a typed
// relation such as derived_from. path is a note or an attachment, exactly as
// the index holds it (a note path is also matched like Canonical). A link
// from the file to itself does not count, and neither does a link to a ghost.
// With no valid folder, any other note counts as outside. It does not refresh.
//
// An ambiguous link (a basename that matches several files) counts for every
// file it may mean, not only the one the tie-break picks, up to
// maxAmbCandidates: a false "linked" costs a missed report, a false "not
// linked" sends a reader to ingest a file that is already ingested. The
// graph (Outgoing, Backlinks) still shows the winner only.
func (ix *Index) LinkedFromOutside(path string, folders []string) bool {
	fk := folderKeys(folders)
	p := slash(path)
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	if _, ok := ix.notes[p]; !ok {
		if _, isAtt := ix.atts[p]; !isAtt {
			c, ok := ix.canonicalLocked(p)
			if !ok {
				return false
			}
			p = c
		}
	}
	outside := func(from string) bool {
		if from == p {
			return false
		}
		e := ix.notes[from]
		return e != nil && !underAny(e.keys.path, fk)
	}
	for _, edge := range ix.in[p] {
		if outside(edge.From) {
			return true
		}
	}
	for _, from := range ix.linkedBy()[p] {
		if outside(from) {
			return true
		}
	}
	return false
}
