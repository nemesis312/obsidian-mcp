package tools_test

import (
	"encoding/json"
	"strings"
	"testing"
)

// linkOf reads the link of a save_memory result.
func (e *env) linkOf(args map[string]any) (link, path string, notes []string) {
	e.t.Helper()
	text, isErr := e.call("save_memory", args)
	if isErr {
		e.t.Fatalf("save_memory(%v): %s", summarize(args), text)
	}
	var o struct {
		Link  string   `json:"link"`
		Path  string   `json:"path"`
		Notes []string `json:"notes"`
	}
	if err := json.Unmarshal([]byte(text), &o); err != nil {
		e.t.Fatalf("%v: %s", err, text)
	}
	return o.Link, o.Path, o.Notes
}

// The link of a save is the ready-to-paste wikilink: the file name without
// .md, and the path without .md when the name alone is ambiguous.
func TestSaveMemoryLink(t *testing.T) {
	e := newEnv(t)
	link, path, _ := e.linkOf(map[string]any{"project": "p", "title": "Acme Corp", "type": "entity", "content": "x"})
	if path != "memory/p/entity/acme-corp.md" || link != "[[acme-corp]]" {
		t.Errorf("path %q, link %q", path, link)
	}
	// Saving again returns the same link (an update and an unchanged repeat).
	for i := 0; i < 2; i++ {
		if l, _, _ := e.linkOf(map[string]any{"project": "p", "title": "Acme Corp", "type": "entity", "content": "more"}); l != "[[acme-corp]]" {
			t.Errorf("repeat %d: link %q", i, l)
		}
	}
	// A dated memory keeps its date in the file name, and so in the link.
	link, path, _ = e.linkOf(map[string]any{"project": "p", "title": "Use keys", "type": "decision", "content": "x"})
	base := strings.TrimSuffix(path[strings.LastIndex(path, "/")+1:], ".md")
	if link != "[["+base+"]]" || !strings.HasPrefix(base, "20") {
		t.Errorf("path %q, link %q", path, link)
	}
	// Another project's page with the same file name: both links are
	// path-qualified where the bare name would be ambiguous.
	link, path, _ = e.linkOf(map[string]any{"project": "q", "title": "Acme Corp", "type": "entity", "content": "x"})
	if path != "memory/q/entity/acme-corp.md" || link != "[[memory/q/entity/acme-corp]]" {
		t.Errorf("path %q, link %q, want a path-qualified link", path, link)
	}
	// An empty request that fails has no link, and the field is a string.
	if text, isErr := e.call("save_memory", map[string]any{"project": "p"}); !isErr || strings.Contains(text, `"link"`) {
		t.Errorf("a refused save: %v %s", isErr, text)
	}
}

// A raw file that exists and is not a note is a real link target, not a ghost.
func TestSaveMemoryDerivedFromExistingFile(t *testing.T) {
	e := newEnv(t)
	e.write("raw/doc.pdf", "not really a pdf")
	e.write("raw/a.md", "# A\n")
	_, path, notes := e.linkOf(map[string]any{
		"project": "p", "title": "Doc", "type": "source", "content": "x",
		"derived_from": []any{"raw/doc.pdf", "raw/a.md"},
	})
	for _, n := range notes {
		if strings.Contains(n, "ghost") || strings.Contains(n, "does not exist") {
			t.Errorf("an existing file is reported as missing: %s", n)
		}
	}
	body := e.read(path)
	if !strings.Contains(body, "raw/doc.pdf") {
		t.Errorf("the note does not name the file:\n%s", body)
	}
	// A file that is not there is still a ghost.
	_, _, notes = e.linkOf(map[string]any{
		"project": "p", "title": "Doc two", "type": "source", "content": "x",
		"derived_from": []any{"raw/missing.pdf"},
	})
	if !strings.Contains(strings.Join(notes, " "), "ghost") {
		t.Errorf("a missing file is not reported: %v", notes)
	}
	// A file cannot be superseded: it is listed, with the reason, not ignored.
	text, isErr := e.call("save_memory", map[string]any{
		"project": "p", "title": "Doc three", "type": "source", "content": "x", "supersedes": []any{"raw/doc.pdf"},
	})
	if isErr || !strings.Contains(text, "not a memory") {
		t.Errorf("supersedes of a file: %v %s", isErr, text)
	}
}

func TestSaveMemoryTypeUnderExistingTitleRefused(t *testing.T) {
	e := newEnv(t)
	e.save(map[string]any{"project": "p", "title": "Acme Corp", "type": "source", "content": "x"})
	text, isErr := e.call("save_memory", map[string]any{"project": "p", "title": "Acme Corp", "type": "entity", "content": "x"})
	if !isErr || !strings.Contains(text, "keeps its type") {
		t.Errorf("a different type under an existing title: %v %s", isErr, text)
	}
	// A distinct title, or an id of its own, works.
	e.save(map[string]any{"project": "p", "title": "Acme Corp (vendor)", "type": "entity", "content": "x"})
	e.save(map[string]any{"project": "p", "title": "Acme Corp", "type": "entity", "id": "acme-entity", "content": "x"})
	d := e.s.GetTool("save_memory").Tool.Description
	for _, want := range []string{"unique within a project whatever the type", "link (the ready-to-paste wikilink", "repeats the latest entry"} {
		if !strings.Contains(d, want) {
			t.Errorf("the save_memory description does not say %q", want)
		}
	}
}
