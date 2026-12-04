package vault

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/testvault"
)

func mentionPaths(p MentionsPage) []string {
	var out []string
	for _, m := range p.Items {
		out = append(out, m.Path)
	}
	return out
}

func TestMentionsUnlinkedOnly(t *testing.T) {
	v := newTestVault(t)
	writeRaw(t, v, "Auth Design.md", "# Auth Design\n\nthe note\n")
	writeRaw(t, v, "links.md", "See [[Auth Design]] and also auth design here.\n")                       // links: excluded
	writeRaw(t, v, "typed.md", "---\nrelations:\n  supersedes: \"[[Auth Design]]\"\n---\nauth design\n") // typed link: excluded
	writeRaw(t, v, "mdlink.md", "[x](Auth%20Design.md) says Auth Design too\n")                          // markdown link: excluded
	writeRaw(t, v, "plain.md", "We met about Auth Design yesterday.\n")                                  // found
	writeRaw(t, v, "upper.md", "AUTH DESIGN is a thing.\n")                                              // other case: found
	writeRaw(t, v, "accents.md", "Áuth Désign, with accents.\n")                                         // other accents: found
	writeRaw(t, v, "longer.md", "The author designed it; authdesign too.\n")                             // inside longer words: not found
	writeRaw(t, v, "apart.md", "auth and then, much later, design.\n")                                   // not consecutive: not found
	writeRaw(t, v, "split.md", "auth\n\n  design on two lines.\n")                                       // consecutive across whitespace: found
	writeRaw(t, v, "front.md", "---\ntitle: Auth Design\n---\nnothing about it\n")                       // only in the frontmatter: not found
	page, err := v.Mentions(context.Background(), "auth design", 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(sorted(mentionPaths(page)), ",")
	if want := "accents.md,plain.md,split.md,upper.md"; got != want {
		t.Errorf("mentions = %s, want %s", got, want)
	}
	if page.Self != "Auth Design.md" || page.HasMore || page.ScanCapped || page.Scanned == 0 || page.BytesRead == 0 {
		t.Errorf("page = %+v", page)
	}
	for _, m := range page.Items {
		if !strings.Contains(m.Snippet, "**") {
			t.Errorf("snippet of %s has no marks: %q", m.Path, m.Snippet)
		}
	}
	// Candidates counts the linkers and the note itself too.
	if page.Candidates < 8 {
		t.Errorf("candidates = %d", page.Candidates)
	}
	// A single-word name is not found inside a longer word.
	writeRaw(t, v, "Auth.md", "# Auth\n")
	writeRaw(t, v, "who.md", "The author wrote it.\nAuth is short.\n")
	writeRaw(t, v, "who2.md", "only the author here\n")
	page, err = v.Mentions(context.Background(), "Auth", 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	got = strings.Join(sorted(mentionPaths(page)), ",")
	if !strings.Contains(got, "who.md") || strings.Contains(got, "who2.md") {
		t.Errorf("single word: %s, want who.md and not who2.md (author is another word)", got)
	}
}

func sorted(s []string) []string {
	out := append([]string(nil), s...)
	for i := range out {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

func TestMentionsNameErrors(t *testing.T) {
	v := newTestVault(t)
	writeRaw(t, v, "A.md", "# a\n")
	writeRaw(t, v, "!!.md", "# x\n")
	writeRaw(t, v, strings.Repeat("w ", 40)+"x.md", "# many\n")
	for _, arg := range []string{"A", "!!", strings.Repeat("w ", 40) + "x"} {
		if _, err := v.Mentions(context.Background(), arg, 0, 10); err == nil {
			t.Errorf("Mentions(%q): want an error for a name that cannot be searched", arg)
		}
	}
	if _, err := v.Mentions(context.Background(), "Nothing Here", 0, 10); err == nil || !strings.Contains(err.Error(), "note not found") {
		t.Errorf("unknown note: %v", err)
	}
	for _, c := range []struct{ off, lim int }{{-1, 10}, {0, -1}} {
		if _, err := v.Mentions(context.Background(), "A", c.off, c.lim); err == nil {
			t.Errorf("offset %d limit %d: want an error", c.off, c.lim)
		}
	}
}

func TestMentionsPaginate(t *testing.T) {
	v := newTestVault(t)
	writeRaw(t, v, "Target Note.md", "# Target Note\n")
	for i := 0; i < 23; i++ {
		writeRaw(t, v, fmt.Sprintf("m%02d.md", i), "we discuss the target note"+strings.Repeat(" target", i)+" today\n")
	}
	ctx := context.Background()
	var all []string
	off := 0
	for pages := 0; ; pages++ {
		p, err := v.Mentions(ctx, "Target Note", off, 5)
		if err != nil {
			t.Fatal(err)
		}
		if p.Limit != 5 || len(p.Items) > 5 {
			t.Fatalf("page: %+v", p)
		}
		all = append(all, mentionPaths(p)...)
		if !p.HasMore {
			break
		}
		if p.NextOffset <= off {
			t.Fatalf("NextOffset %d does not advance from %d", p.NextOffset, off)
		}
		off = p.NextOffset
		if pages > 10 {
			t.Fatal("too many pages")
		}
	}
	whole, err := v.Mentions(ctx, "Target Note", 0, 100)
	if err != nil || len(whole.Items) != 23 || len(all) != 23 {
		t.Fatalf("whole %d, paged %d, %v", len(whole.Items), len(all), err)
	}
	if strings.Join(all, ",") != strings.Join(mentionPaths(whole), ",") {
		t.Errorf("pages differ from the whole list:\n%v\n%v", all, mentionPaths(whole))
	}
	if p, _ := v.Mentions(ctx, "Target Note", 0, 5000); !p.LimitClamped || p.Limit != MaxMentionsLimit {
		t.Errorf("limit 5000: %+v", p)
	}
	if p, _ := v.Mentions(ctx, "Target Note", 0, 0); p.Limit != DefaultMentionsLimit || p.LimitClamped {
		t.Errorf("limit 0: %+v", p)
	}
}

func TestMentionsScanCapReported(t *testing.T) {
	v := newTestVault(t)
	writeRaw(t, v, "Cap Topic.md", "# Cap Topic\n")
	// 450 candidates hold both words but never in a row: none verifies, so the
	// scan reads until it hits MaxMentionReads.
	for i := 0; i < MaxMentionReads+50; i++ {
		writeRaw(t, v, fmt.Sprintf("c%03d.md", i), "cap here and topic there\n")
	}
	p, err := v.Mentions(context.Background(), "Cap Topic", 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if !p.ScanCapped || !p.HasMore || p.Scanned != MaxMentionReads || len(p.Items) != 0 || p.NextOffset < MaxMentionReads {
		t.Fatalf("page = %+v", p)
	}
	// Continuing from NextOffset scans the rest and ends.
	p2, err := v.Mentions(context.Background(), "Cap Topic", p.NextOffset, 10)
	if err != nil || p2.ScanCapped || p2.HasMore || p2.Scanned != 50 {
		t.Errorf("continuation = %+v, %v", p2, err)
	}
}

func TestMentionsByteBudgetAndHeadOnly(t *testing.T) {
	v := newTestVault(t)
	writeRaw(t, v, "Big Topic.md", "# Big Topic\n")
	pad := strings.Repeat("padding words and more words here. ", (MentionHeadBytes+100)/35)
	for i := 0; i < 70; i++ {
		writeRaw(t, v, fmt.Sprintf("b%02d.md", i), "big and topic apart\n"+pad+"\n")
	}
	// Mentions only past the head are not seen, and the note says it was cut.
	writeRaw(t, v, "late.md", "big topic\n"+strings.Repeat("filler words everywhere in this. ", (MentionHeadBytes+100)/33)+"\n")
	writeRaw(t, v, "latest.md", "big and topic\n"+strings.Repeat("filler words everywhere in this. ", (MentionHeadBytes+100)/33)+"\nbig topic\n")
	p, err := v.Mentions(context.Background(), "Big Topic", 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if !p.ScanCapped || p.PartialReads == 0 || p.BytesRead > MaxMentionBytes+MentionHeadBytes {
		t.Errorf("byte budget: %+v", p)
	}
	for _, m := range p.Items {
		if m.Path == "late.md" && !m.HeadOnly {
			t.Errorf("late.md is cut at the head but not flagged: %+v", m)
		}
		if m.Path == "latest.md" {
			t.Errorf("latest.md only mentions the name past the head: %+v", m)
		}
	}
}

func TestMentionsIsCleanAndCancellable(t *testing.T) {
	v := newTestVault(t)
	writeRaw(t, v, "Clean Name.md", "# Clean Name\n")
	writeRaw(t, v, "evil.md", "about clean name \x1b]0;pwned\x07 and ‮drawn\n")
	ctx := context.Background()
	p, err := v.Mentions(ctx, "Clean Name", 0, 10)
	if err != nil || len(p.Items) != 1 {
		t.Fatalf("%+v, %v", p, err)
	}
	if s := p.Items[0].Snippet; strings.ContainsAny(s, "\x1b\x07‮") {
		t.Errorf("snippet = %q", s)
	}
	for i := 0; i < 5; i++ {
		writeRaw(t, v, fmt.Sprintf("more%d.md", i), "clean name appears\n")
	}
	if _, err := v.Mentions(ctx, "Clean Name", 0, 100); err != nil { // refresh reads the new notes
		t.Fatal(err)
	}
	c, cancel := context.WithCancel(ctx)
	var n atomic.Int32
	readNoteHook.set(func() {
		if n.Add(1) == 2 {
			cancel()
		}
	})
	t.Cleanup(func() { readNoteHook.set(nil) })
	if _, err := v.Mentions(c, "Clean Name", 0, 100); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
	if n.Load() != 2 {
		t.Errorf("%d reads, want it to stop at the cancel", n.Load())
	}
}

func TestMentionsSkipsLinkersWithoutReading(t *testing.T) {
	v := newTestVault(t)
	writeRaw(t, v, "Hot Topic.md", "# Hot Topic\n")
	for i := 0; i < 60; i++ {
		writeRaw(t, v, fmt.Sprintf("l%02d.md", i), "[[Hot Topic]] hot topic\n")
	}
	writeRaw(t, v, "free.md", "a hot topic indeed\n")
	if _, err := v.Mentions(context.Background(), "Hot Topic", 0, 10); err != nil {
		t.Fatal(err)
	}
	var reads atomic.Int32
	readNoteHook.set(func() { reads.Add(1) })
	t.Cleanup(func() { readNoteHook.set(nil) })
	p, err := v.Mentions(context.Background(), "Hot Topic", 0, 10)
	if err != nil || strings.Join(mentionPaths(p), ",") != "free.md" {
		t.Fatalf("%+v, %v", p, err)
	}
	if reads.Load() != 2 {
		t.Errorf("%d reads, want 2: the target's head (for its aliases) and free.md; the 60 linkers are never read", reads.Load())
	}
}

func TestMentionsOnAdversarialHub(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a 10,000-note vault")
	}
	v := adversarialVault(t)
	start := time.Now()
	p, err := v.Mentions(context.Background(), "hubnote", 0, 20)
	if err != nil {
		t.Fatal(err)
	}
	// Every spoke links the hub; the hub is mentioned only by notes that link it.
	if len(p.Items) != 0 || p.Scanned > MaxMentionReads {
		t.Errorf("hub mentions: %d items, %d scanned", len(p.Items), p.Scanned)
	}
	testvault.CheckDuration(t, "hub mentions", time.Since(start), slow(2*time.Second))
}
