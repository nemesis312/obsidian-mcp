package testvault

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Case is one adversarial input written by Adversarial. Path is relative to
// the vault root and uses "/": the note for a one-note case, the folder for
// a case made of many notes.
type Case struct{ Name, Path, What string }

// Adversarial writes hostile inputs under root, each in its own folder, and
// returns one Case per input. Every file name is unique across cases, so a
// case never changes how another one resolves. root is created if missing.
// The one thing outside root is the target of the symlink case, which lives
// in a separate temporary directory; on a system that refuses symlinks the
// case is left out.
func Adversarial(tb testing.TB, root string) []Case {
	tb.Helper()
	if err := os.MkdirAll(root, 0o755); err != nil {
		tb.Fatal(err)
	}
	var cases []Case
	write := func(rel, content string) {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			tb.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			tb.Fatal(err)
		}
	}
	add := func(name, p, what string) { cases = append(cases, Case{Name: name, Path: p, What: what}) }

	// 5 MB note of distinct tokens.
	{
		var sb strings.Builder
		sb.WriteString("# Distinct tokens\n\n")
		for i := 0; sb.Len() < 5<<20; i++ {
			sb.WriteString("tk")
			sb.WriteString(strconv.FormatInt(int64(i), 36))
			sb.WriteByte(' ')
		}
		write("adv-bigdistinct/bigdistinct.md", sb.String())
		add("big-distinct-note", "adv-bigdistinct/bigdistinct.md", "5 MB note where every token is different")
	}
	// 1 MB token with no separator.
	{
		write("adv-longtoken/longtoken.md", "# Long token\n\n"+strings.Repeat("abcdefghij", 1<<20/10+1)+"\n")
		add("long-token", "adv-longtoken/longtoken.md", "one token of 1 MB with no separator")
	}
	// Combining-mark flood.
	{
		var b bytes.Buffer
		b.WriteString("# Marks\n\nnormal words before. e")
		for i := 0; i < 500_000; i++ {
			b.WriteString("\u0301")
		}
		b.WriteString(" and normal words after.\n")
		write("adv-marks/marks.md", b.String())
		add("combining-marks", "adv-marks/marks.md", "a letter followed by 500,000 combining marks")
	}
	// 100,000 headings.
	{
		var sb strings.Builder
		for i := 0; i < 100_000; i++ {
			sb.WriteString("## h")
			sb.WriteString(strconv.Itoa(i))
			sb.WriteString("\n")
		}
		write("adv-headings/headings.md", sb.String())
		add("many-headings", "adv-headings/headings.md", "note with 100,000 headings")
	}
	// 100,000 distinct links.
	{
		var sb strings.Builder
		for i := 0; i < 100_000; i++ {
			sb.WriteString("[[lx")
			sb.WriteString(strconv.Itoa(i))
			sb.WriteString("]] ")
		}
		write("adv-links/links.md", sb.String())
		add("many-links", "adv-links/links.md", "note with 100,000 distinct wikilinks, none resolvable")
	}
	// A hub with 10,000 backlinks.
	{
		write("adv-hub/hubnote.md", "# Hub\n\nEverything points here.\n")
		for i := 0; i < 10_000; i++ {
			write(fmt.Sprintf("adv-hub/spoke%05d.md", i), fmt.Sprintf("# Spoke %d\n\nSee [[hubnote]].\n", i))
		}
		add("hub", "adv-hub", "10,000 notes that link one hub (hubnote.md)")
	}
	// A chain of 2,000 notes.
	{
		const n = 2000
		for i := 0; i < n; i++ {
			body := fmt.Sprintf("# Chain %d\n\n", i)
			if i+1 < n {
				body += fmt.Sprintf("Next: [[chain%04d]]\n", i+1)
			}
			write(fmt.Sprintf("adv-chain/chain%04d.md", i), body)
		}
		add("chain", "adv-chain", "2,000 notes, each linking the next (chain0000 to chain1999)")
	}
	// A clique of 300 notes.
	{
		const n = 300
		for i := 0; i < n; i++ {
			var sb strings.Builder
			fmt.Fprintf(&sb, "# Clique %d\n\n", i)
			for j := 0; j < n; j++ {
				if j != i {
					fmt.Fprintf(&sb, "[[clique%03d]] ", j)
				}
			}
			write(fmt.Sprintf("adv-clique/clique%03d.md", i), sb.String())
		}
		add("clique", "adv-clique", "300 notes that each link the other 299")
	}
	// 100,000 plain lines with no blank line: one paragraph. The setext
	// heading scan looks back over such a run.
	{
		var sb strings.Builder
		for i := 0; i < 100_000; i++ {
			sb.WriteString("line ")
			sb.WriteString(strconv.Itoa(i))
			sb.WriteByte('\n')
		}
		write("adv-paragraph/paragraph.md", sb.String())
		add("long-paragraph", "adv-paragraph/paragraph.md", "100,000 short plain lines with no blank line (about 1 MB)")
	}
	// Heading levels that jump between deep and shallow.
	{
		var sb strings.Builder
		levels := [...]int{1, 6, 2, 5, 1, 6, 3, 4}
		for i := 0; i < 100_000; i++ {
			sb.WriteString(strings.Repeat("#", levels[i%len(levels)]))
			sb.WriteString(" a")
			sb.WriteString(strconv.Itoa(i))
			sb.WriteByte('\n')
		}
		write("adv-altheadings/altheadings.md", sb.String())
		add("alternating-headings", "adv-altheadings/altheadings.md", "100,000 headings whose levels alternate between deep and shallow")
	}
	// Self-link and a two-note cycle.
	write("adv-self/selfie.md", "# Self\n\nI link [[selfie]] and [[selfie#Self]].\n")
	add("self-link", "adv-self/selfie.md", "a note that links itself")
	write("adv-cycle/cyclea.md", "# A\n\n[[cycleb]]\n")
	write("adv-cycle/cycleb.md", "# B\n\n[[cyclea]]\n")
	add("cycle", "adv-cycle", "two notes that link each other (cyclea, cycleb)")
	// A note of 50,000 tags.
	{
		var sb strings.Builder
		sb.WriteString("# Tags\n\n")
		for i := 0; i < 50_000; i++ {
			sb.WriteString("#tg")
			sb.WriteString(strconv.Itoa(i))
			sb.WriteByte(' ')
		}
		write("adv-tags/tagflood.md", sb.String())
		add("many-tags", "adv-tags/tagflood.md", "note with 50,000 distinct inline tags")
	}
	// Frontmatter tag floods: one under the 256 KiB frontmatter cap, one
	// over it.
	{
		for _, c := range []struct {
			name, file string
			n          int
			what       string
		}{
			{"frontmatter-tags", "adv-fmtags/fmtags.md", 15_000, "frontmatter with 15,000 distinct tags (about 180 KB, under the 256 KiB cap)"},
			{"frontmatter-tags-over-cap", "adv-fmtags-big/fmtagsbig.md", 60_000, "frontmatter with 60,000 distinct tags (over 256 KiB)"},
		} {
			var sb strings.Builder
			sb.WriteString("---\ntags:\n")
			for i := 0; i < c.n; i++ {
				sb.WriteString("  - ft")
				sb.WriteString(strconv.Itoa(i))
				sb.WriteByte('\n')
			}
			sb.WriteString("---\n\n# Frontmatter tags\n")
			write(c.file, sb.String())
			add(c.name, c.file, c.what)
		}
	}
	// NFD file names. The links use the NFC spelling.
	{
		write("adv-nfd/Cafe\u0301.md", "# Caf\u00e9\n\nNamed in NFD. Links [[Caf\u00e9]] and [[A\u00f1o]].\n")
		write("adv-nfd/An\u0303o.md", "# A\u00f1o\n\nNamed in NFD. Links [[Caf\u00e9]].\n")
		add("nfd-names", "adv-nfd", "notes whose file names are in NFD (Cafe+U+0301, An+U+0303o) linked in NFC")
	}
	// A symlink to a file outside the vault.
	{
		outside := filepath.Join(tb.TempDir(), "outside.md")
		if err := os.WriteFile(outside, []byte("# Outside\n\noutside secret marker\n"), 0o644); err != nil {
			tb.Fatal(err)
		}
		dir := filepath.Join(root, "adv-symlink")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			tb.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(dir, "escape.md")); err != nil {
			tb.Logf("testvault: symlink case skipped: %v", err)
		} else {
			add("symlink-outside", "adv-symlink/escape.md", "a note that is a symlink to a file outside the vault")
		}
	}
	return cases
}
