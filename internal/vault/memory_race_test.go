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

	"github.com/nemesis312/obsidian-mcp/v2/internal/testvault"
)

const (
	saveHelperEnv  = "OBSIDIAN_MCP_SAVE_HELPER" // "save" or "move"
	saveVaultEnv   = "OBSIDIAN_MCP_SAVE_VAULT"
	saveBarrierEnv = "OBSIDIAN_MCP_SAVE_BARRIER"
	saveTagEnv     = "OBSIDIAN_MCP_SAVE_TAG"
	saveRounds     = 25
)

// TestSaveHelperProcess is not a real test: it is the body of the helper
// processes of the race tests.
func TestSaveHelperProcess(t *testing.T) {
	mode := os.Getenv(saveHelperEnv)
	if mode == "" {
		t.Skip("helper process only")
	}
	fail := func(format string, a ...any) {
		fmt.Fprintf(os.Stdout, "error: "+format+"\n", a...)
		os.Exit(2)
	}
	v, err := New(os.Getenv(saveVaultEnv))
	if err != nil {
		fail("%v", err)
	}
	fmt.Fprintln(os.Stdout, "ready")
	barrier := os.Getenv(saveBarrierEnv)
	deadline := time.Now().Add(30 * time.Second)
	for {
		if _, err := os.Stat(barrier); err == nil {
			break
		}
		if time.Now().After(deadline) {
			fail("no barrier")
		}
		time.Sleep(time.Millisecond)
	}
	tag := os.Getenv(saveTagEnv)
	switch mode {
	case "save":
		created := 0
		for i := 0; i < saveRounds; i++ {
			r := SaveRequest{Project: "race", Title: "Shared Note", Type: "note", Content: fmt.Sprintf("entry-%s-%02d", tag, i)}
			var res SaveResult
			for try := 0; ; try++ {
				res, err = v.SaveMemory(context.Background(), r, "")
				if errors.Is(err, ErrBusy) && try < 20 {
					continue
				}
				break
			}
			if err != nil {
				fail("round %d: %v", i, err)
			}
			if res.Action == "created" {
				created++
			}
		}
		fmt.Fprintf(os.Stdout, "created=%d\n", created)
	case "move":
		ctx := context.Background()
		cur := ""
		for i := 0; i < 400 && cur == ""; i++ {
			files, _ := v.ListFiles()
			for _, f := range files {
				if !strings.HasPrefix(f, "park/") {
					cur = f
				}
			}
			if cur == "" {
				time.Sleep(5 * time.Millisecond)
			}
		}
		if cur == "" {
			fail("no note to move")
		}
		for i := 0; i < saveRounds; i++ {
			dest := fmt.Sprintf("park/%s-%d.md", tag, i%2)
			var res MoveResult
			for try := 0; ; try++ {
				res, err = v.MoveNote(ctx, cur, dest, "", false)
				if errors.Is(err, ErrBusy) && try < 20 {
					continue
				}
				break
			}
			if err != nil {
				fail("move %d (%s -> %s): %v", i, cur, dest, err)
			}
			cur = res.To
			time.Sleep(time.Millisecond)
		}
		fmt.Fprintf(os.Stdout, "moved=%d\n", saveRounds)
	}
	os.Exit(0)
}

type helperSpec struct{ mode, tag string }

// runHelpers starts one helper process per spec, releases them together
// through a barrier file and returns their output.
func runHelpers(t *testing.T, root string, specs ...helperSpec) []string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	barrier := filepath.Join(t.TempDir(), "go")
	type proc struct {
		cmd *exec.Cmd
		out *bufio.Reader
	}
	var procs []proc
	for _, s := range specs {
		cmd := exec.Command(exe, "-test.run=^TestSaveHelperProcess$")
		cmd.Env = append(os.Environ(), saveHelperEnv+"="+s.mode, saveVaultEnv+"="+root, saveBarrierEnv+"="+barrier, saveTagEnv+"="+s.tag)
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
		procs = append(procs, proc{cmd, bufio.NewReader(stdout)})
	}
	for i, p := range procs {
		line, _ := p.out.ReadString('\n')
		if line != "ready\n" {
			t.Fatalf("helper %d not ready: %q", i, line)
		}
	}
	if err := os.WriteFile(barrier, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	outs := make([]string, len(procs))
	var wg sync.WaitGroup
	for i, p := range procs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var b strings.Builder
			for {
				line, err := p.out.ReadString('\n')
				b.WriteString(line)
				if err != nil {
					break
				}
			}
			_ = p.cmd.Wait()
			outs[i] = b.String()
		}()
	}
	wg.Wait()
	for i, o := range outs {
		if strings.Contains(o, "error:") {
			t.Fatalf("helper %d: %s", i, o)
		}
	}
	return outs
}

func sumCreated(t *testing.T, outs []string) int {
	t.Helper()
	n := 0
	for _, o := range outs {
		var c int
		if _, err := fmt.Sscanf(strings.TrimSpace(o), "created=%d", &c); err == nil {
			n += c
		}
	}
	return n
}

// checkOneNote asserts the vault holds exactly one "Shared Note" memory with
// every entry the given tags wrote, once, and parseable frontmatter.
func checkOneNote(t *testing.T, root string, tags ...string) {
	t.Helper()
	v, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	files, err := v.ListFiles()
	if err != nil || len(files) != 1 {
		t.Fatalf("notes = %v, err = %v", files, err)
	}
	got := v.raw2(t, files[0])
	fm := fmOf(t, got)
	if fmStr(fm["id"]) != "race-shared-note" || fmStr(fm["project"]) != "race" {
		t.Errorf("frontmatter: %v", fm)
	}
	for _, tag := range tags {
		for i := 0; i < saveRounds; i++ {
			e := fmt.Sprintf("entry-%s-%02d", tag, i)
			if c := strings.Count(got, e); c != 1 {
				t.Errorf("%s appears %d times", e, c)
			}
		}
	}
	if strings.Count(got, "\n## Updates\n") != 1 {
		t.Errorf("want one ## Updates section:\n%s", got)
	}
}

func (v *Vault) raw2(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(v.Root(), filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestTwoProcessesSaveSameMemoryOneNote(t *testing.T) {
	testvault.SkipIfShort(t, "two real processes saving into one vault")
	root := t.TempDir()
	outs := runHelpers(t, root, helperSpec{"save", "a"}, helperSpec{"save", "b"})
	if n := sumCreated(t, outs); n != 1 {
		t.Errorf("created returned %d times across both processes, want 1 (%q)", n, outs)
	}
	checkOneNote(t, root, "a", "b")
}

func TestSaveRacesMove(t *testing.T) {
	root := t.TempDir()
	// The note exists before the race starts, so the mover has something to move.
	v, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.SaveMemory(context.Background(), SaveRequest{Project: "race", Title: "Shared Note", Type: "note", Content: "seed"}, ""); err != nil {
		t.Fatal(err)
	}
	outs := runHelpers(t, root, helperSpec{"save", "s"}, helperSpec{"move", "m"})
	if n := sumCreated(t, outs[:1]); n != 0 {
		t.Errorf("a save created a second note: created=%d", n)
	}
	checkOneNote(t, root, "s")
}

func TestSaveAfterMidnightCrossing(t *testing.T) {
	v := newMemVault(t)
	v.now = time.Date(2026, 12, 1, 23, 59, 58, 0, time.UTC)
	r := SaveRequest{Project: "obs", Title: "Late Night", Type: "decision", Content: "before midnight"}
	a := v.save(t, r)
	v.now = time.Date(2026, 12, 2, 0, 0, 2, 0, time.UTC)
	r.Content = "after midnight"
	b := v.save(t, r)
	if a.Action != "created" || b.Action != "updated" || a.Path != b.Path || countMd(t, v.Vault) != 1 {
		t.Fatalf("%+v then %+v", a, b)
	}
	if !strings.Contains(a.Path, "2026-12-01-late-night") {
		t.Errorf("the file keeps its creation date: %s", a.Path)
	}
}
