package memory_test

import (
	"strings"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/memory"
)

var created = time.Date(2026, 12, 1, 14, 5, 0, 0, time.UTC)

func TestDeriveID(t *testing.T) {
	tests := []struct{ project, title, want string }{
		// A project slug with "-" always gets the hash (D1), and so does a lossy slug.
		{"my-api", "JWT refresh strategy", "my-api-jwt-refresh-strategy-ad2f"},
		{"My API", "Caf\u00e9", "my-api-cafe-ebd3"},
		{"p", "!!!", "p-" + memory.Slug("!!!") + "-fc28"},
		// No loss and no "-" in the project: readable.
		{"api", "JWT refresh strategy", "api-jwt-refresh-strategy"},
		{"Api", "Hello, World!", "api-hello-world"},
	}
	for _, tc := range tests {
		if got := memory.DeriveID(tc.project, tc.title); got != tc.want {
			t.Errorf("DeriveID(%q, %q) = %q, want %q", tc.project, tc.title, got, tc.want)
		}
	}
	long := memory.DeriveID(strings.Repeat("p", 500), strings.Repeat("t", 500))
	if err := memory.ValidID(long); err != nil {
		t.Errorf("a derived id from long input is not valid: %v", err)
	}
}

func TestValidIDRejects(t *testing.T) {
	tests := []struct {
		name, id string
		ok       bool
	}{
		{"plain", "my-api-jwt", true},
		{"unicode", "\u65e5\u672c-id", true},
		{"inner space", "two words", true},
		{"128 bytes", strings.Repeat("a", 128), true},
		{"empty", "", false},
		{"129 bytes", strings.Repeat("a", 129), false},
		{"slash", "a/b", false},
		{"backslash", "a\\b", false},
		{"dotdot path", "../x", false},
		{"newline", "a\nb", false},
		{"tab", "a\tb", false},
		{"nul", "a\x00b", false},
		{"escape", "a\x1bb", false},
		{"bidi override", "a\u202eb", false},
		{"bidi isolate", "a\u2066b", false},
		{"zero width", "a\u200bb", false},
		{"line separator", "a\u2028b", false},
		{"leading space", " a", false},
		{"trailing space", "a ", false},
		{"invalid utf8", "a\xffb", false},
	}
	for _, tc := range tests {
		err := memory.ValidID(tc.id)
		if tc.ok && err != nil {
			t.Errorf("%s: ValidID(%q) = %v, want nil", tc.name, tc.id, err)
		}
		if !tc.ok && err == nil {
			t.Errorf("%s: ValidID(%q) = nil, want an error", tc.name, tc.id)
		}
	}
}

func TestLayout(t *testing.T) {
	tests := []struct {
		name, root, project, typ, title, want string
	}{
		{"dated decision", "memory", "my-api", "decision", "JWT refresh", "memory/my-api/decision/2026-12-01-jwt-refresh.md"},
		{"default root", "", "my-api", "bug", "Crash", "memory/my-api/bug/2026-12-01-crash.md"},
		{"source has no date", "memory", "wiki", "source", "Paper One", "memory/wiki/source/paper-one.md"},
		{"entity has no date", "memory", "wiki", "Entity", "Ada", "memory/wiki/entity/ada.md"},
		{"concept has no date", "memory", "wiki", "concept", "Idea", "memory/wiki/concept/idea.md"},
		{"synthesis has no date", "memory", "wiki", "synthesis", "Overview", "memory/wiki/synthesis/overview.md"},
		{"custom root", "notes/agent", "p", "note", "T", "notes/agent/p/note/2026-12-01-t.md"},
		{"root with backslashes", "notes\\agent\\", "p", "note", "T", "notes/agent/p/note/2026-12-01-t.md"},
		{"project equals type", "memory", "decision", "decision", "X", "memory/decision/decision/2026-12-01-x.md"},
		{"unicode project", "memory", "Proyecto \u00d1and\u00fa", "session", "Revisi\u00f3n", "memory/proyecto-nandu/session/2026-12-01-revision.md"},
		{"hostile root falls back", "../../etc", "p", "note", "T", "memory/p/note/2026-12-01-t.md"},
	}
	for _, tc := range tests {
		if got := memory.Layout(tc.root, tc.project, tc.typ, tc.title, created); got != tc.want {
			t.Errorf("%s: Layout = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestLayoutDateIsUTC(t *testing.T) {
	late := time.Date(2026, 12, 1, 23, 30, 0, 0, time.FixedZone("x", -5*3600)) // 04:30 UTC on 12-02
	if got := memory.Layout("memory", "p", "note", "t", late); got != "memory/p/note/2026-12-02-t.md" {
		t.Errorf("Layout used the local date: %q", got)
	}
}

func TestLayoutNeverEscapesRoot(t *testing.T) {
	for _, in := range hostileTexts {
		for _, typ := range []string{"decision", "source", in} {
			checkLayout(t, "memory", in, typ, in)
		}
	}
}

func checkLayout(t testing.TB, root, project, typ, title string) {
	t.Helper()
	got := memory.Layout(root, project, typ, title, created)
	if !strings.HasPrefix(got, "memory/") || !strings.HasSuffix(got, ".md") {
		t.Fatalf("Layout(%q, %q, %q) = %q: wrong prefix or suffix", project, typ, title, got)
	}
	segs := strings.Split(got, "/")
	if len(segs) != 4 {
		t.Fatalf("Layout(%q, %q, %q) = %q: %d segments, want 4", project, typ, title, got, len(segs))
	}
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." {
			t.Fatalf("Layout = %q has segment %q", got, seg)
		}
		legalEverywhere(t, seg)
	}
	if strings.ContainsAny(got, "\\:") {
		t.Fatalf("Layout = %q has a backslash or colon", got)
	}
	for _, p := range []string{memory.ProjectIndexPath(root, project), memory.LessonsPath(root, project)} {
		if !strings.HasPrefix(p, "memory/") || strings.Count(p, "/") != 2 {
			t.Fatalf("project file path %q escapes or nests", p)
		}
	}
}

func FuzzLayout(f *testing.F) {
	for _, s := range hostileTexts {
		f.Add(s, "decision", s)
	}
	f.Fuzz(func(t *testing.T, project, typ, title string) { checkLayout(t, "memory", project, typ, title) })
}

func TestNormalizeRoot(t *testing.T) {
	ok := map[string]string{
		"":                "memory",
		".":               "memory",
		"memory":          "memory",
		"./memory/":       "memory",
		"a\\b":            "a/b",
		"a//b/./c":        "a/b/c",
		"Notes/Agent Mem": "Notes/Agent Mem",
	}
	for in, want := range ok {
		got, err := memory.NormalizeRoot(in)
		if err != nil || got != want {
			t.Errorf("NormalizeRoot(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"/abs", "..", "a/../b", "C:\\x", "C:", "a\x00b", "a\nb"} {
		if got, err := memory.NormalizeRoot(in); err == nil {
			t.Errorf("NormalizeRoot(%q) = %q, want an error", in, got)
		}
	}
}

func TestClashPath(t *testing.T) {
	a := memory.ClashPath("memory/p/note/2026-12-01-t.md", "id-one")
	b := memory.ClashPath("memory/p/note/2026-12-01-t.md", "id-two")
	if a == b {
		t.Errorf("two ids share a clash path %q", a)
	}
	if a != memory.ClashPath("memory/p/note/2026-12-01-t.md", "ID-ONE") {
		t.Error("the suffix depends on the case of the id")
	}
	if !strings.HasPrefix(a, "memory/p/note/2026-12-01-t-") || !strings.HasSuffix(a, ".md") || len(a) != len("memory/p/note/2026-12-01-t.md")+5 {
		t.Errorf("ClashPath = %q", a)
	}
}

func TestProjectPaths(t *testing.T) {
	if got := memory.ProjectIndexPath("memory", "My API"); got != "memory/my-api/index.md" {
		t.Errorf("ProjectIndexPath = %q", got)
	}
	if got := memory.LessonsPath("vault/mem", "My API"); got != "vault/mem/my-api/lessons.md" {
		t.Errorf("LessonsPath = %q", got)
	}
}

func TestDefaultStatusAndWikiTypes(t *testing.T) {
	for typ, want := range map[string]string{"bug": "open", "Bug": "open", "decision": "active", "session": "active", "source": "active", "": "active"} {
		if got := memory.DefaultStatus(typ); got != want {
			t.Errorf("DefaultStatus(%q) = %q, want %q", typ, got, want)
		}
	}
	for _, typ := range []string{"source", "entity", "concept", "synthesis", " Source "} {
		if !memory.IsWikiType(typ) {
			t.Errorf("IsWikiType(%q) = false", typ)
		}
	}
	for _, typ := range []string{"decision", "bug", "lesson", "", "sources"} {
		if memory.IsWikiType(typ) {
			t.Errorf("IsWikiType(%q) = true", typ)
		}
	}
}
