package memory_test

import (
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/nemesis312/obsidian-mcp/v2/internal/memory"
)

// legalEverywhere reports whether name is a legal file name on Windows, macOS
// and Linux, with or without an extension.
func legalEverywhere(t testing.TB, name string) {
	t.Helper()
	if name == "" || len(name) > 255 {
		t.Fatalf("name %q is empty or too long", name)
	}
	if !utf8.ValidString(name) {
		t.Fatalf("name %q is not valid UTF-8", name)
	}
	if strings.ContainsAny(name, "<>:\"/\\|?*") {
		t.Fatalf("name %q has a character Windows refuses", name)
	}
	for _, r := range name {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			t.Fatalf("name %q has control or format character %U", name, r)
		}
	}
	if strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") || strings.HasPrefix(name, ".") {
		t.Fatalf("name %q starts with a dot or ends with a dot or space", name)
	}
	stem := strings.ToLower(name)
	if i := strings.IndexByte(stem, '.'); i >= 0 {
		stem = stem[:i]
	}
	stem = strings.TrimRight(stem, " ")
	switch stem {
	case "con", "prn", "aux", "nul", "conin$", "conout$":
		t.Fatalf("name %q is a Windows device name", name)
	}
	if len(stem) == 4 && (strings.HasPrefix(stem, "com") || strings.HasPrefix(stem, "lpt")) && stem[3] >= '0' && stem[3] <= '9' {
		t.Fatalf("name %q is a Windows device name", name)
	}
}

var hostileTexts = []string{
	"", " ", "...", "..", ".", "...hidden", ".hidden", "trailing. ", "trailing.. ..",
	"CON", "con", "Con.txt", "NUL", "nul.txt", "AUX", "PRN", "COM1", "com9", "LPT1", "lpt0.md", "COM\u00b9", "\uff23\uff2f\uff2e",
	"a/b\\c", "../../etc/passwd", "..\\..\\windows", "C:\\Windows", "name?<>:\"|*",
	"Caf\u00e9 R\u00e9sum\u00e9", "Cafe\u0301 Re\u0301sume\u0301", // NFC and NFD of the same text
	"\u65e5\u672c\u8a9e\u306e\u30bf\u30a4\u30c8\u30eb", "\u041f\u0440\u0438\u0432\u0435\u0442 \u041c\u0438\u0440", "\ud55c\uad6d\uc5b4 \uc81c\ubaa9",
	"\u0e2a\u0e27\u0e31\u0e2a\u0e14\u0e35", "\u0928\u092e\u0938\u094d\u0924\u0947", "\u0645\u0631\u062d\u0628\u0627",
	"\U0001F680\U0001F680", "emoji \U0001F600 inside", "\u0130stanbul", "\u00d1and\u00fa",
	"a\u202eb", "\u202edecision\u202c", "\u2066x\u2069", "a\u200bb\u200dc\ufeffd", "\u0000nul\u0000", "tab\there\nnewline\r",
	"\xff\xfe bad utf8", "ab\xc3", "\u0301\u0301\u0301", "a\u0301\u0301\u0301\u0301",
	strings.Repeat("a", 10<<10), strings.Repeat("\u65e5", 4000), strings.Repeat("\u0301", 5000), strings.Repeat("a ", 5000),
	strings.Repeat("-", 100), "!!!???", "   leading and trailing   ",
}

func TestSlug(t *testing.T) {
	tests := []struct{ in, want string }{
		{"Hello, World!", "hello-world"},
		{"JWT refresh strategy", "jwt-refresh-strategy"},
		{"Caf\u00e9 R\u00e9sum\u00e9", "cafe-resume"},
		{"Cafe\u0301 Re\u0301sume\u0301", "cafe-resume"},
		{"\u00d1and\u00fa", "nandu"},
		{"\u0130stanbul", "istanbul"},
		{"\u65e5\u672c\u8a9e\u306e\u30bf\u30a4\u30c8\u30eb", "\u65e5\u672c\u8a9e\u306e\u30bf\u30a4\u30c8\u30eb"},
		{"\u041f\u0440\u0438\u0432\u0435\u0442 \u041c\u0438\u0440", "\u043f\u0440\u0438\u0432\u0435\u0442-\u043c\u0438\u0440"},
		{"CON", "con-"},
		{"Nul", "nul-"},
		{"nul.txt", "nul-txt"},
		{"com1", "com1-"},
		{"COM\u00b9", "com1-"},
		{"\uff23\uff2f\uff2e", "con-"},
		{"lpt9", "lpt9-"},
		{"com10", "com10"},
		{"console", "console"},
		{"..", ""},
		{".hidden", "hidden"},
		{"trailing. ", "trailing"},
		{"a/b\\c:d", "a-b-c-d"},
		{"a\u202eb", "ab"},
		{"a\u200bb", "ab"},
		{"x  --  y", "x-y"},
		{"Release 2.0.1", "release-2-0-1"},
		{strings.Repeat("a", 10<<10), strings.Repeat("a", 60)},
	}
	for _, tc := range tests {
		got := memory.Slug(tc.in)
		if tc.want == "" { // only the shape is fixed: untitled-<8 hex>
			if !strings.HasPrefix(got, "untitled-") || len(got) != len("untitled-")+8 {
				t.Errorf("Slug(%q) = %q, want untitled-<8 hex>", tc.in, got)
			}
			continue
		}
		if got != tc.want {
			t.Errorf("Slug(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestSlugHostileProperties(t *testing.T) {
	for _, in := range hostileTexts {
		name := in
		if len(name) > 20 {
			name = name[:20]
		}
		t.Run(name, func(t *testing.T) { checkSlug(t, in) })
	}
}

func checkSlug(t testing.TB, in string) {
	t.Helper()
	got := memory.Slug(in)
	if got == "" {
		t.Fatalf("Slug(%q) is empty", in)
	}
	if len(got) > memory.MaxSlugBytes {
		t.Fatalf("Slug(%q) is %d bytes, over %d", in, len(got), memory.MaxSlugBytes)
	}
	if !utf8.ValidString(got) {
		t.Fatalf("Slug(%q) = %q is not valid UTF-8", in, got)
	}
	if got != norm.NFC.String(got) {
		t.Fatalf("Slug(%q) = %q is not NFC", in, got)
	}
	if got[0] == '-' || strings.Contains(got, "--") {
		t.Fatalf("Slug(%q) = %q has a leading or doubled hyphen", in, got)
	}
	legalEverywhere(t, got)
	legalEverywhere(t, got+".md")
	legalEverywhere(t, "2026-12-01-"+got+".md")
	if again := memory.Slug(got); again != got {
		t.Fatalf("Slug is not idempotent: Slug(%q) = %q, then %q", in, got, again)
	}
}

func TestSlugNFCEqualsNFD(t *testing.T) {
	for _, s := range []string{"Caf\u00e9 \u00d1and\u00fa", "\ud55c\uad6d\uc5b4", "\u0928\u092e\u0938\u094d\u0924\u0947", "\u00c5ngstr\u00f6m"} {
		nfc, nfd := norm.NFC.String(s), norm.NFD.String(s)
		if memory.Slug(nfc) != memory.Slug(nfd) {
			t.Errorf("NFC %q and NFD %q give %q and %q", nfc, nfd, memory.Slug(nfc), memory.Slug(nfd))
		}
	}
}

func TestSlugEmptyFallbackIsStableAndDistinct(t *testing.T) {
	a, b := memory.Slug("!!!"), memory.Slug("???")
	if a == b {
		t.Errorf("different punctuation-only titles share %q", a)
	}
	if a != memory.Slug("!!!") {
		t.Error("the fallback hash is not stable")
	}
}

func FuzzSlug(f *testing.F) {
	for _, s := range hostileTexts {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) { checkSlug(t, s) })
}
