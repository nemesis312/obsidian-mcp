package tools_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An AGENTS.md that is a symlink to a file outside the vault cannot be read by
// get_note, so the overview must not send the caller there.
func TestOverviewAgentsMDSymlinkOutside(t *testing.T) {
	e := newEnv(t)
	outside := filepath.Join(t.TempDir(), "agents.md")
	if err := os.WriteFile(outside, []byte("# outside\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(e.root, "AGENTS.md")); err != nil {
		t.Skipf("symlinks are not available: %v", err)
	}
	out := e.mustCall("get_vault_overview", map[string]any{})
	var o struct {
		Conventions struct {
			AgentsMD bool   `json:"agents_md_in_vault"`
			ReadWith string `json:"read_with"`
		} `json:"conventions"`
	}
	if err := json.Unmarshal([]byte(out), &o); err != nil {
		t.Fatal(err)
	}
	if o.Conventions.AgentsMD || o.Conventions.ReadWith != "get_agent_guide" {
		t.Errorf("conventions = %+v, want the guide tool for a file get_note cannot read", o.Conventions)
	}
}

// Projects that differ only in Unicode form or case count once.
func TestOverviewMemoryProjectsFoldLikeTheFilter(t *testing.T) {
	e := newEnv(t)
	e.write("a.md", "---\nproject: Café\ntype: bug\n---\nx\n")  // NFC
	e.write("b.md", "---\nproject: Café\ntype: bug\n---\nx\n") // NFD
	e.write("c.md", "---\nproject: CAFÉ\ntype: bug\n---\nx\n")
	var o struct {
		Memory struct{ Notes, Projects int } `json:"memory"`
	}
	if err := json.Unmarshal([]byte(e.mustCall("get_vault_overview", map[string]any{})), &o); err != nil {
		t.Fatal(err)
	}
	if o.Memory.Notes != 3 || o.Memory.Projects != 1 {
		t.Errorf("memory = %+v, want 3 notes in 1 project", o.Memory)
	}
}

func TestStaleDefaultCutoffIsSaidSo(t *testing.T) {
	e := newEnv(t)
	p := e.page("list_stale_notes", map[string]any{})
	if !p.hasNote("start of the UTC day") {
		t.Errorf("notes = %v", p.notes())
	}
	if d := e.s.GetTool("list_stale_notes").Tool.Description; !strings.Contains(d, "start of the UTC day 90 days ago") {
		t.Error("the description does not say the default cutoff is a UTC day start")
	}
	if !strings.HasSuffix(p.str("before"), "T00:00:00Z") {
		t.Errorf("before = %q, want a UTC midnight", p.str("before"))
	}
}

func TestListUningestedSourcesNarrowedFolder(t *testing.T) {
	e := newROEnv(t, []string{"raw", "inbox"})
	e.write("inbox/x.md", "# X\n")
	e.write("w3.md", "[[inbox/x]]\n")
	if err := os.MkdirAll(filepath.Join(e.root, "raw", "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	folders := func(p gpage) []string {
		var f []string
		_ = json.Unmarshal(p.obj["folders"], &f)
		return f
	}
	// A narrowed folder: folders names it, and an empty one says it has no files.
	p := e.page("list_uningested_sources", map[string]any{"folder": "raw/empty"})
	if f := folders(p); len(f) != 1 || f[0] != "raw/empty" {
		t.Errorf("folders = %v, want [raw/empty]", f)
	}
	if !p.hasNote("has no files") || p.hasNote("is linked") {
		t.Errorf("notes = %v", p.notes())
	}
	// A folder whose files are all linked says that.
	p = e.page("list_uningested_sources", map[string]any{"folder": "inbox"})
	if !p.hasNote("linked") || p.hasNote("no files") {
		t.Errorf("inbox notes = %v", p.notes())
	}
	// Not narrowed: both folders.
	if f := folders(e.page("list_uningested_sources", map[string]any{})); len(f) != 2 {
		t.Errorf("folders = %v, want both read-only folders", f)
	}
}
