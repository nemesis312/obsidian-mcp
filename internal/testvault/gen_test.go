package testvault_test

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nemesis312/obsidian-mcp/internal/testvault"
)

// treeHash hashes every path and content under root, in walk order.
func treeHash(t *testing.T, root string) string {
	t.Helper()
	h := sha256.New()
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		h.Write([]byte(filepath.ToSlash(rel) + "\x00"))
		if d.IsDir() {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		h.Write(data)
		h.Write([]byte{0})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func TestGenerateDeterministic(t *testing.T) {
	o := testvault.Options{Notes: 300, Folders: 7, Seed: 42, Linked: true}
	a, b := t.TempDir(), t.TempDir()
	sa := testvault.Generate(t, a, o)
	sb := testvault.Generate(t, b, o)
	if ha, hb := treeHash(t, a), treeHash(t, b); ha != hb {
		t.Fatalf("same options gave different trees: %s vs %s", ha, hb)
	}
	if sa.Notes != sb.Notes || sa.Links != sb.Links || sa.Ghosts != sb.Ghosts || sa.Bytes != sb.Bytes {
		t.Fatalf("stats differ: %+v vs %+v", sa, sb)
	}

	o.Seed = 43
	c := t.TempDir()
	testvault.Generate(t, c, o)
	if treeHash(t, a) == treeHash(t, c) {
		t.Fatal("a different seed produced the same tree")
	}
}

func TestGenerateUnlinked(t *testing.T) {
	root := t.TempDir()
	st := testvault.Generate(t, root, testvault.Options{Notes: 100, Folders: 5, Seed: 1})
	if st.Notes != 100 || st.Links != 0 || st.Ghosts != 0 || len(st.Hubs) != 0 {
		t.Fatalf("stats = %+v, want 100 notes and no links", st)
	}
	n := 0
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		n++
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		s := string(data)
		if strings.Contains(s, "[[") || strings.HasPrefix(s, "---") {
			t.Errorf("%s has a link or frontmatter", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if n != 100 {
		t.Fatalf("files = %d, want 100 (no attachments when unlinked)", n)
	}
}

func TestGenerateShape(t *testing.T) {
	if testing.Short() {
		t.Skip("generates 10,000 notes")
	}
	root := t.TempDir()
	st := testvault.Generate(t, root, testvault.Options{Notes: 10000, Folders: 100, Seed: 7, Linked: true})
	if st.Notes != 10000 {
		t.Fatalf("Notes = %d", st.Notes)
	}
	if len(st.Hubs) == 0 {
		t.Fatal("no hub with 500 or more backlinks")
	}
	t.Logf("notes=%d links=%d ghosts=%d bytes=%d hubs=%d", st.Notes, st.Links, st.Ghosts, st.Bytes, len(st.Hubs))
	for _, h := range st.Hubs {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(h))); err != nil {
			t.Errorf("hub %s: %v", h, err)
		}
	}
	if st.Ghosts == 0 || st.Ghosts > 300 || st.Links < 30000 {
		t.Errorf("Links = %d, Ghosts = %d", st.Links, st.Ghosts)
	}

	var fm, rel, accents int
	var bytes int64
	projects := map[string]bool{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".md") {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		bytes += int64(len(data))
		s := string(data)
		if strings.HasPrefix(s, "---\n") {
			fm++
			end := strings.Index(s[4:], "\n---\n")
			head := s[4 : 4+end]
			for _, line := range strings.Split(head, "\n") {
				if v, ok := strings.CutPrefix(line, "project: "); ok {
					projects[v] = true
				}
			}
			if strings.Contains(head, "\nrelations:\n") {
				rel++
			}
		}
		if strings.Contains(s, "apagón") || strings.Contains(s, "decisión") || strings.Contains(s, "año") {
			accents++
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if bytes != st.Bytes {
		t.Errorf("Stats.Bytes = %d, files hold %d", st.Bytes, bytes)
	}
	if pct := float64(fm) / 100; pct < 10 || pct > 14 {
		t.Errorf("frontmatter in %.1f%% of notes, want about 12%%", pct)
	}
	if pct := float64(rel) / 100; pct < 2 || pct > 4 {
		t.Errorf("relations in %.1f%% of notes, want about 3%%", pct)
	}
	if len(projects) < 20 {
		t.Errorf("distinct projects = %d, want at least 20", len(projects))
	}
	if accents < 1000 {
		t.Errorf("only %d notes hold apagón, decisión or año", accents)
	}
	if avg := bytes / 10000; avg < 500 || avg > 3000 {
		t.Errorf("average note size %d bytes, want between 0.5 and 3 KB", avg)
	}
}

func TestAdversarialWrites(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "vault")
	cases := testvault.Adversarial(t, root)
	if len(cases) < 11 {
		t.Fatalf("cases = %d, want at least 11", len(cases))
	}
	names := map[string]bool{}
	for _, c := range cases {
		if names[c.Name] || c.Name == "" || c.What == "" {
			t.Errorf("bad or duplicate case %+v", c)
		}
		names[c.Name] = true
		if filepath.IsAbs(c.Path) || strings.Contains(c.Path, `\`) || strings.Contains(c.Path, "..") {
			t.Errorf("case %s: path %q must be relative and slash-separated", c.Name, c.Path)
		}
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(c.Path))); err != nil {
			t.Errorf("case %s: %v", c.Name, err)
		}
	}

	for _, c := range cases {
		if c.Name != "big-distinct-note" {
			continue
		}
		fi, err := os.Stat(filepath.Join(root, filepath.FromSlash(c.Path)))
		if err != nil {
			t.Fatal(err)
		}
		if fi.Size() < 5<<20 {
			t.Errorf("big note is %d bytes, want at least 5 MB", fi.Size())
		}
	}

	// Nothing may be written beside root, and every file under it is a
	// regular file or a symlink created on purpose.
	entries, err := os.ReadDir(base)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "vault" {
		t.Errorf("entries next to root = %v, want only vault", entries)
	}
	links := 0
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			links++
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if links > 1 {
		t.Errorf("symlinks = %d, want at most the one outside-link case", links)
	}
	if links == 1 && !names["symlink-outside"] {
		t.Error("a symlink exists but its case was not reported")
	}
}
