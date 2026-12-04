package index_test

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
)

func TestOrphansInFolder(t *testing.T) {
	ix := graphOf(t, map[string]string{
		"in/free.md":   "alone",
		"in/linked.md": "alone but linked from outside",
		"in/self.md":   wl("self"),
		"in/out.md":    wl("in/free-no"), // links a ghost: has an outgoing edge
		"top.md":       wl("linked"),
		"lonely.md":    "",
		"INBOX/x.md":   "",
	})
	if got, want := ix.OrphansIn(sc(t, index.Filter{Folder: "in"})), []string{"in/free.md"}; !reflect.DeepEqual(got, want) {
		t.Errorf("in = %v, want %v", got, want)
	}
	if got, want := ix.OrphansIn(sc(t, index.Filter{Folder: "IN/"})), []string{"in/free.md"}; !reflect.DeepEqual(got, want) {
		t.Errorf("IN/ = %v, want %v (folders compare like Filter says)", got, want)
	}
	if got, want := ix.OrphansIn(index.Scope{}), []string{"INBOX/x.md", "in/free.md", "lonely.md"}; !reflect.DeepEqual(got, want) {
		t.Errorf("all = %v, want %v", got, want)
	}
	if _, err := (index.Filter{Folder: "../x"}).Normalize(); err == nil {
		t.Error("an invalid filter is an error at Normalize, not an empty list")
	}
	if got := ix.OrphansIn(sc(t, index.Filter{Folder: "nothing"})); got == nil || len(got) != 0 {
		t.Errorf("empty folder = %#v, want an empty list", got)
	}
}

func TestOrphansInUnfilteredEqualsOrphans(t *testing.T) {
	ix := buildFixture(t)
	if got, want := ix.OrphansIn(index.Scope{}), ix.Orphans(); !reflect.DeepEqual(got, want) || len(want) != 3 {
		t.Errorf("OrphansIn = %v, Orphans = %v", got, want)
	}
}

func TestUnresolvedGroupsByTarget(t *testing.T) {
	notes := map[string]string{
		"a.md": wl("Ghost") + "[[Other One]]",
		"b.md": wl("ghost.md"),
		"c.md": "[[GHOST]] and [x](Ghost.md)",
		"d.md": wl("real"), "real.md": "",
	}
	for i := 0; i < 8; i++ { // sources past the fifth are counted, not listed
		notes[fmt.Sprintf("m%d.md", i)] = wl("Ghost")
	}
	ix := graphOf(t, notes)
	got := ix.UnresolvedTargets(index.Scope{})
	if len(got) != 2 {
		t.Fatalf("got %+v, want 2 targets", got)
	}
	g := got[0]
	if g.Target != "ghost" || g.Links != 11 || g.SourcesTotal != 11 || g.Example != "Ghost" || g.Raw != "[[Ghost]]" {
		t.Errorf("ghost = %+v", g)
	}
	if want := []string{"a.md", "b.md", "c.md", "m0.md", "m1.md"}; !reflect.DeepEqual(g.Sources, want) {
		t.Errorf("sources = %v, want %v", g.Sources, want)
	}
	if o := got[1]; o.Target != "other one" || o.Links != 1 || o.Example != "Other One" || !reflect.DeepEqual(o.Sources, []string{"a.md"}) {
		t.Errorf("other = %+v", o)
	}
}

func TestUnresolvedOrder(t *testing.T) {
	ix := graphOf(t, map[string]string{
		"a.md": wl("zeta", "beta", "alpha"), "b.md": wl("beta", "zeta"), "c.md": wl("zeta"),
	})
	var got []string
	for _, u := range ix.UnresolvedTargets(index.Scope{}) {
		got = append(got, fmt.Sprintf("%s:%d", u.Target, u.Links))
	}
	// Most links first, then by target.
	if want := []string{"zeta:3", "beta:2", "alpha:1"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	for i := 0; i < 20; i++ {
		if again := ix.UnresolvedTargets(index.Scope{}); len(again) != 3 || again[1].Target != "beta" {
			t.Fatalf("run %d: order changed", i)
		}
	}
}

func TestUnresolvedFolderFilterIsSourceFolder(t *testing.T) {
	ix := graphOf(t, map[string]string{
		"in/a.md": wl("Ghost", "Only In"), "out/b.md": wl("Ghost", "Only Out"),
		"outer.md": wl("ghost"),
	})
	got := ix.UnresolvedTargets(sc(t, index.Filter{Folder: "in"}))
	if len(got) != 2 {
		t.Fatalf("got %+v", got)
	}
	for _, u := range got {
		if u.Target == "ghost" && (u.Links != 1 || u.SourcesTotal != 1 || !reflect.DeepEqual(u.Sources, []string{"in/a.md"})) {
			t.Errorf("sources outside the folder leaked in: %+v", u)
		}
		if u.Target == "only out" {
			t.Errorf("a target linked only from outside the folder: %+v", u)
		}
	}
	if all := ix.UnresolvedTargets(index.Scope{}); all[0].Target != "ghost" || all[0].Links != 3 {
		t.Errorf("unfiltered = %+v", all)
	}
	if _, err := (index.Filter{Folder: "/etc"}).Normalize(); err == nil {
		t.Error("an absolute folder must be rejected by Normalize")
	}
}

func TestUnresolvedIncludesTypedGhosts(t *testing.T) {
	ix, _ := buildRelvault(t)
	got := ix.UnresolvedTargets(index.Scope{})
	if len(got) != 1 || got[0].Target != "missing target" || got[0].Sources[0] != "Hub.md" || got[0].Links != 1 {
		t.Fatalf("got %+v", got)
	}
	// A note that links the same ghost plainly and through a relation counts two links.
	ix2 := graphOf(t, map[string]string{"a.md": "---\nrelations:\n  blocks: \"[[Nope]]\"\n---\n" + wl("Nope")})
	u := ix2.UnresolvedTargets(index.Scope{})
	if len(u) != 1 || u[0].Links != 2 || u[0].SourcesTotal != 1 {
		t.Errorf("got %+v", u)
	}
}

func TestUnresolvedCostOnManyGhosts(t *testing.T) {
	notes := map[string]string{}
	for i := 0; i < 2_000; i++ {
		notes[fmt.Sprintf("n%04d.md", i)] = wl(fmt.Sprintf("g%d", i%500), fmt.Sprintf("h%d", i))
	}
	ix := graphOf(t, notes)
	start := time.Now()
	got := ix.UnresolvedTargets(index.Scope{})
	if elapsed := time.Since(start); elapsed > scale(time.Second) {
		t.Errorf("took %v", elapsed)
	}
	if len(got) != 2_500 || got[0].Links != 4 {
		t.Errorf("targets = %d, top links = %d", len(got), got[0].Links)
	}
}
