package tools

import (
	"fmt"
	"strings"
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"
)

// The worst move result stays under the response cap: from and to are
// clipped like every other path, and every list is at its budget.
func TestMoveResultWorstCaseFitsTheCap(t *testing.T) {
	long := strings.Repeat("\x01", 4000)
	p := func(i int) string { return fmt.Sprintf("%03d-", i) + strings.Repeat("\x01", 1100) }
	res := vault.MoveResult{From: long, To: long, Version: "sha256:0123456789abcdef", DryRun: true}
	for i := 0; i < 200; i++ {
		var links []vault.LinkEdit
		for j := 0; j < 30; j++ {
			links = append(links, vault.LinkEdit{Old: strings.Repeat("\x01", 500), New: strings.Repeat("\x01", 500)})
		}
		res.Updated = append(res.Updated, vault.LinkChange{Path: p(i), Links: links})
		res.Failed = append(res.Failed, vault.RenameFailure{Path: p(i), Error: strings.Repeat("\x01", 500)})
		res.Warnings = append(res.Warnings, strings.Repeat("\x01", 600))
		res.SkippedReadOnly = append(res.SkippedReadOnly, p(i))
	}
	res.SkippedReadOnlyTotal = 200
	var n Notes
	out := boundMoveResult(res, &n)
	out.Notes = n
	if got := wireSize(jsonResult(out)); got > HardCapBytes {
		t.Fatalf("worst-case move result is %d wire bytes, cap %d", got, HardCapBytes)
	}
	if !out.FromTooLong || !out.ToTooLong || len(out.From) > maxPathBytes+4 || len(out.To) > maxPathBytes+4 {
		t.Errorf("from/to not clipped: %d, %d bytes, flags %v %v", len(out.From), len(out.To), out.FromTooLong, out.ToTooLong)
	}
}

// A long skipped path is cut, but it is not a note with a path_too_long flag
// and the notes must not say so.
func TestSkippedPathsDoNotClaimPathTooLong(t *testing.T) {
	res := vault.MoveResult{From: "a.md", To: "b.md", Updated: []vault.LinkChange{}, Failed: []vault.RenameFailure{},
		SkippedReadOnly: []string{"raw/" + strings.Repeat("x", 1500)}, SkippedReadOnlyTotal: 1}
	var n Notes
	boundMoveResult(res, &n)
	text := strings.Join(n.items, "\n")
	if strings.Contains(text, "path_too_long") {
		t.Errorf("move notes claim path_too_long: %q", text)
	}
	if !strings.Contains(text, "skipped_read_only") {
		t.Errorf("move notes say nothing about the skipped list: %q", text)
	}

	var rn Notes
	renameReportOf("a", "b", vault.RenameResult{SkippedReadOnly: []string{"raw/" + strings.Repeat("x", 1500)}, SkippedReadOnlyTotal: 1}, &rn)
	rtext := strings.Join(rn.items, "\n")
	if strings.Contains(rtext, "path_too_long") {
		t.Errorf("rename notes claim path_too_long: %q", rtext)
	}
}
