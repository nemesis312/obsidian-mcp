package vault

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
)

// A supersedes target bigger than the index read cap is not rewritten: the
// guard is held while the whole note is read and written, so it is reported in
// not_superseded with the limit, and the file is untouched.
func TestSupersedesRefusesTargetOverReadCap(t *testing.T) {
	v := newMemVault(t)
	rel := "memory/obs/decision/huge.md"
	v.putRaw(t, rel, "---\nid: huge-1\ntitle: Huge\ntype: decision\nproject: obs\nstatus: active\n---\nBody.\n")
	abs := filepath.Join(v.Root(), filepath.FromSlash(rel))
	if err := os.Truncate(abs, index.MaxReadBytes+1); err != nil { // sparse: fast
		t.Fatal(err)
	}
	before, err := os.Stat(abs)
	if err != nil {
		t.Fatal(err)
	}

	res := v.save(t, SaveRequest{Project: "obs", Title: "New", Type: "decision", Content: "n", Supersedes: []string{rel}})
	if res.Action != "created" || len(res.Superseded) != 0 || len(res.NotSuperseded) != 1 {
		t.Fatalf("%+v", res)
	}
	why := res.NotSuperseded[0].Reason
	if !strings.Contains(why, strconv.Itoa(index.MaxReadBytes)) && !strings.Contains(why, "8 MiB") {
		t.Errorf("the reason must name the limit: %q", why)
	}
	after, err := os.Stat(abs)
	if err != nil {
		t.Fatal(err)
	}
	if after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		t.Error("the oversize target was rewritten")
	}
}
