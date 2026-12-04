package markdown_test

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
	"github.com/nemesis312/obsidian-mcp/v2/internal/testvault"
)

func readGolden(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "frontmatter", dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func goldenUpdates(t *testing.T, dir string) map[string]any {
	t.Helper()
	var u map[string]any
	if err := json.Unmarshal([]byte(readGolden(t, dir, "updates.json")), &u); err != nil {
		t.Fatal(err)
	}
	return u
}

func TestUntouchedKeysKeepBytes(t *testing.T) {
	for _, dir := range []string{"scalar", "list-and-trailing"} {
		t.Run(dir, func(t *testing.T) {
			in := readGolden(t, dir, "input.md")
			want := readGolden(t, dir, "expected.md")
			got, err := markdown.UpdateFrontmatter(in, goldenUpdates(t, dir))
			if err != nil {
				t.Fatal(err)
			}
			if got != want {
				t.Errorf("got:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}

func TestNoOpIsByteIdentical(t *testing.T) {
	in := readGolden(t, "scalar", "input.md")
	withDate := "---\ndate: 2024-01-02\nn: 3.0\nlist:\n  - a\n  - b\nmap:\n  k: v\n---\nbody\n"
	cases := []struct {
		name    string
		content string
		updates map[string]any
	}{
		{"scalar same", in, map[string]any{"alpha": "plain text"}},
		{"quoted same", in, map[string]any{"title": "Double", "zeta": "single"}},
		{"list same", in, map[string]any{"tags": []any{"a", "b"}}},
		{"flow list same", in, map[string]any{"flow": []string{"x", "y"}}},
		{"nested map same", in, map[string]any{"nested": map[string]any{"k": "v", "n": 2}}},
		{"null for absent key", in, map[string]any{"missing": nil}},
		{"empty updates", in, map[string]any{}},
		{"nil updates", in, nil},
		{"3 against 3.0", withDate, map[string]any{"n": float64(3)}},
		{"date as text", withDate, map[string]any{"date": "2024-01-02"}},
		{"no frontmatter, empty", "just text\n", map[string]any{}},
		{"no frontmatter, null", "just text\n", map[string]any{"a": nil}},
		{"BOM", "\uFEFF" + in, map[string]any{"alpha": "plain text"}},
		{"CRLF", strings.ReplaceAll(in, "\n", "\r\n"), map[string]any{"alpha": "plain text"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := markdown.UpdateFrontmatter(c.content, c.updates)
			if err != nil {
				t.Fatal(err)
			}
			if got != c.content {
				t.Errorf("a no-op changed the content:\n%q\n%q", got, c.content)
			}
		})
	}
}

func TestCRLFAndBOM(t *testing.T) {
	in := "\uFEFF---\r\n# c\r\na: 1\r\nb: two\r\n---\r\nbody\r\n"
	got, err := markdown.UpdateFrontmatter(in, map[string]any{"b": []string{"x", "z"}, "c": "new"})
	if err != nil {
		t.Fatal(err)
	}
	want := "\uFEFF---\r\n# c\r\na: 1\r\nb:\r\n  - x\r\n  - z\r\nc: new\r\n---\r\nbody\r\n"
	if got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
	if strings.Count(got, "\uFEFF") != 1 || !strings.HasPrefix(got, "\uFEFF---") {
		t.Errorf("BOM must stay first, once: %q", got)
	}
	if strings.Contains(strings.ReplaceAll(got, "\r\n", ""), "\n") {
		t.Errorf("a bare LF in a CRLF note: %q", got)
	}
	// No frontmatter yet, with a BOM.
	got, err = markdown.UpdateFrontmatter("\uFEFFbody\n", map[string]any{"a": 1})
	if err != nil {
		t.Fatal(err)
	}
	if got != "\uFEFF---\na: 1\n---\nbody\n" {
		t.Errorf("got %q", got)
	}
}

func TestAddAndDeleteKeys(t *testing.T) {
	in := "---\nb: 1\nc:\n  - x\n  - y\nd: 2\n---\nbody\n"
	cases := []struct {
		name    string
		updates map[string]any
		want    string
	}{
		{"new keys in name order", map[string]any{"z": 1, "m": 2}, "---\nb: 1\nc:\n  - x\n  - y\nd: 2\nm: 2\nz: 1\n---\nbody\n"},
		{"delete first", map[string]any{"b": nil}, "---\nc:\n  - x\n  - y\nd: 2\n---\nbody\n"},
		{"delete middle list", map[string]any{"c": nil}, "---\nb: 1\nd: 2\n---\nbody\n"},
		{"delete last", map[string]any{"d": nil}, "---\nb: 1\nc:\n  - x\n  - y\n---\nbody\n"},
		{"delete every key", map[string]any{"b": nil, "c": nil, "d": nil}, "---\n---\nbody\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := markdown.UpdateFrontmatter(in, c.updates)
			if err != nil {
				t.Fatal(err)
			}
			if got != c.want {
				t.Errorf("got %q\nwant %q", got, c.want)
			}
		})
	}
	// An empty block gets keys; a note without frontmatter gets a block.
	got, err := markdown.UpdateFrontmatter("---\n---\nbody\n", map[string]any{"a": 1})
	if err != nil || got != "---\na: 1\n---\nbody\n" {
		t.Errorf("empty block: %q, %v", got, err)
	}
	got, err = markdown.UpdateFrontmatter("body\n", map[string]any{"b": 2, "a": 1, "gone": nil})
	if err != nil || got != "---\na: 1\nb: 2\n---\nbody\n" {
		t.Errorf("no frontmatter: %q, %v", got, err)
	}
}

func TestReplaceValueShapes(t *testing.T) {
	in := "---\na: 1\nb: [x]\nc:\n  k: v\n---\n"
	got, err := markdown.UpdateFrontmatter(in, map[string]any{"a": []string{"p", "q"}, "b": "now text", "c": "plain"})
	if err != nil {
		t.Fatal(err)
	}
	if want := "---\na:\n  - p\n  - q\nb: now text\nc: plain\n---\n"; got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
	tricky := []string{"123", "2024-01-02", "true", "null", "[[x]]", "a: b", "- x", "# not a comment", "yes", "0x1F", "multi\nline"}
	for _, s := range tricky {
		out, err := markdown.UpdateFrontmatter(in, map[string]any{"a": s})
		if err != nil {
			t.Fatalf("%q: %v", s, err)
		}
		fm, _, err := markdown.ParseFrontmatter(out)
		if err != nil {
			t.Fatalf("%q: %v", s, err)
		}
		if fm.Data["a"] != s {
			t.Errorf("%q read back as %#v", s, fm.Data["a"])
		}
	}
}

func TestRefusedShapes(t *testing.T) {
	cases := []struct {
		name, content string
		updates       map[string]any
		mention       string
	}{
		{"flow root", "---\n{a: 1}\n---\nbody\n", map[string]any{"a": 2}, "not a block mapping"},
		{"flow root, no change", "---\n{a: 1}\n---\nbody\n", map[string]any{"a": 1}, "not a block mapping"},
		{"list root", "---\n- a\n- b\n---\nbody\n", map[string]any{"a": 2}, "not a block mapping"},
		{"anchored and aliased", "---\nbase: &b\n  x: 1\nother: *b\n---\n", map[string]any{"base": "z"}, `"base"`},
		{"alias key", "---\nbase: &b\n  x: 1\nother: *b\n---\n", map[string]any{"other": "z"}, `"other"`},
		{"delete anchored", "---\nbase: &b\n  x: 1\nother: *b\n---\n", map[string]any{"base": nil}, `"base"`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := markdown.UpdateFrontmatter(c.content, c.updates)
			if err == nil {
				t.Fatalf("want an error, got %q", got)
			}
			if got != "" {
				t.Errorf("an error must return no content: %q", got)
			}
			if !strings.Contains(err.Error(), c.mention) || !strings.Contains(err.Error(), "nothing was written") {
				t.Errorf("err = %v, want it to mention %s and that nothing was written", err, c.mention)
			}
		})
	}
	// An untouched anchor and its alias are fine.
	in := "---\nbase: &b\n  x: 1\nother: *b\nt: 1\n---\n"
	got, err := markdown.UpdateFrontmatter(in, map[string]any{"t": 2})
	if err != nil || got != "---\nbase: &b\n  x: 1\nother: *b\nt: 2\n---\n" {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestLimitsStillApply(t *testing.T) {
	updates := map[string]any{"a": 1}
	_, err := markdown.UpdateFrontmatter("---\na: 1\na: 2\n---\n", updates)
	if err == nil || !strings.Contains(err.Error(), "already defined") {
		t.Errorf("duplicate keys: err = %v", err)
	}
	_, err = markdown.UpdateFrontmatter("---\nk: "+strings.Repeat("x", markdown.MaxFrontmatterBytes)+"\n---\n", updates)
	if err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("oversized: err = %v", err)
	}
	var b strings.Builder
	b.WriteString("---\nbase: &b\n")
	for i := 0; i < 3000; i++ {
		fmt.Fprintf(&b, "  k%d: 1\n", i)
	}
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&b, "a%d: *b\n", i)
	}
	b.WriteString("---\n")
	_, err = markdown.UpdateFrontmatter(b.String(), updates)
	if err == nil || !strings.Contains(err.Error(), "too many keys") {
		t.Errorf("alias bomb: err = %v", err)
	}
	b.Reset()
	b.WriteString("---\n")
	for i := 0; i < 4000; i++ {
		fmt.Fprintf(&b, "k%d: 1\n", i)
	}
	b.WriteString("---\n")
	if _, err = markdown.UpdateFrontmatter(b.String(), updates); err == nil || !strings.Contains(err.Error(), "too many keys") {
		t.Errorf("4000 keys: err = %v", err)
	}
	b.Reset()
	b.WriteString("---\n")
	for i := 0; i < 3900; i++ {
		fmt.Fprintf(&b, "k%d: 1\n", i)
	}
	b.WriteString("---\nbody\n")
	start := time.Now()
	out, err := markdown.UpdateFrontmatter(b.String(), map[string]any{"k1950": "changed"})
	took := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	if limit := testvault.Scale(200 * time.Millisecond); took > limit {
		t.Errorf("3,900 keys took %v, limit %v", took, limit)
	}
	if !strings.Contains(out, "\nk1950: changed\n") || strings.Count(out, "\n") != strings.Count(b.String(), "\n") {
		t.Error("only k1950 should change")
	}
}

func TestResultParsesBack(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	keys := []string{"a", "b", "c", "d", "e", "title", "tags", "x-y"}
	val := func() any {
		switch rng.Intn(6) {
		case 0:
			return rng.Intn(100)
		case 1:
			return []any{"p", fmt.Sprint(rng.Intn(9))}
		case 2:
			return fmt.Sprintf("v %d: [x]", rng.Intn(5))
		case 3:
			return true
		case 4:
			return map[string]any{"k": rng.Intn(3)}
		}
		return "plain"
	}
	for i := 0; i < 200; i++ {
		first := map[string]any{}
		for _, k := range keys {
			if rng.Intn(2) == 0 {
				first[k] = val()
			}
		}
		note, err := markdown.UpdateFrontmatter("# T\n\nbody\n", first)
		if err != nil {
			t.Fatal(err)
		}
		before, _, err := markdown.ParseFrontmatter(note)
		if err != nil {
			t.Fatal(err)
		}
		updates := map[string]any{}
		for _, k := range keys {
			switch rng.Intn(4) {
			case 0:
				updates[k] = val()
			case 1:
				updates[k] = nil
			}
		}
		out, err := markdown.UpdateFrontmatter(note, updates)
		if err != nil {
			t.Fatalf("iteration %d: %v\n%s\n%v", i, err, note, updates)
		}
		after, body, err := markdown.ParseFrontmatter(out)
		if err != nil {
			t.Fatalf("iteration %d: result does not parse: %v\n%s", i, err, out)
		}
		if body != "# T\n\nbody\n" {
			t.Errorf("iteration %d: body changed: %q", i, body)
		}
		var oldData map[string]any
		if before != nil {
			oldData = before.Data
		}
		for k, old := range oldData {
			if _, touched := updates[k]; touched {
				continue
			}
			if !reflect.DeepEqual(after.Data[k], old) {
				t.Errorf("iteration %d: untouched %q changed: %v -> %v", i, k, old, after.Data[k])
			}
		}
		for k, v := range updates {
			got, ok := after.Data[k]
			if v == nil {
				if ok {
					t.Errorf("iteration %d: %q should be gone", i, k)
				}
				continue
			}
			wantJSON, _ := json.Marshal(v)
			gotJSON, _ := json.Marshal(got)
			if string(wantJSON) != string(gotJSON) {
				t.Errorf("iteration %d: %q = %s, want %s", i, k, gotJSON, wantJSON)
			}
		}
		again, err := markdown.UpdateFrontmatter(out, updates)
		if err != nil || again != out {
			t.Errorf("iteration %d: the second identical update is not a no-op (%v)", i, err)
		}
	}
}
