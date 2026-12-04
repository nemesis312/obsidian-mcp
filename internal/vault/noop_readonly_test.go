package vault

import (
	"strings"
	"testing"
)

// A write that would change nothing is skipped, but only after the read-only
// check: in a read-only folder it is refused, never reported as success.
func TestNoOpWriteInReadOnlyFolderIsRefused(t *testing.T) {
	ver := VersionOf([]byte(roNote))
	sections := []string{"\nbody [[b]]\n", "body [[b]]\n", "body [[b]]", "\nbody [[b]]"}

	// The control: in a writable folder every one of these changes nothing.
	free := roVault(t, "other")
	var sameSection string
	for _, c := range sections {
		snap, err := free.EditSection("raw/a.md", "Sec", SectionReplace, c, ver)
		if err == nil && snap.Version == ver {
			sameSection = c
			break
		}
	}
	if sameSection == "" {
		t.Fatal("no section content leaves the note unchanged: the test would prove nothing")
	}
	calls := map[string]func(v *Vault) error{
		"UpdateFrontmatter": func(v *Vault) error {
			_, err := v.UpdateFrontmatter("raw/a.md", map[string]any{"title": "A"}, "")
			return err
		},
		"UpdateFrontmatter null for an absent key": func(v *Vault) error {
			_, err := v.UpdateFrontmatter("raw/a.md", map[string]any{"absent": nil}, "")
			return err
		},
		"ReplaceNote": func(v *Vault) error {
			_, err := v.ReplaceNote("raw/a.md", roNote, ver)
			return err
		},
		"EditSection replace": func(v *Vault) error {
			_, err := v.EditSection("raw/a.md", "Sec", SectionReplace, sameSection, ver)
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			if err := call(roVault(t, "other")); err != nil {
				t.Fatalf("control, in a writable folder: %v", err)
			}
			v := roVault(t, "raw")
			before := get(t, v, "raw/a.md")
			wantReadOnly(t, v, name, call(v))
			if get(t, v, "raw/a.md") != before {
				t.Error("the note changed")
			}
		})
	}
}

// The way out a refusal names depends on the caller: replace_note edits a note
// that exists; create_note has no note yet.
func TestFrontmatterRefusalAdvice(t *testing.T) {
	v := newTestVault(t)
	put(t, v, "flow.md", "---\n{a: 1}\n---\nbody\n")
	_, err := v.UpdateFrontmatter("flow.md", map[string]any{"a": 2}, "")
	if err == nil || !strings.Contains(err.Error(), "replace_note") || !strings.Contains(err.Error(), "nothing was written") {
		t.Errorf("update_frontmatter: %v", err)
	}
	_, err = v.CreateNote("new.md", "---\n{a: 1}\n---\nbody\n", map[string]any{"a": 2})
	if err == nil {
		t.Fatal("create_note: want a refusal")
	}
	msg := err.Error()
	if strings.Contains(msg, "replace_note") || !strings.Contains(msg, "Omit the frontmatter") || !strings.Contains(msg, "nothing was written") {
		t.Errorf("create_note: %v", err)
	}
	if _, serr := v.ReadNote("new.md"); serr == nil {
		t.Error("a refused create left a note")
	}
	// An error that is not a refusal gets no advice.
	put(t, v, "bad.md", "---\na: [1\n---\nbody\n")
	_, err = v.UpdateFrontmatter("bad.md", map[string]any{"a": 2}, "")
	if err == nil || strings.Contains(err.Error(), "replace_note") {
		t.Errorf("invalid YAML: %v", err)
	}
}
