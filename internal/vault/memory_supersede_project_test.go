package vault

import (
	"strings"
	"testing"
)

// Superseding a note of another project stays allowed, but the result says so:
// it names the target and its project.
func TestSupersedesAcrossProjectsIsNoted(t *testing.T) {
	v := newMemVault(t)
	v.putRaw(t, "memory/other/decision/old.md", "---\nid: old-x\ntitle: Old\ntype: decision\nproject: other\nstatus: active\n---\nBody.\n")
	v.putRaw(t, "memory/obs/decision/same.md", "---\nid: same-1\ntitle: Same\ntype: decision\nproject: obs\nstatus: active\n---\nBody.\n")

	res := v.save(t, SaveRequest{Project: "obs", Title: "New", Type: "decision", Content: "n", Supersedes: []string{"memory/other/decision/old.md", "same"}})
	if len(res.Superseded) != 2 || len(res.NotSuperseded) != 0 {
		t.Fatalf("a cross-project supersedes stays allowed: %+v", res)
	}
	if !strings.Contains(v.raw(t, "memory/other/decision/old.md"), "status: superseded") {
		t.Error("the cross-project target was not marked")
	}
	var found []string
	for _, n := range res.Notes {
		if strings.Contains(n, "marked anyway") {
			found = append(found, n)
		}
	}
	if len(found) != 1 || !strings.Contains(found[0], "memory/other/decision/old.md") || !strings.Contains(found[0], `"other"`) || !strings.Contains(found[0], `"obs"`) {
		t.Errorf("want one note naming the target path and both projects, got %q (all notes %q)", found, res.Notes)
	}
	for _, n := range res.Notes {
		if strings.Contains(n, "same.md") {
			t.Errorf("a same-project target must not be noted: %q", n)
		}
	}
}
