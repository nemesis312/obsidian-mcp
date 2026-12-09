package sync

import (
	"bytes"
	"crypto/sha256"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
	"github.com/nemesis312/obsidian-mcp/v2/internal/memory"
	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"
)

func managedLessons(root string, note Note) bool {
	projectDir, underRoot := strings.CutPrefix(path.Dir(note.Path), root+"/")
	return underRoot && projectDir != "" && !strings.Contains(projectDir, "/") &&
		path.Base(note.Path) == "lessons.md" && bytes.Contains(note.Data, []byte(memory.LessonsStart))
}

func (p *syncPlan) recomputeLessons(root string, local inventory, remote map[string]Note) {
	excluded := make(map[string]bool)
	for _, conflict := range p.conflicts {
		for _, versions := range [][]*Version{conflict.Local, conflict.Remote} {
			for _, item := range versions {
				excluded[vault.SyncPathKey(item.Path)] = true
			}
		}
	}
	groups := make(map[string][]memory.Lesson)
	for _, note := range remote {
		if excluded[vault.SyncPathKey(note.Path)] || !strings.HasPrefix(note.Path, root+"/") {
			continue
		}
		fm, _, err := markdown.ParseFrontmatter(string(note.Data))
		if err != nil || fm == nil {
			continue
		}
		outcome, _ := fm.ScalarText("outcome")
		status, _ := fm.ScalarText("status")
		project, _ := fm.ScalarText("project")
		title, _ := fm.ScalarText("title")
		typ, _ := fm.ScalarText("type")
		if project == "" || title == "" || typ == "" || memory.IsWikiType(typ) ||
			markdown.Key(status) == memory.StatusSuperseded ||
			markdown.Key(outcome) != memory.OutcomeCorrected && markdown.Key(outcome) != memory.OutcomeDeadEnd {
			continue
		}
		correction, _ := fm.ScalarText("correction")
		if correction == "" {
			correction = title
		}
		dateText, _ := fm.ScalarText("updated")
		date, err := time.Parse(time.RFC3339, dateText)
		if err != nil {
			dateText, _ = fm.ScalarText("date")
			date, _ = time.Parse("2006-01-02", dateText)
		}
		lessonPath := memory.LessonsPath(root, project)
		groups[lessonPath] = append(groups[lessonPath], memory.Lesson{
			Path: note.Path, Title: title, Text: correction, Outcome: outcome, Date: date,
		})
	}
	positions := make(map[string]int, len(p.operations))
	for i, op := range p.operations {
		positions[op.Identity] = i
	}
	for path, note := range remote {
		if excluded[vault.SyncPathKey(path)] || !managedLessons(root, note) {
			continue
		}
		id, valid := noteIdentity(note)
		if !valid {
			continue
		}
		group := groups[path]
		slices.SortFunc(group, func(a, b memory.Lesson) int {
			if order := b.Date.Compare(a.Date); order != 0 {
				return order
			}
			return strings.Compare(a.Path, b.Path)
		})
		block := memory.RenderLessons(group[:min(50, len(group))])
		rendered, err := memory.ReplaceBlock(string(note.Data), block)
		if err != nil || len(rendered) > maxBlobBytes || rendered == string(note.Data) {
			continue
		}
		note.Data = []byte(rendered)
		remote[path] = note
		target := &Version{Note: note, Hash: sha256.Sum256(note.Data)}
		if i, exists := positions[id]; exists {
			p.operations[i].After = target
		} else if !sameVersion(local.versions[id], target) {
			p.operations = append(p.operations, operation{Identity: id, Before: local.versions[id], After: target})
		}
	}
	slices.SortFunc(p.operations, func(a, b operation) int { return strings.Compare(a.Identity, b.Identity) })
}
