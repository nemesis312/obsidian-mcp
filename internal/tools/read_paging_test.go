package tools_test

import (
	"encoding/json"
	"fmt"
	"runtime"
	"sort"
	"strings"
	"testing"
)

// pathOf builds a vault-relative note path of exactly n bytes (".md" included)
// made of directories of at most 100 bytes, each starting with prefix, filled
// with fill.
func pathOf(prefix, fill string, n int) string {
	var parts []string
	rest := n - len(".md")
	for rest > 0 {
		seg := 100
		if rest <= 101 {
			seg = rest
		}
		s := prefix + strings.Repeat(fill, seg)
		parts = append(parts, s[:seg])
		rest -= seg + 1
	}
	p := strings.Join(parts, "/")
	for len(p)+len(".md") < n {
		p += "x"
	}
	return p + ".md"
}

// pageAll follows next_cursor of list_vault_files until it is absent and returns
// every path seen, in order, and how many calls it took.
func (e *env) pageAll(args map[string]any) (all []string, calls int) {
	e.t.Helper()
	cursor := ""
	for calls < 500 {
		a := map[string]any{}
		for k, v := range args {
			a[k] = v
		}
		if cursor != "" {
			a["cursor"] = cursor
		}
		o := e.obj("list_vault_files", a)
		calls++
		var files []string
		if err := json.Unmarshal(o["files"], &files); err != nil {
			e.t.Fatal(err)
		}
		all = append(all, files...)
		cursor = jstr(e.t, o, "next_cursor")
		if cursor == "" {
			if jbool(e.t, o, "truncated") {
				e.t.Fatalf("truncated is true with no next_cursor after %d paths; notes: %s", len(all), o["notes"])
			}
			return all, calls
		}
		if len(files) == 0 {
			e.t.Fatal("a page with a cursor and no files would loop")
		}
	}
	e.t.Fatal("paging did not end")
	return nil, 0
}

// hostileFill is three characters that cost six bytes each in the JSON of a
// response ("<" becomes \u003c) and one byte on disk. Windows refuses "<", ">"
// and the rest of :"/\|?* in file names, so there it is "&&&": legal, and
// escaped to \u0026 just the same.
func hostileFill() string {
	if runtime.GOOS == "windows" {
		return "&&&"
	}
	return "<&>"
}

func TestListVaultFilesPagesPastLongPaths(t *testing.T) {
	e := newEnv(t)
	budget := 1000 - len(e.root) - 8
	long := pathOf("d", "p", min(558, budget))
	wide := "zz" + strings.Repeat(hostileFill()[:1], 175) + ".md"
	want := []string{"a.md", "b.md", "c.md", long, "mzz.md", wide, "zzz1.md", "zzz2.md", "zzz3.md"}
	for _, p := range want {
		e.write(p, "x")
	}
	sort.Strings(want)
	for _, limit := range []int{1, 2, 3, 6} {
		got, _ := e.pageAll(map[string]any{"limit": limit})
		if strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("limit %d: got %d paths, want %d: %q", limit, len(got), len(want), got)
		}
	}
}

// The operating system limits a path to about 1,024 bytes including the vault
// root, so the longest paths a test can create are a little under that.
func TestListVaultFilesPagesTwentyEscapedPaths(t *testing.T) {
	e := newEnv(t)
	n := 1000 - len(e.root) - 8
	var want []string
	for i := 0; i < 20; i++ {
		p := pathOf(fmt.Sprintf("%02d", i), hostileFill(), n)
		e.write(p, "x")
		want = append(want, p)
	}
	sort.Strings(want)
	got, calls := e.pageAll(map[string]any{"limit": 1})
	if strings.Join(got, "\n") != strings.Join(want, "\n") || calls != 20 {
		t.Errorf("got %d paths in %d calls, want 20 in 20", len(got), calls)
	}
}
