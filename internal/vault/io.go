package vault

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
	"github.com/nemesis312/obsidian-mcp/v2/internal/search"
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
	content, err := v.readNoteBounded(path, safePath)
	return string(content), err
}

// readNoteBounded reads a whole note, refusing one over MaxNoteBytes: by its
// size before reading, and by never reading past the limit when the file
// grows after the stat.
func (v *Vault) readNoteBounded(arg, safePath string) ([]byte, error) {
	f, rel, closeAll, err := v.openRegular("read note", arg, safePath)
	if err != nil {
		return nil, err
	}
	defer closeAll()
	if info, serr := f.Stat(); serr == nil && info.Size() > MaxNoteBytes {
		return nil, errNoteTooBig(rel, info.Size())
	}
	content, err := io.ReadAll(io.LimitReader(f, MaxNoteBytes+1))
	if err != nil {
		return nil, v.fsError("read note", arg, err)
	}
	if len(content) > MaxNoteBytes {
		return nil, errNoteTooBig(rel, int64(len(content)))
	}
	return content, nil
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
	f, _, closeAll, err := v.openRegular(op, arg, safePath)
	if err != nil {
		return nil, false, err
	}
	defer closeAll()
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

// openRegular opens safePath, a path ValidatePath returned for arg, through an
// os.Root on the vault (so a symlink swapped in after the check cannot lead
// outside it) and refuses anything but a regular file (a FIFO is rejected
// without blocking). It returns the file, its vault-relative path and a
// function that closes the file and the root. Errors name arg or a
// vault-relative path, prefixed with op.
func (v *Vault) openRegular(op, arg, safePath string) (f *os.File, rel string, closeAll func(), err error) {
	rel, err = filepath.Rel(v.security.root, safePath)
	if err != nil || !relInside(rel) {
		return nil, "", nil, errOutside
	}
	root, err := os.OpenRoot(v.security.root)
	if err != nil {
		return nil, "", nil, v.fsError(op, arg, err)
	}
	f, err = root.OpenFile(rel, os.O_RDONLY|openNonblock, 0)
	if err != nil {
		root.Close()
		return nil, "", nil, v.fsError(op, arg, err)
	}
	closeAll = func() { f.Close(); root.Close() }
	info, err := f.Stat()
	if err != nil {
		closeAll()
		return nil, "", nil, v.fsError(op, arg, err)
	}
	if !info.Mode().IsRegular() {
		closeAll()
		return nil, "", nil, fmt.Errorf("%s %s: not a regular file", op, filepath.ToSlash(rel))
	}
	return f, rel, closeAll, nil
}

// MaxRangeBytes is the largest window ReadNoteRange returns.
const MaxRangeBytes = 1 << 20

// ReadNoteRange reads the window of the note arg addresses (see AddressNote)
// that starts at byte offset and holds at most max bytes, through the same
// validated, root-scoped open as ReadNote. It returns:
//
//   - snap: the canonical path, the version of the WHOLE note (the token
//     VersionOf gives for all its bytes, so expected_version of a write tool
//     accepts it) and Content, the window;
//   - size: the length of the whole note in bytes;
//   - truncated: true when bytes remain after the window.
//
// The window is cut on a rune boundary (it may be a few bytes shorter than
// max); the bytes of invalid UTF-8 are cut one by one. Reading the
// window from successive offsets, each the previous offset plus the window
// length, reproduces the note byte for byte. An offset past the end, at the
// end of a non-empty note, or inside a multi-byte character is an *ArgError
// that says which offset to use.
//
// The file is streamed once: every byte goes through the hash of the version,
// and only the window (at most max+4 bytes) is kept, so the cost is one read of
// the file and no allocation proportional to it. The size and the version are
// those of the bytes actually read, so they agree with each other even when the
// file changes while it is read.
func (v *Vault) ReadNoteRange(ctx context.Context, arg string, offset, max int) (snap NoteSnapshot, size int, truncated bool, err error) {
	if offset < 0 {
		return snap, 0, false, argErrorf("offset must not be negative")
	}
	if max < utf8.UTFMax || max > MaxRangeBytes {
		return snap, 0, false, argErrorf("max must be between %d and %d bytes", utf8.UTFMax, MaxRangeBytes)
	}
	rel, err := v.AddressNote(arg)
	if err != nil {
		return snap, 0, false, err
	}
	safePath, err := v.security.ValidatePath(rel)
	if err != nil {
		return snap, 0, false, err
	}
	readNoteHook.run()

	// Keep [lo, hi): up to 3 bytes before the window (to tell whether offset
	// falls inside a character) and one byte after it (to tell whether the
	// cut falls inside one).
	lo := max0(offset - (utf8.UTFMax - 1))
	hi := offset + max + 1
	var (
		win     []byte
		version string
	)
	for attempt := 0; ; attempt++ {
		var changed bool
		win, size, version, changed, err = v.rangePass(ctx, arg, rel, safePath, lo, hi)
		if err != nil {
			return snap, 0, false, err
		}
		if !changed {
			break
		}
		if attempt > 0 {
			return snap, 0, false, errChangedWhileRead(rel)
		}
	}

	if offset > size || offset == size && size > 0 {
		if offset == size {
			return snap, size, false, argErrorf("offset %d is at the end of the note (size %d bytes): there is nothing left to read. Use an offset below %d", offset, size, size)
		}
		if size == 0 {
			return snap, 0, false, argErrorf("the note is empty (0 bytes), so offset %d is past its end. Use offset 0", offset)
		}
		return snap, size, false, argErrorf("offset %d is past the end of the note (size %d bytes). Use an offset between 0 and %d", offset, size, max0(size-1))
	}
	ws := offset - lo // where the window starts in win
	if start, inside := insideRune(win, ws); inside {
		return snap, size, false, argErrorf("offset %d is inside a multi-byte character that starts at byte %d. Use offset %d", offset, offset-(ws-start), offset-(ws-start))
	}
	avail := win[ws:]
	cut := len(avail)
	if len(avail) > max { // more than the window: cut it on a rune boundary
		cut = max
		n := max
		for steps := 0; steps < utf8.UTFMax-1 && n > 0 && !utf8.RuneStart(avail[n]); steps++ {
			n--
		}
		if n > 0 && utf8.RuneStart(avail[n]) {
			cut = n
		}
		truncated = true
	}
	return NoteSnapshot{Path: rel, Content: string(avail[:cut]), Version: version}, size, truncated, nil
}

// MaxNoteBytes is the largest note get_note and get_note_metadata read. Every
// call hashes the whole note (that is the version a write tool checks), so this
// keeps one call to a few tens of milliseconds and reading a note to the end
// linear enough to finish. A larger note is refused up front, with its size and
// this limit, instead of being read.
const MaxNoteBytes = 64 << 20

// FrontmatterHeadBytes is how much of the start of a note is read to find its
// frontmatter: the longest frontmatter markdown.ParseFrontmatter accepts, plus
// room for a byte order mark, the two --- lines and blank space.
const FrontmatterHeadBytes = markdown.MaxFrontmatterBytes + 64<<10

// errChangedWhileRead is the failure for a note that changed size while it was
// read, twice in a row.
func errChangedWhileRead(rel string) error {
	return fmt.Errorf("read note %s: the note changed while it was being read. Try again in a moment", filepath.ToSlash(rel))
}

// errNoteTooBig is the refusal of a note over MaxNoteBytes.
func errNoteTooBig(rel string, size int64) error {
	return argErrorf("the note %s is %d bytes, over the %d bytes (%d MiB) this server reads from one note, because every call computes the version over the whole note. Its frontmatter can still be read with get_frontmatter and its links with get_outgoing_links and get_backlinks. To read its text, split it into smaller notes",
		filepath.ToSlash(rel), size, int64(MaxNoteBytes), MaxNoteBytes>>20)
}

// errResultTooBig is the refusal of a write whose resulting note would be over
// MaxNoteBytes. The note is never written, so it is as it was.
func errResultTooBig(rel string, size int) error {
	return argErrorf("the note %s would be %d bytes after this change, over the %d bytes (%d MiB) this server writes to one note; nothing was written and the note is unchanged. Split the content into smaller notes",
		filepath.ToSlash(rel), size, int64(MaxNoteBytes), MaxNoteBytes>>20)
}

// checkResultSize refuses a write of n bytes to rel when n is over MaxNoteBytes.
func checkResultSize(rel string, n int) error {
	if n > MaxNoteBytes {
		return errResultTooBig(rel, n)
	}
	return nil
}

// readNoteAfterStreamHook, when set by a test, runs after a pass has read the
// whole note and before its size is checked against the file.
var readNoteAfterStreamHook testHook

// rangePass streams the note once: every byte goes through the hash of the
// version, and the bytes in [lo, hi) of the file are kept. size and version are
// those of the bytes read. changed is true when the file's size at the end
// differs from the bytes read (it was modified during the read), so the pass is
// not trustworthy and the caller may try again.
func (v *Vault) rangePass(ctx context.Context, arg, rel, safePath string, lo, hi int) (win []byte, size int, version string, changed bool, err error) {
	f, _, closeAll, err := v.openRegular("read note", rel, safePath)
	if err != nil {
		return nil, 0, "", false, notFoundAs(arg, err)
	}
	defer closeAll()
	if info, serr := f.Stat(); serr == nil && info.Size() > MaxNoteBytes {
		return nil, 0, "", false, errNoteTooBig(rel, info.Size())
	}
	win = make([]byte, 0, hi-lo)
	h := sha256.New()
	buf := make([]byte, 64<<10)
	var pos int64
	for {
		if err := ctx.Err(); err != nil {
			return nil, 0, "", false, err
		}
		n, rerr := f.Read(buf)
		if n > 0 {
			h.Write(buf[:n])
			a, b := int64(lo), int64(hi)
			if pos > a {
				a = pos
			}
			if end := pos + int64(n); end < b {
				b = end
			}
			if a < b {
				win = append(win, buf[a-pos:b-pos]...)
			}
			pos += int64(n)
			if pos > MaxNoteBytes {
				return nil, 0, "", false, errNoteTooBig(rel, pos)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return nil, 0, "", false, v.fsError("read note", rel, rerr)
		}
	}
	readNoteAfterStreamHook.run()
	info, serr := f.Stat()
	if serr != nil {
		return nil, 0, "", false, v.fsError("read note", rel, serr)
	}
	return win, int(pos), "sha256:" + hex.EncodeToString(h.Sum(nil)[:8]), info.Size() != pos, nil
}

func max0(n int) int {
	if n < 0 {
		return 0
	}
	return n
}

// insideRune reports whether index ws of win, which is preceded by up to three
// bytes of the file, falls strictly inside a valid multi-byte character, and
// the index where that character starts.
func insideRune(win []byte, ws int) (start int, inside bool) {
	if ws == 0 || ws >= len(win) || utf8.RuneStart(win[ws]) {
		return 0, false
	}
	for k := 1; k < utf8.UTFMax && ws-k >= 0; k++ {
		s := ws - k
		if !utf8.RuneStart(win[s]) {
			continue
		}
		r, w := utf8.DecodeRune(win[s:])
		if r == utf8.RuneError && w <= 1 {
			return 0, false // not a valid character: the byte at ws is on its own
		}
		return s, s+w > ws
	}
	return 0, false
}

// NoteLinkEdges returns the canonical path of the note arg addresses and its
// deduped outgoing edges (in source order) and its backlink edges (sorted by
// source note), with one stat walk for both (GetOutgoingLinks and GetBacklinks
// together would walk twice).
func (v *Vault) NoteLinkEdges(arg string) (rel string, out, back []index.Edge, err error) {
	if _, err := v.relArg(arg); err != nil {
		return "", nil, nil, err
	}
	ix, err := v.freshIndex()
	if err != nil {
		return "", nil, nil, err
	}
	rel, err = v.addressNote(arg, false)
	if err != nil {
		return "", nil, nil, err
	}
	if out, err = ix.OutgoingNoRefresh(rel); err != nil {
		return "", nil, nil, graphErr(ix, arg, rel, err)
	}
	if back, err = ix.BacklinksNoRefresh(rel); err != nil {
		return "", nil, nil, graphErr(ix, arg, rel, err)
	}
	return rel, out, back, nil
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
		return errNotMarkdown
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
	if err := checkResultSize(norm, len(content)); err != nil {
		return err
	}
	safePath, err := v.resolveNote(norm)
	if err != nil {
		return err
	}
	// The last line of defence for any caller that forgot to check: before
	// a directory is made or a byte written.
	lex, ok := v.noteRel(norm)
	if !ok {
		return errInvalid
	}
	if err := v.checkWritableResolved(lex, safePath); err != nil {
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
	if err := v.chainOutside(r, filepath.Dir(rel), lex); err != nil {
		return err
	}
	if err := r.MkdirAll(filepath.Dir(rel), 0o755); err != nil {
		return v.fsError("create directory for", norm, err)
	}
	pin, err := v.pinParent(r, rel)
	if err != nil {
		return v.pinError("write note", norm, err)
	}
	defer pin.Close()
	prev, existed, kept := pin.prevContent()
	if err := writeFileAtomic(pin.root, pin.base, []byte(content)); err != nil {
		var ae *ArgError
		if errors.As(err, &ae) {
			return err // a refusal that already names the note
		}
		return v.fsError("write note", norm, err)
	}
	if err := pin.recheck(); err != nil {
		return refused(err, pin.rollbackWrite(prev, existed, kept))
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

	f, _, closeAll, err := v.openRegular("read canvas", path, safePath)
	if err != nil {
		return nil, err
	}
	defer closeAll()
	// The size is checked before reading, and ParseCanvas caps the nodes and
	// edges: decoding costs many times the file size in memory (a node of
	// "{}" is 2 bytes and a CanvasNode about 200).
	info, err := f.Stat()
	if err != nil {
		return nil, v.fsError("read canvas", path, err)
	}
	if info.Size() > MaxCanvasBytes {
		return nil, fmt.Errorf("canvas %s is too large to read: %d bytes, the limit is %d bytes (4 MiB); open it in Obsidian or split it into smaller canvases", path, info.Size(), int64(MaxCanvasBytes))
	}
	// The file may grow after the stat: never read past the limit.
	content, err := io.ReadAll(io.LimitReader(f, MaxCanvasBytes+1))
	if err != nil {
		return nil, v.fsError("read canvas", path, err)
	}
	if len(content) > MaxCanvasBytes {
		return nil, fmt.Errorf("canvas %s is too large to read: it is over %d bytes (4 MiB); open it in Obsidian or split it into smaller canvases", path, int64(MaxCanvasBytes))
	}
	return markdown.ParseCanvas(content)
}

// MaxCanvasBytes is the largest .canvas file ReadCanvas reads (4 MiB).
const MaxCanvasBytes = 4 << 20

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
	head, partial, err := v.ReadNoteHead(rel, FrontmatterHeadBytes)
	if err != nil {
		return nil, err
	}
	return ParseFrontmatterHead(head, partial)
}

// ParseFrontmatterHead parses the frontmatter in head, the first bytes of a
// note (partial is true when the note continues after them). A head that ends
// before the closing --- of a frontmatter block is refused instead of parsed
// as a truncated block. A note without frontmatter gives an empty map.
func ParseFrontmatterHead(head string, partial bool) (map[string]interface{}, error) {
	fm, _, err := markdown.ParseFrontmatter(head)
	if err != nil {
		if partial && fm == nil && strings.Contains(err.Error(), "unclosed frontmatter") {
			return nil, fmt.Errorf("frontmatter too large or not closed: the closing --- was not found in the first %d bytes of the note (a frontmatter is at most %d bytes)", len(head), markdown.MaxFrontmatterBytes)
		}
		return nil, err
	}
	if fm == nil || fm.Data == nil {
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
