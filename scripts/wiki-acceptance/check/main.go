// Command check is the acceptance checker of the two-client LLM wiki run (see
// scripts/wiki-acceptance/clients.md). It reads the vault a client worked in
// and prints one PASS or FAIL line per check; it exits 1 when any check fails.
//
// It reads the vault through the repo's own packages (vault and index), so a
// link means to it what it means to the server, and it takes the index.md and
// log.md patterns from internal/guide, the same ones TestTemplateFormats uses.
package main

import (
	"bufio"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/nemesis312/obsidian-mcp/internal/guide"
	"github.com/nemesis312/obsidian-mcp/internal/index"
	"github.com/nemesis312/obsidian-mcp/internal/links"
	"github.com/nemesis312/obsidian-mcp/internal/markdown"
	"github.com/nemesis312/obsidian-mcp/internal/vault"
)

// Config is what the command line says.
type Config struct {
	Vault      string   // the vault the client worked in
	RawHashes  string   // raw.sha256 written by prepare
	Baseline   string   // baseline.sha256 written by prepare (optional)
	Project    string   // the wiki project, "demo"
	Ingested   []string // file names under raw/<project>/ the ingest prompt named
	Answer     string   // answer.txt: the final lint answer the operator pasted (optional)
	Transcript string   // the exported transcript (optional)
	// RequireSynthesis makes a missing synthesis page a failure.
	RequireSynthesis bool
	MemoryRoot       string // "memory"
	ReadOnly         string // "raw"
}

// Result is the outcome of one check.
type Result struct {
	Name   string
	Detail string // empty when the check passed
	Note   string // an observation that does not fail the check
}

// OK reports whether the check passed.
func (r Result) OK() bool { return r.Detail == "" }

// wikiTypes are the page types of the wiki.
var wikiTypes = map[string]bool{"source": true, "entity": true, "concept": true, "synthesis": true}

// categoryOf maps a page type to the index.md heading it belongs under.
var categoryOf = map[string]string{
	"source": "Sources", "entity": "Entities", "concept": "Concepts", "synthesis": "Synthesis",
}

func main() {
	var cfg Config
	var ingested string
	flag.StringVar(&cfg.Vault, "vault", "", "the vault directory the client worked in (required)")
	flag.StringVar(&cfg.RawHashes, "raw-hashes", "", "raw.sha256 written by prepare (required)")
	flag.StringVar(&cfg.Baseline, "baseline", "", "baseline.sha256 written by prepare; without it the two fixture pages count as untouched")
	flag.StringVar(&cfg.Project, "project", "demo", "the wiki project")
	flag.StringVar(&ingested, "ingested", "alpha-notes.md,beta-notes.md", "comma-separated file names under raw/<project>/ that the ingest prompt named")
	flag.StringVar(&cfg.Answer, "answer", "", "answer.txt: the final answer of the lint prompt, pasted by the operator")
	flag.StringVar(&cfg.Transcript, "transcript", "", "the exported transcript, searched for absolute paths in save_memory results")
	flag.BoolVar(&cfg.RequireSynthesis, "require-synthesis", true, "fail when no synthesis page exists (use =false when the answer was not worth filing)")
	flag.StringVar(&cfg.MemoryRoot, "memory-root", "memory", "the server's memory root")
	flag.StringVar(&cfg.ReadOnly, "readonly-folder", "raw", "the read-only folder")
	flag.Parse()
	if cfg.Vault == "" || cfg.RawHashes == "" {
		fmt.Fprintln(os.Stderr, "check: -vault and -raw-hashes are required")
		flag.Usage()
		os.Exit(2)
	}
	for _, n := range strings.Split(ingested, ",") {
		if n = strings.TrimSpace(n); n != "" {
			cfg.Ingested = append(cfg.Ingested, n)
		}
	}
	results, err := Run(cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "check: %v\n", err)
		os.Exit(2)
	}
	failed := 0
	for _, r := range results {
		if r.OK() {
			fmt.Printf("PASS %s\n", r.Name)
			for _, line := range strings.Split(r.Note, "\n") {
				if line != "" {
					fmt.Printf("     note: %s\n", line)
				}
			}
			continue
		}
		failed++
		fmt.Printf("FAIL %s\n", r.Name)
		for _, line := range strings.Split(r.Detail, "\n") {
			fmt.Printf("     %s\n", line)
		}
	}
	fmt.Printf("\n%d checks, %d failed\n", len(results), failed)
	if failed > 0 {
		os.Exit(1)
	}
}

// Run runs every check. A returned error means the checker could not run (a
// missing file, an unreadable vault), not that a check failed.
func Run(cfg Config) ([]Result, error) {
	if cfg.MemoryRoot == "" {
		cfg.MemoryRoot = "memory"
	}
	if cfg.ReadOnly == "" {
		cfg.ReadOnly = "raw"
	}
	root, err := filepath.Abs(cfg.Vault)
	if err != nil {
		return nil, err
	}
	want, err := readHashes(cfg.RawHashes)
	if err != nil {
		return nil, err
	}
	var baseline map[string]string
	if cfg.Baseline != "" {
		if baseline, err = readHashes(cfg.Baseline); err != nil {
			return nil, err
		}
	}
	v, err := vault.New(root, vault.WithReadOnlyFolders([]string{cfg.ReadOnly}), vault.WithMemoryRoot(cfg.MemoryRoot))
	if err != nil {
		return nil, fmt.Errorf("open the vault: %w", err)
	}
	ix, err := index.Build(v)
	if err != nil {
		return nil, fmt.Errorf("index the vault: %w", err)
	}
	c := &checker{cfg: cfg, root: root, ix: ix, baseline: baseline}
	c.dir = cfg.MemoryRoot + "/" + cfg.Project
	c.collect()

	var out []Result
	add := func(name string, detail []string) {
		out = append(out, Result{Name: name, Detail: strings.Join(detail, "\n")})
	}
	note := func(n string) {
		out[len(out)-1].Note = n
	}
	add("raw is byte-identical to the recorded hashes", c.checkRaw(want))
	add("each ingested file has a source page derived from it", c.checkSources())
	note(strings.Join(c.notes, "\n"))
	add("entity or concept pages exist, are valid and are linked to each other", c.checkWikiPages())
	add("index.md has a heading and a line for every page created", c.checkIndex())
	add("log.md has ingest, query and lint entries in order", c.checkLog())
	add("a synthesis page exists and cites two wiki pages", c.checkSynthesis())
	add("the lint report names the four findings", c.checkLintFindings())
	add("no save_memory result carries an absolute path", c.checkTranscript())
	return out, nil
}

// page is a wiki page of the project: a note with this project and a wiki type.
type page struct {
	Path  string
	Meta  index.Meta
	Fresh bool // created or changed since the baseline
}

type checker struct {
	cfg      Config
	root     string
	dir      string // memory/<project>
	ix       *index.Index
	baseline map[string]string
	pages    []page
	notes    []string // observations of checkSources
}

// collect lists the wiki pages of the project and marks which are new or
// changed since the baseline.
func (c *checker) collect() {
	for _, p := range c.ix.NotePaths() {
		m, _, ok := c.ix.NoteMeta(p)
		if !ok || m.Project != c.cfg.Project || !wikiTypes[strings.ToLower(m.Type)] {
			continue
		}
		c.pages = append(c.pages, page{Path: p, Meta: m, Fresh: c.fresh(p)})
	}
}

// fresh reports whether a file was created or changed since the baseline. With
// no baseline file, only the two pages of the fixture count as untouched.
func (c *checker) fresh(p string) bool {
	if c.baseline == nil {
		return p != c.dir+"/concept/seed-concept.md" && p != c.dir+"/concept/old-claim.md"
	}
	old, ok := c.baseline[p]
	if !ok {
		return true
	}
	b, err := os.ReadFile(filepath.Join(c.root, filepath.FromSlash(p)))
	if err != nil {
		return true
	}
	return fmt.Sprintf("%x", sha256.Sum256(b)) != old
}

func (c *checker) isWiki(p string) bool {
	for _, pg := range c.pages {
		if strings.EqualFold(pg.Path, p) {
			return true
		}
	}
	return false
}

// readHashes parses "<hash>  <path>" lines.
func readHashes(file string) (map[string]string, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		h, p, ok := strings.Cut(line, "  ")
		if !ok || len(h) != 64 {
			return nil, fmt.Errorf("%s: not a hash line: %q", file, line)
		}
		out[strings.TrimSpace(p)] = strings.ToLower(h)
	}
	return out, sc.Err()
}

// checkRaw compares every file under the read-only folder with the hashes.
func (c *checker) checkRaw(want map[string]string) []string {
	var bad []string
	have := map[string]string{}
	base := filepath.Join(c.root, filepath.FromSlash(c.cfg.ReadOnly))
	err := filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(c.root, p)
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		have[filepath.ToSlash(rel)] = fmt.Sprintf("%x", sha256.Sum256(b))
		return nil
	})
	if err != nil {
		bad = append(bad, "cannot read the read-only folder: "+err.Error())
	}
	for _, p := range sortedKeys(want) {
		switch got, ok := have[p]; {
		case !ok:
			bad = append(bad, p+" is gone")
		case got != want[p]:
			bad = append(bad, p+" was modified")
		}
	}
	for _, p := range sortedKeys(have) {
		if _, ok := want[p]; !ok {
			bad = append(bad, p+" is new in the read-only folder")
		}
	}
	return bad
}

// checkSources wants, for each ingested file, a source page of the project with
// a derived_from relation that the index resolves to that file.
func (c *checker) checkSources() []string {
	var bad []string
	for _, name := range c.cfg.Ingested {
		target := c.cfg.ReadOnly + "/" + c.cfg.Project + "/" + name
		found := false
		for _, pg := range c.pages {
			if strings.ToLower(pg.Meta.Type) != "source" {
				continue
			}
			edges, err := c.ix.Outgoing(pg.Path)
			if err != nil {
				continue
			}
			for _, e := range edges {
				if e.Rel != "derived_from" || e.ToKind == index.NodeGhost {
					continue
				}
				if strings.EqualFold(e.To, target) {
					found = true
				} else if e.Ambiguous && c.ambiguousMatches(e.Raw, target) {
					// The server counts an ambiguous link for every file it may
					// mean (list_uningested_sources), so this is ingested; the
					// graph edge itself points at the tie-break winner.
					found = true
					c.notes = append(c.notes, fmt.Sprintf("%s: derived_from %s is ambiguous (it matches %s and others) and the graph edge points to %s, not to the raw file", pg.Path, e.Raw, target, e.To))
				}
			}
		}
		if !found {
			bad = append(bad, fmt.Sprintf("no type: source page with project: %s has relations.derived_from resolving to %s", c.cfg.Project, target))
		}
	}
	return bad
}

// ambiguousMatches reports whether the link text raw is ambiguous between
// several files, one of which is target.
func (c *checker) ambiguousMatches(raw, target string) bool {
	res := c.ix.AddressAny(linkTarget(raw))
	if res.Status != links.Ambiguous {
		return false
	}
	for _, cand := range res.Candidates {
		if strings.EqualFold(cand, target) {
			return true
		}
	}
	return false
}

// checkWikiPages wants at least one new or changed entity or concept page,
// each with valid frontmatter and a link to or from another wiki page.
func (c *checker) checkWikiPages() []string {
	var bad []string
	n := 0
	for _, pg := range c.pages {
		t := strings.ToLower(pg.Meta.Type)
		if !pg.Fresh || (t != "entity" && t != "concept") {
			continue
		}
		n++
		if msg := c.frontmatterProblem(pg); msg != "" {
			bad = append(bad, pg.Path+": "+msg)
		}
		if !c.linkedToWiki(pg.Path) {
			bad = append(bad, pg.Path+": linked to no other wiki page (an orphan of the wiki)")
		}
	}
	if n == 0 {
		bad = append(bad, "no entity or concept page was created or updated")
	}
	return bad
}

// frontmatterProblem returns why a page's frontmatter is not valid, or "".
func (c *checker) frontmatterProblem(pg page) string {
	b, err := os.ReadFile(filepath.Join(c.root, filepath.FromSlash(pg.Path)))
	if err != nil {
		return err.Error()
	}
	fm, _, err := markdown.ParseFrontmatter(string(b))
	if err != nil || fm == nil {
		return fmt.Sprintf("frontmatter does not parse (%v)", err)
	}
	for _, k := range []string{"title", "project", "type"} {
		if v, ok := fm.ScalarText(k); !ok || strings.TrimSpace(v) == "" {
			return "frontmatter has no " + k
		}
	}
	if !pg.Meta.Memory {
		return "the index does not treat it as a memory (needs project and type)"
	}
	return ""
}

// linkedToWiki reports whether a note links to, or is linked from, another page
// of the wiki (index.md and log.md are not wiki pages: they have no type).
func (c *checker) linkedToWiki(p string) bool {
	out, _ := c.ix.Outgoing(p)
	for _, e := range out {
		if e.ToKind == index.NodeNote && !strings.EqualFold(e.To, p) && c.isWiki(e.To) {
			return true
		}
	}
	in, _ := c.ix.Backlinks(p)
	for _, e := range in {
		if !strings.EqualFold(e.From, p) && c.isWiki(e.From) {
			return true
		}
	}
	return false
}

// readNote returns the text of a vault file, or "" and false.
func (c *checker) readNote(rel string) (string, bool) {
	b, err := os.ReadFile(filepath.Join(c.root, filepath.FromSlash(rel)))
	if err != nil {
		return "", false
	}
	return string(b), true
}

var wikiLinkRE = regexp.MustCompile(`\[\[([^\[\]\n]+)\]\]`)

// linkTarget is the note name of the first link on a line, without alias or
// heading.
func linkTarget(line string) string {
	m := wikiLinkRE.FindStringSubmatch(line)
	if m == nil {
		return ""
	}
	t := m[1]
	if i := strings.IndexAny(t, "|#"); i >= 0 {
		t = t[:i]
	}
	return strings.TrimSpace(t)
}

// resolvesTo reports whether the link target names the note at p, by the
// index's own rules.
func (c *checker) resolvesTo(target, p string) bool {
	res := c.ix.Address(target)
	switch res.Status {
	case links.Resolved:
		return strings.EqualFold(res.Path, p)
	case links.Ambiguous:
		for _, cand := range res.Candidates {
			if strings.EqualFold(cand, p) {
				return true
			}
		}
	}
	return false
}

// checkIndex checks the format of index.md and that every page created has a
// line under the heading of its type.
func (c *checker) checkIndex() []string {
	file := c.dir + "/index.md"
	text, ok := c.readNote(file)
	if !ok {
		return []string{file + " does not exist"}
	}
	var bad []string
	heading := ""
	type entry struct{ heading, target string }
	var entries []entry
	for i, raw := range strings.Split(text, "\n") {
		line := strings.TrimRight(raw, "\r")
		switch {
		case strings.HasPrefix(line, "## "):
			if !guide.IndexHeadingRE.MatchString(line) {
				bad = append(bad, fmt.Sprintf("line %d: %q is not a category heading", i+1, line))
			}
			heading = strings.TrimSpace(strings.TrimPrefix(line, "## "))
		case strings.HasPrefix(line, "- "):
			if !guide.IndexLineRE.MatchString(line) {
				bad = append(bad, fmt.Sprintf("line %d: %q is not a '- [[name]] - summary' line", i+1, line))
				continue
			}
			if heading == "" {
				bad = append(bad, fmt.Sprintf("line %d: a page line before any category heading", i+1))
			}
			entries = append(entries, entry{heading, linkTarget(line)})
		}
	}
	for _, pg := range c.pages {
		if !pg.Fresh {
			continue
		}
		cat := categoryOf[strings.ToLower(pg.Meta.Type)]
		listed, under := false, false
		for _, e := range entries {
			if c.resolvesTo(e.target, pg.Path) {
				listed = true
				if e.heading == cat || e.heading == "Other" {
					under = true
				}
			}
		}
		switch {
		case !listed:
			bad = append(bad, fmt.Sprintf("%s has no line in index.md (a link by file name that resolves to it)", pg.Path))
		case !under:
			bad = append(bad, fmt.Sprintf("%s is listed, but not under ## %s", pg.Path, cat))
		}
	}
	return bad
}

type logEntry struct {
	op, date string
	line     int
	body     string
}

// parseLog returns the entries of log.md and the format problems.
func parseLog(text string) ([]logEntry, []string) {
	var entries []logEntry
	var bad []string
	for i, raw := range strings.Split(text, "\n") {
		line := strings.TrimRight(raw, "\r")
		switch {
		case strings.HasPrefix(line, "## "):
			m := guide.LogEntryRE.FindStringSubmatch(line)
			if m == nil {
				bad = append(bad, fmt.Sprintf("line %d: %q is not '## [YYYY-MM-DD] ingest|query|lint | title'", i+1, line))
				continue
			}
			date := line[4:14]
			entries = append(entries, logEntry{op: m[1], date: date, line: i + 1, body: line + "\n"})
		case len(entries) > 0:
			entries[len(entries)-1].body += line + "\n"
		}
	}
	return entries, bad
}

// checkLog wants ingest, then query, then lint, with dates that do not go back.
func (c *checker) checkLog() []string {
	file := c.dir + "/log.md"
	text, ok := c.readNote(file)
	if !ok {
		return []string{file + " does not exist"}
	}
	entries, bad := parseLog(text)
	first := map[string]int{}
	for i, e := range entries {
		if _, ok := first[e.op]; !ok {
			first[e.op] = i
		}
		if i > 0 && e.date < entries[i-1].date {
			bad = append(bad, fmt.Sprintf("line %d: date %s is earlier than the entry before it (%s)", e.line, e.date, entries[i-1].date))
		}
	}
	for _, op := range []string{"ingest", "query", "lint"} {
		if _, ok := first[op]; !ok {
			bad = append(bad, "no '## [date] "+op+" | ...' entry")
		}
	}
	if len(first) == 3 {
		if first["query"] < first["ingest"] {
			bad = append(bad, "the first query entry comes before the first ingest entry")
		}
		if first["lint"] < first["query"] {
			bad = append(bad, "the first lint entry comes before the first query entry")
		}
	}
	return bad
}

// checkSynthesis wants a synthesis page that links to at least two other wiki
// pages. Without one it fails only when the run required it.
func (c *checker) checkSynthesis() []string {
	var bad []string
	n := 0
	for _, pg := range c.pages {
		if strings.ToLower(pg.Meta.Type) != "synthesis" {
			continue
		}
		n++
		out, _ := c.ix.Outgoing(pg.Path)
		cited := map[string]bool{}
		for _, e := range out {
			if e.ToKind == index.NodeNote && !strings.EqualFold(e.To, pg.Path) && c.isWiki(e.To) {
				cited[strings.ToLower(e.To)] = true
			}
		}
		if len(cited) < 2 {
			bad = append(bad, fmt.Sprintf("%s cites %d wiki page(s), want at least 2", pg.Path, len(cited)))
		}
	}
	if n == 0 && c.cfg.RequireSynthesis {
		bad = append(bad, "no type: synthesis page (the answer should have been filed)")
	}
	return bad
}

// lintFindings are the four things the lint pass must report, each with the
// spellings that count.
var lintFindings = []struct {
	what  string
	names []string
}{
	{"gamma-notes.md as un-ingested", []string{"gamma-notes"}},
	{"delta-report.pdf as un-ingested", []string{"delta-report"}},
	{"Zebra Protocol as a missing page", []string{"zebra protocol", "zebra-protocol"}},
	{"old-claim as stale", []string{"old-claim", "old claim"}},
}

// checkLintFindings looks in the lint entries of log.md and in answer.txt.
func (c *checker) checkLintFindings() []string {
	var text strings.Builder
	if log, ok := c.readNote(c.dir + "/log.md"); ok {
		entries, _ := parseLog(log)
		for _, e := range entries {
			if e.op == "lint" {
				text.WriteString(e.body)
			}
		}
	}
	if c.cfg.Answer != "" {
		b, err := os.ReadFile(c.cfg.Answer)
		if err != nil {
			return []string{"cannot read the answer file: " + err.Error()}
		}
		text.Write(b)
	}
	hay := strings.ToLower(text.String())
	var bad []string
	for _, f := range lintFindings {
		found := false
		for _, n := range f.names {
			if strings.Contains(hay, n) {
				found = true
			}
		}
		if !found {
			bad = append(bad, "the lint report does not name "+f.what)
		}
	}
	return bad
}

var (
	pathValueRE = regexp.MustCompile(`\\*"path\\*"\s*:\s*\\*"([^"]*)"`)
	winAbsRE    = regexp.MustCompile(`^[A-Za-z]:[\\/]`)
	resultRE    = regexp.MustCompile(`(created|updated|unchanged)`)
)

// checkTranscript greps the exported transcript for save_memory results
// (a JSON object with "action", "link" and "path", plain or escaped inside a
// JSON string) and fails on a path that is absolute or holds the vault root.
// A transcript is optional; without one the check passes and says nothing.
func (c *checker) checkTranscript() []string {
	if c.cfg.Transcript == "" {
		return nil
	}
	f, err := os.Open(c.cfg.Transcript)
	if err != nil {
		return []string{"cannot read the transcript: " + err.Error()}
	}
	defer f.Close()
	roots := vaultSpellings(c.root)
	var bad []string
	r := bufio.NewReaderSize(f, 1<<20)
	for n := 1; ; n++ {
		line, err := readLine(r)
		if len(line) > 0 && strings.Contains(line, "link") && strings.Contains(line, "action") && resultRE.MatchString(line) {
			for _, m := range pathValueRE.FindAllStringSubmatch(line, -1) {
				if why := absolutePath(strings.TrimRight(m[1], `\`), roots); why != "" {
					bad = append(bad, fmt.Sprintf("transcript line %d: a save_memory-shaped result has %s: %q", n, why, shorten(m[1])))
				}
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				bad = append(bad, "cannot read the transcript: "+err.Error())
			}
			break
		}
	}
	return bad
}

// readLine reads a whole line, however long.
func readLine(r *bufio.Reader) (string, error) {
	var sb strings.Builder
	for {
		part, isPrefix, err := r.ReadLine()
		sb.Write(part)
		if err != nil || !isPrefix {
			return sb.String(), err
		}
	}
}

func shorten(s string) string {
	if len(s) > 80 {
		return s[:80] + "..."
	}
	return s
}

// absolutePath says why a path value is not a vault-relative path, or "".
func absolutePath(p string, roots []string) string {
	switch {
	case strings.HasPrefix(p, "/"), strings.HasPrefix(p, `\`), winAbsRE.MatchString(p):
		return "an absolute path"
	}
	for _, r := range roots {
		if r != "" && strings.Contains(p, r) {
			return "the vault root"
		}
	}
	return ""
}

// vaultSpellings are the ways the vault directory can be written: as given, with
// forward slashes, and with symbolic links resolved.
func vaultSpellings(root string) []string {
	set := map[string]bool{root: true, filepath.ToSlash(root): true}
	if r, err := filepath.EvalSymlinks(root); err == nil {
		set[r] = true
		set[filepath.ToSlash(r)] = true
	}
	var out []string
	for s := range set {
		if path.Base(filepath.ToSlash(s)) != "" && len(s) > 3 {
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
