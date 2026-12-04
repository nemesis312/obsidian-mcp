package vault

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/testvault"
)

func addressVault(t *testing.T) *Vault {
	t.Helper()
	v := newTestVault(t)
	writeRaw(t, v, "sub/Deep Note.md", "deep")
	writeRaw(t, v, "v1.2 notes.md", "dots")
	writeRaw(t, v, "caf\u00e9.md", "nfc") // NFC
	writeRaw(t, v, "a/Dup.md", "a")
	writeRaw(t, v, "b/Dup.md", "b")
	writeRaw(t, v, ".trash/Old.md", "old")
	writeRaw(t, v, "img.png", "png")
	return v
}

func TestAddressNote(t *testing.T) {
	v := addressVault(t)
	ok := []struct{ in, want string }{
		{"sub/Deep Note.md", "sub/Deep Note.md"},
		{"sub/Deep Note", "sub/Deep Note.md"},
		{"Deep Note", "sub/Deep Note.md"},
		{"deep note", "sub/Deep Note.md"},
		{"/sub/Deep Note", "sub/Deep Note.md"},
		{"sub\\Deep Note", "sub/Deep Note.md"},
		{"SUB/deep note.md", "sub/Deep Note.md"},
		{"./sub/Deep Note.md", "sub/Deep Note.md"},
		{"v1.2 notes", "v1.2 notes.md"},
		{"cafe\u0301", "caf\u00e9.md"}, // NFD argument, NFC file
		{".trash/Old.md", ".trash/Old.md"},
	}
	for _, c := range ok {
		got, err := v.AddressNote(c.in)
		if err != nil || got != c.want {
			t.Errorf("AddressNote(%q) = %q, %v; want %q", c.in, got, err, c.want)
		}
	}

	bad := []struct{ in, want string }{
		{"Dup", `ambiguous note name "Dup": matches a/Dup.md, b/Dup.md; pass one of these paths`},
		{"Deep Not", "note not found: Deep Not; did you mean: sub/Deep Note.md?"},
		{"img.png", "note not found: img.png"},
		{"../x", "note not found: ../x"},
		{"nope", "note not found: nope"},
	}
	for _, c := range bad {
		_, err := v.AddressNote(c.in)
		if err == nil || err.Error() != c.want {
			t.Errorf("AddressNote(%q) err = %v; want %q", c.in, err, c.want)
		}
	}
	var amb *AmbiguousNoteError
	if _, err := v.AddressNote("Dup"); !errors.As(err, &amb) || strings.Join(amb.Candidates, ",") != "a/Dup.md,b/Dup.md" {
		t.Errorf("AddressNote(Dup) = %v; want *AmbiguousNoteError with both candidates", err)
	}

	if _, err := v.AddressNote(".obsidian/x.md"); violationCode(err) != CodePathProtected {
		t.Errorf("AddressNote(.obsidian/x.md) err = %v; want a protected-folder PathViolation", err)
	} else if strings.Contains(err.Error(), "x.md") || strings.Contains(err.Error(), "path_violation") {
		t.Errorf("the error repeats a path or shows a code: %v", err)
	}

	abs := []string{filepath.Join(v.Root(), "v1.2 notes.md"), v.Root()}
	if runtime.GOOS == "windows" {
		abs = append(abs, `C:\x.md`, `\\srv\share\x.md`, `//srv/share/x.md`, `C:x.md`, "/"+filepath.ToSlash(v.Root())+"/v1.2 notes.md", `/C:/x.md`)
	}
	for _, in := range abs {
		if _, err := v.AddressNote(in); !errors.Is(err, ErrAbsolutePath) {
			t.Errorf("AddressNote(%q) err = %v; want ErrAbsolutePath", in, err)
		}
	}
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		up := strings.ToUpper(filepath.Join(v.Root(), "v1.2 notes.md"))
		if _, err := v.AddressNote(up); !errors.Is(err, ErrAbsolutePath) {
			t.Errorf("AddressNote(case-folded root) err = %v; want ErrAbsolutePath", err)
		}
	}
	if _, err := v.AddressNote("a\x00.md"); err == nil {
		t.Error("AddressNote with NUL: want error")
	}

	all := append([]string{"Dup", "Deep Not", "img.png", "../x", ".obsidian/x.md", "../../etc/passwd", "a\x00b"}, abs...)
	for _, in := range all {
		_, err := v.AddressNote(in)
		if err != nil && strings.Contains(err.Error(), v.Root()) {
			t.Errorf("AddressNote(%q) leaks root: %q", in, err)
		}
	}
}

// The ambiguity message lists at most 10 candidates.
func TestAmbiguousNoteErrorTruncates(t *testing.T) {
	c := make([]string, 13)
	for i := range c {
		c[i] = fmt.Sprintf("d%02d/X.md", i)
	}
	got := (&AmbiguousNoteError{Arg: "X", Candidates: c}).Error()
	want := `ambiguous note name "X": matches ` + strings.Join(c[:10], ", ") + ", … (3 more); pass one of these paths"
	if got != want {
		t.Errorf("Error() = %q\nwant      %q", got, want)
	}
}

func TestSuggest(t *testing.T) {
	notes := []string{"Projects.md", "archive/Projects.md", "Other.md", "my projects list.md"}
	got := suggest("Projcts", notes, 5)
	if strings.Join(got, ",") != "Projects.md,archive/Projects.md" {
		t.Errorf("suggest(Projcts) = %v", got)
	}
	got = suggest("project", notes, 5)
	if strings.Join(got, ",") != "Projects.md,archive/Projects.md,my projects list.md" {
		t.Errorf("suggest(project) = %v", got)
	}
	if got := suggest("x", []string{"a.md"}, 5); len(got) != 0 {
		t.Errorf("suggest(x) = %v, want empty", got)
	}
	if got := suggest("Projcts", notes, 1); len(got) != 1 {
		t.Errorf("suggest max 1 = %v", got)
	}
}

func TestSuggestBounds(t *testing.T) {
	notes := make([]string, 5000)
	for i := range notes {
		notes[i] = fmt.Sprintf("dir%d/%s note %d.md", i%50, strings.Repeat("ab", 60), i)
	}
	q := strings.Repeat("ab", 5000)
	start := time.Now()
	_ = suggest(q, notes, 5)
	if d := time.Since(start); d > testvault.Scale(time.Second) {
		t.Errorf("suggest took %v, want < 1s (scaled)", d)
	}
}

// Close names never end the band early, so this measures the per-row cost:
// it must be O(k) per row, not O(len(name)).
func TestSuggestBandCost(t *testing.T) {
	q := strings.Repeat("a", 128)
	notes := make([]string, 20000)
	for i := range notes {
		// 124 shared runes and 4 others: distance 4, just over the limit of 3.
		notes[i] = fmt.Sprintf("d%d/%s%04d.md", i%100, strings.Repeat("a", 124), i%10000)
	}
	limit := testvault.Scale(time.Second)
	start := time.Now()
	_ = suggest(q, notes, 5)
	if d := time.Since(start); d > limit {
		t.Errorf("suggest took %v, want < %v", d, limit)
	}
}

// The band reset keeps the results of the full computation.
func TestBoundedLevenshtein(t *testing.T) {
	cases := []struct {
		a, b string
		k    int
		d    int
		ok   bool
	}{
		{"kitten", "sitting", 3, 3, true},
		{"kitten", "sitting", 2, 0, false},
		{"abc", "abc", 0, 0, true},
		{"", "ab", 2, 2, true},
		{"ab", "", 1, 0, false},
		{"abcdef", "azcdxf", 3, 2, true},
		{"aaaa", "bbbb", 3, 0, false},
		{"flaw", "lawn", 2, 2, true},
	}
	for _, c := range cases {
		d, ok := boundedLevenshtein([]rune(c.a), []rune(c.b), c.k)
		if ok != c.ok || ok && d != c.d {
			t.Errorf("boundedLevenshtein(%q,%q,%d) = %d,%v; want %d,%v", c.a, c.b, c.k, d, ok, c.d, c.ok)
		}
	}
}

// Randomized check of the band against the full dynamic program.
func TestBoundedLevenshteinMatchesFull(t *testing.T) {
	full := func(a, b []rune) int {
		prev := make([]int, len(b)+1)
		for j := range prev {
			prev[j] = j
		}
		for i := 1; i <= len(a); i++ {
			cur := make([]int, len(b)+1)
			cur[0] = i
			for j := 1; j <= len(b); j++ {
				c := prev[j-1]
				if a[i-1] != b[j-1] {
					c++
				}
				cur[j] = min(c, prev[j]+1, cur[j-1]+1)
			}
			prev = cur
		}
		return prev[len(b)]
	}
	rnd := rand.New(rand.NewPCG(1, 2))
	word := func() []rune {
		r := make([]rune, rnd.IntN(12))
		for i := range r {
			r[i] = rune('a' + rnd.IntN(3))
		}
		return r
	}
	for n := 0; n < 20000; n++ {
		a, b, k := word(), word(), rnd.IntN(5)
		want := full(a, b)
		d, ok := boundedLevenshtein(a, b, k)
		if ok != (want <= k) || ok && d != want {
			t.Fatalf("boundedLevenshtein(%q,%q,%d) = %d,%v; full distance %d", string(a), string(b), k, d, ok, want)
		}
	}
}

// A symlink "a -> ." makes "a/a/.../a/x.md" valid. Canonicalizing every
// segment would list the (large) folder once per segment; the work is
// bounded and the rest of the path is kept as given.
func TestOnDiskNameSymlinkLoopBounded(t *testing.T) {
	v := newTestVault(t)
	for i := range 20000 {
		writeRaw(t, v, fmt.Sprintf("f%05d.txt", i), "")
	}
	writeRaw(t, v, "x.md", "x")
	mustSymlink(t, ".", filepath.Join(v.Root(), "a"))

	// Stay under the kernel's own symlink-hop limit (40 on Linux, 32 on macOS).
	const hops = 25
	arg := strings.Repeat("a/", hops) + "x.md"
	start := time.Now()
	got, err := v.AddressNote(arg)
	took := time.Since(start)
	if err != nil {
		t.Fatalf("AddressNote(%d hops): %v", hops, err)
	}
	if got != arg {
		t.Errorf("AddressNote = %q, want the given spelling %q", got, arg)
	}
	if limit := testvault.Scale(200 * time.Millisecond); took > limit {
		t.Errorf("AddressNote took %v, want under %v", took, limit)
	}

	// The work bound itself: 20,000 names per listing stop at 200,000 names.
	var b onDiskBudget
	v.onDiskNameWith(strings.Repeat("a/", 30)+"x.md", &b)
	if b.dirs > 64 || b.names > 200_000+20_001 {
		t.Errorf("listed %d directories and %d names, want at most 64 and about 200000", b.dirs, b.names)
	}
}

func TestOnDiskNameStillCanonicalizes(t *testing.T) {
	v := newTestVault(t)
	writeRaw(t, v, "Sub/Deep Note.md", "d")
	writeRaw(t, v, "caf\u00E9/Note.md", "n")
	for _, c := range []struct{ in, want string }{
		{"sub/deep note.md", "Sub/Deep Note.md"},
		{"SUB/DEEP NOTE.MD", "Sub/Deep Note.md"},
		{"Sub/Deep Note.md", "Sub/Deep Note.md"},
		{"cafe\u0301/Note.md", "caf\u00E9/Note.md"},
		{"Sub/missing.md", "Sub/missing.md"},
	} {
		if got := v.onDiskName(c.in); got != c.want {
			t.Errorf("onDiskName(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestAddressFragmentStripped(t *testing.T) {
	v := addressVault(t)
	for _, in := range []string{
		"Deep Note#Heading", "deep note#^abc123", "Deep Note#", "sub/Deep Note#Intro",
		"sub/Deep Note.md#Intro", "/sub/Deep Note#H", `sub\Deep Note#H`, "Deep Note#a#b",
	} {
		got, err := v.AddressNote(in)
		if err != nil || got != "sub/Deep Note.md" {
			t.Errorf("AddressNote(%q) = %q, %v; want sub/Deep Note.md", in, got, err)
		}
		if frag := v.IgnoredFragment(in); !strings.HasPrefix(frag, "#") || !strings.HasSuffix(in, frag) {
			t.Errorf("IgnoredFragment(%q) = %q", in, frag)
		}
	}
	for _, in := range []string{"Nope#H", "#Heading", "#", "Dup#H"} {
		_, err := v.AddressNote(in)
		if err == nil {
			t.Errorf("AddressNote(%q): want an error", in)
		}
		if frag := v.IgnoredFragment(in); frag != "" {
			t.Errorf("IgnoredFragment(%q) = %q, want none", in, frag)
		}
	}
	// The not-found text names what the caller sent, fragment included.
	if _, err := v.AddressNote("Nope#H"); err == nil || err.Error() != "note not found: Nope#H" {
		t.Errorf("AddressNote(Nope#H) err = %v", err)
	}
	// A stripped name that is ambiguous stays ambiguous.
	var amb *AmbiguousNoteError
	if _, err := v.AddressNote("Dup#H"); !errors.As(err, &amb) {
		t.Errorf("AddressNote(Dup#H) = %v; want *AmbiguousNoteError", err)
	}
}

func TestAddressFragmentExactWins(t *testing.T) {
	v := addressVault(t)
	writeRaw(t, v, "Hash#1.md", "exact")
	writeRaw(t, v, "Hash.md", "base")
	writeRaw(t, v, "dir/C#.md", "csharp")
	for _, c := range []struct{ in, want string }{
		{"Hash#1", "Hash#1.md"},
		{"Hash#1.md", "Hash#1.md"},
		{"hash#1", "Hash#1.md"},
		{"dir/C#", "dir/C#.md"},
		{"C#", "dir/C#.md"},
		{"Hash#2", "Hash.md"}, // no such exact note: the name before the # wins
	} {
		got, err := v.AddressNote(c.in)
		if err != nil || got != c.want {
			t.Errorf("AddressNote(%q) = %q, %v; want %q", c.in, got, err, c.want)
		}
	}
	for _, in := range []string{"Hash#1", "Hash#1.md", "dir/C#"} {
		if frag := v.IgnoredFragment(in); frag != "" {
			t.Errorf("IgnoredFragment(%q) = %q; the note was found as written", in, frag)
		}
	}
}

// The fragment never widens what is reachable: the name before it goes
// through the same validation as any argument.
func TestAddressFragmentNoBypass(t *testing.T) {
	v := addressVault(t)
	writeRaw(t, v, "x.md", "x")
	for _, in := range []string{".obsidian/x#y", ".git/config#y", "sub/../.git/x#y", ".OBSIDIAN/x#y"} {
		_, err := v.AddressNote(in)
		if violationCode(err) != CodePathProtected {
			t.Errorf("AddressNote(%q) err = %v; want a protected-folder PathViolation", in, err)
		}
		if frag := v.IgnoredFragment(in); frag != "" {
			t.Errorf("IgnoredFragment(%q) = %q", in, frag)
		}
	}
	// A fragment in the middle of a folder name: the part before it is
	// looked up like any name and finds no note.
	for _, in := range []string{"sub/.obsidian#y/z", ".obsidian#y", "sub/../.git#y"} {
		if got, err := v.AddressNote(in); err == nil {
			t.Errorf("AddressNote(%q) = %q; want an error", in, got)
		}
	}
	abs := filepath.Join(v.Root(), "x.md")
	for _, in := range []string{"../x#y", "../../etc/passwd#y", abs + "#y", "/../x#y", "sub/../../x#y"} {
		got, err := v.AddressNote(in)
		if err == nil {
			t.Errorf("AddressNote(%q) = %q; want an error", in, got)
			continue
		}
		if strings.Contains(err.Error(), v.Root()) {
			t.Errorf("AddressNote(%q) leaks the root: %v", in, err)
		}
	}
}

// A write that carries no expected_version does not take the fragment
// fallback: "proj#2024/plan" must not append to proj.md. The refusal names
// the note the part before the "#" addresses.
func TestAddressFragmentUnversionedWriteRefused(t *testing.T) {
	v := newTestVault(t)
	writeRaw(t, v, "proj.md", "# Proj\n\n## Risks\n")
	snap, err := v.ReadNoteVersioned("proj")
	if err != nil {
		t.Fatal(err)
	}
	check := func(name string, err error) {
		t.Helper()
		if err == nil {
			t.Errorf("%s: want a refusal", name)
			return
		}
		if !strings.Contains(err.Error(), `"proj.md"`) || !strings.Contains(err.Error(), "expected_version") {
			t.Errorf("%s err = %q; want it to name proj.md and expected_version", name, err)
		}
		if strings.Contains(err.Error(), v.Root()) {
			t.Errorf("%s leaks the root: %v", name, err)
		}
		if !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s err = %v; want a not-found refusal", name, err)
		}
	}
	for _, arg := range []string{"proj#2024/plan", "proj#Risks", "proj#^blk"} {
		_, err := v.AppendToNote(arg, "x", "")
		check("AppendToNote("+arg+")", err)
		_, err = v.UpdateFrontmatter(arg, map[string]any{"a": 1}, "")
		check("UpdateFrontmatter("+arg+")", err)
		_, err = v.EditSection(arg, "Risks", SectionAppend, "x", "")
		check("EditSection append("+arg+")", err)
		_, err = v.EditSection(arg, "Risks", SectionPrepend, "x", "")
		check("EditSection prepend("+arg+")", err)
		_, err = v.MoveNote(context.Background(), arg, "moved", "", false)
		check("MoveNote("+arg+")", err)
	}
	if got := readRaw(t, v, "proj.md"); got != "# Proj\n\n## Risks\n" {
		t.Errorf("proj.md changed: %q", got)
	}
	if _, err := os.Stat(filepath.Join(v.Root(), "moved.md")); err == nil {
		t.Error("an unversioned move through a fragment moved a note")
	}
	// The same call with the plain name works, and so do versioned writes.
	if _, err := v.AppendToNote("proj", "plain", ""); err != nil {
		t.Errorf("AppendToNote(proj): %v", err)
	}
	snap, _ = v.ReadNoteVersioned("proj")
	if _, err := v.AppendToNote("proj#Risks", "more", snap.Version); err != nil {
		t.Errorf("versioned AppendToNote through a fragment: %v", err)
	}
	snap, _ = v.ReadNoteVersioned("proj")
	if _, err := v.EditSection("proj#Risks", "Risks", SectionReplace, "r", snap.Version); err != nil {
		t.Errorf("EditSection replace through a fragment: %v", err)
	}
	snap, _ = v.ReadNoteVersioned("proj")
	if _, err := v.ReplaceNote("proj#Risks", "new\n", snap.Version); err != nil {
		t.Errorf("ReplaceNote through a fragment: %v", err)
	}
	// replace_note without a version keeps its own refusal.
	if _, err := v.ReplaceNote("proj#Risks", "z", ""); !errors.Is(err, ErrVersionRequired) {
		t.Errorf("ReplaceNote without a version = %v; want ErrVersionRequired", err)
	}
	// A fragment that names nothing keeps the plain not-found text.
	if _, err := v.AppendToNote("Nope#H", "x", ""); err == nil || err.Error() != "note not found: Nope#H" {
		t.Errorf("AppendToNote(Nope#H) err = %v", err)
	}
}

// A refused exact path is not "missing": the fragment never falls back to the
// base note then. "esc#x/a" goes through a symlink out of the vault, so the
// exact path is refused, and "esc" is a note.
func TestAddressFragmentRefusedExactNoFallback(t *testing.T) {
	v := newTestVault(t)
	writeRaw(t, v, "esc.md", "base")
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "a.md"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(v.Root(), "esc#x")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	for _, in := range []string{"esc#x/a", "esc#x/a.md"} {
		if got, err := v.AddressNote(in); err == nil {
			t.Errorf("AddressNote(%q) = %q; want an error, not the note before the #", in, got)
		}
		if frag := v.IgnoredFragment(in); frag != "" {
			t.Errorf("IgnoredFragment(%q) = %q", in, frag)
		}
		if _, err := v.AppendToNote(in, "x", ""); err == nil || strings.Contains(err.Error(), "esc.md") {
			t.Errorf("AppendToNote(%q) err = %v; want a plain refusal", in, err)
		}
	}
}

// onDiskName substitutes an entry only when it is the file the given
// spelling reaches: "\u0130nfo" has the same links.Key as "i\u0307nfo" but is
// not that folder on a file system that tells them apart.
func TestOnDiskNameSubstitutesOnlySameFile(t *testing.T) {
	v := newTestVault(t)
	writeRaw(t, v, "i\u0307nfo/x.md", "x")
	given := "\u0130nfo/x.md"
	got := v.onDiskName(given)
	if got == given {
		return
	}
	a, err1 := os.Lstat(filepath.Join(v.Root(), filepath.FromSlash(given)))
	if errors.Is(err1, fs.ErrNotExist) {
		return // a spelling that is not there (case-sensitive file system) is canonicalized
	}
	b, err2 := os.Lstat(filepath.Join(v.Root(), filepath.FromSlash(got)))
	if err1 != nil || err2 != nil || !os.SameFile(a, b) {
		t.Errorf("onDiskName(%q) = %q, a different entry than the given spelling", given, got)
	}
}

// A given spelling that does not exist is replaced by the unique entry with
// the same key; this holds on a case-sensitive file system (the spelling is
// missing) and on a case-insensitive one (it reaches the same entry).
func TestOnDiskNameCanonicalizesMissingSpelling(t *testing.T) {
	v := newTestVault(t)
	writeRaw(t, v, "Foo Bar/Note One.md", "n")
	if got, want := v.onDiskName("foo bar/NOTE ONE.md"), "Foo Bar/Note One.md"; got != want {
		t.Errorf("onDiskName = %q, want %q", got, want)
	}
	// Two entries sharing a key are never guessed between.
	writeRaw(t, v, "Dup/x.md", "x")
	writeRaw(t, v, "dUP/y.md", "y")
	a, errA := os.Lstat(filepath.Join(v.Root(), "Dup"))
	b, errB := os.Lstat(filepath.Join(v.Root(), "dUP"))
	if errA != nil || errB != nil || os.SameFile(a, b) {
		return // the file system folds both spellings into one folder
	}
	if got := v.onDiskName("DUP/x.md"); got != "DUP/x.md" {
		t.Errorf("onDiskName(DUP/x.md) = %q, want the given spelling", got)
	}
}
