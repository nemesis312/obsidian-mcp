package memory

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
)

var ErrReconcileConflict = errors.New("memory: concurrent versions require explicit resolution")

// Reconcile combines compatible edits without changing the inputs. Nil means
// the note is absent. Human-authored sections and incompatible edits are
// preserved by returning a conflict for the caller to record with all inputs.
// lessons, when supplied, is the recomputed projection for an existing managed
// lessons block. Its surrounding Markdown still follows ordinary merge rules.
func Reconcile(base, local, remote []byte, lessons *string) ([]byte, error) {
	for _, version := range [][]byte{base, local, remote} {
		if version != nil && !validReconcileVersion(version) {
			return nil, ErrReconcileConflict
		}
	}
	matches := func(a, b []byte) bool { return (a == nil) == (b == nil) && bytes.Equal(a, b) }
	var result []byte
	switch {
	case matches(local, remote), matches(remote, base):
		result = local
	case matches(local, base):
		result = remote
	case local == nil || remote == nil:
		return nil, ErrReconcileConflict
	default:
		var err error
		result, err = reconcileNote(base, local, remote, lessons != nil)
		if err != nil {
			return nil, err
		}
	}
	if lessons != nil && bytes.Contains(result, []byte(LessonsStart)) {
		rendered, err := ReplaceBlock(string(result), *lessons)
		if err != nil {
			return nil, ErrReconcileConflict
		}
		return []byte(rendered), nil
	}
	return result, nil
}

func validReconcileVersion(version []byte) bool {
	if !utf8.Valid(version) || bytes.IndexByte(version, 0) >= 0 {
		return false
	}
	note := string(version)
	if _, _, err := markdown.ParseFrontmatter(note); err != nil {
		return false
	}
	if !strings.Contains(note, LessonsStart) && !strings.Contains(note, LessonsEnd) {
		return true
	}
	_, err := ReplaceBlock(note, RenderLessons(nil))
	return err == nil
}

type noteParts struct {
	header string
	body   string
	fields map[string]any
}

func splitReconcileNote(version []byte, deriveLessons bool) noteParts {
	note := string(version)
	if deriveLessons && strings.Contains(note, LessonsStart) {
		// Keep the block in place while removing its derived differences.
		note, _ = ReplaceBlock(note, RenderLessons(nil))
	}
	fm, _, _ := markdown.ParseFrontmatter(note) // checked before merge
	if fm == nil {
		return noteParts{body: note}
	}
	_, _, end, _ := markdown.FrontmatterSpan(note)
	return noteParts{header: note[:end], body: note[end:], fields: fm.Data}
}

func reconcileNote(base, local, remote []byte, deriveLessons bool) ([]byte, error) {
	b, l, r := splitReconcileNote(base, deriveLessons), splitReconcileNote(local, deriveLessons), splitReconcileNote(remote, deriveLessons)
	header, ok := chooseVersion(b.header, l.header, r.header)
	if !ok {
		var err error
		header, err = mergeMetadata(b, l, r)
		if err != nil {
			return nil, err
		}
	}
	body, ok := chooseVersion(b.body, l.body, r.body)
	if !ok {
		body, ok = mergeUpdateBodies(b.body, l.body, r.body)
		if !ok {
			return nil, ErrReconcileConflict
		}
	}
	return []byte(header + body), nil
}

func chooseVersion[T comparable](base, local, remote T) (T, bool) {
	if local == remote || remote == base {
		return local, true
	}
	return remote, local == base
}

type metadataValue struct {
	value   any
	present bool
}

func field(fields map[string]any, key string) metadataValue {
	value, present := fields[key]
	return metadataValue{value: value, present: present}
}

func mergeMetadata(base, local, remote noteParts) (string, error) {
	keys := make(map[string]bool)
	for _, fields := range []map[string]any{base.fields, local.fields, remote.fields} {
		for key := range fields {
			keys[key] = true
		}
	}
	// Pick a deterministic anchor while retaining its comments and formatting.
	anchor := local
	if remote.header < local.header {
		anchor = remote
	}
	comments := func(header string) string {
		var result strings.Builder
		for _, line := range strings.Split(header, "\n") {
			if _, comment, ok := strings.Cut(line, "#"); ok {
				result.WriteString(comment)
				result.WriteByte('\n')
			}
		}
		return result.String()
	}
	bc, lc, rc := comments(base.header), comments(local.header), comments(remote.header)
	wanted, ok := chooseVersion(bc, lc, rc)
	if !ok {
		return "", ErrReconcileConflict
	}
	if comments(anchor.header) != wanted {
		if lc == wanted {
			anchor = local
		} else {
			anchor = remote
		}
	}
	updates := make(map[string]any)
	for key := range keys {
		b, l, r := field(base.fields, key), field(local.fields, key), field(remote.fields, key)
		var chosen metadataValue
		switch {
		case reflect.DeepEqual(l, r), reflect.DeepEqual(b, r):
			chosen = l
		case reflect.DeepEqual(b, l):
			chosen = r
		default:
			if stamp, ok := mergeTimestamp(key, l, r); ok {
				chosen = stamp
				break
			}
			list, ok := mergeMetadataList(key, b, l, r)
			if !ok {
				return "", ErrReconcileConflict
			}
			chosen = metadataValue{value: list, present: true}
		}
		if reflect.DeepEqual(chosen, field(anchor.fields, key)) {
			continue
		}
		if chosen.present && chosen.value == nil {
			return "", ErrReconcileConflict // the editor uses nil to remove a key
		}
		updates[key] = chosen.value
	}
	header, err := markdown.UpdateFrontmatter(anchor.header, updates)
	if err != nil || comments(header) != wanted {
		return "", ErrReconcileConflict
	}
	return header, nil
}

// mergeTimestamp settles the server-managed stamps when both sides changed
// them: created keeps the earliest instant and updated the latest. Ties use
// the smaller text, so the result does not depend on which side is local.
// A missing or unparseable stamp still conflicts.
func mergeTimestamp(key string, local, remote metadataValue) (metadataValue, bool) {
	if key != "created" && key != "updated" {
		return metadataValue{}, false
	}
	lt, lOK := timestampValue(local)
	rt, rOK := timestampValue(remote)
	if !lOK || !rOK {
		return metadataValue{}, false
	}
	switch {
	case lt.Equal(rt):
		if fmt.Sprint(remote.value) < fmt.Sprint(local.value) {
			return remote, true
		}
		return local, true
	case (key == "created") == rt.Before(lt):
		return remote, true
	default:
		return local, true
	}
}

func timestampValue(value metadataValue) (time.Time, bool) {
	if !value.present {
		return time.Time{}, false
	}
	switch v := value.value.(type) {
	case time.Time:
		return v, true
	case string:
		for _, layout := range []string{TimeLayout, time.RFC3339} {
			if t, err := time.Parse(layout, v); err == nil {
				return t, true
			}
		}
	}
	return time.Time{}, false
}

func mergeMetadataList(key string, base, local, remote metadataValue) ([]string, bool) {
	switch key {
	case "tags", "related", "supersedes", "derived_from":
	default:
		return nil, false
	}
	toSet := func(value metadataValue) (map[string]string, bool) {
		set := make(map[string]string)
		if !value.present {
			return set, true
		}
		items, ok := value.value.([]any)
		if !ok {
			return nil, false
		}
		for _, item := range items {
			label, ok := item.(string)
			if !ok {
				return nil, false
			}
			if _, exists := set[markdown.Key(label)]; exists {
				return nil, false
			}
			set[markdown.Key(label)] = label
		}
		return set, true
	}
	b, bOK := toSet(base)
	l, lOK := toSet(local)
	r, rOK := toSet(remote)
	if !bOK || !lOK || !rOK {
		return nil, false
	}
	return mergeStringSets(b, l, r)
}

func mergeStringSets(base, local, remote map[string]string) ([]string, bool) {
	keys := make(map[string]bool, len(base)+len(local)+len(remote))
	for _, set := range []map[string]string{base, local, remote} {
		for key := range set {
			keys[key] = true
		}
	}
	var result []string
	for key := range keys {
		type member struct {
			label   string
			present bool
		}
		get := func(set map[string]string) member {
			label, present := set[key]
			return member{label, present}
		}
		chosen, ok := chooseVersion(get(base), get(local), get(remote))
		if !ok {
			return nil, false
		}
		if chosen.present {
			result = append(result, chosen.label)
		}
	}
	slices.Sort(result)
	return result, true
}

type updateParts struct {
	prefix  string
	suffix  string
	entries map[string]string
}

func splitUpdateBody(body string) (updateParts, bool) {
	ranges, mask := sectionRanges(body, updatesHeading)
	if len(ranges) != 1 {
		return updateParts{prefix: body}, len(ranges) == 0
	}
	start, end := ranges[0][0], ranges[0][1]
	parts := updateParts{prefix: body[:start], suffix: body[end:], entries: make(map[string]string)}
	var at []int
	for pos := start; pos < end; {
		line, _, _ := strings.Cut(mask[pos:end], "\n")
		if isEntryDelimiter(strings.TrimSuffix(line, "\r")) {
			at = append(at, pos)
		}
		pos += len(line) + 1
	}
	if len(at) == 0 {
		return parts, strings.TrimSpace(body[start:end]) == ""
	}
	if strings.TrimSpace(body[start:at[0]]) != "" {
		return parts, false
	}
	at = append(at, end)
	for i, pos := range at[:len(at)-1] {
		entry := strings.TrimRight(body[pos:at[i+1]], "\r\n")
		key, _, _ := strings.Cut(entry, "\n")
		key = strings.TrimRight(key, " \t\r")
		group := strings.Split(parts.entries[key], "\x00")
		if !slices.Contains(group, entry) {
			if parts.entries[key] == "" {
				group = group[:0]
			}
			group = append(group, entry)
			slices.Sort(group)
			parts.entries[key] = strings.Join(group, "\x00")
		}
	}
	return parts, true
}

func mergeUpdateBodies(base, local, remote string) (string, bool) {
	b, bOK := splitUpdateBody(base)
	l, lOK := splitUpdateBody(local)
	r, rOK := splitUpdateBody(remote)
	if !bOK || !lOK || !rOK || l.entries == nil || r.entries == nil {
		return "", false
	}
	prefix, pOK := chooseVersion(b.prefix, l.prefix, r.prefix)
	suffix, sOK := chooseVersion(b.suffix, l.suffix, r.suffix)
	for key, left := range l.entries {
		right, exists := r.entries[key]
		if !exists {
			continue
		}
		baseline := b.entries[key]
		leftItems, rightItems := strings.Split(left, "\x00"), strings.Split(right, "\x00")
		retainsBase := func(items []string) bool {
			for _, entry := range strings.Split(baseline, "\x00") {
				if entry != "" && !slices.Contains(items, entry) {
					return false
				}
			}
			return true
		}
		if retainsBase(leftItems) && retainsBase(rightItems) {
			all := append(leftItems, rightItems...)
			slices.Sort(all)
			union := strings.Join(slices.Compact(all), "\x00")
			l.entries[key], r.entries[key] = union, union
		}
	}
	entries, eOK := mergeStringSets(b.entries, l.entries, r.entries)
	if !pOK || !sOK || !eOK {
		return "", false
	}
	if len(entries) == 0 {
		return prefix + suffix, true
	}
	eol := eolOf(prefix)
	return prefix + strings.ReplaceAll(strings.Join(entries, eol+eol), "\x00", eol+eol) + eol + eol + suffix, true
}
