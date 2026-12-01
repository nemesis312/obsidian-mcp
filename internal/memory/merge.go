package memory

import (
	"fmt"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/nemesis312/obsidian-mcp/internal/markdown"
)

// RelationValue is the wikilink the server writes for target, for a body line
// or a frontmatter relation: "[[target]]". The target is cleaned first, so it
// has no bracket, pipe or backtick and the link is never inside code. YAML
// quotes the value when the note is written. An unusable target gives "".
func RelationValue(target string) string {
	t := cleanTarget(target)
	if t == "" {
		return ""
	}
	return "[[" + t + "]]"
}

// PlanCreate builds a new memory: its vault-relative path (see Layout, with
// s.Root) and its full content. The frontmatter carries id, title, type,
// project, status, tags, created, updated, outcome, correction and relations,
// in that order. The body is, in order, a link line for a source note's
// derived_from targets, the caller's content and a "## Related" section.
func PlanCreate(s Save, now time.Time) (path string, content string, err error) {
	if s, err = s.clean(true); err != nil {
		return "", "", err
	}
	id, err := ResolveID(s)
	if err != nil {
		return "", "", err
	}
	status := s.Status
	if status == "" {
		status = DefaultStatus(s.Type)
	}
	fm := &yaml.Node{Kind: yaml.MappingNode}
	add := func(k string, v any) error {
		var vn yaml.Node
		if err := vn.Encode(v); err != nil {
			return err
		}
		fm.Content = append(fm.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: k}, &vn)
		return nil
	}
	pairs := []struct {
		k string
		v any
		// skip says to leave the key out.
		skip bool
	}{
		{"id", id, false}, {"title", s.Title, false}, {"type", s.Type, false},
		{"project", s.Project, false}, {"status", status, false},
		{"tags", s.Tags, len(s.Tags) == 0},
		{"created", stamp(now), false}, {"updated", stamp(now), false},
		{"outcome", s.Outcome, s.Outcome == ""},
		{"correction", s.Correction, s.Correction == ""},
	}
	rels := relationsOf(s)
	for _, p := range pairs {
		if p.skip {
			continue
		}
		if err := add(p.k, p.v); err != nil {
			return "", "", fmt.Errorf("encode %s: %w", p.k, err)
		}
	}
	if len(rels) > 0 {
		if err := add("relations", rels); err != nil {
			return "", "", fmt.Errorf("encode relations: %w", err)
		}
	}
	y, err := yaml.Marshal(fm)
	if err != nil {
		return "", "", fmt.Errorf("encode frontmatter: %w", err)
	}

	var body strings.Builder
	if s.Type == "source" && len(s.DerivedFrom) > 0 {
		links := make([]string, len(s.DerivedFrom))
		for i, t := range s.DerivedFrom {
			links[i] = RelationValue(t)
		}
		body.WriteString("Derived from: " + strings.Join(links, ", ") + "\n\n")
	}
	if c := strings.TrimSpace(s.Content); c != "" {
		body.WriteString(c + "\n")
	}
	out := body.String()
	out = addRelated(out, s.Related)

	content = "---\n" + string(y) + "---\n"
	if out != "" {
		content += "\n" + out
	}
	return Layout(s.Root, s.Project, s.Type, s.Title, now), content, nil
}

// relationsOf is the relations map of a new note: supersedes and derived_from
// as lists of wikilinks, with the name kept stable.
func relationsOf(s Save) map[string][]string {
	rels := map[string][]string{}
	for name, targets := range map[string][]string{"supersedes": s.Supersedes, "derived_from": s.DerivedFrom} {
		for _, t := range targets {
			if v := RelationValue(t); v != "" {
				rels[name] = append(rels[name], v)
			}
		}
	}
	return rels
}

// str renders a decoded YAML scalar as text.
func str(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case time.Time:
		return stamp(t)
	}
	return fmt.Sprint(v)
}

// MergeFrontmatter applies the additive merge rules of a save to the
// frontmatter old of an existing memory and returns the keys to write.
//
//   - Scalars the caller sent (title, status, outcome, correction) replace the
//     old value when it differs; scalars not sent are not in the result.
//   - tags and the relations supersedes and derived_from are unioned: the old
//     entries first, in order, then the new ones, with no repeat.
//   - id, project, type and created never change. A project or a type that
//     differs from the note's is an error that names update_frontmatter. A
//     note with no id gets one, so the identity survives a title change.
//   - updated is set to now when and only when something else changed.
func MergeFrontmatter(old map[string]any, s Save, now time.Time) (updates map[string]any, changed bool, err error) {
	if s, err = s.clean(false); err != nil {
		return nil, false, err
	}
	updates = map[string]any{}
	for _, f := range []struct{ key, sent string }{{"project", s.Project}, {"type", s.Type}} {
		have := cleanLine(str(old[f.key]), MaxFieldBytes)
		if f.sent == "" {
			continue
		}
		if have == "" {
			updates[f.key] = f.sent // a note found by id that lacks the key
		} else if markdown.Key(have) != markdown.Key(f.sent) {
			return nil, false, fmt.Errorf("%s of this memory is %q and the call sent %q: "+
				"a memory keeps its %s; use update_frontmatter to change it", f.key, have, f.sent, f.key)
		}
	}
	oldID := strings.TrimSpace(str(old["id"]))
	switch {
	case oldID == "":
		id := s.ID
		if id == "" {
			p := firstNonEmpty(cleanLine(str(old["project"]), MaxFieldBytes), s.Project)
			t := firstNonEmpty(s.Title, cleanLine(str(old["title"]), MaxTitleBytes))
			if p != "" && t != "" {
				id = DeriveID(p, t)
			}
		}
		if id != "" {
			updates["id"] = id
		}
	case s.ID != "" && markdown.Key(s.ID) != markdown.Key(oldID):
		return nil, false, fmt.Errorf("id of this memory is %q and the call sent %q: an id never changes", oldID, s.ID)
	}
	for _, f := range []struct{ key, sent string }{
		{"title", s.Title}, {"status", s.Status}, {"outcome", s.Outcome}, {"correction", s.Correction},
	} {
		if f.sent != "" && f.sent != str(old[f.key]) {
			updates[f.key] = f.sent
		}
	}
	if tags, ok := unionList(old["tags"], s.Tags); ok {
		updates["tags"] = tags
	}
	if rels, ok := mergeRelations(old["relations"], s); ok {
		updates["relations"] = rels
	}
	if len(updates) == 0 {
		return updates, false, nil
	}
	updates["updated"] = stamp(now)
	return updates, true, nil
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// asList reads a YAML value as a list: a list as it is, a scalar as one
// entry, null as none.
func asList(v any) []any {
	switch t := v.(type) {
	case nil:
		return nil
	case []any:
		return t
	}
	return []any{v}
}

// unionList returns old followed by the entries of add that old lacks (a
// case-sensitive comparison of their text) and whether anything was added.
// Old entries are kept as decoded.
func unionList(old any, add []string) ([]any, bool) {
	cur := asList(old)
	seen := make(map[string]bool, len(cur)+len(add))
	for _, v := range cur {
		seen[str(v)] = true
	}
	out := append([]any(nil), cur...)
	added := false
	for _, a := range add {
		if !seen[a] {
			seen[a] = true
			out = append(out, a)
			added = true
		}
	}
	return out, added
}

// mergeRelations unions the supersedes and derived_from targets of s into the
// old relations value. Other relation names, and the order of the keys, are
// kept; the value is rewritten only when something is added.
func mergeRelations(old any, s Save) (map[string]any, bool) {
	cur, _ := old.(map[string]any)
	out := make(map[string]any, len(cur)+2)
	for k, v := range cur {
		out[k] = v
	}
	changed := false
	for _, f := range []struct {
		name    string
		targets []string
	}{{"derived_from", s.DerivedFrom}, {"supersedes", s.Supersedes}} {
		var add []string
		for _, t := range f.targets {
			if v := RelationValue(t); v != "" {
				add = append(add, v)
			}
		}
		if len(add) == 0 {
			continue
		}
		if list, ok := unionList(out[f.name], add); ok {
			out[f.name] = list
			changed = true
		}
	}
	if !changed {
		return nil, false
	}
	return out, true
}

// PlanUpdate decides how a save changes an existing memory. existing is the
// whole note and fm its decoded frontmatter.
//
// By default the update is additive: the caller's content becomes a dated
// entry at the end of the "## Updates" section (created when missing),
// unless an identical entry is already there, and related targets the note
// does not link to yet are added under "## Related". With ReplaceBody the
// content replaces the whole body (the caller must hold a version token; that
// check belongs to the vault). A save that changes nothing returns a Plan
// with Unchanged set and nothing to write.
func PlanUpdate(s Save, existing string, fm map[string]any, now time.Time) (Plan, error) {
	s, err := s.clean(false)
	if err != nil {
		return Plan{}, err
	}
	updates, fmChanged, err := MergeFrontmatter(fm, s, now)
	if err != nil {
		return Plan{}, err
	}
	body := existing
	if _, _, blockEnd, ok := markdown.FrontmatterSpan(existing); ok {
		body = existing[blockEnd:]
	}

	var p Plan
	newBody := body
	if s.ReplaceBody {
		newBody = strings.TrimSpace(s.Content)
		if newBody != "" {
			newBody += "\n"
		}
		newBody = addRelated(newBody, s.Related)
		if newBody != "" && !strings.HasPrefix(newBody, "\n") && body != "" && strings.HasPrefix(body, "\n") {
			newBody = "\n" + newBody // keep the blank line after the frontmatter
		}
	} else {
		if text := strings.TrimSpace(s.Content); text != "" && !ContainsEntry(body, text) {
			p.BodyAdd = UpdatesEntry(now, text)
			newBody = appendUpdate(newBody, p.BodyAdd)
		}
		newBody = addRelated(newBody, s.Related)
	}
	bodyChanged := newBody != body

	if !fmChanged && !bodyChanged {
		return Plan{Unchanged: true}, nil
	}
	if !fmChanged {
		updates["updated"] = stamp(now)
	}
	p.Frontmatter = updates
	if bodyChanged {
		p.NewBody, p.HasBody = newBody, true
	}
	return p, nil
}
