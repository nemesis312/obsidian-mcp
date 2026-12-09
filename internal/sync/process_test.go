package sync

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

const childMode = "OBS_SYNC_TEST_CHILD"

func TestGitRunnerBoundsOutput(t *testing.T) {
	cmd := testChild(t.Context(), "flood")
	out := limitedOutput{remaining: 1024}
	cmd.Stdout = &out
	cmd.WaitDelay = 2 * time.Second
	if err := runProcess(t.Context(), cmd); err == nil || !out.exceeded || out.buf.Len() != 1024 {
		t.Fatalf("stdout cap: %v, captured %d bytes, overflow %v", err, out.buf.Len(), out.exceeded)
	}
}

func TestGitRunnerCancelsDescendant(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := testChild(ctx, "parent", dir)
	cmd.WaitDelay = 2 * time.Second
	errors := make(chan error, 1)
	go func() { errors <- runProcess(ctx, cmd) }()

	until := time.NewTimer(5 * time.Second)
	defer until.Stop()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		if _, err := os.Stat(filepath.Join(dir, "ready")); err == nil {
			break
		}
		select {
		case err := <-errors:
			t.Fatalf("parent exited before the descendant started: %v", err)
		case <-until.C:
			t.Fatal("descendant did not start")
		case <-tick.C:
		}
	}
	cancel()
	select {
	case err := <-errors:
		if err == nil {
			t.Fatal("expected cancellation failure")
		}
	case <-time.After(4 * time.Second):
		t.Fatal("runner did not return after cancellation")
	}
	// A surviving child will write the marker immediately when released.
	if err := os.WriteFile(filepath.Join(dir, "release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(400 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(dir, "alive")); !os.IsNotExist(err) {
		t.Fatal("descendant survived group cancellation")
	}
}

func testChild(ctx context.Context, mode string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, os.Args[0], append([]string{"-test.run=^TestSyncChildProcess$", "--"}, args...)...)
	cmd.Env = append(os.Environ(), childMode+"="+mode)
	return cmd
}

func TestSyncChildProcess(t *testing.T) {
	switch os.Getenv(childMode) {
	case "flood":
		_, err := io.Copy(os.Stdout, bytes.NewReader(make([]byte, 1<<20)))
		if err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	case "parent":
		cmd := testChild(t.Context(), "descendant", os.Args[len(os.Args)-1])
		if err := cmd.Run(); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	case "descendant":
		dir := os.Args[len(os.Args)-1]
		if err := os.WriteFile(filepath.Join(dir, "ready"), nil, 0o600); err != nil {
			os.Exit(2)
		}
		for deadline := time.Now().Add(6 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if _, err := os.Stat(filepath.Join(dir, "release")); err == nil {
				if err := os.WriteFile(filepath.Join(dir, "alive"), nil, 0o600); err != nil {
					os.Exit(2)
				}
				os.Exit(0)
			}
		}
		os.Exit(1)
	}
}
