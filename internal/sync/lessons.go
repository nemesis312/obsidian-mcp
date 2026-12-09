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

func managedLessons(note Note) bool {
	return path.Base(note.Path) == "lessons.md" && bytes.Contains(note.Data, []byte(memory.LessonsStart))
}

func (p *syncPlan) recomputeLessons(local inventory, remote map[string]Note) {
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
		if excluded[vault.SyncPathKey(note.Path)] {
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
		// Derivations use shared inputs in the same project directory tree,
		// regardless of which memory root wrote the original block.
		dir := path.Dir(note.Path)
		for dir != "." && path.Base(dir) != memory.Slug(project) {
			dir = path.Dir(dir)
		}
		if dir == "." {
			continue
		}
		lessonPath := path.Join(dir, "lessons.md")
		groups[lessonPath] = append(groups[lessonPath], memory.Lesson{
			Path: note.Path, Title: title, Text: correction, Outcome: outcome, Date: date,
		})
	}
	positions := make(map[string]int, len(p.operations))
	for i, op := range p.operations {
		positions[op.Identity] = i
	}
	for rel, note := range remote {
		if excluded[vault.SyncPathKey(rel)] || !bytes.Contains(note.Data, []byte(memory.LessonsStart)) {
			continue
		}
		id, valid := noteIdentity(note)
		if !valid {
			continue
		}
		group := groups[rel]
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
		remote[rel] = note
		target := &Version{Note: note, Hash: sha256.Sum256(note.Data)}
		if i, exists := positions[id]; exists {
			p.operations[i].After = target
		} else if !sameVersion(local.versions[id], target) {
			p.operations = append(p.operations, operation{Identity: id, Before: local.versions[id], After: target})
		}
	}
	slices.SortFunc(p.operations, func(a, b operation) int { return strings.Compare(a.Identity, b.Identity) })
}
