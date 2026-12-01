package tools_test

import (
	"strings"
	"testing"
)

func TestSaveMemoryToolSaysWhatItRemoved(t *testing.T) {
	e := newEnv(t)
	o := e.save(map[string]any{"project": "obs", "type": "note", "title": "dirty", "content": "a\x00b\xffc"})
	if joined := strings.Join(o.Notes, " "); !strings.Contains(joined, "2 invalid bytes") || !strings.Contains(joined, "content") {
		t.Errorf("content note = %q", o.Notes)
	}
	if strings.ContainsAny(e.read(o.Path), "\x00\xff") {
		t.Error("the bytes were kept")
	}
	// Items that are the same once cleaned are one item, and the note says what was removed.
	o = e.save(map[string]any{"project": "obs", "type": "note", "title": "dirty tags", "tags": []any{"ab", "a\xffb", "a\x00b"}})
	if got := e.read(o.Path); strings.Count(got, "- ab") != 1 {
		t.Errorf("tags not deduped after cleaning:\n%s", got)
	}
	if joined := strings.Join(o.Notes, " "); !strings.Contains(joined, "tags") || !strings.Contains(joined, "invalid") {
		t.Errorf("tags note = %q", o.Notes)
	}
	clean := e.save(map[string]any{"project": "obs", "type": "note", "title": "clean", "content": "fine"})
	if strings.Contains(strings.Join(clean.Notes, " "), "invalid") {
		t.Errorf("a clean save has a note: %q", clean.Notes)
	}
}

func TestMaterializeLessonsToolNotesAnEmptyProject(t *testing.T) {
	e := newEnv(t)
	e.write("memory/obs/note/a.md", memoryNote("obs", "note", "active", "Plain", "b"))
	empty := e.materialize(map[string]any{"project": "obsv"})
	if joined := strings.Join(empty.Notes, " "); !strings.Contains(joined, "no memories") || !strings.Contains(joined, "project") {
		t.Errorf("no note for a project without memories: %q", empty.Notes)
	}
	if known := e.materialize(map[string]any{"project": "obs"}); strings.Contains(strings.Join(known.Notes, " "), "no memories") {
		t.Errorf("a project with memories and no lessons gets the typo note: %q", known.Notes)
	}
}

func TestMemoryToolDescriptionsAreAccurate(t *testing.T) {
	e := newEnv(t)
	st := e.s.GetTool("save_memory").Tool
	rel, _ := toolSchema(st).Properties["related"].(map[string]any)
	if d, _ := rel["description"].(string); strings.Contains(d, "frontmatter") || !strings.Contains(d, "## Related") {
		t.Errorf("related: %q", d)
	}
	if strings.Contains(st.Description, "A name that matches no note, or more than one, is reported in not_superseded") {
		t.Error("only supersedes reports in not_superseded")
	}
	if !strings.Contains(st.Description, "ghost link") {
		t.Error("the description must say what happens to an unmatched related or derived_from name")
	}
}
