package tools

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"
)

// Hostile reports: thousands of entries with the longest paths and error texts
// the vault could produce. The report stays under the wire cap, its counts are
// exact, its lists are the first entries sorted, and a cut is said in the notes.
func TestRenameReportHostileSizes(t *testing.T) {
	long := strings.Repeat("d/", 480) + "n"
	var res vault.RenameResult
	for i := 4999; i >= 0; i-- { // unsorted on purpose
		res.Renamed = append(res.Renamed, fmt.Sprintf("%s%05d.md", long, i))
	}
	for i := 299; i >= 0; i-- {
		res.Failed = append(res.Failed, vault.RenameFailure{
			Path:  fmt.Sprintf("%s%05d.md", long, i),
			Error: "frontmatter skipped: " + strings.Repeat("<&\"é\n", 3000),
		})
	}
	var n Notes
	rep := renameReportOf("old", "new", res, &n)
	rep.Notes = n
	if size := wireSize(jsonResult(rep)); size > HardCapBytes {
		t.Fatalf("the report is %d bytes on the wire, over %d", size, HardCapBytes)
	}
	if rep.NotesUpdated != 5000 || rep.FailedTotal != 300 || rep.FrontmatterSkippedTotal != 300 {
		t.Errorf("counts: %d %d %d", rep.NotesUpdated, rep.FailedTotal, rep.FrontmatterSkippedTotal)
	}
	if len(rep.RenamedFiles) == 0 || len(rep.RenamedFiles) > reportMaxEntries || !rep.RenamedTruncated || !rep.FailedTruncated || len(rep.FailedFiles) == 0 || len(rep.FailedFiles) > reportMaxEntries {
		t.Errorf("lists: renamed %d (%v) failed %d (%v)", len(rep.RenamedFiles), rep.RenamedTruncated, len(rep.FailedFiles), rep.FailedTruncated)
	}
	if !sort.StringsAreSorted(rep.RenamedFiles) || !strings.HasSuffix(rep.RenamedFiles[0], "00000.md") {
		t.Errorf("renamed_files is not the first sorted entries: %.60s", rep.RenamedFiles[0])
	}
	if !strings.HasSuffix(rep.FailedFiles[0].Path, "00000.md") || len(rep.FailedFiles[0].Error) > maxReportErrorBytes+4 {
		t.Errorf("failed_files[0]: path %.60s, error %d bytes", rep.FailedFiles[0].Path, len(rep.FailedFiles[0].Error))
	}
	joined := strings.Join(reportNotesText(rep.Notes), " ")
	omittedRenamed := 5000 - len(rep.RenamedFiles)
	omittedFailed := 300 - len(rep.FailedFiles)
	if !strings.Contains(joined, fmt.Sprintf("%d of the 5000 renamed notes are not listed", omittedRenamed)) || !strings.Contains(joined, fmt.Sprintf("%d of the 300 failed notes are not listed", omittedFailed)) {
		t.Errorf("the notes must say how many entries were left out (%d and %d): %v", omittedRenamed, omittedFailed, reportNotesText(rep.Notes))
	}
}

func TestMoveReportHostileSizes(t *testing.T) {
	long := strings.Repeat("d/", 480) + "n"
	var res vault.MoveResult
	res.From, res.To, res.Version = "a.md", "b.md", "sha256:x"
	for i := 799; i >= 0; i-- {
		var links []vault.LinkEdit
		for j := 0; j < 500; j++ {
			links = append(links, vault.LinkEdit{Old: "[[" + strings.Repeat("o", 2000) + "]]", New: "[[" + strings.Repeat("n", 2000) + "]]"})
		}
		res.Updated = append(res.Updated, vault.LinkChange{Path: fmt.Sprintf("%s%04d.md", long, i), Links: links})
		res.Failed = append(res.Failed, vault.RenameFailure{Path: fmt.Sprintf("%s%04d.md", long, i), Error: strings.Repeat("e<", 4000)})
		res.Warnings = append(res.Warnings, fmt.Sprintf("warning %04d: %s", i, strings.Repeat("w&", 3000)))
	}
	var n Notes
	rep := boundMoveResult(res, &n)
	rep.Notes = n
	if size := wireSize(jsonResult(rep)); size > HardCapBytes {
		t.Fatalf("the report is %d bytes on the wire, over %d", size, HardCapBytes)
	}
	if rep.FailedTotal != 800 || rep.UpdatedTotal != 800 || rep.WarningsTotal != 800 || !rep.Truncated {
		t.Errorf("counts: %d %d %d truncated %v", rep.FailedTotal, rep.UpdatedTotal, rep.WarningsTotal, rep.Truncated)
	}
	if len(rep.Failed) == 0 || len(rep.Updated) == 0 || len(rep.Warnings) == 0 || len(rep.Failed) > reportMaxEntries || len(rep.Updated) > reportMaxEntries || len(rep.Warnings) > reportMaxEntries {
		t.Errorf("lists: %d %d %d", len(rep.Failed), len(rep.Updated), len(rep.Warnings))
	}
	// Failures keep their share of the budget however big the other lists are.
	if len(rep.Failed) < 10 {
		t.Errorf("failures were squeezed out: %d listed", len(rep.Failed))
	}
	for _, u := range rep.Updated {
		if u.LinksTotal != 500 || len(u.Links) > maxLinksPerNote || !u.LinksTruncated {
			t.Fatalf("an updated entry lists %d of %d links", len(u.Links), u.LinksTotal)
		}
	}
	if rep.Failed[0].Path > rep.Failed[len(rep.Failed)-1].Path || rep.Updated[0].Path > rep.Updated[len(rep.Updated)-1].Path {
		t.Error("lists are not sorted by path")
	}
	if !strings.HasSuffix(rep.Updated[0].Path, "0000.md") || !strings.HasPrefix(rep.Warnings[0], "warning 0000") {
		t.Errorf("not the first entries: %.40s %.20s", rep.Updated[0].Path, rep.Warnings[0])
	}
}

// Nothing is cut when nothing is large.
func TestMoveReportSmallIsExact(t *testing.T) {
	res := vault.MoveResult{From: "a.md", To: "b.md", Version: "v",
		Updated:  []vault.LinkChange{{Path: "z.md", Links: []vault.LinkEdit{{Old: "[[a]]", New: "[[b]]"}}}, {Path: "m.md", Links: []vault.LinkEdit{{Old: "[[a]]", New: "[[b]]"}}}},
		Warnings: []string{"w2", "w1"}}
	var n Notes
	rep := boundMoveResult(res, &n)
	if rep.Truncated || rep.UpdatedTotal != 2 || rep.Updated[0].Path != "m.md" || rep.Warnings[0] != "w1" || rep.Failed == nil || n.Len() != 0 {
		t.Errorf("%+v notes %d", rep, n.Len())
	}
}

func TestCapListKeepsAtLeastOneAndCounts(t *testing.T) {
	items := make([]string, 500)
	for i := range items {
		items[i] = strings.Repeat("x", 1000)
	}
	kept, omitted := capList(items, 100, 5000, nil)
	if len(kept) == 0 || len(kept)+omitted != 500 || len(kept) > 5 {
		t.Errorf("kept %d omitted %d", len(kept), omitted)
	}
	kept, omitted = capList(items[:3], 100, 1<<20, nil)
	if len(kept) != 3 || omitted != 0 {
		t.Errorf("kept %d omitted %d", len(kept), omitted)
	}
}

// A cursor key too long for a cursor is dropped, so paging falls back to an offset.
func TestCursorKeyFallsBackToOffset(t *testing.T) {
	if cursorKey("short") != "short" || cursorKey(strings.Repeat("x", maxCursorKeyBytes+1)) != "" {
		t.Error("cursorKey")
	}
	a := &args{def: newTool("t", "", []param{cursorParam()}), vals: map[string]any{"cursor": ""}}
	var n Notes
	s := a.NextCursor(&n, cursor{Off: 5, After: cursorKey(strings.Repeat("é", 3000)), Total: 9})
	if s == "" || n.Len() != 0 {
		t.Errorf("a long key must not prevent a cursor: %q %v", s, n)
	}
}

func reportNotesText(n Notes) []string {
	b, _ := n.MarshalJSON()
	var out []string
	_ = json.Unmarshal(b, &out)
	return out
}

// Real write failures are listed before the notes whose frontmatter was only
// skipped, so a cut of failed_files never hides a failure behind skipped notes.
func TestRenameReportHardFailuresFirst(t *testing.T) {
	var res vault.RenameResult
	for i := 0; i < 250; i++ {
		res.Failed = append(res.Failed, vault.RenameFailure{Path: fmt.Sprintf("a%03d.md", i), Error: "frontmatter skipped: bad yaml"})
	}
	for i := 0; i < 3; i++ {
		res.Failed = append(res.Failed, vault.RenameFailure{Path: fmt.Sprintf("z%d.md", 2-i), Error: "write z: permission denied"})
	}
	var n Notes
	rep := renameReportOf("old", "new", res, &n)
	if rep.FailedTotal != 253 || rep.FrontmatterSkippedTotal != 250 || len(rep.FailedFiles) != reportMaxEntries || !rep.FailedTruncated {
		t.Fatalf("counts: %d %d listed %d", rep.FailedTotal, rep.FrontmatterSkippedTotal, len(rep.FailedFiles))
	}
	for i, want := range []string{"z0.md", "z1.md", "z2.md"} {
		if rep.FailedFiles[i].Path != want || strings.HasPrefix(rep.FailedFiles[i].Error, "frontmatter skipped") {
			t.Fatalf("failed_files[%d] = %+v, want the failure of %s first", i, rep.FailedFiles[i], want)
		}
	}
	if rep.FailedFiles[3].Path != "a000.md" || rep.FailedFiles[4].Path != "a001.md" {
		t.Errorf("skipped notes must follow, by path: %+v %+v", rep.FailedFiles[3], rep.FailedFiles[4])
	}
}
