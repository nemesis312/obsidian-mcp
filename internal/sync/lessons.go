package sync

import (
	"bytes"
	"crypto/sha256"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
	"github.com/nemesis312/obsidian-mcp/v2/internal/memory"
	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"
)

func managedLessons(note Note) bool {
	return path.Base(note.Path) == "lessons.md" &&
		(bytes.Contains(note.Data, []byte(memory.LessonsStart)) || bytes.Contains(note.Data, []byte(memory.LessonsEnd)))
}

func (p *syncPlan) recomputeLessons(state *checkpoint, local, fetched inventory, remote map[string]Note, tip Commit) {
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
	for _, rel := range slices.Sorted(maps.Keys(remote)) {
		note := remote[rel]
		if !managedLessons(note) {
			continue
		}
		id, valid := noteIdentity(note)
		position, planned := positions[id]
		if !valid || excluded[vault.SyncPathKey(rel)] && !planned {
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
		if err == nil && len(rendered) > maxBlobBytes {
			rendered, err = memory.ReplaceBlock(string(note.Data), memory.RenderLessons(nil))
		}
		if err != nil || len(rendered) > maxBlobBytes {
			delete(remote, rel)
			if previous := fetched.versions[id]; previous != nil {
				remote[previous.Path] = previous.Note
			}
			key := conflictKey(id)
			p.conflicts[key] = conflict{ID: key, Identity: id, Revision: state.nextConflictRevision(),
				Reason: "generated lessons block cannot be safely synchronized", Tip: tip,
				Base: state.Bases[id].Version, Local: variants(local, id), Remote: variants(fetched, id)}
			if planned {
				// Keep indices valid until all derivations are processed.
				p.operations[position] = operation{}
			}
			continue
		}
		if rendered == string(note.Data) {
			continue
		}
		note.Data = []byte(rendered)
		remote[rel] = note
		target := &Version{Note: note, Hash: sha256.Sum256(note.Data)}
		if planned {
			p.operations[position].After = target
		} else if !sameVersion(local.versions[id], target) {
			p.operations = append(p.operations, operation{Identity: id, Before: local.versions[id], After: target})
		}
	}
	p.operations = slices.DeleteFunc(p.operations, func(op operation) bool { return op.Identity == "" })
	slices.SortFunc(p.operations, func(a, b operation) int { return strings.Compare(a.Identity, b.Identity) })
}
