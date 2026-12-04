package tools

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"

	"github.com/mark3labs/mcp-go/mcp"
)

// Argument rules. Clients and models send what they can: a number as a string,
// a boolean as "true", an array as one comma-separated string, a parameter
// name in another case, an extra parameter nobody declared. The tools accept
// every form below, deterministically, and refuse the rest with a sentence
// that names the parameter and says what to send:
//
//   - null, and an empty string, mean "not given" (the default applies).
//   - integer: a JSON number with no fraction (10 or 10.0) or a string of one
//     ("10", " 10 ", "10.0"). A value above the maximum or below the minimum
//     is moved to it and a note says so. 1.5, "ten", true and "NaN" are refused.
//   - boolean: true/false, the strings true/false/yes/no/1/0 in any case, and
//     the numbers 1 and 0.
//   - text: a string; a whole number or a boolean is read as its text
//     (tags: [2024] means "2024"). Objects and arrays are refused. Text longer
//     than 8 KiB (one item of a list: 512 bytes) is refused.
//   - list: an array of text, or a string that holds a JSON array, or one
//     comma-separated string. Items are trimmed, empty ones dropped, duplicates
//     removed (the first stays). More than the maximum is refused, or cut with
//     a note for a truncating list. An item over the longest allowed refuses the
//     call, except in a list that drops long items (seeds of query_graph): the
//     item is left out, its position is reported (args.LongItems) and the
//     others are still used.
//   - enum: text matched ignoring case and surrounding spaces.
//   - date: YYYY-MM-DD or RFC 3339 text.
//   - names: a parameter sent as Limit, MAXTOKENS or max-tokens is read as
//     limit / max_tokens (case, "_", "-" and spaces ignored) with a note; the
//     exact name wins if both are sent.
//   - unknown parameters are ignored and named in a note; one that looks like
//     a typo of a declared parameter says which. They never fail a call.
//
// Error text never repeats the value that was sent.

// args holds the arguments of one call, read and checked against the tool's
// declaration. Its accessors panic on a parameter the tool did not declare
// (a programming error that any test of the tool finds).
type args struct {
	def   *toolDef
	vals  map[string]any
	given map[string]bool
	long  map[string][]int // lists that drop long items: where the dropped ones were
	notes Notes
}

// parse reads and checks every declared parameter of req. The first problem is
// returned as a sentence for the caller. The returned args is never nil: on
// an error it still holds the notes made so far (a misspelt parameter name), so
// the error result can carry them.
//
// Read tools are lenient: an unknown parameter is ignored and named in a note.
// Write tools (newWriteTool) are strict: an unknown parameter is an error, so a
// misspelt guard such as dry_runn or expected_versoin can never be ignored
// while the write goes ahead; a variant of a declared name (case, "-", "_") is
// still honoured, because it can only mean that parameter. A parameter marked
// guard() that is sent empty or null is an error too, never "use the default".
func (d *toolDef) parse(req mcp.CallToolRequest) (*args, error) {
	a := &args{def: d, vals: map[string]any{}, given: map[string]bool{}, long: map[string][]int{}}
	raw, err := argumentObject(req)
	if err != nil {
		return a, err
	}

	// Map each sent name to a declared parameter: exact, then alike.
	resolved := map[string]any{}
	var unknown []string
	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	sort.Strings(keys) // never depend on map order
	for _, k := range keys {
		if _, ok := d.byName[k]; ok {
			resolved[k] = raw[k]
		}
	}
	for _, k := range keys {
		if _, ok := d.byName[k]; ok {
			continue
		}
		if p, ok := d.alike(k); ok {
			if _, taken := resolved[p]; !taken {
				resolved[p] = raw[k]
				a.notes.Addf("The parameter %s was read as %s. Use the exact name %s.", quoteName(k), p, p)
				continue
			}
		}
		unknown = append(unknown, k)
	}
	if err := a.noteUnknown(unknown); err != nil {
		return a, err
	}

	for _, p := range d.params {
		v, present := resolved[p.name]
		if present && p.isGuard && isEmpty(p, v) {
			return a, fmt.Errorf("%s was sent empty. It protects this call, so send a real value or leave it out. %s", p.name, p.acceptedForms())
		}
		if present && isAbsent(p, v) {
			present = false
		}
		if !present {
			if p.isRequired {
				return a, fmt.Errorf("%s is required. %s", p.name, p.acceptedForms())
			}
			a.vals[p.name] = p.zero()
			continue
		}
		var val any
		var note string
		var err error
		if p.kind == kList {
			var items []string
			var long []int
			items, long, note, err = coerceList(p.name, v, p.maxItems, p.itemLimit(), p.truncate, p.dropLong, p.strictBytes)
			val = items
			if len(long) > 0 {
				a.long[p.name] = long
			}
		} else {
			val, note, err = p.coerce(v)
		}
		if err != nil {
			return a, err
		}
		if note != "" {
			a.notes.Add(note)
		}
		a.vals[p.name] = val
		a.given[p.name] = true
	}
	return a, nil
}

// argumentObject returns the arguments as a map; no arguments is an empty one.
func argumentObject(req mcp.CallToolRequest) (map[string]any, error) {
	switch m := req.Params.Arguments.(type) {
	case nil:
		return map[string]any{}, nil
	case map[string]any:
		return m, nil
	default:
		return nil, errors.New("The arguments must be a JSON object of named parameters, for example {\"query\": \"auth\"}.")
	}
}

// isAbsent reports whether v counts as "not given" for p: null always; an empty
// or white-space text for every parameter except raw text, which is passed
// through byte for byte (an empty string is a value).
func isAbsent(p param, v any) bool {
	if v == nil {
		return true
	}
	s, ok := v.(string)
	return ok && !p.raw && strings.TrimSpace(s) == ""
}

// isEmpty reports whether v is null or an empty string, for the guard check.
func isEmpty(p param, v any) bool {
	if v == nil {
		return true
	}
	s, ok := v.(string)
	return ok && strings.TrimSpace(s) == ""
}

// alike finds the declared parameter that k is the same as ignoring case and
// the separators "_", "-" and " ".
func (d *toolDef) alike(k string) (string, bool) {
	nk := looseName(k)
	if nk == "" {
		return "", false
	}
	for _, p := range d.params {
		if looseName(p.name) == nk {
			return p.name, true
		}
	}
	return "", false
}

// looseName folds a parameter name for comparison: lower case, "_" and "-"
// removed. A name with any other character (a space, a path, an accent) folds
// to "" and is never taken for a declared parameter.
func looseName(s string) string {
	var sb strings.Builder
	for _, r := range s {
		switch {
		case r == '_' || r == '-':
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			sb.WriteRune(r)
		case r >= 'A' && r <= 'Z':
			sb.WriteRune(r + 'a' - 'A')
		default:
			return ""
		}
	}
	return sb.String()
}

// quoteName quotes a parameter name for a note. A name that is not a plain
// identifier (it could be a path or any text) is not repeated.
func quoteName(k string) string {
	if k == "" || len(k) > 40 {
		return "(a name that is not a plain identifier)"
	}
	for _, r := range k {
		if !(r == '_' || r == '-' || r == '.' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return "(a name that is not a plain identifier)"
		}
	}
	return strconv.Quote(k)
}

const maxUnknownListed = 5

// unknownParts says that k is not a parameter: the statement, and what to do
// (the closest declared name when one is a likely typo, else the list).
func (a *args) unknownParts(k string) (statement, advice string) {
	statement = fmt.Sprintf("%s is not a parameter of this tool", quoteName(k))
	if near := a.def.nearest(k); near != "" {
		return statement, fmt.Sprintf("Did you mean %s?", near)
	}
	return statement, fmt.Sprintf("This tool takes: %s.", a.def.names())
}

// noteUnknown handles the parameters the tool does not declare, in sorted order.
// A read tool ignores them and says so in a note. A write tool refuses the call
// before anything is done.
func (a *args) noteUnknown(unknown []string) error {
	if len(unknown) == 0 {
		return nil
	}
	sort.Strings(unknown)
	var parts []string
	for i, k := range unknown {
		if i == maxUnknownListed {
			if a.def.writes {
				parts = append(parts, fmt.Sprintf("%d more unknown parameters.", len(unknown)-i))
			} else {
				a.notes.Addf("%d more unknown parameters were ignored.", len(unknown)-i)
			}
			break
		}
		st, adv := a.unknownParts(k)
		if a.def.writes {
			parts = append(parts, st+". "+adv)
		} else {
			a.notes.Add(st + " and was ignored. " + adv)
		}
	}
	if a.def.writes {
		return fmt.Errorf("Nothing was changed. %s Send the call again with the exact parameter names.", strings.Join(parts, " "))
	}
	return nil
}

// names lists the declared parameters, sorted.
func (d *toolDef) names() string {
	var names []string
	for _, p := range d.params {
		names = append(names, p.name)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// nearest returns the declared parameter within edit distance 2 of k (1 when
// the name is 4 letters or shorter), the closest first and then alphabetical,
// or "".
func (d *toolDef) nearest(k string) string {
	if len(k) > 40 {
		return ""
	}
	lk := strings.ToLower(k)
	best, bestDist := "", 99
	for _, p := range d.params {
		limit := 2
		if len(p.name) <= 4 {
			limit = 1
		}
		dist := editDistance(lk, strings.ToLower(p.name), limit)
		if dist <= limit && (dist < bestDist || dist == bestDist && p.name < best) {
			best, bestDist = p.name, dist
		}
	}
	return best
}

// editDistance is the Levenshtein distance of a and b, or limit+1 as soon as it
// is known to be larger. It works on bytes; names are ASCII.
func editDistance(a, b string, limit int) int {
	if d := len(a) - len(b); d > limit || -d > limit {
		return limit + 1
	}
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		rowMin := cur[0]
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
			rowMin = min(rowMin, cur[j])
		}
		if rowMin > limit {
			return limit + 1
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

// zero is the value of p when it was not sent.
func (p param) zero() any {
	switch p.kind {
	case kInt:
		return p.def
	case kBool:
		return p.defBool
	case kEnum:
		return p.defEnum
	case kList:
		return []string(nil)
	case kDate:
		return time.Time{}
	}
	return ""
}

// acceptedForms is the sentence that tells a caller what to send for p.
func (p param) acceptedForms() string {
	switch p.kind {
	case kInt:
		return fmt.Sprintf("Send a whole number from %d to %d, for example %d.", p.min, p.max, p.def)
	case kBool:
		return "Send true or false."
	case kEnum:
		return "Send one of: " + strings.Join(p.allowed, ", ") + "."
	case kList:
		return "Send an array of strings, or one comma-separated string."
	case kDate:
		return "Send a date as YYYY-MM-DD or RFC 3339, for example 2025-03-01 or 2025-03-01T10:00:00Z."
	}
	return "Send text."
}

// coerce reads v as p's kind. The note is non-empty when a number was moved
// into its range or items were cut.
func (p param) coerce(v any) (val any, note string, err error) {
	switch p.kind {
	case kInt:
		n, note, err := coerceInt(p.name, v, p.min, p.max)
		if err != nil {
			return nil, "", fmt.Errorf("%s: %w", p.name, err)
		}
		return n, note, nil
	case kBool:
		b, err := coerceBool(v)
		if err != nil {
			return nil, "", fmt.Errorf("%s must be true or false (a boolean, or the text true or false)", p.name)
		}
		return b, "", nil
	case kEnum:
		s, err := coerceText(v, 64)
		if err != nil {
			return nil, "", fmt.Errorf("%s must be one of: %s", p.name, strings.Join(p.allowed, ", "))
		}
		s = strings.ToLower(strings.TrimSpace(s))
		for _, a := range p.allowed {
			if a == s {
				return a, "", nil
			}
		}
		return nil, "", fmt.Errorf("%s must be one of: %s", p.name, strings.Join(p.allowed, ", "))
	case kList:
		items, _, note, err := coerceList(p.name, v, p.maxItems, p.itemLimit(), p.truncate, p.dropLong, p.strictBytes)
		if err != nil {
			return nil, "", err
		}
		return items, note, nil
	case kDate:
		s, err := coerceText(v, 64)
		if err != nil {
			return nil, "", fmt.Errorf("%s must be a date as YYYY-MM-DD or RFC 3339", p.name)
		}
		t, err := index.ParseFilterTime(s, p.endOfDay)
		if err != nil {
			return nil, "", fmt.Errorf("%s must be a date as YYYY-MM-DD or RFC 3339, for example 2025-03-01 or 2025-03-01T10:00:00Z", p.name)
		}
		return t, "", nil
	}
	limit := p.maxBytes
	if limit == 0 {
		limit = maxStringBytes
		if p.raw {
			limit = maxRawBytes
		}
	}
	s, err := coerceText(v, limit)
	if err != nil {
		if errors.Is(err, errTooLong) {
			return nil, "", fmt.Errorf("%s is too long: send at most %d bytes", p.name, limit)
		}
		if _, isBool := v.(bool); isBool {
			return nil, "", fmt.Errorf("%s must be text; true and false are not text. Send the words as a string", p.name)
		}
		return nil, "", fmt.Errorf("%s must be text (a string)", p.name)
	}
	if !p.raw {
		s = strings.TrimSpace(s)
	}
	return s, "", nil
}

var errTooLong = errors.New("too long")
var errBadType = errors.New("wrong type")

// coerceText reads v as text. max < 0 means no length check.
func coerceText(v any, max int) (string, error) {
	var s string
	switch x := v.(type) {
	case string:
		s = x
	case float64:
		if x != math.Trunc(x) || math.Abs(x) >= 1e15 {
			return "", errBadType
		}
		s = strconv.FormatFloat(x, 'f', -1, 64)
	case int:
		s = strconv.Itoa(x)
	case int64:
		s = strconv.FormatInt(x, 10)
	case json.Number:
		s = x.String()
	default: // booleans, objects, arrays and null are not text
		return "", errBadType
	}
	if max >= 0 && len(s) > max {
		return "", errTooLong
	}
	return s, nil
}

// coerceInt reads v as a whole number and moves it into [min, max]. The note
// says so when it had to. It echoes nothing but a number.
func coerceInt(name string, v any, min, max int) (n int, note string, err error) {
	bad := fmt.Errorf("must be a whole number from %d to %d, sent as a number or as a string of digits", min, max)
	var f float64
	ok := true
	switch x := v.(type) {
	case float64:
		f = x
	case int:
		f = float64(x)
	case int64:
		f = float64(x)
	case json.Number:
		f, ok = parseNumberText(x.String())
	case string:
		f, ok = parseNumberText(strings.TrimSpace(x))
	default:
		ok = false
	}
	if !ok || math.IsNaN(f) || (!math.IsInf(f, 0) && f != math.Trunc(f)) {
		return 0, "", bad
	}
	shown := "a very large number"
	if math.Abs(f) < 1e15 {
		shown = strconv.FormatInt(int64(f), 10)
	} else if f < 0 {
		shown = "a very small number"
	}
	switch {
	case f > float64(max):
		return max, fmt.Sprintf("%s was %s, above the maximum of %d; %d was used.", name, shown, max, max), nil
	case f < float64(min):
		return min, fmt.Sprintf("%s was %s, below the minimum of %d; %d was used.", name, shown, min, min), nil
	}
	return int(f), "", nil
}

// parseNumberText reads a decimal number written with digits, a sign, a point
// and an exponent only ("10", "-3", "10.0", "1e3"). Words such as NaN, Inf and
// hexadecimal forms are refused. A number too large for a float is infinite.
func parseNumberText(s string) (float64, bool) {
	if s == "" || len(s) > 400 {
		return 0, false
	}
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r == '+' || r == '-' || r == '.' || r == 'e' || r == 'E') {
			return 0, false
		}
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return 0, false
	}
	return f, true
}

// coerceBool reads v as a boolean.
func coerceBool(v any) (bool, error) {
	switch x := v.(type) {
	case bool:
		return x, nil
	case float64:
		switch x {
		case 1:
			return true, nil
		case 0:
			return false, nil
		}
	case int:
		switch x {
		case 1:
			return true, nil
		case 0:
			return false, nil
		}
	case string:
		switch strings.ToLower(strings.TrimSpace(x)) {
		case "true", "yes", "1":
			return true, nil
		case "false", "no", "0":
			return false, nil
		}
	}
	return false, errBadType
}

// coerceList reads v as a list of text items (see the rules at the top). With
// dropLong, an item over itemMax is left out instead of refusing the call, and
// its position is returned in long: the index it has in the list of all items
// (trimmed, not empty, not repeated), long ones included, counted before the
// list is cut to maxItems. A long item beyond the first maxItems is only
// counted in the cut note. Dropping keeps no copy of the item.
func coerceList(name string, v any, maxItems, itemMax int, truncate, dropLong, strictBytes bool) (items []string, long []int, note string, err error) {
	form := fmt.Errorf("%s must be an array of strings, or one comma-separated string", name)
	var raw []string
	switch x := v.(type) {
	case []string:
		raw = x
	case []any:
		for _, e := range x {
			if e == nil {
				return nil, nil, "", fmt.Errorf("%s must not contain null; send an array of strings", name)
			}
			s, err := coerceText(e, -1)
			if err != nil {
				return nil, nil, "", form
			}
			raw = append(raw, s)
		}
	case string:
		if len(x) > maxListInputBytes {
			return nil, nil, "", fmt.Errorf("%s is too long: send at most %d bytes", name, maxListInputBytes)
		}
		t := strings.TrimSpace(x)
		if strings.HasPrefix(t, "[") {
			var arr []any
			if json.Unmarshal([]byte(t), &arr) == nil {
				return coerceList(name, arr, maxItems, itemMax, truncate, dropLong, strictBytes)
			}
		}
		raw = strings.Split(x, ",")
	default:
		return nil, nil, "", form
	}
	seen := map[string]bool{}
	removed := 0     // invalid bytes taken out of the items
	var longAt []int // positions in the list of all items
	count := 0
	for _, s := range raw {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if len(s) > itemMax {
			if !dropLong {
				return nil, nil, "", fmt.Errorf("an item of %s is longer than %d bytes", name, itemMax)
			}
			// Repeats are told apart by a hash-sized key, so a long item is not
			// kept in memory.
			key := fmt.Sprintf("\x00%x", sha256.Sum256([]byte(s)))
			if !seen[key] {
				seen[key] = true
				longAt = append(longAt, count)
				count++
			}
			continue
		}
		// Clean first, so two items that differ only in invalid bytes are one.
		if clean := cleanItem(s); len(clean) != len(s) {
			if strictBytes {
				return nil, nil, "", fmt.Errorf("an item of %s has a NUL or invalid UTF-8 byte; send plain text items", name)
			}
			removed += len(s) - len(clean)
			s = strings.TrimSpace(clean)
			if s == "" {
				continue
			}
		}
		if seen[s] {
			continue
		}
		seen[s] = true
		items = append(items, s)
		count++
	}
	if count > maxItems {
		if !truncate {
			return nil, nil, "", fmt.Errorf("%s accepts at most %d items; %d were sent", name, maxItems, count)
		}
		note = fmt.Sprintf("%s had %d items; only the first %d were used.", name, count, maxItems)
		// Keep the first maxItems of all items, long ones included.
		longAt = longAt[:sort.SearchInts(longAt, maxItems)]
		items = items[:maxItems-len(longAt)]
	}
	if removed > 0 {
		if note != "" {
			note += " "
		}
		note += fmt.Sprintf("%s: %d invalid bytes (NUL or invalid UTF-8) were removed from its items.", name, removed)
	}
	return items, longAt, note, nil
}

// cleanItem removes NUL bytes and invalid UTF-8 from a list item.
func cleanItem(s string) string {
	if utf8.ValidString(s) && !strings.ContainsRune(s, 0) {
		return s
	}
	return strings.ReplaceAll(strings.ToValidUTF8(s, ""), "\x00", "")
}

// Accessors. They return the value read by parse (the default when the
// parameter was not sent).

func (a *args) value(name string) any {
	v, ok := a.vals[name]
	if !ok {
		panic("tools: tool " + a.def.name + " reads the undeclared parameter " + name)
	}
	return v
}

// Str is a text parameter ("" when not sent).
func (a *args) Str(name string) string { return a.value(name).(string) }

// Int is an integer parameter, already inside its range.
func (a *args) Int(name string) int { return a.value(name).(int) }

// Bool is a boolean parameter.
func (a *args) Bool(name string) bool { return a.value(name).(bool) }

// Enum is an enum parameter, one of its allowed values.
func (a *args) Enum(name string) string { return a.value(name).(string) }

// LongItems returns where the items of a list parameter that were dropped for
// being too long stood, in the order described at coerceList (nil when none).
func (a *args) LongItems(name string) []int {
	a.value(name)
	return append([]int(nil), a.long[name]...)
}

// List is a list parameter (nil when not sent). The slice is the caller's.
func (a *args) List(name string) []string {
	return append([]string(nil), a.value(name).([]string)...)
}

// Time is a date parameter (the zero time when not sent).
func (a *args) Time(name string) time.Time { return a.value(name).(time.Time) }

// Given reports whether the caller sent a non-empty value for name.
func (a *args) Given(name string) bool {
	a.value(name)
	return a.given[name]
}

// Notes returns the notes the argument rules made so far (clamped numbers,
// unknown or renamed parameters), as a copy the handler adds its own to. Every
// response carries its notes under the key "notes".
func (a *args) Notes() Notes { return a.notes.Copy() }

// Filter builds the note filter from the standard filter parameters the tool
// declared (see filterParams). The vault checks it (Normalize) and answers an
// invalid one with an error that says what is wrong.
func (a *args) Filter() index.Filter {
	f := index.Filter{Memory: a.def.memory}
	has := func(n string) bool { _, ok := a.vals[n]; return ok }
	if has("folder") {
		f.Folder = a.Str("folder")
	}
	if has("project") {
		f.Project = a.Str("project")
	}
	if has("type") {
		f.Type = a.Str("type")
	}
	if has("status") {
		f.Status = a.Str("status")
	}
	if has("tags") {
		f.Tags = a.List("tags")
	}
	if has("since") {
		f.Since = a.Time("since")
	}
	if has("until") {
		f.Until = a.Time("until")
	}
	return f
}

// fingerprint identifies the request a cursor was issued for: the tool and
// the normalized value of every parameter except cursor, limit and those
// marked notInCursor. Two calls with the same meaning (a number sent as text,
// a default sent explicitly) have the same fingerprint.
func (a *args) fingerprint() string {
	parts := []string{a.def.name}
	if a.def.memory {
		parts = append(parts, "memory=true")
	}
	for _, p := range a.def.params {
		if !p.fingerprinted() {
			continue
		}
		var s string
		switch v := a.vals[p.name].(type) {
		case string:
			s = v
		case int:
			s = strconv.Itoa(v)
		case bool:
			s = strconv.FormatBool(v)
		case []string:
			s = strings.Join(v, "\x1f")
		case time.Time:
			if !v.IsZero() {
				s = v.UTC().Format(time.RFC3339Nano)
			}
		}
		parts = append(parts, p.name+"="+s)
	}
	return fingerprint(parts...)
}
