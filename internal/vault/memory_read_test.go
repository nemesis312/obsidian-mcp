package vault

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
	"github.com/nemesis312/obsidian-mcp/v2/internal/search"
	"github.com/nemesis312/obsidian-mcp/v2/internal/testvault"
)

// mrNote writes a memory note at rel. extra is more frontmatter lines.
func mrNote(t testing.TB, v *Vault, rel, project, typ, title, status, updated, extra string) {
	t.Helper()
	var sb strings.Builder
	sb.WriteString("---\n")
	fmt.Fprintf(&sb, "title: %s\n", title)
	if project != "" {
		fmt.Fprintf(&sb, "project: %s\n", project)
	}
	if typ != "" {
		fmt.Fprintf(&sb, "type: %s\n", typ)
	}
	if status != "" {
		fmt.Fprintf(&sb, "status: %s\n", status)
	}
	if updated != "" {
		fmt.Fprintf(&sb, "updated: %s\n", updated)
	}
	sb.WriteString(extra)
	fmt.Fprintf(&sb, "---\n# %s\n\nBody about %s with the word zebra.\n", title, title)
	writeRaw(t, v, rel, sb.String())
}

func mrTreeHash(t testing.TB, root string) [32]byte {
	t.Helper()
	h := sha256.New()
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		info, err := d.Info()
		if err != nil {
			return err
		}
		// A folder's size and mtime are left out: NTFS settles a folder's
		// mtime lazily, and the entries it holds are hashed on their own.
		if d.IsDir() {
			fmt.Fprintf(h, "%s|dir\n", filepath.ToSlash(rel))
		} else {
			fmt.Fprintf(h, "%s|file|%d|%d\n", filepath.ToSlash(rel), info.Size(), info.ModTime().UnixNano())
		}
		if !d.IsDir() {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			h.Write(b)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

func mrPaths(p SearchPage) []string {
	var out []string
	for _, h := range p.Hits {
		out = append(out, h.Path)
	}
	slices.Sort(out)
	return out
}

func TestSearchMemoryScopes(t *testing.T) {
	v := newTestVault(t)
	mrNote(t, v, "memory/api/bug/2026-12-01-crash.md", "api", "bug", "Crash", "open", "2026-12-01", "tags: [alpha, beta]\n")
	mrNote(t, v, "memory/api/decision/2026-11-01-old.md", "api", "decision", "Old choice", "superseded", "2026-11-01", "")
	mrNote(t, v, "memory/api/decision/2026-12-02-new.md", "api", "decision", "New choice", "active", "2026-12-02", "")
	mrNote(t, v, "memory/web/bug/2026-12-03-ui.md", "web", "bug", "UI glitch", "resolved", "2026-12-03", "")
	mrNote(t, v, "memory/api/concept/rate-limit.md", "api", "concept", "Rate limit", "active", "2026-10-01", "")
	// Not memories: no project, no type, or reserved names without both.
	writeRaw(t, v, "plain.md", "# Plain\n\nzebra only\n")
	writeRaw(t, v, "typeless.md", "---\nproject: api\n---\nzebra typeless\n")
	writeRaw(t, v, "memory/api/index.md", "---\ntitle: Index\n---\nzebra index\n")
	writeRaw(t, v, "memory/api/log.md", "---\ntitle: Log\n---\nzebra log\n")
	writeRaw(t, v, "memory/api/lessons.md", "# Lessons\n\nzebra lessons\n")
	writeRaw(t, v, "AGENTS.md", "# Agents\n\nzebra agents\n")
	ctx := context.Background()

	all, err := v.SearchMemory(ctx, SearchRequest{Query: "zebra"})
	if err != nil {
		t.Fatal(err)
	}
	if all.Total != 5 {
		t.Errorf("total = %d, want 5 memories: %v", all.Total, mrPaths(all))
	}
	for _, h := range all.Hits {
		for _, bad := range []string{"plain.md", "typeless.md", "index.md", "log.md", "lessons.md", "AGENTS.md"} {
			if strings.HasSuffix(h.Path, bad) {
				t.Errorf("%s returned", h.Path)
			}
		}
	}
	// A filter-only call lists by date, a caller cannot turn Memory off.
	got, err := v.SearchMemory(ctx, SearchRequest{Filter: index.Filter{Project: "api", Memory: false}})
	if err != nil || got.Total != 4 {
		t.Errorf("project api = %d, %v", got.Total, err)
	}
	// Superseded notes are returned with their status shown.
	sup, err := v.SearchMemory(ctx, SearchRequest{Query: "zebra", Filter: index.Filter{Status: "superseded"}})
	if err != nil || sup.Total != 1 || sup.Hits[0].Meta.Status != "superseded" {
		t.Errorf("superseded = %+v, %v", sup, err)
	}
	// Wiki types are returned.
	wiki, err := v.SearchMemory(ctx, SearchRequest{Filter: index.Filter{Type: "concept"}})
	if err != nil || wiki.Total != 1 {
		t.Errorf("concept = %+v, %v", wiki, err)
	}
	tag, err := v.SearchMemory(ctx, SearchRequest{Query: "zebra", Filter: index.Filter{Tags: []string{"alpha"}}})
	if err != nil || tag.Total != 1 {
		t.Errorf("tag = %+v, %v", tag, err)
	}
	since, _ := index.ParseFilterTime("2026-12-02", false)
	until, _ := index.ParseFilterTime("2026-12-02", true)
	day, err := v.SearchMemory(ctx, SearchRequest{Filter: index.Filter{Since: since, Until: until}})
	if err != nil || day.Total != 1 || day.Hits[0].Meta.Title != "New choice" {
		t.Errorf("dates = %+v, %v", day, err)
	}
	// Neither a query nor a filter is still an error: SearchMemory forces the flag, not a scope.
	if _, err := v.SearchMemory(ctx, SearchRequest{}); err != nil {
		t.Errorf("empty request lists memories by date: %v", err)
	}
}

func TestSearchMemoryOneWalk(t *testing.T) {
	v := newTestVault(t)
	mrNote(t, v, "memory/api/bug/a.md", "api", "bug", "A", "open", "2026-12-01", "")
	if n := countWalks(t, func() {
		if _, err := v.SearchMemory(context.Background(), SearchRequest{Query: "zebra"}); err != nil {
			t.Error(err)
		}
	}); n != 1 {
		t.Errorf("%d stat walks, want 1", n)
	}
}

// ctxFixture is a project with bugs, decisions, lessons and hubs.
func ctxFixture(t *testing.T, bugs, decisions int) *Vault {
	t.Helper()
	v := newTestVault(t)
	for i := 0; i < bugs; i++ {
		mrNote(t, v, fmt.Sprintf("memory/api/bug/b%02d.md", i), "api", "bug", fmt.Sprintf("Bug %02d", i), "open",
			fmt.Sprintf("2026-11-%02d", 1+i%28), "")
	}
	mrNote(t, v, "memory/api/bug/fixed.md", "api", "bug", "Fixed bug", "resolved", "2026-11-30", "")
	for i := 0; i < decisions; i++ {
		mrNote(t, v, fmt.Sprintf("memory/api/decision/d%02d.md", i), "api", "decision", fmt.Sprintf("Decision %02d", i), "active",
			fmt.Sprintf("2026-10-%02d", 1+i%28), "")
	}
	mrNote(t, v, "memory/api/decision/replaced.md", "api", "decision", "Replaced decision", "superseded", "2026-10-30", "")
	mrNote(t, v, "memory/api/session/lesson1.md", "api", "session", "Retry storm", "active", "2026-12-01", "outcome: corrected\ncorrection: Never retry without backoff\n")
	mrNote(t, v, "memory/api/session/lesson2.md", "api", "session", "Cache dead end", "active", "2026-11-20", "outcome: dead_end\n")
	mrNote(t, v, "memory/api/session/lesson3.md", "api", "session", "Old lesson", "superseded", "2026-11-21", "outcome: corrected\ncorrection: replaced\n")
	mrNote(t, v, "memory/api/concept/hub.md", "api", "concept", "Hub concept", "active", "2026-09-01", "")
	mrNote(t, v, "memory/api/source/src.md", "api", "source", "Source page", "active", "2026-09-02", "")
	mrNote(t, v, "memory/web/bug/other.md", "web", "bug", "Web bug", "open", "2026-12-01", "")
	// The hub links to the source and to a bug; the source links back.
	hub := "---\ntitle: Hub concept\nproject: api\ntype: concept\nstatus: active\nupdated: 2026-09-01\n---\n# Hub concept\n\nSee [[src]] and [[b00]] and [[d00]].\n"
	writeRaw(t, v, "memory/api/concept/hub.md", hub)
	writeRaw(t, v, "memory/api/index.md", "# Index\n")
	return v
}

func ctxSection(r ContextResult, name string) *ContextSection {
	for i := range r.Sections {
		if r.Sections[i].Name == name {
			return &r.Sections[i]
		}
	}
	return nil
}

func ctxHas(s *ContextSection, path string) bool {
	if s == nil {
		return false
	}
	for _, it := range s.Items {
		if it.Path == path {
			return true
		}
	}
	return false
}

func TestSessionContextExcludesClosed(t *testing.T) {
	v := ctxFixture(t, 3, 3)
	ctx := context.Background()
	r, err := v.SessionContext(ctx, ContextRequest{Project: "api", MaxTokens: 8000})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"memory/api/bug/fixed.md", "memory/api/decision/replaced.md", "memory/api/session/lesson3.md"} {
		for _, s := range r.Sections {
			if ctxHas(&s, p) {
				t.Errorf("%s present in %s without IncludeClosed", p, s.Name)
			}
		}
	}
	if s := ctxSection(r, "open_bugs"); s == nil || s.Total != 3 {
		t.Errorf("open_bugs = %+v", s)
	}
	if ctxHas(ctxSection(r, "open_bugs"), "memory/web/bug/other.md") {
		t.Error("another project's bug leaked")
	}
	r2, err := v.SessionContext(ctx, ContextRequest{Project: "api", MaxTokens: 8000, IncludeClosed: true})
	if err != nil {
		t.Fatal(err)
	}
	if !ctxHas(ctxSection(r2, "open_bugs"), "memory/api/bug/fixed.md") {
		t.Error("resolved bug missing with IncludeClosed")
	}
	if !ctxHas(ctxSection(r2, "active_decisions"), "memory/api/decision/replaced.md") {
		t.Error("superseded decision missing with IncludeClosed")
	}
}

func TestSessionContextOrderAndBudget(t *testing.T) {
	v := ctxFixture(t, 40, 40)
	ctx := context.Background()
	order := []string{"open_bugs", "active_decisions", "lessons", "hubs"}
	for _, budget := range []int{200, 2000, 8000} {
		r, err := v.SessionContext(ctx, ContextRequest{Project: "api", MaxTokens: budget})
		if err != nil {
			t.Fatal(err)
		}
		if r.MaxTokens != budget {
			t.Errorf("max_tokens = %d, want %d", r.MaxTokens, budget)
		}
		if r.EstimatedTokens > budget {
			t.Errorf("budget %d: estimate %d over", budget, r.EstimatedTokens)
		}
		// The estimate is the sum over each item's JSON.
		sum := 0
		var names []string
		for _, s := range r.Sections {
			names = append(names, s.Name)
			if s.Total > 0 && len(s.Items) == 0 {
				t.Errorf("budget %d: %s is non-empty and kept nothing", budget, s.Name)
			}
			if s.Omitted != s.Total-len(s.Items) {
				t.Errorf("budget %d: %s omitted %d, total %d, shown %d", budget, s.Name, s.Omitted, s.Total, len(s.Items))
			}
			for _, it := range s.Items {
				b, _ := json.Marshal(it)
				sum += search.EstimateTokens(string(b))
			}
		}
		if sum != r.EstimatedTokens {
			t.Errorf("budget %d: sum of items %d, estimate %d", budget, sum, r.EstimatedTokens)
		}
		if !slices.Equal(names, order) {
			t.Errorf("budget %d: sections %v, want %v", budget, names, order)
		}
		if got := ctxSection(r, "open_bugs"); got.Total != 40 {
			t.Errorf("open_bugs total = %d, want 40", got.Total)
		}
		if budget == 200 && (!r.Truncated || len(r.Next) == 0) {
			t.Errorf("200 tokens: truncated %v next %v", r.Truncated, r.Next)
		}
	}
	// Newest first inside a section.
	r, _ := v.SessionContext(ctx, ContextRequest{Project: "api", MaxTokens: 8000})
	items := ctxSection(r, "open_bugs").Items
	for i := 1; i < len(items); i++ {
		if items[i].Date > items[i-1].Date {
			t.Errorf("bugs not newest first: %s before %s", items[i-1].Date, items[i].Date)
		}
	}
	if les := ctxSection(r, "lessons"); les.Total != 2 || les.Items[0].Title != "Retry storm" {
		t.Errorf("lessons = %+v", les)
	}
	// A bigger budget never shows fewer items.
	small, _ := v.SessionContext(ctx, ContextRequest{Project: "api", MaxTokens: 2000})
	big, _ := v.SessionContext(ctx, ContextRequest{Project: "api", MaxTokens: 8000})
	if len(ctxSection(big, "open_bugs").Items) < len(ctxSection(small, "open_bugs").Items) {
		t.Error("a bigger budget shows fewer bugs")
	}
	if _, err := v.SessionContext(ctx, ContextRequest{Project: "api", MaxTokens: -1}); err == nil {
		t.Error("negative max_tokens: want an error")
	}
	huge, err := v.SessionContext(ctx, ContextRequest{Project: "api", MaxTokens: 1 << 30})
	if err != nil || huge.MaxTokens != MaxContextTokens {
		t.Errorf("huge budget = %d, %v", huge.MaxTokens, err)
	}
	def, _ := v.SessionContext(ctx, ContextRequest{Project: "api"})
	if def.MaxTokens != DefaultContextTokens {
		t.Errorf("default budget = %d", def.MaxTokens)
	}
}

func TestSessionContextWikiOnlyAsHubs(t *testing.T) {
	v := ctxFixture(t, 2, 2)
	// A wiki page that also carries a lesson outcome must stay out of lessons.
	mrNote(t, v, "memory/api/entity/wikilesson.md", "api", "entity", "Wiki lesson", "active", "2026-12-02", "outcome: corrected\ncorrection: x\n")
	r, err := v.SessionContext(context.Background(), ContextRequest{Project: "api", MaxTokens: 8000})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range r.Sections {
		for _, it := range s.Items {
			if (it.Type == "source" || it.Type == "entity" || it.Type == "concept" || it.Type == "synthesis") && s.Name != "hubs" {
				t.Errorf("wiki page %s in %s", it.Path, s.Name)
			}
		}
	}
	hubs := ctxSection(r, "hubs")
	if !ctxHas(hubs, "memory/api/concept/hub.md") || !ctxHas(hubs, "memory/api/source/src.md") {
		t.Errorf("wiki pages missing from hubs: %+v", hubs)
	}
	if les := ctxSection(r, "lessons"); ctxHas(les, "memory/api/entity/wikilesson.md") {
		t.Error("wiki page in lessons")
	}
	for _, s := range r.Sections {
		for _, it := range s.Items {
			if it.Path == "memory/api/index.md" {
				t.Error("index.md listed")
			}
		}
	}
	if r.IndexPath != "memory/api/index.md" {
		t.Errorf("index path = %q", r.IndexPath)
	}
	if r.LessonsPath != "" {
		t.Errorf("lessons path = %q, the file does not exist", r.LessonsPath)
	}
	writeRaw(t, v, "memory/api/lessons.md", "# Lessons\n")
	r, _ = v.SessionContext(context.Background(), ContextRequest{Project: "api"})
	if r.LessonsPath != "memory/api/lessons.md" {
		t.Errorf("lessons path = %q", r.LessonsPath)
	}
}

func TestSessionContextUnknownProject(t *testing.T) {
	v := ctxFixture(t, 2, 2)
	for _, p := range []string{"", "nope"} {
		r, err := v.SessionContext(context.Background(), ContextRequest{Project: p})
		if err != nil {
			t.Fatalf("project %q: %v", p, err)
		}
		if len(r.Sections) != 0 {
			t.Errorf("project %q: sections %+v", p, r.Sections)
		}
		joined := strings.Join(r.Projects, "|")
		if !strings.Contains(joined, "api") || !strings.Contains(joined, "web") {
			t.Errorf("project %q: projects = %v", p, r.Projects)
		}
		if len(r.Notes) == 0 {
			t.Errorf("project %q: no note telling the caller to pass a project", p)
		}
	}
	// The note says what is wrong: no project given, or one given and not found.
	none, _ := v.SessionContext(context.Background(), ContextRequest{})
	if n := strings.Join(none.Notes, " "); !strings.Contains(n, "pass project to get its session context") || strings.Contains(n, "no memories for project") {
		t.Errorf("no project: notes = %v", none.Notes)
	}
	missing, _ := v.SessionContext(context.Background(), ContextRequest{Project: "nope"})
	if n := strings.Join(missing.Notes, " "); !strings.Contains(n, `no memories for project "nope"`) || !strings.Contains(n, "known projects are listed") || strings.Contains(n, "pass project to get") {
		t.Errorf("unknown project: notes = %v", missing.Notes)
	}
	long, _ := v.SessionContext(context.Background(), ContextRequest{Project: strings.Repeat("z", 5000)})
	if n := strings.Join(long.Notes, " "); len(n) > 1000 || !strings.Contains(n, "no memories for project") {
		t.Errorf("long unknown project: %d bytes of notes", len(n))
	}
	// A known project does not list projects, and a differently cased name is the same project.
	r, err := v.SessionContext(context.Background(), ContextRequest{Project: "API"})
	if err != nil || len(r.Projects) != 0 || len(r.Sections) == 0 {
		t.Errorf("API = %+v, %v", r, err)
	}
}

func TestSessionContextNoFileReads(t *testing.T) {
	v := ctxFixture(t, 3, 3)
	if _, err := v.SessionContext(context.Background(), ContextRequest{Project: "api"}); err != nil { // builds the index
		t.Fatal(err)
	}
	var reads atomic.Int32
	readNoteHook.set(func() { reads.Add(1) })
	t.Cleanup(func() { readNoteHook.set(nil) })
	if _, err := v.SessionContext(context.Background(), ContextRequest{Project: "api", IncludeClosed: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := v.SessionContext(context.Background(), ContextRequest{}); err != nil {
		t.Fatal(err)
	}
	if n := reads.Load(); n != 0 {
		t.Errorf("%d note reads, want 0", n)
	}
	if n := countWalks(t, func() {
		if _, err := v.SessionContext(context.Background(), ContextRequest{Project: "api"}); err != nil {
			t.Error(err)
		}
	}); n != 1 {
		t.Errorf("%d stat walks, want 1", n)
	}
}

func TestSessionContextNoWrites(t *testing.T) {
	v := ctxFixture(t, 3, 3)
	before := mrTreeHash(t, v.Root())
	for _, r := range []ContextRequest{{Project: "api"}, {Project: "api", IncludeClosed: true}, {}} {
		if _, err := v.SessionContext(context.Background(), r); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := v.SearchMemory(context.Background(), SearchRequest{Query: "zebra"}); err != nil {
		t.Fatal(err)
	}
	if mrTreeHash(t, v.Root()) != before {
		t.Error("the tree changed")
	}
}

func TestSessionContextLargeProject(t *testing.T) {
	if testing.Short() {
		t.Skip("writes 50,000 notes")
	}
	v := newTestVault(t)
	const n = 50000
	for i := 0; i < n; i++ {
		typ, status := "decision", "active"
		extra := ""
		switch i % 5 {
		case 0:
			typ, status = "bug", "open"
		case 1:
			extra = "outcome: corrected\ncorrection: fix it\n"
		}
		d := fmt.Sprintf("2026-%02d-%02d", 1+i%12, 1+i%28)
		mrNote(t, v, fmt.Sprintf("memory/big/%s/n%05d.md", typ, i), "big", typ, fmt.Sprintf("Note %05d", i), status, d, extra)
	}
	ctx := context.Background()
	if _, err := v.SessionContext(ctx, ContextRequest{Project: "big"}); err != nil { // builds the index
		t.Fatal(err)
	}
	// The gate is the engine: the stat walk of 50,000 files is disk-bound and
	// measured on its own, then the query runs on the fresh index.
	ix, err := v.freshIndex()
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	secs, err := contextSections(ix, "big", false, v.MemoryRoot())
	if err != nil {
		t.Fatal(err)
	}
	var eng ContextResult
	fillBudget(&eng, secs, 4000)
	took := time.Since(start)
	testvault.CheckDuration(t, "session context engine over 50,000 memories", took, testvault.Scale(100*time.Millisecond))

	start = time.Now()
	r, err := v.SessionContext(ctx, ContextRequest{Project: "big", MaxTokens: 4000})
	whole := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("engine %v, whole call (with the stat walk) %v", took, whole)
	if r.EstimatedTokens > 4000 {
		t.Errorf("estimate %d over the budget", r.EstimatedTokens)
	}
	if got := ctxSection(r, "open_bugs"); got == nil || got.Total != n/5 {
		t.Errorf("open_bugs = %+v", got)
	}
	b, _ := json.Marshal(r)
	if len(b) > 102400 {
		t.Errorf("response %d bytes", len(b))
	}
}
