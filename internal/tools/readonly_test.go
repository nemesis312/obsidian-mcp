package tools_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/server"

	"github.com/nemesis312/obsidian-mcp/v2/internal/tools"
	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"
)

const roNoteText = "---\ntitle: A\ntags: [topic]\n---\n# A\n\n## Sec\n\nbody #topic [[b]]\n"

// newROEnv is newEnv on a vault whose folders are read-only, holding
// raw/a.md (with the tag topic and a section), raw/deep/c.md and the
// writable b.md and w.md (which links b and raw/a).
func newROEnv(t *testing.T, folders []string, opts ...vault.Option) *env {
	t.Helper()
	all := append([]vault.Option{vault.WithReadOnlyFolders(folders)}, opts...)
	v, err := vault.New(t.TempDir(), all...)
	if err != nil {
		t.Fatal(err)
	}
	s := server.NewMCPServer("test", "0", tools.ServerOptions()...)
	tools.RegisterAll(s, v)
	e := &env{t: t, s: s, root: v.Root()}
	e.write("raw/a.md", roNoteText)
	e.write("raw/deep/c.md", "# C\n")
	e.write("b.md", "# B\n")
	e.write("w.md", "[[raw/a]] [[b]]\n")
	return e
}

// treeHash hashes every file and folder of the vault (names, modes of
// folders, contents), leaving out the guard's own folder.
func treeHash(t *testing.T, root string) string {
	t.Helper()
	h := sha256.New()
	var names []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		if rel == ".obsidian-mcp" {
			return filepath.SkipDir
		}
		names = append(names, rel)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(names)
	for _, rel := range names {
		fmt.Fprintf(h, "%s\x00", rel)
		fi, err := os.Lstat(filepath.Join(root, rel))
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().IsRegular() {
			b, err := os.ReadFile(filepath.Join(root, rel))
			if err != nil {
				t.Fatal(err)
			}
			h.Write(b)
		}
		fmt.Fprintf(h, "\x00%v\x00", fi.IsDir())
	}
	return hex.EncodeToString(h.Sum(nil))
}

// anyVersion is a well-formed version that matches nothing: a read-only
// refusal must come before any version check.
const anyVersion = "sha256:0123456789abcdef"

// readOnlyCases is one call per write tool (and per way into a read-only
// folder) that must be refused. A write tool without an entry fails
// TestEveryWriteToolRefusedInReadOnly, so a tool added later cannot slip by.
func readOnlyCases() map[string][]map[string]any {
	return map[string][]map[string]any{
		"create_note":        {{"path": "raw/new.md", "content": "x"}, {"path": "Raw/sub/new", "content": "x", "frontmatter": map[string]any{"k": "v"}}},
		"append_to_note":     {{"path": "raw/a.md", "content": "x"}},
		"patch_note":         {{"path": "raw/a.md", "content": "x", "expected_version": anyVersion}},
		"update_frontmatter": {{"path": "raw/a.md", "updates": map[string]any{"title": "Z"}}},
		"delete_note":        {{"path": "raw/a.md", "expected_version": anyVersion}},
		"edit_section":       {{"path": "raw/a.md", "heading": "Sec", "mode": "append", "content": "x"}},
		"move_note": {
			{"path": "raw/a.md", "new_path": "moved.md"},
			{"path": "b.md", "new_path": "raw/b.md"},
			{"path": "raw/a.md", "new_path": "moved.md", "dry_run": true},
			{"path": "b.md", "new_path": "raw/b.md", "dry_run": true},
			{"path": "raw/a.md", "new_path": "raw/A.md"},
		},
		// The memory root cannot be set inside a read-only folder, so the way in
		// is a symlink (see readOnlySetups).
		"save_memory":         {{"project": "p", "type": "decision", "title": "t", "content": "x"}},
		"materialize_lessons": {{"project": "p"}},
		// Every note holding the tag is inside the folder, so the rename
		// writes nothing; it reports the skipped notes (see
		// TestRenameTagSkipsReadOnlyTool), which is its refusal.
	}
}

// refusalOnly lists the tools whose read-only behavior is a report, not an
// error: rename_tag skips the notes (TestRenameTagSkipsReadOnlyTool).
var reportsInsteadOfRefusing = map[string]bool{"rename_tag": true}

// laterCases are write tools of later tasks of the plan whose cases run once
// they are registered. None is pending now.
func laterCases() map[string][]map[string]any { return map[string][]map[string]any{} }

// readOnlySetups prepare the vault of a case. The memory root may not sit
// inside a read-only folder, so the only way a memory write lands in one is a
// symlink: memory points into raw, and the check must follow it.
var readOnlySetups = map[string]func(t *testing.T, e *env){
	"save_memory":         memoryLinkedIntoRaw,
	"materialize_lessons": memoryLinkedIntoRaw,
}

func memoryLinkedIntoRaw(t *testing.T, e *env) {
	t.Helper()
	if err := os.Symlink(filepath.Join(e.root, "raw"), filepath.Join(e.root, "memory")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
}

func TestEveryWriteToolRefusedInReadOnly(t *testing.T) {
	cases := readOnlyCases()
	e := newROEnv(t, []string{"raw"})
	for name, st := range e.s.ListTools() {
		if st.Tool.Annotations.ReadOnlyHint != nil && *st.Tool.Annotations.ReadOnlyHint {
			continue
		}
		if reportsInsteadOfRefusing[name] {
			continue
		}
		if _, ok := cases[name]; !ok {
			if _, later := laterCases()[name]; later {
				t.Errorf("%s is registered: move its case from laterCases to readOnlyCases, with a memory root inside the read-only folder", name)
				continue
			}
			t.Errorf("write tool %s has no case in readOnlyCases: add one that proves a path inside a read-only folder is refused", name)
		}
	}
	for name, list := range cases {
		if e.s.GetTool(name) == nil {
			t.Errorf("readOnlyCases names %s, which is not registered", name)
			continue
		}
		for i, args := range list {
			t.Run(fmt.Sprintf("%s/%d", name, i), func(t *testing.T) {
				e := newROEnv(t, []string{"raw"})
				if setup := readOnlySetups[name]; setup != nil {
					setup(t, e)
				}
				before := treeHash(t, e.root)
				out, isErr := e.call(name, args)
				if !isErr {
					t.Fatalf("not refused: %s", out)
				}
				if !strings.Contains(out, "raw") || !strings.Contains(out, "--readonly-folders") {
					t.Errorf("the text must name the folder and the setting: %q", out)
				}
				for _, root := range []string{e.root, filepath.ToSlash(e.root), strings.TrimPrefix(e.root, "/private")} {
					if len(root) > 1 && strings.Contains(out, root) {
						t.Errorf("the text holds an absolute path: %q", out)
					}
				}
				if got := treeHash(t, e.root); got != before {
					t.Error("the tree changed")
				}
			})
		}
	}
}

// A write tool of a later task, once registered, must have its case: this
// pins the registry so the table above is kept whole.
func TestLaterWriteToolsHaveACaseWhenRegistered(t *testing.T) {
	e := newROEnv(t, []string{"raw"})
	for name := range laterCases() {
		if e.s.GetTool(name) != nil {
			if _, ok := readOnlyCases()[name]; !ok {
				t.Errorf("%s is registered and has no read-only case", name)
			}
		}
	}
}

func TestRenameTagSkipsReadOnlyTool(t *testing.T) {
	e := newROEnv(t, []string{"raw"})
	e.write("free.md", "#topic here\n")
	for i := 0; i < 130; i++ {
		e.write(fmt.Sprintf("raw/t%03d.md", i), "#topic in raw\n")
	}
	rawBefore := treeHash(t, filepath.Join(e.root, "raw"))
	out := e.mustCall("rename_tag", map[string]any{"old_tag": "topic", "new_tag": "subject"})
	var r struct {
		NotesUpdated int      `json:"notes_updated"`
		Renamed      []string `json:"renamed_files"`
		Skipped      []string `json:"skipped_read_only"`
		SkippedTotal int      `json:"skipped_read_only_total"`
		Failed       int      `json:"failed_total"`
		Notes        []string `json:"notes"`
	}
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatal(err)
	}
	if r.NotesUpdated != 1 || len(r.Renamed) != 1 || r.Renamed[0] != "free.md" || r.Failed != 0 {
		t.Errorf("updated %d renamed %q failed %d", r.NotesUpdated, r.Renamed, r.Failed)
	}
	// raw/a.md holds the tag too: 131 skipped, 100 listed.
	if r.SkippedTotal != 131 || len(r.Skipped) != 100 || r.Skipped[0] != "raw/a.md" {
		t.Errorf("skipped total %d listed %d first %v", r.SkippedTotal, len(r.Skipped), r.Skipped)
	}
	if !strings.Contains(strings.Join(r.Notes, "\n"), "read-only") {
		t.Errorf("notes do not say what was skipped: %q", r.Notes)
	}
	if got := treeHash(t, filepath.Join(e.root, "raw")); got != rawBefore {
		t.Error("the read-only folder changed")
	}
}

func TestMoveReportsReadOnlyLinkersTool(t *testing.T) {
	for _, dry := range []bool{true, false} {
		e := newROEnv(t, []string{"raw"})
		e.write("raw/l.md", "[[old/b]]\n")
		e.write("old/b.md", "# b\n")
		out := e.mustCall("move_note", map[string]any{"path": "old/b", "new_path": "new/b", "dry_run": dry})
		var r struct {
			Skipped      []string `json:"skipped_read_only"`
			SkippedTotal int      `json:"skipped_read_only_total"`
			Warnings     []string `json:"warnings"`
		}
		if err := json.Unmarshal([]byte(out), &r); err != nil {
			t.Fatal(err)
		}
		if len(r.Skipped) != 1 || r.Skipped[0] != "raw/l.md" || r.SkippedTotal != 1 {
			t.Errorf("dry=%v skipped %q total %d", dry, r.Skipped, r.SkippedTotal)
		}
		if got := e.read("raw/l.md"); got != "[[old/b]]\n" {
			t.Errorf("raw/l.md changed: %q", got)
		}
		if !strings.Contains(out, "read-only") {
			t.Errorf("dry=%v: the report says nothing about read-only notes: %s", dry, out)
		}
	}
}

// Without a read-only folder the keys are absent, so a client that parses a
// move or a rename sees nothing new.
func TestReadOnlyDefaultChangesNothing(t *testing.T) {
	e := newEnv(t)
	e.write("old/b.md", "# b\n#t\n")
	e.write("w.md", "[[old/b]]\n")
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"move_note", map[string]any{"path": "old/b", "new_path": "new/b", "dry_run": true}},
		{"move_note", map[string]any{"path": "old/b", "new_path": "new/b"}},
		{"rename_tag", map[string]any{"old_tag": "t", "new_tag": "u"}},
	} {
		out := e.mustCall(c.tool, c.args)
		for _, key := range []string{"skipped_read_only", "skipped_read_only_total"} {
			if strings.Contains(out, key) {
				t.Errorf("%s: %q present with no read-only folder: %s", c.tool, key, out)
			}
		}
	}
	out := e.mustCall("get_vault_overview", map[string]any{})
	var ov struct {
		RO []string `json:"read_only_folders"`
	}
	if err := json.Unmarshal([]byte(out), &ov); err != nil {
		t.Fatal(err)
	}
	if ov.RO == nil || len(ov.RO) != 0 {
		t.Errorf("read_only_folders = %v, want an empty list", ov.RO)
	}
}

func TestOverviewListsReadOnlyFolders(t *testing.T) {
	e := newROEnv(t, []string{"./raw/", `inbox\clips`, "RAW"})
	out := e.mustCall("get_vault_overview", map[string]any{})
	var ov struct {
		RO []string `json:"read_only_folders"`
	}
	if err := json.Unmarshal([]byte(out), &ov); err != nil {
		t.Fatal(err)
	}
	if len(ov.RO) != 2 || ov.RO[0] != "raw" || ov.RO[1] != "inbox/clips" {
		t.Errorf("read_only_folders = %q, want [raw inbox/clips]", ov.RO)
	}
	if strings.Contains(out, e.root) {
		t.Error("the overview holds the vault root")
	}
}

// The sentence at the end of a description says what the tool really does
// with a read-only folder.
func TestReadOnlyDescriptionsMatchBehavior(t *testing.T) {
	e := newEnv(t)
	want := map[string]string{
		"rename_tag": "skipped and reported, not refused",
		"move_note":  "notes there that link the moved note are skipped and reported",
	}
	for name, st := range e.s.ListTools() {
		if st.Tool.Annotations.ReadOnlyHint != nil && *st.Tool.Annotations.ReadOnlyHint {
			continue
		}
		d := st.Tool.Description
		if w, ok := want[name]; ok {
			if !strings.Contains(d, w) {
				t.Errorf("%s: description lacks %q", name, w)
			}
			continue
		}
		if !strings.HasSuffix(d, "is refused with nothing changed; get_vault_overview lists the read-only folders.") {
			t.Errorf("%s: description does not end with the refuse sentence", name)
		}
	}
}

// Folder names in the overview are not cut at the short limit of other names.
func TestOverviewKeepsLongReadOnlyFolderNames(t *testing.T) {
	long := strings.Repeat("folder-name-", 10) + "end" // 123 bytes
	e := newROEnv(t, []string{long + "/sub"})
	out := e.mustCall("get_vault_overview", map[string]any{})
	var ov struct {
		RO []string `json:"read_only_folders"`
	}
	if err := json.Unmarshal([]byte(out), &ov); err != nil {
		t.Fatal(err)
	}
	if len(ov.RO) != 1 || ov.RO[0] != long+"/sub" {
		t.Errorf("read_only_folders = %q", ov.RO)
	}
}

func TestOverviewReadOnlyFoldersStayUnderTheBudget(t *testing.T) {
	var folders []string
	for i := 0; i < vault.MaxReadOnlyFolders; i++ {
		folders = append(folders, fmt.Sprintf("d%02d", i)+strings.Repeat("\x01", 500))
	}
	e := newROEnv(t, folders)
	out, wire, isErr := e.callWire("get_vault_overview", map[string]any{})
	if isErr {
		t.Fatal(out)
	}
	if wire > 60*1024 {
		t.Errorf("overview is %d wire bytes, documented under 60 KB", wire)
	}
}

func TestWriteToolDescriptionsMentionReadOnly(t *testing.T) {
	e := newEnv(t)
	for name, st := range e.s.ListTools() {
		if st.Tool.Annotations.ReadOnlyHint != nil && *st.Tool.Annotations.ReadOnlyHint {
			continue
		}
		d := st.Tool.Description
		if !strings.Contains(d, "read-only folder") || !strings.Contains(d, "get_vault_overview") {
			t.Errorf("%s: the description must say a path inside a read-only folder is refused and that get_vault_overview lists them", name)
		}
	}
}

// Hostile arguments against a vault with a read-only folder never put the
// vault root in a result, and never change the read-only folder.
func TestReadOnlyHostileArgumentsLeakNoRoot(t *testing.T) {
	hostile := func(root string) []string {
		return []string{
			"", "raw", "raw/", "../raw/a.md", "raw/../raw/a.md", "./raw/a.md", `raw\a.md`, "RAW/a.md", "/raw/a.md",
			root, filepath.Join(root, "raw", "a.md"), "raw/a.md\x00", "raw/\u202ea.md", strings.Repeat("raw/", 300) + "a.md",
			"C:\\raw\\a.md", "\\\\host\\share\\raw\\a.md", "raw/a.md/..", "..", ".obsidian/x.md", "a:b",
		}
	}
	n := len(hostile(""))
	for i := 0; i < n; i++ {
		e := newROEnv(t, []string{"raw"})
		h := hostile(e.root)[i]
		rawBefore := treeHash(t, filepath.Join(e.root, "raw"))
		for _, c := range []struct {
			tool string
			args map[string]any
		}{
			{"create_note", map[string]any{"path": h, "content": "x"}},
			{"append_to_note", map[string]any{"path": h, "content": "x"}},
			{"delete_note", map[string]any{"path": h, "expected_version": anyVersion}},
			{"move_note", map[string]any{"path": h, "new_path": "x.md", "dry_run": true}},
			{"move_note", map[string]any{"path": "b.md", "new_path": h, "dry_run": true}},
			{"move_note", map[string]any{"path": h, "new_path": h}},
			{"rename_tag", map[string]any{"old_tag": h, "new_tag": "z"}},
			{"rename_tag", map[string]any{"old_tag": "topic", "new_tag": h}},
		} {
			out, _ := e.call(c.tool, c.args)
			for _, r := range []string{e.root, filepath.ToSlash(e.root), strings.TrimPrefix(e.root, "/private")} {
				if len(r) > 1 && strings.Contains(out, r) {
					t.Errorf("%s(%.40q): result holds the vault root: %.300q", c.tool, h, out)
				}
			}
		}
		if got := treeHash(t, filepath.Join(e.root, "raw")); got != rawBefore {
			t.Errorf("hostile value %.60q changed the read-only folder", h)
		}
	}
}
