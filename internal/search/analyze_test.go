package search_test

import (
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/nemesis312/obsidian-mcp/v2/internal/markdown"
	"github.com/nemesis312/obsidian-mcp/v2/internal/search"
)

func tokens(s string) []string {
	var out []string
	search.Tokenize(s, func(t string) { out = append(out, t) })
	return out
}

func TestTokenize(t *testing.T) {
	cases := []struct {
		name, in string
		want     []string
	}{
		{"spanish", "¿Qué pasó? ¡Hubo un apagón. Decisión!", []string{"que", "paso", "hubo", "un", "apagon", "decision"}},
		{"camel", "refreshToken", []string{"refreshtoken", "refresh", "token"}},
		{"acronym", "HTTPServer", []string{"httpserver", "http", "server"}},
		{"snake and kebab", "snake_case_name kebab-name", []string{"snake", "case", "name", "kebab", "name"}},
		{"version", "v1.2", []string{"v1"}},
		{"url", "https://example.com/Foo-bar?x=1", []string{"https", "example", "com", "foo", "bar"}},
		{"han and kana", "今日は天気", []string{"今", "日", "は", "天", "気"}},
		{"cjk beside latin", "go言語です", []string{"go", "言", "語", "で", "す"}},
		{"emoji separates", "hello\U0001F389world", []string{"hello", "world"}},
		{"invalid utf8 splits", "ab\xffcd \xff\xfe", []string{"ab", "cd"}},
		{"short dropped", "a b c d", nil},
		{"decomposed", "Apagón", []string{"apagon"}},
		{"digits", "2024 q3", []string{"2024", "q3"}},
		{"empty", "", nil},
	}
	for _, c := range cases {
		if got := tokens(c.in); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: Tokenize(%q) = %q, want %q", c.name, c.in, got, c.want)
		}
	}
}

func TestTokenizeLimits(t *testing.T) {
	if got := tokens(strings.Repeat("a", 300)); len(got) != 0 {
		t.Errorf("a 300-byte run gave %d terms", len(got))
	}
	if got := tokens(strings.Repeat("b", 70)); len(got) != 0 {
		t.Errorf("a 70-byte term gave %d terms", len(got))
	}
	if got := tokens(strings.Repeat("b", 64)); len(got) != 1 {
		t.Errorf("a 64-byte term gave %d terms, want 1", len(got))
	}
	for _, text := range []string{
		"a" + strings.Repeat("́", 500_000),
		strings.Repeat("́", 500_000),
		strings.Repeat("é", 250_000),
	} {
		start := time.Now()
		got := tokens(text)
		if d := time.Since(start); d > scaled(200*time.Millisecond) {
			t.Errorf("mark flood took %v", d)
		}
		for _, term := range got {
			if len(term) > 64 || !utf8.ValidString(term) {
				t.Errorf("bad term of %d bytes", len(term))
			}
		}
		if len(got) != 0 {
			t.Errorf("mark flood gave %d terms", len(got))
		}
	}
}

func TestAnalyzeCaps(t *testing.T) {
	var b strings.Builder
	for i := 0; b.Len() < 5<<20; i++ {
		b.WriteString("w")
		b.WriteString(strconv.Itoa(i))
		b.WriteByte(' ')
	}
	start := time.Now()
	p := search.Analyze(search.Fields{Title: "Hostile", Body: b.String()})
	if d := time.Since(start); d > scaled(time.Second) {
		t.Errorf("Analyze of 5 MB took %v", d)
	}
	if p.Terms() > search.MaxTermsPerDoc || !p.Partial {
		t.Errorf("terms = %d (max %d), partial = %v", p.Terms(), search.MaxTermsPerDoc, p.Partial)
	}
	// The title is kept: it is analyzed before the body.
	c := search.NewCorpus(search.Limits{})
	c.Put("a", p)
	if hits, _ := c.Search(search.Query{Terms: []string{"hostile"}}, nil, 5); len(hits) != 1 {
		t.Errorf("title term lost under the term cap")
	}

	small := search.Analyze(search.Fields{Body: "alpha beta"})
	if small.Partial {
		t.Error("small note is partial")
	}
}

func TestBodyCutOnRuneBoundary(t *testing.T) {
	s := strings.Repeat("x", search.MaxBodyBytes-1) + "é" + "tail"
	got := search.CutBody(s)
	if !utf8.ValidString(got) || len(got) != search.MaxBodyBytes-1 {
		t.Errorf("cut = %d bytes, valid=%v", len(got), utf8.ValidString(got))
	}
	s2 := strings.Repeat("x", search.MaxBodyBytes-2) + "é" + "tail"
	if got := search.CutBody(s2); len(got) != search.MaxBodyBytes {
		t.Errorf("cut at a boundary = %d bytes", len(got))
	}
}

func TestParseQuery(t *testing.T) {
	var words []string
	for i := 0; i < 400; i++ {
		words = append(words, "word"+strconv.Itoa(i))
	}
	q, info := search.ParseQuery(strings.Join(words, " "), false)
	if len(q.Terms) != search.MaxQueryTerms || info.Dropped == 0 || !info.Truncated {
		t.Errorf("400 words: %d terms, dropped %d, truncated %v", len(q.Terms), info.Dropped, info.Truncated)
	}

	// More distinct terms than the limit, within the byte limit.
	var few []string
	for i := 0; i < 30; i++ {
		few = append(few, "t"+strconv.Itoa(i)+"x")
	}
	q, info = search.ParseQuery(strings.Join(few, " "), true)
	if len(q.Terms) != 16 || info.Dropped != 14 || info.Truncated || !q.All {
		t.Errorf("30 terms: %d kept, dropped %d, truncated %v, all %v", len(q.Terms), info.Dropped, info.Truncated, q.All)
	}

	long := strings.Repeat("ñandú ", 200)
	q, info = search.ParseQuery(long, false)
	if !info.Truncated {
		t.Error("long query not truncated")
	}
	for _, term := range q.Terms {
		if !utf8.ValidString(term) {
			t.Errorf("invalid term %q", term)
		}
	}
	// A 512-byte cut that lands inside a multi-byte rune.
	q, _ = search.ParseQuery(strings.Repeat("a", 511)+"é"+" tail", false)
	for _, term := range q.Terms {
		if !utf8.ValidString(term) {
			t.Errorf("cut split a rune: %q", term)
		}
	}

	q, _ = search.ParseQuery("Apagón apagon APAGÓN", false)
	if !reflect.DeepEqual(q.Terms, []string{"apagon"}) {
		t.Errorf("duplicates not merged: %q", q.Terms)
	}
	for _, in := range []string{"", "   ", "?!.,;", "\xff\xfe\xfd", "a"} {
		q, _ := search.ParseQuery(in, false)
		if len(q.Terms) != 0 {
			t.Errorf("ParseQuery(%q) = %q", in, q.Terms)
		}
	}
}

func TestExtractHeadings(t *testing.T) {
	body := "# One\r\ntext\n## Two ##\n```\n# not a heading\n```\n    # indented code\n#hashtag\n####### seven\n### Three `code` #\n#\n  ## Spaced\n"
	want := []string{"One", "Two", "Three `code`", "Spaced"}
	if got := search.ExtractHeadings(body); !reflect.DeepEqual(got, want) {
		t.Errorf("headings = %q, want %q", got, want)
	}
	start := time.Now()
	got := search.ExtractHeadings(strings.Repeat("# h\n", 100_000))
	if len(got) != search.MaxHeadings {
		t.Errorf("100,000 headings gave %d, want the cap %d", len(got), search.MaxHeadings)
	}
	if d := time.Since(start); d > scaled(time.Second) {
		t.Errorf("100,000 headings took %v", d)
	}
}

func FuzzTokenize(f *testing.F) {
	for _, s := range []string{"", "apagón", "refreshToken", "今日は", "á́", "\xff\xfe", "HTTPServer v1.2 snake_case", strings.Repeat("x", 300)} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		search.Tokenize(s, func(term string) {
			if !utf8.ValidString(term) || term == "" || len(term) > 256 {
				t.Fatalf("bad term %q", term)
			}
			if utf8.RuneCountInString(term) > 1 && len(term) > 64 {
				t.Fatalf("term over the limit: %d bytes", len(term))
			}
		})
	})
}

func FuzzParseQuery(f *testing.F) {
	for _, s := range []string{"", "apagón decisión", "a b c d e f g h i j k l m n o p q r s t", "\xff", strings.Repeat("ñ", 400)} {
		f.Add(s, false)
	}
	f.Fuzz(func(t *testing.T, s string, all bool) {
		q, info := search.ParseQuery(s, all)
		if len(q.Terms) > search.MaxQueryTerms || info.Dropped < 0 {
			t.Fatalf("terms %d dropped %d", len(q.Terms), info.Dropped)
		}
		for _, term := range q.Terms {
			if !utf8.ValidString(term) || term == "" {
				t.Fatalf("bad term %q", term)
			}
		}
	})
}

func TestStripFrontmatter(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"plain", "---\ntitle: x\n---\nbody\n", "body\n"},
		{"crlf", "---\r\ntitle: x\r\n---\r\nbody", "body"},
		{"bom", "\uFEFF---\ntitle: x\n---\nbody", "body"},
		{"spaces on delimiters", "--- \ntitle: x\n ---\nbody", "body"},
		{"empty block", "---\n---\nbody", "body"},
		{"closing last line", "---\na: 1\n---", ""},
		{"unterminated", "---\ntitle: x\nbody", "---\ntitle: x\nbody"},
		{"two lines only", "---\n---", "---\n---"},
		{"no frontmatter", "# Title\n---\nx\n---\n", "# Title\n---\nx\n---\n"},
		{"not at the start", "\n---\na: 1\n---\nbody", "\n---\na: 1\n---\nbody"},
		{"empty", "", ""},
		{"no newline", "---", "---"},
	}
	for _, c := range cases {
		if got := search.StripFrontmatter(c.in); got != c.want {
			t.Errorf("%s: StripFrontmatter(%q) = %q, want %q", c.name, c.in, got, c.want)
		}
	}
	// The same decision as the markdown package.
	for _, c := range cases {
		if c.name == "bom" {
			continue
		}
		_, body, err := markdown.ParseFrontmatter(c.in)
		if err == nil && search.StripFrontmatter(c.in) != body && c.name != "closing last line" {
			t.Errorf("%s: differs from markdown.ParseFrontmatter body %q", c.name, body)
		}
	}
}

func TestAnalyzeIgnoresFrontmatterText(t *testing.T) {
	c := search.NewCorpus(search.Limits{})
	c.Put("n", search.Analyze(search.Fields{Body: "---\ntitle: secretword\n---\nvisible text"}))
	if _, total := c.Search(terms("secretword"), nil, 5); total != 0 {
		t.Error("frontmatter text was indexed as body")
	}
	if _, total := c.Search(terms("visible"), nil, 5); total != 1 {
		t.Error("body text lost")
	}
}

// ExtractHeadings must not amplify a hostile note: the old MaskCode-based scan
// allocated about 90 times the input.
func TestExtractHeadingsMemory(t *testing.T) {
	cases := map[string]string{
		"inline spans":    strings.Repeat("`a` ", 2<<20),
		"unclosed span":   strings.Repeat("`a ", 2<<20),
		"double backtick": strings.Repeat("`` ` ", 2<<20),
		"100k headings":   strings.Repeat("# h\n", 100_000),
		"fence noise":     strings.Repeat("```\n# x\n", 200_000),
	}
	for name, body := range cases {
		var m1, m2 runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&m1)
		got := search.ExtractHeadings(body)
		runtime.ReadMemStats(&m2)
		alloc := m2.TotalAlloc - m1.TotalAlloc
		// The result holds one string header (16 bytes) per heading; allow 4x the input.
		if limit := uint64(4*len(body)) + 1<<20; alloc > limit {
			t.Errorf("%s: allocated %d bytes for %d bytes of input (limit %d)", name, alloc, len(body), limit)
		}
		_ = got
	}
	if got := search.ExtractHeadings("```\n" + strings.Repeat("# x\n", 10) + "```\n"); len(got) != 0 {
		t.Errorf("headings inside fences: %q", got)
	}
}
