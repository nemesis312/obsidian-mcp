//go:build unix

package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A FIFO in raw is skipped and reported; reading it would block the checker
// forever.
func TestCheckerSkipsFIFOInRaw(t *testing.T) {
	w := prepareWorkspace(t)
	fifo := filepath.Join(w.vault, "raw", "demo", "pipe.md")
	if err := syscall.Mkfifo(fifo, 0o644); err != nil {
		t.Skipf("no mkfifo: %v", err)
	}
	// Release a reader stuck on the FIFO when the test ends.
	t.Cleanup(func() {
		if f, err := os.OpenFile(fifo, os.O_RDWR, 0); err == nil {
			f.Close()
		}
	})
	type out struct {
		r   Result
		err error
	}
	done := make(chan out, 1)
	go func() {
		res, err := Run(freshConfig(w))
		var o out
		o.err = err
		for _, r := range res {
			if r.Name == rawCheck {
				o.r = r
			}
		}
		done <- o
	}()
	select {
	case o := <-done:
		if o.err != nil {
			t.Fatal(o.err)
		}
		if !o.r.OK() {
			t.Errorf("a skipped FIFO is not a failure: %s", o.r.Detail)
		}
		if len(o.r.Notes) != 1 || !strings.Contains(o.r.Notes[0], `"raw/demo/pipe.md"`) {
			t.Errorf("the skip must be reported: %q", o.r.Notes)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the checker hung on a FIFO in raw")
	}
}
