package vault

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// Review fix 1: wiki pages with a lesson outcome are excluded before the
// index's 50-lesson cap, so they cannot hide the real lessons or skew total.
func TestSessionContextWikiLessonsDoNotHideRealOnes(t *testing.T) {
	v := newTestVault(t)
	for i := 0; i < 60; i++ {
		mrNote(t, v, fmt.Sprintf("memory/api/entity/w%02d.md", i), "api", "entity", fmt.Sprintf("Wiki %02d", i), "active",
			"2026-12-02", "outcome: corrected\ncorrection: wiki\n")
	}
	for i := 0; i < 3; i++ {
		mrNote(t, v, fmt.Sprintf("memory/api/session/l%d.md", i), "api", "session", fmt.Sprintf("Lesson %d", i), "active",
			"2026-11-01", "outcome: corrected\ncorrection: real\n")
	}
	r, err := v.SessionContext(context.Background(), ContextRequest{Project: "api", MaxTokens: 8000})
	if err != nil {
		t.Fatal(err)
	}
	les := ctxSection(r, "lessons")
	if les == nil || les.Total != 3 || len(les.Items) != 3 {
		t.Errorf("lessons = %+v, want 3 of 3", les)
	}
}

// Review fix 2: the budget also bounds the wire size, even when the result is
// wrapped as a JSON string (a quote is then 4 bytes).
func TestSessionContextWireBudgetQuoteHeavy(t *testing.T) {
	v := newTestVault(t)
	title := "'" + strings.Repeat(`"`, 280) + "'"
	for i := 0; i < 120; i++ {
		mrNote(t, v, fmt.Sprintf("memory/api/bug/q%03d.md", i), "api", "bug", title, "open",
			fmt.Sprintf("2026-11-%02d", 1+i%28), "")
	}
	r, err := v.SessionContext(context.Background(), ContextRequest{Project: "api", MaxTokens: 1 << 30})
	if err != nil {
		t.Fatal(err)
	}
	inner, _ := json.Marshal(r)
	wrapped, _ := json.Marshal(string(inner))
	if len(wrapped) > 102400-8000 {
		t.Errorf("wrapped wire size %d, want under the cap with headroom", len(wrapped))
	}
	if !r.Truncated {
		t.Error("trimmed result not marked truncated")
	}
	if !strings.Contains(strings.Join(r.Notes, "|"), "size") {
		t.Errorf("no note about the size trim: %v", r.Notes)
	}
}

// Review fix 3: the project is cleaned like the index cleans it.
func TestSessionContextProjectCleaned(t *testing.T) {
	v := newTestVault(t)
	mrNote(t, v, "memory/api/bug/a.md", "api", "bug", "A", "open", "2026-12-01", "")
	long := strings.Repeat("p", 250)
	mrNote(t, v, "memory/long/bug/a.md", long, "bug", "L", "open", "2026-12-01", "")
	for _, p := range []string{"a​pi", "  API  ", long} {
		r, err := v.SessionContext(context.Background(), ContextRequest{Project: p})
		if err != nil {
			t.Fatal(err)
		}
		if got := ctxSection(r, "open_bugs"); got == nil || got.Total != 1 {
			t.Errorf("project %.12q: open_bugs = %+v, projects %v", p, got, r.Projects)
		}
	}
}

// Review fix 4: a note shown in open_bugs or active_decisions is not a hub.
func TestSessionContextHubsSkipListedNotes(t *testing.T) {
	v := ctxFixture(t, 3, 3)
	r, err := v.SessionContext(context.Background(), ContextRequest{Project: "api", MaxTokens: 8000})
	if err != nil {
		t.Fatal(err)
	}
	hubs := ctxSection(r, "hubs")
	if !ctxHas(hubs, "memory/api/concept/hub.md") {
		t.Fatalf("hubs = %+v", hubs)
	}
	for _, name := range []string{"open_bugs", "active_decisions"} {
		for _, it := range ctxSection(r, name).Items {
			if ctxHas(hubs, it.Path) {
				t.Errorf("%s is in %s and in hubs", it.Path, name)
			}
		}
	}
}

// The session context finds index.md and lessons.md under the configured
// memory root, not under the default one.
func TestSessionContextUsesConfiguredMemoryRoot(t *testing.T) {
	v, err := New(t.TempDir(), WithMemoryRoot("notes/mem"))
	if err != nil {
		t.Fatal(err)
	}
	mrNote(t, v, "notes/mem/api/session/a.md", "api", "session", "Alpha", "active", "2026-12-02", "")
	writeRaw(t, v, "notes/mem/api/index.md", "# Index\n")
	writeRaw(t, v, "notes/mem/api/lessons.md", "# Lessons\n")
	// Files under the default root must not be picked up.
	mrNote(t, v, "memory/other/session/b.md", "other", "session", "Beta", "active", "2026-12-02", "")
	writeRaw(t, v, "memory/other/index.md", "# Index\n")
	r, err := v.SessionContext(context.Background(), ContextRequest{Project: "api"})
	if err != nil {
		t.Fatal(err)
	}
	if r.IndexPath != "notes/mem/api/index.md" {
		t.Errorf("index path = %q", r.IndexPath)
	}
	if r.LessonsPath != "notes/mem/api/lessons.md" {
		t.Errorf("lessons path = %q", r.LessonsPath)
	}
	r, err = v.SessionContext(context.Background(), ContextRequest{Project: "other"})
	if err != nil {
		t.Fatal(err)
	}
	if r.IndexPath != "" {
		t.Errorf("index path under the default root = %q, want none", r.IndexPath)
	}
}
