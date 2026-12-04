package vault

import (
	"strings"
	"testing"
	"time"
)

// A page named like the raw file it is derived from, or like a note it relates
// to, must still link to that other file: the bare name would also match the
// page itself, once it exists, and the tie-break would point the link back at
// the page.
func TestSaveLinksStayUnambiguousWithOwnName(t *testing.T) {
	v := newMemVault(t, WithReadOnlyFolders([]string{"raw"}))
	v.putRaw(t, "raw/demo/alpha-notes.md", "# Alpha\n")
	v.putRaw(t, "raw/demo/delta-report.pdf", "pdf")

	check := func(t *testing.T, p string) {
		t.Helper()
		ix, err := v.freshIndex()
		if err != nil {
			t.Fatal(err)
		}
		edges, err := ix.Outgoing(p)
		if err != nil {
			t.Fatal(err)
		}
		var derived, related bool
		for _, e := range edges {
			if e.To == p {
				t.Errorf("an edge points back at the page itself: %+v", e)
			}
			if e.Ambiguous {
				t.Errorf("ambiguous edge: %+v", e)
			}
			if e.To == "raw/demo/alpha-notes.md" && e.Rel == "derived_from" {
				derived = true
			}
			if e.To == "raw/demo/alpha-notes.md" && e.Rel == "" {
				related = true
			}
		}
		if !derived || !related {
			t.Errorf("derived_from edge = %v, related edge = %v; edges: %+v\n%s", derived, related, edges, v.raw(t, p))
		}
		page, err := v.UningestedSources("", "", 50)
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range page.Items {
			if it.Path == "raw/demo/alpha-notes.md" {
				t.Errorf("alpha-notes.md is still listed as un-ingested")
			}
		}
	}

	req := SaveRequest{Project: "demo", Title: "Alpha notes", Type: "source", Content: "Summary.",
		DerivedFrom: []string{"raw/demo/alpha-notes.md"}, Related: []string{"raw/demo/alpha-notes.md"}}
	res := v.save(t, req)
	check(t, res.Path)
	if body := v.raw(t, res.Path); !strings.Contains(body, "[[raw/demo/alpha-notes]]") {
		t.Errorf("the path form was not written:\n%s", body)
	}

	// The same call again, with the page now in the index, is unchanged.
	v.now = t0.Add(time.Hour)
	if again := v.save(t, req); again.Path != res.Path || again.Action != "unchanged" {
		t.Errorf("repeat = %+v", again)
	}
	check(t, res.Path)

	// A non-note file keeps its path with the extension.
	res2 := v.save(t, SaveRequest{Project: "demo", Title: "Delta report", Type: "source", Content: "S.", DerivedFrom: []string{"raw/demo/delta-report.pdf"}})
	if !strings.Contains(v.raw(t, res2.Path), "[[raw/demo/delta-report.pdf]]") {
		t.Errorf("attachment link:\n%s", v.raw(t, res2.Path))
	}
	// A name that stays unique is still written bare.
	v.putRaw(t, "Unique Note.md", "# U\n")
	res3 := v.save(t, SaveRequest{Project: "demo", Title: "Other", Type: "note", Content: "x", Related: []string{"Unique Note"}})
	if !strings.Contains(v.raw(t, res3.Path), "[[Unique Note]]") {
		t.Errorf("a unique name was not written bare:\n%s", v.raw(t, res3.Path))
	}
}
