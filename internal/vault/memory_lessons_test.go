package vault

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
	"github.com/nemesis312/obsidian-mcp/v2/internal/memory"
	"github.com/nemesis312/obsidian-mcp/v2/internal/testvault"
)

const (
	lessonsHelperEnv  = "OBSIDIAN_MCP_LESSONS_HELPER" // the vault path
	lessonsBarrierEnv = "OBSIDIAN_MCP_LESSONS_BARRIER"
)

// TestLessonsHelperProcess is not a real test: it is the body of the helper
// processes of TestMaterializeRace.
func TestLessonsHelperProcess(t *testing.T) {
	dir := os.Getenv(lessonsHelperEnv)
	if dir == "" {
		t.Skip("helper process only")
	}
	fail := func(format string, a ...any) {
		fmt.Fprintf(os.Stdout, "error: "+format+"\n", a...)
		os.Exit(2)
	}
	v, err := New(dir)
	if err != nil {
		fail("%v", err)
	}
	fmt.Fprintln(os.Stdout, "ready")
	deadline := time.Now().Add(30 * time.Second)
	for {
		if _, err := os.Stat(os.Getenv(lessonsBarrierEnv)); err == nil {
			break
		}
		if time.Now().After(deadline) {
			fail("no barrier")
		}
		time.Sleep(time.Millisecond)
	}
	for i := 0; i < 15; i++ {
		for try := 0; ; try++ {
			_, err = v.MaterializeLessons(context.Background(), "race", 0, false)
			if errors.Is(err, ErrBusy) && try < 20 {
				continue
			}
			break
		}
		if err != nil {
			fail("round %d: %v", i, err)
		}
	}
	os.Exit(0)
}

// lessonVault is a vault with one project holding the kinds of memory the
// lessons rule has to tell apart.
func lessonVault(t *testing.T, opts ...Option) *clockVault {
	t.Helper()
	v := newMemVault(t, opts...)
	v.save(t, SaveRequest{Project: "obs", Title: "Wrong Index", Type: "decision", Content: "c", Outcome: "corrected", Correction: "Always refresh the index first"})
	v.now = t0.Add(time.Hour)
	v.save(t, SaveRequest{Project: "obs", Title: "Cache Idea", Type: "note", Content: "tried a cache", Outcome: "dead_end"})
	v.now = t0.Add(2 * time.Hour)
	v.save(t, SaveRequest{Project: "obs", Title: "Fine One", Type: "decision", Content: "ok", Outcome: "useful"})
	return v
}

func lessonsFile(t *testing.T, v *Vault) string {
	t.Helper()
	return v.raw(t, memory.LessonsPath(v.MemoryRoot(), "obs"))
}

func TestMaterializeCreatesFile(t *testing.T) {
	v := lessonVault(t)
	res, err := v.MaterializeLessons(context.Background(), "obs", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	want := memory.LessonsPath(v.MemoryRoot(), "obs")
	if res.Action != "created" || res.Path != want || res.Lessons != 2 || res.Total != 2 || res.DryRun || res.Version == "" {
		t.Fatalf("%+v", res)
	}
	got := lessonsFile(t, v.Vault)
	if !strings.HasPrefix(got, memory.LessonsStart+"\n") || !strings.HasSuffix(got, memory.LessonsEnd+"\n") {
		t.Errorf("markers missing:\n%s", got)
	}
	if res.Block == "" || !strings.Contains(got, res.Block) {
		t.Errorf("block %q is not in the file", res.Block)
	}
	if !strings.Contains(got, "Always refresh the index first") || !strings.Contains(got, "Cache Idea") {
		t.Errorf("lessons missing:\n%s", got)
	}
	if strings.Contains(got, "Fine One") {
		t.Errorf("a useful note is not a lesson:\n%s", got)
	}
	if strings.Index(got, "Cache Idea") > strings.Index(got, "Always refresh") {
		t.Errorf("not newest first:\n%s", got)
	}
}

func TestMaterializeSelectionRules(t *testing.T) {
	v := lessonVault(t)
	v.now = t0.Add(3 * time.Hour)
	// A superseded lesson, a wiki page and another project's lesson are not
	// lessons of this project's file.
	old := v.save(t, SaveRequest{Project: "obs", Title: "Old Lesson", Type: "decision", Content: "x", Outcome: "corrected", Correction: "stale lesson"})
	v.save(t, SaveRequest{Project: "obs", Title: "Wiki Page", Type: "concept", Content: "x", Outcome: "corrected", Correction: "wiki lesson"})
	v.save(t, SaveRequest{Project: "other", Title: "Elsewhere", Type: "decision", Content: "x", Outcome: "corrected", Correction: "other project lesson"})
	v.save(t, SaveRequest{Project: "obs", Title: "Newer", Type: "decision", Content: "x", Supersedes: []string{old.Path}})
	res, err := v.MaterializeLessons(context.Background(), "obs", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	got := lessonsFile(t, v.Vault)
	for _, bad := range []string{"stale lesson", "wiki lesson", "other project lesson"} {
		if strings.Contains(got, bad) {
			t.Errorf("%q must not be a lesson:\n%s", bad, got)
		}
	}
	if res.Lessons != 2 || res.Total != 2 {
		t.Errorf("%+v", res)
	}
}

func TestMaterializeCap(t *testing.T) {
	v := newMemVault(t)
	for i := 0; i < 60; i++ {
		v.now = t0.Add(time.Duration(i) * time.Minute)
		v.save(t, SaveRequest{Project: "obs", Title: fmt.Sprintf("Lesson %02d", i), Type: "decision", Content: "x", Outcome: "corrected", Correction: fmt.Sprintf("fix %02d", i)})
	}
	res, err := v.MaterializeLessons(context.Background(), "obs", 0, true)
	if err != nil {
		t.Fatal(err)
	}
	if res.Lessons != DefaultLessons || DefaultLessons != 20 || res.Total != 60 {
		t.Errorf("default: %+v", res)
	}
	res, err = v.MaterializeLessons(context.Background(), "obs", 1000, true)
	if err != nil || res.Lessons != index.MaxLessons {
		t.Errorf("over cap: %+v %v", res, err)
	}
	res, err = v.MaterializeLessons(context.Background(), "obs", 3, true)
	if err != nil || res.Lessons != 3 || res.Total != 60 || !strings.Contains(res.Block, "fix 59") {
		t.Errorf("limit 3: %+v %v", res, err)
	}
}

func TestMaterializeKeepsHumanText(t *testing.T) {
	for _, eol := range []string{"\n", "\r\n"} {
		t.Run(fmt.Sprintf("%q", eol), func(t *testing.T) {
			v := lessonVault(t)
			p := memory.LessonsPath(v.MemoryRoot(), "obs")
			above := "# My lessons" + eol + eol + "Human text above." + eol + eol
			below := eol + eol + "Human text below, no final newline"
			old := memory.RenderLessons([]memory.Lesson{{Title: "Stale", Text: "stale text"}})
			v.putRaw(t, p, above+strings.ReplaceAll(old, "\n", eol)+below)
			res, err := v.MaterializeLessons(context.Background(), "obs", 0, false)
			if err != nil || res.Action != "updated" {
				t.Fatalf("%+v %v", res, err)
			}
			got := v.raw(t, p)
			if !strings.HasPrefix(got, above+memory.LessonsStart) || !strings.HasSuffix(got, memory.LessonsEnd+below) {
				t.Errorf("text outside the block changed:\n%q", got)
			}
			if strings.Contains(got, "stale text") || !strings.Contains(got, "Always refresh") {
				t.Errorf("block not replaced:\n%q", got)
			}
			if eol == "\r\n" && strings.Contains(strings.ReplaceAll(got, "\r\n", ""), "\n") {
				t.Errorf("a bare LF in a CRLF file:\n%q", got)
			}
		})
	}
}

func TestMaterializeAppendsToFileWithoutMarkers(t *testing.T) {
	v := lessonVault(t)
	p := memory.LessonsPath(v.MemoryRoot(), "obs")
	human := "# Mine\n\nKeep me.\n"
	v.putRaw(t, p, human)
	res, err := v.MaterializeLessons(context.Background(), "obs", 0, false)
	if err != nil || res.Action != "updated" {
		t.Fatalf("%+v %v", res, err)
	}
	if got := v.raw(t, p); !strings.HasPrefix(got, human) || !strings.Contains(got, memory.LessonsStart) {
		t.Errorf("%q", got)
	}
}

func TestMaterializeSecondRunUnchanged(t *testing.T) {
	v := lessonVault(t)
	first, err := v.MaterializeLessons(context.Background(), "obs", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(v.Root(), filepath.FromSlash(first.Path))
	old := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	if err := os.Chtimes(p, old, old); err != nil {
		t.Fatal(err)
	}
	before := v.raw(t, first.Path)
	second, err := v.MaterializeLessons(context.Background(), "obs", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if second.Action != "unchanged" || second.Version != first.Version {
		t.Errorf("%+v vs %+v", second, first)
	}
	st, err := os.Stat(p)
	if err != nil || !st.ModTime().Equal(old) {
		t.Errorf("the file was written: %v", err)
	}
	if v.raw(t, first.Path) != before {
		t.Error("content changed")
	}
	// A new lesson makes the next run an update.
	v.now = t0.Add(5 * time.Hour)
	v.save(t, SaveRequest{Project: "obs", Title: "Fresh", Type: "bug", Content: "x", Outcome: "dead_end"})
	third, err := v.MaterializeLessons(context.Background(), "obs", 0, false)
	if err != nil || third.Action != "updated" || third.Lessons != 3 {
		t.Errorf("%+v %v", third, err)
	}
}

func TestMaterializeRefusesBadMarkers(t *testing.T) {
	s, e := memory.LessonsStart, memory.LessonsEnd
	cases := map[string]string{
		"start only":      "# T\n" + s + "\nx\n",
		"end only":        "# T\n" + e + "\n",
		"end before":      e + "\nx\n" + s + "\n",
		"repeated":        s + "\na\n" + e + "\n" + s + "\nb\n" + e + "\n",
		"nested":          s + "\n" + s + "\n" + e + "\n" + e + "\n",
		"fenced":          "```\n" + s + "\nx\n" + e + "\n```\n",
		"inline code":     "see `" + s + "` here\n" + s + "\n" + e + "\n",
		"shares its line": "text " + s + "\nx\n" + e + "\n",
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			v := lessonVault(t)
			p := memory.LessonsPath(v.MemoryRoot(), "obs")
			v.putRaw(t, p, content)
			res, err := v.MaterializeLessons(context.Background(), "obs", 0, false)
			if err == nil {
				t.Fatalf("no error: %+v", res)
			}
			if v.raw(t, p) != content {
				t.Errorf("the file changed: %q", v.raw(t, p))
			}
			if strings.Contains(err.Error(), v.Root()) {
				t.Errorf("absolute path in %v", err)
			}
		})
	}
}

func TestMaterializeDryRun(t *testing.T) {
	v := lessonVault(t)
	p := memory.LessonsPath(v.MemoryRoot(), "obs")
	res, err := v.MaterializeLessons(context.Background(), "obs", 0, true)
	if err != nil {
		t.Fatal(err)
	}
	if !res.DryRun || res.Action != "would_create" || res.Block == "" || res.Lessons != 2 {
		t.Fatalf("%+v", res)
	}
	if _, err := os.Stat(filepath.Join(v.Root(), filepath.FromSlash(p))); !os.IsNotExist(err) {
		t.Errorf("a dry run created the file: %v", err)
	}
	v.putRaw(t, p, "# Mine\n")
	res, err = v.MaterializeLessons(context.Background(), "obs", 0, true)
	if err != nil || res.Action != "would_update" || v.raw(t, p) != "# Mine\n" {
		t.Errorf("%+v %v", res, err)
	}
	if _, err = v.MaterializeLessons(context.Background(), "obs", 0, false); err != nil {
		t.Fatal(err)
	}
	res, err = v.MaterializeLessons(context.Background(), "obs", 0, true)
	if err != nil || res.Action != "unchanged" {
		t.Errorf("dry run of an up-to-date file: %+v %v", res, err)
	}
}

func TestMaterializeReadOnlyRefused(t *testing.T) {
	// The memory root may not sit inside a read-only folder, so the only way
	// lessons.md lands in one is a symlink: lessons.md points into raw/.
	v := lessonVault(t, WithReadOnlyFolders([]string{"raw"}))
	frozen := "# Frozen\n"
	v.putRaw(t, "raw/frozen.md", frozen)
	if err := os.MkdirAll(filepath.Join(v.Root(), "memory", "obs"), 0o755); err != nil {
		t.Fatal(err)
	}
	mustSymlink(t, filepath.Join(v.Root(), "raw", "frozen.md"), filepath.Join(v.Root(), "memory", "obs", "lessons.md"))
	for _, dry := range []bool{false, true} {
		_, err := v.MaterializeLessons(context.Background(), "obs", 0, dry)
		if err == nil || !strings.Contains(err.Error(), "read-only") {
			t.Fatalf("dry=%v: err = %v", dry, err)
		}
		if strings.Contains(err.Error(), v.Root()) {
			t.Errorf("absolute path in %v", err)
		}
		if v.raw(t, "raw/frozen.md") != frozen {
			t.Error("the read-only file changed")
		}
	}
}

func TestMaterializeRequiresProject(t *testing.T) {
	v := newMemVault(t)
	if _, err := v.MaterializeLessons(context.Background(), "  ", 0, false); err == nil {
		t.Error("an empty project must be refused")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := v.MaterializeLessons(ctx, "obs", 0, false); err == nil {
		t.Error("a cancelled context must be refused")
	}
}

func TestMaterializeNeverRunsFromSave(t *testing.T) {
	v := newMemVault(t)
	v.save(t, SaveRequest{Project: "obs", Title: "Oops", Type: "decision", Content: "x", Outcome: "corrected", Correction: "fix"})
	if _, err := os.Stat(filepath.Join(v.Root(), filepath.FromSlash(memory.LessonsPath(v.MemoryRoot(), "obs")))); !os.IsNotExist(err) {
		t.Errorf("save_memory created lessons.md: %v", err)
	}
}

func TestMaterializedFileIsNotAMemory(t *testing.T) {
	v := lessonVault(t)
	if _, err := v.MaterializeLessons(context.Background(), "obs", 0, false); err != nil {
		t.Fatal(err)
	}
	page, err := v.SearchMemory(context.Background(), SearchRequest{Query: "refresh index", Filter: index.Filter{Project: "obs"}, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range page.Hits {
		if strings.HasSuffix(h.Path, "lessons.md") {
			t.Errorf("lessons.md was returned as a memory: %+v", h)
		}
	}
	res, err := v.MaterializeLessons(context.Background(), "obs", 0, false)
	if err != nil || res.Action != "unchanged" || res.Total != 2 {
		t.Errorf("the file fed itself: %+v %v", res, err)
	}
}

func TestMaterializeRace(t *testing.T) {
	testvault.SkipIfShort(t, "subprocesses racing on materialize_lessons")
	root := t.TempDir()
	v, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if _, err := v.SaveMemory(context.Background(), SaveRequest{Project: "race", Title: fmt.Sprintf("L%d", i), Type: "decision", Content: "x", Outcome: "dead_end"}, ""); err != nil {
			t.Fatal(err)
		}
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	barrier := filepath.Join(t.TempDir(), "go")
	var procs []*exec.Cmd
	var outs []*bufio.Reader
	for i := 0; i < 2; i++ {
		cmd := exec.Command(exe, "-test.run=^TestLessonsHelperProcess$")
		cmd.Env = append(os.Environ(), lessonsHelperEnv+"="+root, lessonsBarrierEnv+"="+barrier)
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
		procs, outs = append(procs, cmd), append(outs, bufio.NewReader(stdout))
	}
	for i, o := range outs {
		if line, _ := o.ReadString('\n'); line != "ready\n" {
			t.Fatalf("helper %d not ready: %q", i, line)
		}
	}
	if err := os.WriteFile(barrier, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := range procs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var rest strings.Builder
			for {
				line, err := outs[i].ReadString('\n')
				rest.WriteString(line)
				if err != nil {
					break
				}
			}
			_ = procs[i].Wait()
			if strings.Contains(rest.String(), "error:") {
				t.Errorf("helper %d: %s", i, rest.String())
			}
		}()
	}
	wg.Wait()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(memory.LessonsPath("", "race"))))
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	if strings.Count(got, memory.LessonsStart) != 1 || strings.Count(got, memory.LessonsEnd) != 1 {
		t.Errorf("markers duplicated:\n%s", got)
	}
	for i := 0; i < 5; i++ {
		if c := strings.Count(got, fmt.Sprintf("L%d", i)); c != 1 {
			t.Errorf("L%d appears %d times", i, c)
		}
	}
}

// Two project names with one slug share one lessons.md; writing it for either
// would overwrite the other's block, so it is refused with nothing written.
func TestMaterializeRefusesSharedSlug(t *testing.T) {
	v := newMemVault(t)
	v.save(t, SaveRequest{Project: "My App", Title: "A", Type: "decision", Content: "x", Outcome: "corrected", Correction: "first project"})
	v.now = t0.Add(time.Hour)
	v.save(t, SaveRequest{Project: "my-app", Title: "B", Type: "decision", Content: "x", Outcome: "corrected", Correction: "second project"})
	for _, project := range []string{"My App", "my-app"} {
		for _, dry := range []bool{false, true} {
			_, err := v.MaterializeLessons(context.Background(), project, 0, dry)
			if err == nil {
				t.Fatalf("%q dry=%v: no error", project, dry)
			}
			for _, want := range []string{"My App", "my-app", "distinct"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("%q: error lacks %q: %v", project, want, err)
				}
			}
		}
	}
	if _, err := os.Stat(filepath.Join(v.Root(), filepath.FromSlash(memory.LessonsPath(v.MemoryRoot(), "my-app")))); !os.IsNotExist(err) {
		t.Errorf("lessons.md was written: %v", err)
	}
	if _, err := v.MaterializeLessons(context.Background(), "other thing", 0, true); err != nil {
		t.Errorf("an unrelated project is refused: %v", err)
	}
}
