package vault

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"github.com/nemesis312/obsidian-mcp/internal/index"
	"github.com/nemesis312/obsidian-mcp/internal/markdown"
	"github.com/nemesis312/obsidian-mcp/internal/search"
)

var (
	_ index.Source        = (*Vault)(nil)
	_ index.BoundedSource = (*Vault)(nil)
	_ index.NoteStatter   = (*Vault)(nil)
)

// walkVault walks the vault without following symlinks (info is from Lstat),
// skipping every hidden file or directory, which covers .obsidian and .git.
// fn gets each non-directory entry with its vault-relative "/" path. A
// subdirectory that cannot be read or searched for lack of permission is
// skipped; any error on the root, including an entry of the root that cannot
// be stat'ed, fails the walk. Walk errors never contain the absolute vault
// root.
func (v *Vault) walkVault(fn func(rel string, info os.FileInfo)) error {
	return filepath.Walk(v.root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			if p != v.root && errors.Is(err, fs.ErrNotExist) {
				return nil // removed while walking
			}
			if p != v.root && errors.Is(err, fs.ErrPermission) && (info != nil && info.IsDir() || filepath.Dir(p) != v.root) {
				// An unreadable subdirectory (info is the dir), or an entry
				// of a non-searchable one that cannot be stat'ed (info is
				// nil): filepath.Walk drops that entry and goes on. The
				// parent is never the root: a non-searchable root fails.
				return filepath.SkipDir
			}
			return v.walkError(p, err)
		}
		if p == v.root {
			return nil
		}
		if strings.HasPrefix(info.Name(), ".") {
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if info.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(v.root, p)
		if err != nil || !relInside(rel) {
			return v.walkError(p, errInvalid)
		}
		fn(filepath.ToSlash(rel), info)
		return nil
	})
}

// StatNote implements index.NoteStatter: the stat data StatNotes would give
// for one note, from Lstat, after the same path validation as a read.
func (v *Vault) StatNote(path string) (index.FileStat, error) {
	if _, err := v.security.ValidatePath(path); err != nil {
		return index.FileStat{}, err
	}
	rel, ok := v.noteRel(path) // lexical, so a symlinked note keeps its own path, as the walk lists it
	if !ok || !isNotePath(rel) {
		return index.FileStat{}, errOutside
	}
	info, err := os.Lstat(filepath.Join(v.root, filepath.FromSlash(rel)))
	if err != nil {
		return index.FileStat{}, v.fsError("stat note", path, err)
	}
	if m := info.Mode(); !m.IsRegular() && m&fs.ModeSymlink == 0 {
		return index.FileStat{}, fmt.Errorf("stat note %s: not a regular file", rel)
	}
	return index.FileStat{Path: rel, Size: info.Size(), ModTime: info.ModTime()}, nil
}

// walkError reports a walk failure with a vault-relative path only.
func (v *Vault) walkError(p string, err error) error {
	rel, rerr := filepath.Rel(v.root, p)
	if rerr != nil || !relInside(rel) {
		rel = "."
	}
	var pe *fs.PathError
	if errors.As(err, &pe) {
		err = pe.Err
	}
	return fmt.Errorf("vault walk failed at %s: %w", filepath.ToSlash(rel), err)
}

// hasExtFold reports whether rel ends in ext, ignoring case, as the link
// resolver does.
func hasExtFold(rel, ext string) bool {
	return len(rel) >= len(ext) && strings.EqualFold(rel[len(rel)-len(ext):], ext)
}

func isNotePath(rel string) bool { return hasExtFold(rel, ".md") }

func isCanvasPath(rel string) bool { return hasExtFold(rel, ".canvas") }

// ListFiles returns all markdown files in the vault, as vault-relative paths
// using "/".
func (v *Vault) ListFiles() ([]string, error) {
	var files []string
	err := v.walkVault(func(rel string, _ os.FileInfo) {
		if isNotePath(rel) {
			files = append(files, rel)
		}
	})
	return files, err
}

// StatNotes implements index.Source: the same set as ListFiles, with stat data.
// Size and ModTime come from Lstat, so edits to the target of a symlinked
// note are not detected until the link itself changes. Entries that are
// neither regular files nor symlinks (FIFOs, sockets, devices) are skipped.
func (v *Vault) StatNotes() ([]index.FileStat, error) {
	statWalkHook.run()
	var out []index.FileStat
	err := v.walkVault(func(rel string, info os.FileInfo) {
		if m := info.Mode(); !m.IsRegular() && m&fs.ModeSymlink == 0 {
			return
		}
		if isNotePath(rel) {
			out = append(out, index.FileStat{Path: rel, Size: info.Size(), ModTime: info.ModTime()})
		}
	})
	return out, err
}

// StatAttachments implements index.Source: every regular file that is not a
// note or a canvas. Symlinks are skipped entirely, so nothing outside the
// vault is ever listed.
func (v *Vault) StatAttachments() ([]index.FileStat, error) {
	var out []index.FileStat
	err := v.walkVault(func(rel string, info os.FileInfo) {
		if !info.Mode().IsRegular() || isNotePath(rel) || isCanvasPath(rel) {
			return
		}
		out = append(out, index.FileStat{Path: rel, Size: info.Size(), ModTime: info.ModTime()})
	})
	return out, err
}

// ListCanvases returns all .canvas files in the vault, as vault-relative
// paths using "/".
func (v *Vault) ListCanvases() ([]string, error) {
	var canvases []string
	err := v.walkVault(func(rel string, _ os.FileInfo) {
		if isCanvasPath(rel) {
			canvases = append(canvases, rel)
		}
	})
	return canvases, err
}

// statWalkHook, when set by a test, runs at the start of every StatNotes, so
// a test can count the stat walks a call makes.
var statWalkHook testHook

// testHook is a function a test may install to observe the vault. It is an
// atomic pointer, so a test that installs or removes it while another
// goroutine queries the vault is not a data race.
type testHook struct{ p atomic.Pointer[func()] }

func (h *testHook) set(f func()) {
	if f == nil {
		h.p.Store(nil)
		return
	}
	h.p.Store(&f)
}

func (h *testHook) get() func() {
	if f := h.p.Load(); f != nil {
		return *f
	}
	return nil
}

func (h *testHook) run() {
	if f := h.p.Load(); f != nil {
		(*f)()
	}
}

// SetStatWalkHook installs f to run at the start of every stat walk of the
// vault (nil removes it) and returns a function that puts the previous hook
// back. It exists so a test of a caller (the tools package) can count the walks
// one call makes. The hook is process-wide: tests that use it must not run in
// parallel with others that query a vault.
func SetStatWalkHook(f func()) (restore func()) {
	prev := statWalkHook.get()
	statWalkHook.set(f)
	return func() { statWalkHook.set(prev) }
}

// readNoteHook, when set by a test, runs between validation and open.
var readNoteHook testHook

// ReadNote reads a markdown note by path. After ValidatePath, the file is
// read with readValidated.
func (v *Vault) ReadNote(path string) (string, error) {
	safePath, err := v.security.ValidatePath(path)
	if err != nil {
		return "", err
	}
	readNoteHook.run()
	content, err := v.readValidated("read note", path, safePath)
	return string(content), err
}

// ReadNoteHead implements index.BoundedSource: it reads at most max bytes of a
// note through the same validated, root-scoped open as ReadNote. When the
// note is longer, the content is cut on a rune boundary and partial is true.
func (v *Vault) ReadNoteHead(path string, max int) (content string, partial bool, err error) {
	if max <= 0 {
		return "", false, errors.New("read note: max must be positive")
	}
	safePath, err := v.security.ValidatePath(path)
	if err != nil {
		return "", false, err
	}
	readNoteHook.run()
	b, partial, err := v.readValidatedLimit("read note", path, safePath, max)
	return string(b), partial, err
}

// readValidated reads safePath, a path ValidatePath returned for arg. The
// file is opened through an os.Root on the vault, so a symlink swapped in
// after the check cannot lead outside the vault, and only a regular file is
// read (a FIFO is rejected without blocking: O_NONBLOCK on unix). Errors
// name arg or a vault-relative path, prefixed with op.
func (v *Vault) readValidated(op, arg, safePath string) ([]byte, error) {
	b, _, err := v.readValidatedLimit(op, arg, safePath, 0)
	return b, err
}

// readValidatedLimit is readValidated that reads at most limit bytes when
// limit > 0 (limit <= 0 reads the whole file). A longer file is cut on a
// rune boundary and partial is true. The file is never read past limit+1
// bytes.
func (v *Vault) readValidatedLimit(op, arg, safePath string, limit int) (content []byte, partial bool, err error) {
	rel, err := filepath.Rel(v.security.root, safePath)
	if err != nil || !relInside(rel) {
		return nil, false, errOutside
	}

	root, err := os.OpenRoot(v.security.root)
	if err != nil {
		return nil, false, v.fsError(op, arg, err)
	}
	defer root.Close()
	f, err := root.OpenFile(rel, os.O_RDONLY|openNonblock, 0)
	if err != nil {
		return nil, false, v.fsError(op, arg, err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, false, v.fsError(op, arg, err)
	}
	if !info.Mode().IsRegular() {
		return nil, false, fmt.Errorf("%s %s: not a regular file", op, filepath.ToSlash(rel))
	}
	var r io.Reader = f
	if limit > 0 {
		r = io.LimitReader(f, int64(limit)+1)
	}
	content, err = io.ReadAll(r)
	if err != nil {
		return nil, false, v.fsError(op, arg, err)
	}
	if limit > 0 && len(content) > limit {
		n := limit
		for n > 0 && !utf8.RuneStart(content[n]) {
			n--
		}
		content, partial = content[:n], true
	}
	return content, partial, nil
}

// NormalizeNotePath enforces that write operations only target markdown notes.
// A path without extension gets ".md" appended; any other extension is an error.
func NormalizeNotePath(path string) (string, error) {
	if path == "" || strings.HasSuffix(path, "/") {
		return "", fmt.Errorf("invalid note path: %q", path)
	}
	switch ext := filepath.Ext(path); {
	case ext == "":
		return path + ".md", nil
	case strings.EqualFold(ext, ".md"):
		return path, nil
	default:
		return "", fmt.Errorf("only .md notes are supported (got %q extension)", ext)
	}
}

// resolveNote normalizes the extension and validates the path against the vault.
func (v *Vault) resolveNote(path string) (string, error) {
	norm, err := NormalizeNotePath(path)
	if err != nil {
		return "", err
	}
	safe, err := v.security.ValidatePath(norm)
	if err != nil {
		return "", err
	}
	return safe, requireMarkdownTarget(safe)
}

// requireMarkdownTarget ensures the symlink-resolved target is a .md file, so
// a "note.md" symlink cannot be used to overwrite or delete e.g. a script.
func requireMarkdownTarget(resolved string) error {
	if !strings.EqualFold(filepath.Ext(resolved), ".md") {
		return fmt.Errorf("path_violation: note resolves to a non-markdown file")
	}
	return nil
}

// noteRel returns the vault-relative "/" path of a validated note path. It
// is lexical, so a symlinked note keeps its own path, as the walk lists it.
func (v *Vault) noteRel(norm string) (string, bool) {
	abs := norm
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(v.root, norm)
	}
	rel, err := filepath.Rel(v.root, filepath.Clean(abs))
	if err != nil || !relInside(rel) || rel == "." {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// indexUpdate refreshes one note in the link index, if it was built. If it
// was not, the lazy Build sees the write. An Update error is ignored: the
// next Refresh heals it.
func (v *Vault) indexUpdate(norm string) {
	ix := v.idx.Load()
	if ix == nil {
		return
	}
	if rel, ok := v.noteRel(norm); ok {
		_ = ix.Update(rel)
	}
}

// indexRemove drops one note from the link index, if it was built.
func (v *Vault) indexRemove(norm string) {
	ix := v.idx.Load()
	if ix == nil {
		return
	}
	if rel, ok := v.noteRel(norm); ok {
		ix.Remove(rel)
	}
}

// writeNoteLocked writes content to the note at path (created or
// overwritten) atomically, through an os.Root on the vault. The caller holds
// the write guard and updates the index after releasing it.
func (v *Vault) writeNoteLocked(path, content string) error {
	norm, err := NormalizeNotePath(path)
	if err != nil {
		return err
	}
	safePath, err := v.resolveNote(norm)
	if err != nil {
		return err
	}

	rel, err := v.rootRel(safePath)
	if err != nil {
		return err
	}
	beforeWrite(rel)

	r, err := v.openRoot()
	if err != nil {
		return v.fsError("write note", norm, err)
	}
	defer r.Close()
	if err := r.MkdirAll(filepath.Dir(rel), 0o755); err != nil {
		return v.fsError("create directory for", norm, err)
	}
	if err := writeFileAtomic(r, rel, []byte(content)); err != nil {
		return v.fsError("write note", norm, err)
	}
	return nil
}

// ReadCanvas reads a .canvas file (extension in any case). A symlink must
// lead to a .canvas file too. The file is read like a note (readValidated),
// so a FIFO is refused without blocking.
func (v *Vault) ReadCanvas(path string) (*markdown.Canvas, error) {
	path, err := v.relArg(path)
	if err != nil {
		return nil, err
	}
	notCanvas := fmt.Errorf("not a canvas file: %s; get_canvas reads .canvas files only", path)
	if !isCanvasPath(path) {
		return nil, notCanvas
	}
	safePath, err := v.security.ValidatePath(path)
	if err != nil {
		return nil, err
	}
	if !isCanvasPath(safePath) {
		return nil, notCanvas
	}

	content, err := v.readValidated("read canvas", path, safePath)
	if err != nil {
		return nil, err
	}
	return markdown.ParseCanvas(content)
}

// SearchVaultResult is the answer of SearchVaultPage. Total is how many notes
// matched; Truncated is true when Paths holds fewer (the cap is
// MaxSearchVaultResults, and index.MaxSearchDepth bounds what can be ranked:
// PagingLimited says Total went past it). Terms are the folded words used;
// DroppedTerms and QueryTruncated say the query was cut (16 words, 512
// bytes). PartialDocs counts the notes indexed in part, whose text may not be
// fully searchable.
type SearchVaultResult struct {
	Paths          []string `json:"matches"`
	Total          int      `json:"total"`
	Truncated      bool     `json:"truncated"`
	Terms          []string `json:"terms"`
	DroppedTerms   int      `json:"dropped_terms,omitempty"`
	QueryTruncated bool     `json:"query_truncated,omitempty"`
	PagingLimited  bool     `json:"paging_limited,omitempty"`
	PartialDocs    int      `json:"partial_docs,omitempty"`
}

// SearchVaultPage is the form search_vault keeps (phase 4, Q1): the ranked
// engine with match-all, so a path is returned only when it holds every word
// of the query as a whole folded word (the nearest to the old phrase search;
// there is no stemming, "authen" does not find "authentication"). Best first,
// at most MaxSearchVaultResults paths, no file read. Its errors speak to a
// caller that has only a query string.
func (v *Vault) SearchVaultPage(query string) (SearchVaultResult, error) {
	if strings.TrimSpace(query) == "" {
		return SearchVaultResult{}, argErrorf("the query must not be empty")
	}
	if q, _ := search.ParseQuery(query, true); len(q.Terms) == 0 {
		return SearchVaultResult{}, argErrorf("the query has no searchable words: search matches whole words of at least 2 letters or digits, and ignores symbols such as \"C++\"")
	}
	page, err := v.Search(context.Background(), SearchRequest{Query: query, All: true, Limit: MaxSearchVaultResults, NoSnippets: true})
	if err != nil {
		return SearchVaultResult{}, err
	}
	out := SearchVaultResult{
		Paths: make([]string, 0, len(page.Hits)), Total: page.Total, Terms: page.Terms,
		DroppedTerms: page.DroppedTerms, QueryTruncated: page.QueryTruncated, PagingLimited: page.PagingLimited, PartialDocs: page.PartialDocs,
	}
	for _, h := range page.Hits {
		out.Paths = append(out.Paths, h.Path)
	}
	out.Truncated = page.Total > len(out.Paths)
	return out, nil
}

// SearchVault returns the paths SearchVaultPage returns and nothing else: it
// cannot say that more notes matched. Use SearchVaultPage.
func (v *Vault) SearchVault(query string) ([]string, error) {
	r, err := v.SearchVaultPage(query)
	return r.Paths, err
}

// GetFrontmatter extracts frontmatter from the note arg addresses (see
// AddressNote).
func (v *Vault) GetFrontmatter(arg string) (map[string]interface{}, error) {
	rel, err := v.AddressNote(arg)
	if err != nil {
		return nil, err
	}
	content, err := v.ReadNote(rel)
	if err != nil {
		return nil, err
	}

	fm, _, err := markdown.ParseFrontmatter(content)
	if err != nil {
		return nil, err
	}

	if fm == nil {
		return make(map[string]interface{}), nil
	}

	return fm.Data, nil
}

// NoteExists checks if a note exists
func (v *Vault) NoteExists(path string) bool {
	safePath, err := v.security.ValidatePath(path)
	if err != nil {
		return false
	}

	info, err := os.Stat(safePath)
	return err == nil && !info.IsDir()
}

// ResolvePath resolves a note name to a full path
func (v *Vault) ResolvePath(name string) (string, error) {
	// If already ends with .md, try as-is
	if strings.HasSuffix(name, ".md") {
		if v.NoteExists(name) {
			return name, nil
		}
	}

	// Try adding .md
	withExt := name
	if !strings.HasSuffix(name, ".md") {
		withExt = name + ".md"
	}

	if v.NoteExists(withExt) {
		return withExt, nil
	}

	return "", fmt.Errorf("note not found: %s", name)
}
