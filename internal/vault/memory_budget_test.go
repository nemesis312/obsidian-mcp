package vault

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
	"github.com/nemesis312/obsidian-mcp/v2/internal/testvault"
)

// memRow is one operation of the phase 5 budget table (plan, Task 13).
type memRow struct {
	budgetRow
	// Disk marks a gate dominated by the stat walk or file writes: it goes
	// through testvault.CheckDuration (logged, not enforced, on Windows).
	Disk bool
	// Per divides a Run that repeats the operation Per times.
	Per int
}

// The phase 5 budgets on a 10,000-note vault with 1,000 memories of project
// "bench" (50 of them lessons) and 10,000 files in the read-only folder raw:
// the median of 15 runs of each operation must stay under its gate. The table
// is logged for the PR.
func TestMemoryBudgets10k(t *testing.T) {
	if testing.Short() {
		t.Skip("generates 10,000 notes")
	}
	root := t.TempDir()
	st := testvault.Generate(t, root, testvault.Options{Notes: benchNotes, Folders: benchFolders, Seed: 1, Linked: true})
	if st.Notes != benchNotes {
		t.Fatalf("generator wrote %d notes", st.Notes)
	}
	mems := testvault.AddMemories(t, root, testvault.MemoryOptions{Project: "bench", N: 1000, LessonEvery: 20})
	if mems.Lessons != 50 {
		t.Fatalf("%d lessons", mems.Lessons)
	}
	rawDir := filepath.Join(root, "raw")
	if err := os.MkdirAll(rawDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10000; i++ {
		if err := os.WriteFile(filepath.Join(rawDir, fmt.Sprintf("f%05d.pdf", i)), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(root, "wiki"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "wiki", "index.md"), []byte("[[f00001.pdf]] [[f00002.pdf]]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	v, err := New(root, WithReadOnlyFolders([]string{"raw"}))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// Heap first: nothing else of this test is alive yet.
	var m0, m1 runtime.MemStats
	runtime.GC()
	runtime.GC()
	runtime.ReadMemStats(&m0)
	ix, err := index.Build(v)
	if err != nil {
		t.Fatal(err)
	}
	runtime.GC()
	runtime.GC()
	runtime.ReadMemStats(&m1)
	heapMB := float64(int64(m1.HeapAlloc)-int64(m0.HeapAlloc)) / (1 << 20)
	if got := len(ix.NotePaths()); got < benchNotes+1000 {
		t.Fatalf("index holds %d notes", got)
	}
	if _, err := v.freshIndex(); err != nil { // warm the vault's own index
		t.Fatal(err)
	}
	if ids := ix.ByID(mems.FirstID); len(ids) != 1 || ids[0] != mems.First {
		t.Fatalf("ByID(%q) = %v", mems.FirstID, ids)
	}

	ms, us := time.Millisecond, time.Microsecond
	nextUpd, nextNew := 0, 0
	rows := []memRow{
		{budgetRow: budgetRow{Name: "save_memory, existing id, additive update, end to end", Target: 90 * ms, Gate: 400 * ms, Run: func() error {
			nextUpd++
			// memory number 7k has type decision (memoryTypes has 7 entries).
			n := 7 * (nextUpd + 1)
			res, err := v.SaveMemory(ctx, SaveRequest{Project: "bench", Type: "decision", ID: fmt.Sprintf("bench-m%05d", n),
				Title: fmt.Sprintf("Memory %05d token decision", n), Content: fmt.Sprintf("budget update %d", nextUpd)}, "")
			if err == nil {
				err = need(res.Action == "updated", "action "+res.Action)
			}
			return err
		}}, Disk: true},
		{budgetRow: budgetRow{Name: "save_memory, new memory, end to end", Target: 90 * ms, Gate: 400 * ms, Run: func() error {
			nextNew++
			res, err := v.SaveMemory(ctx, SaveRequest{Project: "bench", Type: "decision", Title: fmt.Sprintf("Budget new memory %d", nextNew),
				Content: "a brand new memory"}, "")
			if err == nil {
				err = need(res.Action == "created", "action "+res.Action)
			}
			return err
		}}, Disk: true},
		{budgetRow: budgetRow{Name: "ByID lookup", Target: 10 * us, Gate: 1 * ms, Run: func() error {
			for i := 0; i < 1000; i++ {
				if got := ix.ByID(fmt.Sprintf("bench-m%05d", i%1000)); len(got) != 1 {
					return fmt.Errorf("ByID = %v", got)
				}
			}
			return nil
		}}, Per: 1000},
		{budgetRow: budgetRow{Name: "get_session_context, engine", Target: 5 * ms, Gate: 50 * ms, Engine: true, Run: func() error {
			r, err := v.SessionContext(ctx, ContextRequest{Project: "bench", MaxTokens: 4000})
			if err == nil {
				err = need(len(r.Sections) > 0, "no sections")
			}
			return err
		}}},
		{budgetRow: budgetRow{Name: "search_memory, 3 terms, engine", Target: 5 * ms, Gate: 50 * ms, Engine: true, Run: func() error {
			p, err := v.SearchMemory(ctx, SearchRequest{Query: "token memory decision", Limit: 10})
			if err == nil {
				err = need(len(p.Hits) > 0, "no hits")
			}
			return err
		}}},
		{budgetRow: budgetRow{Name: "list_stale_notes, one page, engine", Target: 10 * ms, Gate: 75 * ms, Engine: true, Run: func() error {
			p, err := v.StaleNotes(index.Filter{}, time.Date(2999, 1, 1, 0, 0, 0, 0, time.UTC), "", 100)
			if err == nil {
				err = need(len(p.Items) == 100, fmt.Sprintf("%d items", len(p.Items)))
			}
			return err
		}}},
		{budgetRow: budgetRow{Name: "list_uningested_sources, one page, 10,000 files, engine", Target: 10 * ms, Gate: 75 * ms, Engine: true, Run: func() error {
			p, err := v.UningestedSources("", "", 100)
			if err == nil {
				err = need(len(p.Items) == 100 && p.Total == 9998, fmt.Sprintf("%d items of %d", len(p.Items), p.Total))
			}
			return err
		}}},
		{budgetRow: budgetRow{Name: "materialize_lessons, 50 lessons, end to end", Target: 90 * ms, Gate: 400 * ms,
			// Each run changes a lesson, so the block is rewritten.
			Setup: func(i int) error {
				p := filepath.Join(root, filepath.FromSlash(mems.First))
				body := fmt.Sprintf("---\nid: %s\ntitle: Memory 00000 token decision\ntype: decision\nproject: bench\nstatus: active\nupdated: 2026-01-01\noutcome: corrected\ncorrection: budget correction %d\n---\n\nbody\n", mems.FirstID, i)
				if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
					return err
				}
				when := time.Now().Add(time.Duration(i+1) * time.Minute)
				return os.Chtimes(p, when, when)
			},
			Run: func() error {
				res, err := v.MaterializeLessons(ctx, "bench", 50, false)
				if err == nil {
					err = need(res.Lessons == 50 && res.Action != "unchanged", fmt.Sprintf("%d lessons, %s", res.Lessons, res.Action))
				}
				return err
			}}, Disk: true},
	}

	scale := budgetScale()
	var table strings.Builder
	fmt.Fprintf(&table, "\n%-58s %10s %10s %10s\n", "operation (10,000 notes, 1,000 memories)", "median", "target", "gate")
	for _, row := range rows {
		runs := row.Runs
		if runs == 0 {
			runs = 15
		}
		var got []time.Duration
		for i := 0; i < runs; i++ {
			if row.Setup != nil {
				if err := row.Setup(i); err != nil {
					t.Fatalf("%s: %v", row.Name, err)
				}
			}
			start := time.Now()
			if err := row.Run(); err != nil {
				t.Fatalf("%s: %v", row.Name, err)
			}
			d := time.Since(start)
			if row.Engine {
				s := time.Now()
				if _, err := v.freshIndex(); err != nil {
					t.Fatal(err)
				}
				d = max(0, d-time.Since(s))
			}
			if row.Per > 0 {
				d /= time.Duration(row.Per)
			}
			got = append(got, d)
		}
		med := median(got)
		gate := row.Gate * scale
		fmt.Fprintf(&table, "%-58s %10s %10s %10s\n", row.Name, med.Round(time.Microsecond), row.Target, gate)
		if row.Disk {
			testvault.CheckDuration(t, row.Name+": median", med, gate)
		} else if med > gate {
			t.Errorf("%s: median %v over the gate %v", row.Name, med, gate)
		}
	}
	fmt.Fprintf(&table, "%-58s %9.1fM %10s %10s\n", "retained heap of the index after a GC", heapMB, "75M", "150M")
	t.Log(table.String())
	if heapMB > 150 {
		t.Errorf("the index retains %.1f MB, gate 150 MB", heapMB)
	}
	runtime.KeepAlive(ix)
}
