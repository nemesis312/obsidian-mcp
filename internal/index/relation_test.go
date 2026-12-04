package index_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
)

func TestParseRelation(t *testing.T) {
	for in, want := range map[string]string{
		"": "", "   ": "", "links_to": "links_to", " LINKS_TO ": "links_to",
		"supersedes": "supersedes", "Caused By": "caused_by", "related-to": "related_to",
	} {
		r, err := index.ParseRelation(in)
		if err != nil || r.String() != want {
			t.Errorf("ParseRelation(%q) = %q, %v; want %q", in, r.String(), err, want)
		}
	}
	// The rule is the frontmatter's: any non-empty name of at most 64 bytes.
	for _, bad := range []string{strings.Repeat("a", 65), strings.Repeat("é", 33)} {
		if _, err := index.ParseRelation(bad); err == nil {
			t.Errorf("ParseRelation(%q) is accepted", bad)
		}
	}
}

func TestHasRelationAndRelationNames(t *testing.T) {
	ix := graphOf(t, relNotes())
	has := func(s string) bool { return ix.HasRelation(rl(s)) }
	if !has("") || !has("links_to") || !has("supersedes") || !has("Supersedes") {
		t.Error("a relation the vault uses is reported missing")
	}
	if has("blocks") || has("typo") {
		t.Error("a relation no note uses is reported present")
	}
	if !reflect.DeepEqual(ix.RelationNames(0), []index.NameCount{{Name: "supersedes", Count: 2}}) {
		t.Errorf("RelationNames = %v", ix.RelationNames(0))
	}
	// A vault with only plain links has no typed relation and has links_to.
	plain := graphOf(t, map[string]string{"a.md": wl("b"), "b.md": ""})
	if plain.HasRelation(rl("supersedes")) || !plain.HasRelation(rl("links_to")) || len(plain.RelationNames(10)) != 0 {
		t.Error("plain vault")
	}
	// No links at all: not even links_to.
	if none := graphOf(t, map[string]string{"a.md": ""}); none.HasRelation(rl("links_to")) || none.HasRelation(index.Relation{}) {
		t.Error("a vault without links has no relation")
	}
}

func TestRelationNamesAreBounded(t *testing.T) {
	notes := map[string]string{"t.md": ""}
	var fm strings.Builder
	fm.WriteString("---\nrelations:\n")
	for i := 0; i < 60; i++ {
		fm.WriteString("  r" + string(rune('a'+i%26)) + string(rune('a'+i/26)) + ": \"[[t]]\"\n")
	}
	fm.WriteString("---\n")
	for i := 0; i < 30; i++ {
		notes["n"+string(rune('a'+i))+".md"] = fm.String()
	}
	ix := graphOf(t, notes)
	if got := ix.RelationNames(1000); len(got) != 60 {
		t.Errorf("len = %d, want the 60 names, capped at 100", len(got))
	}
	if got := ix.RelationNames(5); len(got) != 5 || got[0].Count != 30 {
		t.Errorf("limit: %v", got)
	}
}
