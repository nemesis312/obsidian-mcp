package markdown_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
	"github.com/nemesis312/obsidian-mcp/v2/internal/testvault"
)

// Review findings for the surgical frontmatter edit, one test each.

// A block scalar with clip chomping at the end of the frontmatter decodes the
// same before and after an edit of its neighbour.
func TestBlockScalarLastKey(t *testing.T) {
	for _, ind := range []string{"|", ">", "|+", "|-", ">-"} {
		t.Run(ind, func(t *testing.T) {
			in := "---\ndesc: " + ind + "\n  a\n  b\n---\nbody\n"
			got, err := markdown.UpdateFrontmatter(in, map[string]any{"tags": "x"})
			if err != nil {
				t.Fatalf("append after the block scalar: %v", err)
			}
			if want := "---\ndesc: " + ind + "\n  a\n  b\ntags: x\n---\nbody\n"; got != want {
				t.Errorf("got %q\nwant %q", got, want)
			}
			in = "---\ndesc: " + ind + "\n  a\n  b\nz: 1\n---\nbody\n"
			got, err = markdown.UpdateFrontmatter(in, map[string]any{"z": nil})
			if err != nil {
				t.Fatalf("delete after the block scalar: %v", err)
			}
			if want := "---\ndesc: " + ind + "\n  a\n  b\n---\nbody\n"; got != want {
				t.Errorf("got %q\nwant %q", got, want)
			}
			// Editing the block scalar itself, last in the frontmatter.
			got, err = markdown.UpdateFrontmatter("---\nz: 1\ndesc: "+ind+"\n  a\n  b\n---\n", map[string]any{"z": 2})
			if err != nil || got != "---\nz: 2\ndesc: "+ind+"\n  a\n  b\n---\n" {
				t.Errorf("edit before the block scalar: %q, %v", got, err)
			}
		})
	}
}

// The reader and the editor decode a block scalar at the end of the
// frontmatter alike: the line break before the closing --- belongs to it.
func TestParseKeepsFinalNewlineOfLastBlockScalar(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"literal clip", "---\ndesc: |\n  a\n  b\n---\n", "a\nb\n"},
		{"folded clip", "---\ndesc: >\n  a\n  b\n---\n", "a b\n"},
		{"literal keep", "---\ndesc: |+\n  a\n  b\n---\n", "a\nb\n"},
		{"literal strip", "---\ndesc: |-\n  a\n  b\n---\n", "a\nb"},
		{"crlf", "---\r\ndesc: |\r\n  a\r\n  b\r\n---\r\n", "a\nb\n"},
		{"bom", "\uFEFF---\ndesc: |\n  a\n---\n", "a\n"},
		{"not last", "---\ndesc: |\n  a\n  b\nz: 1\n---\n", "a\nb\n"},
		{"plain scalar", "---\ndesc: v\n---\n", "v"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fm, _, err := markdown.ParseFrontmatter(c.in)
			if err != nil {
				t.Fatal(err)
			}
			if fm.Data["desc"] != c.want {
				t.Errorf("desc = %q, want %q", fm.Data["desc"], c.want)
			}
			// Editing a neighbour never changes what the reader sees.
			out, err := markdown.UpdateFrontmatter(c.in, map[string]any{"zz": 1})
			if err != nil {
				t.Fatal(err)
			}
			after, _, err := markdown.ParseFrontmatter(out)
			if err != nil || after.Data["desc"] != fm.Data["desc"] {
				t.Errorf("after an edit desc = %q, %v", after.Data["desc"], err)
			}
		})
	}
}

func TestDocumentEndRefused(t *testing.T) {
	cases := map[string]string{
		"document end":         "---\na: 1\n...\nb: 2\n---\nx\n",
		"document end comment": "---\na: 1\n... # end\nb: 2\n---\nx\n",
		"document end only":    "---\na: 1\n...\n---\nx\n",
		"second document":      "---\na: 1\n--- {b: 2}\n---\nx\n",
		"crlf document end":    "---\r\na: 1\r\n...\r\nb: 2\r\n---\r\nx\r\n",
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			for _, up := range []map[string]any{{"a": 3}, {"n": 1}, {"a": nil}} {
				got, err := markdown.UpdateFrontmatter(in, up)
				if err == nil {
					t.Fatalf("%v: want a refusal, got %q", up, got)
				}
				if !strings.Contains(err.Error(), "more than one YAML document") || !strings.Contains(err.Error(), "nothing was written") {
					t.Errorf("err = %v", err)
				}
				var r *markdown.EditRefusedError
				if !errors.As(err, &r) {
					t.Errorf("%T is not an *EditRefusedError", err)
				}
			}
		})
	}
	// A "..." inside a block scalar is text.
	in := "---\na: |\n  ...\n  x\nb: 1\n---\n"
	if got, err := markdown.UpdateFrontmatter(in, map[string]any{"b": 2}); err != nil || got != "---\na: |\n  ...\n  x\nb: 2\n---\n" {
		t.Errorf("indented ...: %q, %v", got, err)
	}
}

func TestExplicitAndSplitKeysRefused(t *testing.T) {
	cases := []struct {
		name, in string
		up       map[string]any
	}{
		{"? on the key line", "---\n? b\n: 2\nc: 3\n---\n", map[string]any{"c": 4}},
		{"? on its own line, touch the key before", "---\na: 1\n?\n  b\n: 2\nc: 3\n---\nx\n", map[string]any{"a": 9}},
		{"? on its own line, delete the key before", "---\na: 1\n?\n  b\n: 2\nc: 3\n---\nx\n", map[string]any{"a": nil}},
		{"? on its own line, touch the key after", "---\na: 1\n?\n  b\n: 2\nc: 3\n---\nx\n", map[string]any{"c": 9}},
		{"anchor on its own line", "---\n&x\nb: 2\nc: 3\n---\nx\n", map[string]any{"c": 9}},
		{"tag on its own line", "---\n!!map\nb: 2\nc: 3\n---\nx\n", map[string]any{"c": 9}},
		{"append beside an explicit key", "---\n? b\n: 2\n---\n", map[string]any{"z": 1}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := markdown.UpdateFrontmatter(c.in, c.up)
			if err == nil {
				t.Fatalf("want a refusal, got %q", got)
			}
			msg := err.Error()
			if !strings.Contains(msg, "explicit key") && !strings.Contains(msg, "an explicit key, an anchor or a tag") || !strings.Contains(msg, "nothing was written") {
				t.Errorf("err = %v", err)
			}
		})
	}
	// A no-op does not need the spans.
	in := "---\na: 1\n?\n  b\n: 2\n---\n"
	if got, err := markdown.UpdateFrontmatter(in, map[string]any{"a": 1}); err != nil || got != in {
		t.Errorf("no-op: %q, %v", got, err)
	}
	// Text that only looks like one is not refused.
	in = "---\na: |\n  ?\n  !tag\nb: 1\n---\n"
	if got, err := markdown.UpdateFrontmatter(in, map[string]any{"b": 2}); err != nil || got != "---\na: |\n  ?\n  !tag\nb: 2\n---\n" {
		t.Errorf("block scalar text: %q, %v", got, err)
	}
}

// NEL, LS, PS and a lone CR count as line breaks for yaml.v3, so its line
// numbers and ours must agree, and the tool must never write one raw.
func TestLineBreakCharacters(t *testing.T) {
	for _, ch := range []string{"\u0085", "\u2028", "\u2029", "\r"} {
		t.Run(fmt.Sprintf("%U", []rune(ch)[0]), func(t *testing.T) {
			// A note that already has it, in a double-quoted value.
			in := "---\na: \"x" + ch + "y\"\nb: 2\n# keep\nc: 3\nd: 4\n---\nbody\n"
			got, err := markdown.UpdateFrontmatter(in, map[string]any{"b": 9, "d": nil})
			if err != nil {
				t.Fatal(err)
			}
			if want := "---\na: \"x" + ch + "y\"\nb: 9\n# keep\nc: 3\n---\nbody\n"; got != want {
				t.Errorf("got %q\nwant %q", got, want)
			}
			// The tool itself: write it, add a key, edit that key.
			note := "---\nb: 1\n---\nbody\n"
			value := "x" + ch + " y"
			note, err = markdown.UpdateFrontmatter(note, map[string]any{"a": value})
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(strings.TrimPrefix(note, "---\n"), ch) {
				t.Errorf("a raw %q was written: %q", ch, note)
			}
			note, err = markdown.UpdateFrontmatter(note, map[string]any{"c": "new"})
			if err != nil {
				t.Fatalf("add c: %v", err)
			}
			note, err = markdown.UpdateFrontmatter(note, map[string]any{"c": "newer", "b": nil})
			if err != nil {
				t.Fatalf("edit c: %v", err)
			}
			fm, _, err := markdown.ParseFrontmatter(note)
			if err != nil {
				t.Fatal(err)
			}
			if fm.Data["a"] != value || fm.Data["c"] != "newer" || len(fm.Data) != 2 {
				t.Errorf("read back %#v from %q", fm.Data, note)
			}
			// A key with the character is escaped too.
			out, err := markdown.UpdateFrontmatter("---\nb: 1\n---\n", map[string]any{"k" + ch + "k": 1})
			if err != nil || strings.Contains(strings.TrimPrefix(out, "---\n"), ch) {
				t.Errorf("key: %q, %v", out, err)
			}
		})
	}
	// YAML writes a key with a line feed as an explicit "? " key, which could
	// not be edited later: it is refused, with or without a frontmatter.
	for _, in := range []string{"---\nb: 1\n---\n", "body\n"} {
		out, err := markdown.UpdateFrontmatter(in, map[string]any{"a\nb": 1})
		if err == nil || !strings.Contains(err.Error(), "line break") || !strings.Contains(err.Error(), "nothing was written") {
			t.Errorf("key with a line feed in %q: %q, %v", in, out, err)
		}
	}
}

// An indented comment inside the lines of a changed key goes with its value.
// This is documented (update_frontmatter and the plan), not a bug.
func TestIndentedCommentGoesWithTheKey(t *testing.T) {
	in := "---\na: 1\n  # about a\n# about b\nb: 2\n---\n"
	got, err := markdown.UpdateFrontmatter(in, map[string]any{"a": 9})
	if err != nil {
		t.Fatal(err)
	}
	if want := "---\na: 9\n# about b\nb: 2\n---\n"; got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

func TestNoOpOnAliasKey(t *testing.T) {
	cases := []struct {
		in string
		up map[string]any
	}{
		{"---\na: &x 1\nb: *x\n---\n", map[string]any{"b": 1}},
		{"---\na: &x [p, q]\nb: *x\n---\n", map[string]any{"b": []any{"p", "q"}}},
		{"---\na: &x {k: v}\nb: *x\n---\n", map[string]any{"b": map[string]any{"k": "v"}}},
		{"---\na: &x 1\nb: *x\n---\n", map[string]any{"b": 1, "a": 1}},
	}
	for _, c := range cases {
		got, err := markdown.UpdateFrontmatter(c.in, c.up)
		if err != nil || got != c.in {
			t.Errorf("%q %v: got %q, %v", c.in, c.up, got, err)
		}
	}
	// A real change to an alias key is still refused.
	if _, err := markdown.UpdateFrontmatter("---\na: &x 1\nb: *x\n---\n", map[string]any{"b": 2}); err == nil {
		t.Error("changing an alias key must be refused")
	}
}

func TestRefusalMessagesHaveTheirOwnCause(t *testing.T) {
	cases := []struct {
		name, in string
		up       map[string]any
		want     string
	}{
		{"flow", "---\n{a: 1}\n---\n", map[string]any{"a": 2}, "not a block mapping"},
		{"multi-document", "---\na: 1\n...\nb: 1\n---\n", map[string]any{"a": 2}, "more than one YAML document"},
		{"explicit key", "---\n? a\n: 1\nb: 1\n---\n", map[string]any{"b": 2}, "explicit key"},
		{"--- line", "---\na: 1\n---\n", map[string]any{"a": "x\n---\ny"}, "line that is just ---"},
		{"--- line, new key", "---\na: 1\n---\n", map[string]any{"n": "x\n---\ny"}, "line that is just ---"},
		{"--- line, no frontmatter", "body\n", map[string]any{"n": "x\n---\ny"}, "line that is just ---"},
		{"alias key", "---\na: &x 1\nb: *x\n---\n", map[string]any{"b": 2}, "is an alias"},
		{"aliased elsewhere", "---\na: &x 1\nb: *x\n---\n", map[string]any{"a": 2}, "refer to by alias"},
		{"merge key", "---\nbase: &b {x: 1}\n<<: *b\n---\n", map[string]any{"x": nil}, "merge key"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := markdown.UpdateFrontmatter(c.in, c.up)
			if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "nothing was written") {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
			if strings.Contains(err.Error(), "replace_note") {
				t.Errorf("the markdown package does not know the tools: %v", err)
			}
		})
	}
}

// A refusal quotes a key at most 40 runes long, not the 250 KiB it may be.
func TestRefusalCutsLongKeys(t *testing.T) {
	long := strings.Repeat("k", 200_000) // only an explicit or a caller's key can be this long (an implicit key is at most 1024 characters)
	mid := strings.Repeat("m", 1000)
	cases := []struct {
		name, in string
		up       map[string]any
	}{
		{"merge key", "---\nbase: &b\n  ? " + long + "\n  : 1\n<<: *b\n---\n", map[string]any{long: nil}},
		{"alias key", "---\na: &x 1\n" + mid + ": *x\n---\n", map[string]any{mid: 2}},
		{"aliased elsewhere", "---\n" + mid + ": &x 1\nb: *x\n---\n", map[string]any{mid: 2}},
		{"--- line", "---\na: 1\n---\n", map[string]any{long: "x\n---\ny"}},
		{"explicit key", "---\n? " + long + "\n: 1\nb: 1\n---\n", map[string]any{"b": 2}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := markdown.UpdateFrontmatter(c.in, c.up)
			if err == nil {
				t.Fatal("want a refusal")
			}
			if len(err.Error()) > 600 {
				t.Errorf("the error is %d bytes long", len(err.Error()))
			}
		})
	}
}

// aliasedElsewhere used to walk the whole document once per touched key.
func TestEditCostWhenEveryKeyIsTouched(t *testing.T) {
	gate := testvault.Scale(200 * time.Millisecond)
	build := func(keys int, value func(i int) string) (string, map[string]any) {
		var b strings.Builder
		b.WriteString("---\n")
		up := map[string]any{}
		for i := 0; i < keys; i++ {
			fmt.Fprintf(&b, "k%d:%s\n", i, value(i))
			up[fmt.Sprintf("k%d", i)] = fmt.Sprintf("new%d", i)
		}
		b.WriteString("---\nbody\n")
		return b.String(), up
	}
	cases := []struct {
		name string
		in   string
		up   map[string]any
	}{}
	in, up := build(3900, func(i int) string { return " v" })
	cases = append(cases, struct {
		name string
		in   string
		up   map[string]any
	}{"3,900 flat keys, all touched", in, up})
	in, up = build(3000, func(i int) string { return "\n" + strings.Repeat("- a\n", 11) + "- z" })
	cases = append(cases, struct {
		name string
		in   string
		up   map[string]any
	}{"3,000 list keys, all touched", in, up})
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			start := time.Now()
			out, err := markdown.UpdateFrontmatter(c.in, c.up)
			took := time.Since(start)
			if err != nil {
				t.Fatal(err)
			}
			if took > gate {
				t.Errorf("took %v, limit %v", took, gate)
			}
			fm, _, err := markdown.ParseFrontmatter(out)
			if err != nil || len(fm.Data) != len(c.up) || fm.Data["k7"] != "new7" || !strings.HasSuffix(out, "---\nbody\n") {
				t.Errorf("result is wrong: %v", err)
			}
		})
	}
}

// Golden cases: the exact output, for the shapes the review found.
func TestSurgicalGoldenCases(t *testing.T) {
	const bom = "\uFEFF"
	cases := []struct {
		name, in string
		up       map[string]any
		want     string
	}{
		{"crlf, block scalar last, append", "---\r\ndesc: |\r\n  a\r\n  b\r\n---\r\nx\r\n", map[string]any{"t": "val"},
			"---\r\ndesc: |\r\n  a\r\n  b\r\nt: val\r\n---\r\nx\r\n"},
		{"crlf, delete after block scalar", "---\r\ndesc: >\r\n  a\r\nz: 1\r\n---\r\n", map[string]any{"z": nil},
			"---\r\ndesc: >\r\n  a\r\n---\r\n"},
		{"bom, block scalar last, append", bom + "---\ndesc: |+\n  a\n---\n", map[string]any{"t": 1},
			bom + "---\ndesc: |+\n  a\nt: 1\n---\n"},
		{"bom, crlf, comment kept", bom + "---\r\n# c\r\na: 1\r\nb: 2\r\n---\r\n", map[string]any{"b": 3},
			bom + "---\r\n# c\r\na: 1\r\nb: 3\r\n---\r\n"},
		{"anchor and alias untouched", "---\nbase: &b\n  x: 1\nuse: *b\nnum: 1\n---\n", map[string]any{"num": 2},
			"---\nbase: &b\n  x: 1\nuse: *b\nnum: 2\n---\n"},
		{"anchor on the key line", "---\n&k a: 1\nb: 2\n---\n", map[string]any{"b": 3},
			"---\n&k a: 1\nb: 3\n---\n"},
		{"u+2028 in a quoted value", "---\na: \"x\u2028y\"\nb: 2\nc: 3\n---\n", map[string]any{"b": 9},
			"---\na: \"x\u2028y\"\nb: 9\nc: 3\n---\n"},
		{"u+0085 in a quoted value, delete the key after", "---\na: \"x\u0085y\"\nb: 2\nc: 3\n---\n", map[string]any{"b": nil},
			"---\na: \"x\u0085y\"\nc: 3\n---\n"},
		{"block scalar last, replace it", "---\na: 1\ndesc: |\n  a\n---\n", map[string]any{"desc": "new"},
			"---\na: 1\ndesc: new\n---\n"},
		{"empty value last, append", "---\na:\n---\n", map[string]any{"b": 1},
			"---\na:\nb: 1\n---\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := markdown.UpdateFrontmatter(c.in, c.up)
			if err != nil {
				t.Fatal(err)
			}
			if got != c.want {
				t.Errorf("got %q\nwant %q", got, c.want)
			}
			if again, err := markdown.UpdateFrontmatter(got, c.up); err != nil || again != got {
				t.Errorf("not idempotent: %q, %v", again, err)
			}
		})
	}
}
