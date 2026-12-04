package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/testvault"
)

// The end-to-end performance run of the phase 6 report (docs/performance.md).
// It builds the real binary, starts it over stdio on a generated 10,000-note
// vault, and calls ten representative tools the way a client does. It is
// skipped unless OBSIDIAN_MCP_E2E=1, because it builds a binary and generates
// a large vault:
//
//	OBSIDIAN_MCP_E2E=1 go test -run TestE2EStdio -v ./cmd/obsidian-mcp
//
// The numbers are logged, not gated: the gates of the report are
// TestBudgets10k and TestMemoryBudgets10k. The test fails only when a call
// returns an error or a response over the hard cap.

const e2eHardCap = 102400

type e2eClient struct {
	t   *testing.T
	in  io.WriteCloser
	out *bufio.Reader
	id  int
}

// call sends one request and returns its result and the size of the
// response line on the wire.
func (c *e2eClient) call(method string, params any) (json.RawMessage, int) {
	c.t.Helper()
	c.id++
	req := map[string]any{"jsonrpc": "2.0", "id": c.id, "method": method}
	if params != nil {
		req["params"] = params
	}
	b, err := json.Marshal(req)
	if err != nil {
		c.t.Fatal(err)
	}
	if _, err := c.in.Write(append(b, '\n')); err != nil {
		c.t.Fatal(err)
	}
	for {
		line, err := c.out.ReadBytes('\n')
		if err != nil {
			c.t.Fatalf("%s: reading the response: %v", method, err)
		}
		var resp struct {
			ID     *int            `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(line, &resp); err != nil {
			c.t.Fatalf("%s: a line of stdout is not JSON-RPC: %q", method, line)
		}
		if resp.ID == nil || *resp.ID != c.id {
			continue // a notification
		}
		if resp.Error != nil {
			c.t.Fatalf("%s: %s", method, resp.Error.Message)
		}
		return resp.Result, len(line) - 1
	}
}

// tool calls one tool and returns the elapsed time and the wire size.
func (c *e2eClient) tool(name string, args map[string]any) (time.Duration, int) {
	c.t.Helper()
	start := time.Now()
	res, size := c.call("tools/call", map[string]any{"name": name, "arguments": args})
	d := time.Since(start)
	var r struct {
		IsError bool `json:"isError"`
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(res, &r); err != nil {
		c.t.Fatalf("%s: %v", name, err)
	}
	if r.IsError {
		msg := ""
		if len(r.Content) > 0 {
			msg = r.Content[0].Text
		}
		c.t.Fatalf("%s failed: %s", name, msg)
	}
	if size > e2eHardCap {
		c.t.Errorf("%s: response of %d bytes is over the hard cap of %d", name, size, e2eHardCap)
	}
	return d, size
}

func TestE2EStdio(t *testing.T) {
	if os.Getenv("OBSIDIAN_MCP_E2E") != "1" {
		t.Skip("set OBSIDIAN_MCP_E2E=1 to run the end-to-end performance run")
	}
	bin := filepath.Join(t.TempDir(), "obsidian-mcp")
	build := exec.Command("go", "build", "-trimpath", "-o", bin, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	if fi, err := os.Stat(bin); err == nil {
		t.Logf("binary: %.1f MB (this platform, no -s -w)", float64(fi.Size())/(1<<20))
	}

	root := t.TempDir()
	st := testvault.Generate(t, root, testvault.Options{Notes: 10000, Folders: 100, Seed: 1, Linked: true})
	if len(st.Hubs) == 0 {
		t.Fatal("the generated vault has no hub")
	}
	hub := st.Hubs[0]
	editPath, heading := noteWithHeading(t, root, hub)

	// Process start to the first tools/list: start the process, initialize,
	// list. The clock stops when the list has been read.
	start := time.Now()
	cmd := exec.Command(bin, "--vault", root)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = io.Discard
	cmd.Env = append(os.Environ(), "OBSIDIAN_MCP_NO_UPDATE_CHECK=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { in.Close(); _ = cmd.Wait() })
	c := &e2eClient{t: t, in: in, out: bufio.NewReaderSize(stdout, 1<<20)}

	c.call("initialize", map[string]any{"protocolVersion": "2024-11-05", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	if _, err := in.Write([]byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n")); err != nil {
		t.Fatal(err)
	}
	res, listBytes := c.call("tools/list", nil)
	toFirstList := time.Since(start)
	var list struct {
		Tools []json.RawMessage `json:"tools"`
	}
	if err := json.Unmarshal(res, &list); err != nil {
		t.Fatal(err)
	}
	t.Logf("process start to first tools/list: %v; %d tools, %d bytes on the wire", toFirstList.Round(time.Millisecond), len(list.Tools), listBytes)

	seq := 0
	type probe struct {
		name string
		args func() map[string]any
	}
	probes := []probe{
		{"search_notes", func() map[string]any { return map[string]any{"query": "token memory decision", "limit": 10} }},
		{"query_graph", func() map[string]any {
			return map[string]any{"query": "token memory decision", "depth": 2, "max_tokens": 2000}
		}},
		{"get_neighbors", func() map[string]any { return map[string]any{"path": hub, "depth": 1} }},
		{"get_neighbors depth 2", func() map[string]any { return map[string]any{"path": hub, "depth": 2} }},
		{"list_vault_files tags", func() map[string]any { return map[string]any{"tags": []string{"topic002"}} }},
		{"get_note_metadata", func() map[string]any { return map[string]any{"path": hub} }},
		{"get_vault_overview", func() map[string]any { return map[string]any{"top": 10} }},
		{"get_orphaned_notes", func() map[string]any { return map[string]any{} }},
		{"edit_section", func() map[string]any {
			seq++
			return map[string]any{"path": editPath, "heading": heading, "mode": "append", "content": fmt.Sprintf("Edit %d.", seq)}
		}},
		{"save_memory", func() map[string]any {
			seq++
			return map[string]any{"project": "e2e", "type": "decision", "title": fmt.Sprintf("E2E memory %d", seq), "content": "A decision recorded by the end-to-end run."}
		}},
	}
	toolName := func(label string) string { return strings.SplitN(label, " ", 2)[0] }

	t.Logf("%-26s %10s %10s %8s", "tool (10,000 notes)", "first", "median/15", "bytes")
	for i, p := range probes {
		first, size := c.tool(toolName(p.name), p.args())
		if i == 0 {
			t.Logf("(the first call of the process pays the cold index build: %v)", first.Round(time.Millisecond))
		}
		var ds []time.Duration
		for range 15 {
			d, _ := c.tool(toolName(p.name), p.args())
			ds = append(ds, d)
		}
		sort.Slice(ds, func(a, b int) bool { return ds[a] < ds[b] })
		t.Logf("%-26s %10v %10v %8d", p.name, first.Round(10*time.Microsecond), ds[len(ds)/2].Round(10*time.Microsecond), size)
	}
}

// noteWithHeading returns a note (not the hub) that has a "## " heading and
// the text of that heading, so edit_section has a section to append to.
func noteWithHeading(t *testing.T, root, not string) (string, string) {
	t.Helper()
	var path, heading string
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || path != "" || d.IsDir() || !strings.HasSuffix(p, ".md") {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if rel == not {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for _, l := range strings.Split(string(b), "\n") {
			if h, ok := strings.CutPrefix(l, "## "); ok && strings.TrimSpace(h) != "" {
				path, heading = rel, strings.TrimSpace(h)
				return nil
			}
		}
		return nil
	})
	if err != nil || path == "" {
		t.Fatalf("no note with a ## heading: %v", err)
	}
	return path, heading
}
