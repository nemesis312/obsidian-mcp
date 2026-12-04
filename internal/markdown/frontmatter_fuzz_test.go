package markdown_test

import (
	"fmt"
	"math/rand"
	"strconv"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
)

// The generator builds a frontmatter from blocks of YAML shapes (scalars,
// block scalars, flow collections, anchors, explicit keys, comments, odd line
// breaks, a document end), updates some of its keys, and checks what
// UpdateFrontmatter promises: a refusal, or a result that keeps every other
// key's value and bytes, decodes to the wanted data, and is stable when the
// same update is applied again.

type fuzzBlock struct {
	key   string
	lines []string // the lines of the block, without line terminators
}

func fuzzGenBlock(r *rand.Rand, key string, anchors *[]string) fuzzBlock {
	v := []string{"v", "hello world", "3", "true", "2024-01-02", "'q'", "\"d\"", "~", "x # c"}[r.Intn(9)]
	switch r.Intn(36) {
	case 0:
		return fuzzBlock{key, []string{key + ": " + v}}
	case 1:
		return fuzzBlock{key, []string{key + ": " + v + " # trailing"}}
	case 2:
		return fuzzBlock{key, []string{key + ":", "- a", "- b"}}
	case 3:
		return fuzzBlock{key, []string{key + ":", "  - a", "  # inner", "  - b"}}
	case 4:
		return fuzzBlock{key, []string{key + ": [a, b]"}}
	case 5:
		return fuzzBlock{key, []string{key + ": [a,", "  b]"}}
	case 6:
		return fuzzBlock{key, []string{key + ": |", "  line1", "", "  line2"}}
	case 7:
		return fuzzBlock{key, []string{key + ": |+", "  line1", "", ""}}
	case 8:
		return fuzzBlock{key, []string{key + ": >-", "  folded", "  more"}}
	case 9:
		return fuzzBlock{key, []string{key + ": |2-", "    ind", "   less"}}
	case 10:
		return fuzzBlock{key, []string{key + ": one", "  two", "  three"}}
	case 11:
		return fuzzBlock{key, []string{key + ": \"one", "#two", "three\""}}
	case 12:
		a := "an" + key
		*anchors = append(*anchors, a)
		return fuzzBlock{key, []string{key + ": &" + a + " val"}}
	case 13:
		if len(*anchors) > 0 {
			return fuzzBlock{key, []string{key + ": *" + (*anchors)[r.Intn(len(*anchors))]}}
		}
		return fuzzBlock{key, []string{key + ": !!str 5"}}
	case 14:
		return fuzzBlock{key, []string{key + ":"}}
	case 15:
		return fuzzBlock{key, []string{"? " + key, ": " + v}}
	case 16:
		return fuzzBlock{key, []string{"?", "  " + key, ": " + v}}
	case 17:
		return fuzzBlock{key, []string{"\"" + key + "\": " + v}}
	case 18:
		return fuzzBlock{key, []string{key + ":", "  a: 1", "  # c", "  b: 2"}}
	case 19:
		return fuzzBlock{key, []string{key + ":\t" + v}}
	case 20:
		return fuzzBlock{key, []string{key + ": {x: 1,", "  y: 2}"}}
	case 21:
		return fuzzBlock{key, []string{key + ": 'it''s'"}}
	case 22:
		return fuzzBlock{key, []string{key + ": \"x\ry\""}}
	case 23:
		return fuzzBlock{key, []string{key + ": \"foo\u2028bar\""}}
	case 24:
		return fuzzBlock{key, []string{key + ": \"a\u0085b\"", "# kept"}}
	case 25:
		return fuzzBlock{key, []string{"&a" + key + " " + key + ": v"}}
	case 26:
		return fuzzBlock{key, []string{"!!str " + key + ": v"}}
	case 27:
		return fuzzBlock{key, []string{key + ": !!map", "  a: 1"}}
	case 28:
		return fuzzBlock{key, []string{key + ": &m" + key, "  a: 1"}}
	case 29:
		return fuzzBlock{key, []string{key + ": \"1 # c\rd\""}}
	case 30:
		return fuzzBlock{key, []string{key + ": >", "", "  folded", "", "  x"}}
	case 31:
		return fuzzBlock{key, []string{key + ": 'multi", "", "  line'"}}
	case 32:
		return fuzzBlock{key, []string{key + ": !!binary |", "  R0lG"}}
	case 33:
		return fuzzBlock{key, []string{key + ": |", "  last", "  block"}}
	case 34:
		return fuzzBlock{key, []string{key + ": >", "  clip", "  chomp"}}
	default:
		return fuzzBlock{key, []string{key + ": \\\"x\\\" # y"}}
	}
}

var fuzzSeps = [][]string{{}, {}, {}, {""}, {"# c0"}, {"  # indented"}, {"", "# c0", ""}, {"#"}}

func fuzzUpdateValue(r *rand.Rand) any {
	switch r.Intn(14) {
	case 0:
		return nil
	case 1:
		return float64(r.Intn(5))
	case 2:
		return r.Intn(2) == 0
	case 3:
		return []any{"a", "b"}
	case 4:
		return map[string]any{"x": "1", "y": []any{"z"}}
	case 5:
		s := []string{"", "true", "3", "a: b", "x\ny", "x\n---\ny", "# c", "- a", "[[x]]", "é", " lead", "trail ", "null", "~", "yes",
			"a\r\nb", " ", "...", "x\n...\ny", "'", "\"", "---", "key: v\nother: w", "x\u2028y", "x\u0085y", "x\u2029", "a\rb", "|", "? x"}
		return s[r.Intn(len(s))]
	case 6:
		return 0.5
	case 7:
		return []any{}
	case 8:
		return map[string]any{}
	default:
		return []string{"v", "hello world", "3", "true", "new"}[r.Intn(5)]
	}
}

// fuzzDecode decodes the frontmatter of a note the way UpdateFrontmatter
// reads it: the YAML text keeps its final line break.
func fuzzDecode(note string) (map[string]any, bool) {
	note = strings.TrimPrefix(note, "\uFEFF")
	lines := strings.SplitAfter(note, "\n")
	if len(lines) < 3 || strings.TrimSpace(lines[0]) != "---" {
		return nil, true
	}
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			var data map[string]any
			if err := yaml.Unmarshal([]byte(strings.Join(lines[1:i], "")), &data); err != nil {
				return nil, false
			}
			return data, true
		}
	}
	return nil, false
}

func fuzzSame(a, b map[string]any) bool {
	x, _ := yaml.Marshal(a)
	y, _ := yaml.Marshal(b)
	return string(x) == string(y) || len(a) == 0 && len(b) == 0
}

func fuzzCase(t *testing.T, r *rand.Rand) string {
	nk := 1 + r.Intn(6)
	var anchors []string
	var blocks []fuzzBlock
	var inLines []string
	var blockOf []int // per line: its block, or -1 for a separator, -2 after a document end
	for i := 0; i < nk; i++ {
		if r.Intn(3) == 0 {
			for _, s := range fuzzSeps[r.Intn(len(fuzzSeps))] {
				inLines = append(inLines, s)
				blockOf = append(blockOf, -1)
			}
		}
		b := fuzzGenBlock(r, fmt.Sprintf("k%d", i), &anchors)
		blocks = append(blocks, b)
		for _, l := range b.lines {
			inLines = append(inLines, l)
			blockOf = append(blockOf, len(blocks)-1)
		}
	}
	if r.Intn(12) == 0 {
		inLines = append(inLines, "...")
		blockOf = append(blockOf, -2)
		if r.Intn(2) == 0 {
			inLines = append(inLines, "kz: 1")
			blockOf = append(blockOf, -2)
		}
	}
	eol := "\n"
	if r.Intn(4) == 0 {
		eol = "\r\n"
	}
	pre := ""
	if r.Intn(6) == 0 {
		pre = "\uFEFF"
	}
	body := []string{"", "body\n", "# T\n\ntext\n---\nmore"}[r.Intn(3)]
	in := pre + "---" + eol + strings.Join(inLines, eol)
	if len(inLines) > 0 {
		in += eol
	}
	in += "---" + eol + body

	if _, _, err := markdown.ParseFrontmatter(in); err != nil {
		return "unreadable" // the reader refuses it: not an input of the editor
	}
	oldData, ok := fuzzDecode(in)
	if !ok {
		return "unreadable"
	}
	up := map[string]any{}
	touched := map[int]bool{}
	for i := range blocks {
		if r.Intn(3) == 0 {
			up[blocks[i].key] = fuzzUpdateValue(r)
			touched[i] = true
		}
	}
	if r.Intn(3) == 0 {
		up["zz"+strconv.Itoa(r.Intn(3))] = fuzzUpdateValue(r)
	}
	if len(up) == 0 {
		up[blocks[0].key] = fuzzUpdateValue(r)
		touched[0] = true
	}
	for k, v := range up {
		if ss, ok := v.([]string); ok {
			up[k] = ss[r.Intn(len(ss))]
		}
	}

	out, err := markdown.UpdateFrontmatter(in, up)
	if err != nil {
		return "refused" // a refusal is always allowed
	}
	fail := func(kind string) {
		t.Helper()
		t.Fatalf("%s\nIN  %q\nUP  %v\nOUT %q", kind, in, up, out)
	}

	want := map[string]any{}
	for k, v := range oldData {
		want[k] = v
	}
	for k, v := range up {
		if v == nil {
			delete(want, k)
		} else {
			want[k] = v
		}
	}
	if _, _, err := markdown.ParseFrontmatter(out); err != nil {
		fail("the result is not readable: " + err.Error())
	}
	got, ok := fuzzDecode(out)
	if !ok || !fuzzSame(want, got) {
		fail(fmt.Sprintf("the data is wrong: want %v, got %v", want, got))
	}

	// Every line of an untouched block, and every separator, is still there.
	// A comment indented inside a changed key's lines is lost by design.
	outLines := map[string]int{}
	for _, l := range strings.Split(strings.TrimPrefix(out, "\uFEFF"), eol) {
		outLines[l]++
	}
	for i, l := range inLines {
		if b := blockOf[i]; b >= 0 && touched[b] || strings.HasPrefix(l, " ") && strings.HasPrefix(strings.TrimSpace(l), "#") {
			continue
		}
		if outLines[l] == 0 {
			fail(fmt.Sprintf("the line %q was lost", l))
		}
		outLines[l]--
	}

	// No raw break character that was not there before.
	for _, ch := range []string{"\u0085", "\u2028", "\u2029"} {
		if strings.Count(out, ch) > strings.Count(in, ch) {
			fail(fmt.Sprintf("a raw %q was written", ch))
		}
	}

	again, err := markdown.UpdateFrontmatter(out, up)
	if err != nil || again != out {
		fail(fmt.Sprintf("not idempotent: %q, %v", again, err))
	}
	return "checked"
}

func FuzzSurgicalEdit(f *testing.F) {
	for i := int64(0); i < 100; i++ {
		f.Add(i)
	}
	f.Fuzz(func(t *testing.T, seed int64) {
		fuzzCase(t, rand.New(rand.NewSource(seed)))
	})
}

// A fixed run of the same generator, for every go test.
func TestSurgicalEditGenerated(t *testing.T) {
	n := 3000
	if testing.Short() {
		n = 300
	}
	counts := map[string]int{}
	for seed := int64(1000); seed < int64(1000+n); seed++ {
		counts[fuzzCase(t, rand.New(rand.NewSource(seed)))]++
	}
	t.Logf("cases: %v", counts)
	if counts["checked"] < n/5 {
		t.Errorf("only %d of %d cases were checked", counts["checked"], n)
	}
}
