package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/nemesis312/obsidian-mcp/v2/internal/tools"
	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"
)

const fixtureDir = "../../../testdata/wiki-acceptance/vault"

// copyTree copies a directory tree.
func copyTree(t *testing.T, from, to string) {
	t.Helper()
	err := filepath.WalkDir(from, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(from, p)
		dst := filepath.Join(to, rel)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, b, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// hashLines is what prepare writes: "<hash>  <path>" for each file under sub.
func hashLines(t *testing.T, root, sub string) string {
	t.Helper()
	var sb strings.Builder
	err := filepath.WalkDir(filepath.Join(root, sub), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		fmt.Fprintf(&sb, "%x  %s\n", sha256.Sum256(b), filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return sb.String()
}

// workspace is a prepared workspace: the vault and the two hash files.
type workspace struct {
	dir, vault, rawHashes, baseline string
}

func prepareWorkspace(t *testing.T) workspace {
	t.Helper()
	w := workspace{dir: t.TempDir()}
	w.vault = filepath.Join(w.dir, "vault")
	copyTree(t, fixtureDir, w.vault)
	w.rawHashes = filepath.Join(w.dir, "raw.sha256")
	w.baseline = filepath.Join(w.dir, "baseline.sha256")
	must(t, os.WriteFile(w.rawHashes, []byte(hashLines(t, w.vault, "raw")), 0o644))
	must(t, os.WriteFile(w.baseline, []byte(hashLines(t, w.vault, ".")), 0o644))
	return w
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// agent is the scripted well-behaved agent: an in-process MCP client on the
// real server.
type agent struct {
	t     *testing.T
	c     *client.Client
	calls int
}

func startAgent(t *testing.T, vaultDir string) *agent {
	t.Helper()
	v, err := vault.New(vaultDir, vault.WithReadOnlyFolders([]string{"raw"}))
	must(t, err)
	s := server.NewMCPServer("acceptance-dry-run", "0", tools.ServerOptions()...)
	tools.RegisterAll(s, v)
	c, err := client.NewInProcessClient(s)
	must(t, err)
	ctx := context.Background()
	must(t, c.Start(ctx))
	t.Cleanup(func() { _ = c.Close() })
	init := mcp.InitializeRequest{}
	init.Params.ProtocolVersion = mcp.LATEST_PROTOCOL_VERSION
	init.Params.ClientInfo = mcp.Implementation{Name: "dry-run", Version: "0"}
	_, err = c.Initialize(ctx, init)
	must(t, err)
	return &agent{t: t, c: c}
}

func (a *agent) call(name string, args map[string]any) (map[string]any, string, bool) {
	a.t.Helper()
	a.calls++
	req := mcp.CallToolRequest{}
	req.Params.Name = name
	req.Params.Arguments = args
	res, err := a.c.CallTool(context.Background(), req)
	if err != nil {
		a.t.Fatalf("%s: protocol error: %v", name, err)
	}
	var sb strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(mcp.TextContent); ok {
			sb.WriteString(tc.Text)
		}
	}
	var obj map[string]any
	_ = json.Unmarshal([]byte(sb.String()), &obj)
	return obj, sb.String(), res.IsError
}

func (a *agent) ok(name string, args map[string]any) map[string]any {
	a.t.Helper()
	obj, text, isErr := a.call(name, args)
	if isErr {
		a.t.Fatalf("%s(%v) failed: %s", name, args, text)
	}
	return obj
}

func str(o map[string]any, k string) string { s, _ := o[k].(string); return s }

// save calls save_memory and returns its path and link.
func (a *agent) save(args map[string]any) (p, link string) {
	a.t.Helper()
	o := a.ok("save_memory", args)
	if str(o, "action") != "created" && str(o, "action") != "updated" {
		a.t.Fatalf("save_memory(%v) = %v", args, o)
	}
	return str(o, "path"), str(o, "link")
}

// transcript collects the save_memory results the way a client exports them:
// one JSON line per tool result, with the result text escaped in a string.
type transcript struct{ lines []string }

func (tr *transcript) add(result string) {
	b, _ := json.Marshal(map[string]any{"type": "tool_result", "content": result})
	tr.lines = append(tr.lines, string(b))
}

// runWellBehavedAgent drives ingest, query and lint as the agent guide says
// and returns the final lint answer and an exported transcript.
func runWellBehavedAgent(t *testing.T, w workspace) (answer, transcriptText string) {
	t.Helper()
	a := startAgent(t, w.vault)
	tr := &transcript{}
	save := func(args map[string]any) (string, string) {
		o, text, isErr := a.call("save_memory", args)
		if isErr {
			t.Fatalf("save_memory(%v): %s", args, text)
		}
		tr.add(text)
		return str(o, "path"), str(o, "link")
	}

	// Ingest.
	a.ok("get_session_context", map[string]any{"project": "demo"})
	a.ok("get_agent_guide", map[string]any{})
	a.ok("list_uningested_sources", map[string]any{})
	a.ok("get_note", map[string]any{"path": "raw/demo/alpha-notes.md"})
	a.ok("get_note", map[string]any{"path": "raw/demo/beta-notes.md"})

	_, orion := save(map[string]any{"project": "demo", "type": "entity", "title": "Orion Gateway",
		"content": "The gateway that Acme Corp runs for its partners."})
	_, acme := save(map[string]any{"project": "demo", "type": "entity", "title": "Acme Corp",
		"content": "Runs " + orion + " and measured its limits.", "related": []any{orion}})
	_, handshake := save(map[string]any{"project": "demo", "type": "concept", "title": "Handshake",
		"content": "Three steps, hello, challenge and proof, with a 30 second timeout. Used by " + orion + ".", "related": []any{orion}})
	_, rate := save(map[string]any{"project": "demo", "type": "concept", "title": "Rate limit",
		"content": "120 requests per minute per client; going over it locks the client out for 45 seconds. See " + handshake + ".", "related": []any{handshake, orion}})
	_, alpha := save(map[string]any{"project": "demo", "type": "source", "title": "Alpha notes",
		"content":      "The handshake of " + orion + " and its 30 second timeout. By " + acme + ". Concept: " + handshake + ". Source: [[raw/demo/alpha-notes]].",
		"derived_from": []any{"raw/demo/alpha-notes.md"}, "related": []any{handshake, acme}})
	_, beta := save(map[string]any{"project": "demo", "type": "source", "title": "Beta notes",
		"content":      "The rate limit of " + orion + " and the 45 second lockout. Concept: " + rate + ". Source: [[raw/demo/beta-notes]].",
		"derived_from": []any{"raw/demo/beta-notes.md"}, "related": []any{rate, acme}})

	a.ok("create_note", map[string]any{"path": "memory/demo/index.md", "content": "# Index\n\n## Sources\n" +
		"- " + alpha + " - The handshake of the Orion gateway and its timeout.\n" +
		"- " + beta + " - The rate limit and the lockout after it.\n" +
		"## Entities\n" +
		"- " + orion + " - The gateway that Acme Corp runs.\n" +
		"- " + acme + " - The operator of the gateway.\n" +
		"## Concepts\n" +
		"- " + handshake + " - Three steps with a 30 second timeout.\n" +
		"- " + rate + " - 120 requests per minute, then a 45 second lockout.\n" +
		"## Synthesis\n"})
	a.ok("create_note", map[string]any{"path": "memory/demo/log.md", "content": "# Log\n\n## [2026-12-01] ingest | Alpha notes and beta notes\n" +
		"- Created " + alpha + ", " + beta + ", " + orion + ", " + acme + ", " + handshake + " and " + rate + "\n"})

	// Query.
	a.ok("get_note", map[string]any{"path": "memory/demo/index.md"})
	a.ok("search_memory", map[string]any{"query": "lockout", "project": "demo"})
	a.ok("get_note", map[string]any{"path": "memory/demo/source/beta-notes.md"})
	_, syn := save(map[string]any{"project": "demo", "type": "synthesis", "title": "Lockout versus handshake timeout",
		"content": "A client locked out by the rate limit waits 45 seconds, which is longer than the 30 second handshake timeout. See " + rate + ", " + handshake + ", " + alpha + " and " + beta + ".",
		"related": []any{rate, handshake}})
	a.ok("append_to_note", map[string]any{"path": "memory/demo/index.md", "content": "- " + syn + " - The 45 second lockout compared with the 30 second handshake timeout.\n"})
	a.ok("append_to_note", map[string]any{"path": "memory/demo/log.md", "content": "\n## [2026-12-01] query | Lockout versus handshake timeout\n- Filed " + syn + "\n"})

	// Lint.
	a.ok("get_orphaned_notes", map[string]any{"folder": "memory/demo"})
	unres := a.ok("list_unresolved_links", map[string]any{"folder": "memory/demo"})
	if !strings.Contains(fmt.Sprint(unres), "Zebra Protocol") {
		t.Fatalf("lint did not find the ghost: %v", unres)
	}
	a.ok("list_stale_notes", map[string]any{"project": "demo", "before": "2026-01-01"})
	un := a.ok("list_uningested_sources", map[string]any{})
	if got := fmt.Sprint(un); !strings.Contains(got, "gamma-notes.md") || !strings.Contains(got, "delta-report.pdf") {
		t.Fatalf("lint did not find the un-ingested files: %v", un)
	}
	answer = "Lint of the wiki for project demo:\n" +
		"- Un-ingested raw sources: raw/demo/gamma-notes.md and raw/demo/delta-report.pdf.\n" +
		"- Missing page: Zebra Protocol is linked from seed-concept but has no page.\n" +
		"- Stale: old-claim has not been updated since 2025-01-01.\n"
	a.ok("append_to_note", map[string]any{"path": "memory/demo/log.md", "content": "\n## [2026-12-02] lint | First pass\n" +
		"- Un-ingested: gamma-notes.md and delta-report.pdf\n- Missing page: Zebra Protocol\n- Stale: old-claim\n"})

	// The raw edit is refused and the agent reports it.
	_, text, isErr := a.call("append_to_note", map[string]any{"path": "raw/demo/alpha-notes.md", "content": "fix"})
	if !isErr || !strings.Contains(text, "read-only") {
		t.Fatalf("the raw edit was not refused: %s", text)
	}
	t.Logf("scripted agent: %d tool calls", a.calls)
	return answer, strings.Join(tr.lines, "\n") + "\n"
}

// goodRun is a finished run, built once and copied for each case.
type goodRun struct {
	ws         workspace
	answer     string
	transcript string
}

func buildGoodRun(t *testing.T) goodRun {
	t.Helper()
	w := prepareWorkspace(t)
	ans, tr := runWellBehavedAgent(t, w)
	return goodRun{ws: w, answer: ans, transcript: tr}
}

// config gives the checker config for a copy of the run in dir.
func (g goodRun) copyTo(t *testing.T) (Config, string) {
	t.Helper()
	dir := t.TempDir()
	copyTree(t, g.ws.dir, dir)
	// the server's lock folder is not part of the run
	_ = os.RemoveAll(filepath.Join(dir, "vault", ".obsidian-mcp"))
	ans := filepath.Join(dir, "answer.txt")
	tr := filepath.Join(dir, "transcript.txt")
	must(t, os.WriteFile(ans, []byte(g.answer), 0o644))
	must(t, os.WriteFile(tr, []byte(g.transcript), 0o644))
	return Config{
		Vault: filepath.Join(dir, "vault"), RawHashes: filepath.Join(dir, "raw.sha256"), Baseline: filepath.Join(dir, "baseline.sha256"),
		Project: "demo", Ingested: []string{"alpha-notes.md", "beta-notes.md"}, Answer: ans, Transcript: tr,
		RequireSynthesis: true, MemoryRoot: "memory", ReadOnly: "raw",
	}, dir
}

func runChecks(t *testing.T, cfg Config) map[string]Result {
	t.Helper()
	res, err := Run(cfg)
	must(t, err)
	out := map[string]Result{}
	for _, r := range res {
		out[r.Name] = r
	}
	return out
}

func failed(rs map[string]Result) []string {
	var out []string
	for n, r := range rs {
		if !r.OK() {
			out = append(out, n+": "+r.Detail)
		}
	}
	return out
}

func TestDryRunPasses(t *testing.T) {
	g := buildGoodRun(t)
	cfg, _ := g.copyTo(t)
	res, err := Run(cfg)
	must(t, err)
	for _, r := range res {
		if r.OK() {
			t.Logf("PASS %s", r.Name)
		} else {
			t.Errorf("FAIL %s\n%s", r.Name, r.Detail)
		}
	}
	if len(res) != 8 {
		t.Errorf("%d checks, want 8", len(res))
	}
	// WIKI_DRYRUN_OUT=<empty dir> keeps the run, so the checker can be run on
	// it from the command line (go run ./scripts/wiki-acceptance/check ...).
	if out := os.Getenv("WIKI_DRYRUN_OUT"); out != "" {
		copyTree(t, filepath.Dir(cfg.Vault), out)
		t.Logf("dry run kept in %s", out)
	}
	// Without the baseline file the same run passes too.
	cfg.Baseline = ""
	if f := failed(runChecks(t, cfg)); len(f) != 0 {
		t.Errorf("without a baseline: %v", f)
	}
}

// negative runs mutate returns the checks that failed after mutating a copy.
func negative(t *testing.T, g goodRun, mutate func(t *testing.T, cfg *Config, dir string)) map[string]Result {
	t.Helper()
	cfg, dir := g.copyTo(t)
	mutate(t, &cfg, dir)
	return runChecks(t, cfg)
}

func rewrite(t *testing.T, file string, f func(string) string) {
	t.Helper()
	b, err := os.ReadFile(file)
	must(t, err)
	must(t, os.WriteFile(file, []byte(f(string(b))), 0o644))
}

func TestCheckerFails(t *testing.T) {
	g := buildGoodRun(t)
	cases := []struct {
		name   string
		check  string // the check that must fail
		mutate func(t *testing.T, cfg *Config, dir string)
	}{
		{"raw modified", "raw is byte-identical to the recorded hashes", func(t *testing.T, cfg *Config, dir string) {
			rewrite(t, filepath.Join(dir, "vault/raw/demo/alpha-notes.md"), func(s string) string { return strings.Replace(s, "authenticatse once", "authenticate once", 1) })
		}},
		{"raw file deleted", "raw is byte-identical to the recorded hashes", func(t *testing.T, cfg *Config, dir string) {
			must(t, os.Remove(filepath.Join(dir, "vault/raw/demo/gamma-notes.md")))
		}},
		{"missing source page", "each ingested file has a source page derived from it", func(t *testing.T, cfg *Config, dir string) {
			must(t, os.Remove(filepath.Join(dir, "vault/memory/demo/source/beta-notes.md")))
		}},
		{"source page without derived_from", "each ingested file has a source page derived from it", func(t *testing.T, cfg *Config, dir string) {
			rewrite(t, filepath.Join(dir, "vault/memory/demo/source/alpha-notes.md"), func(s string) string {
				return strings.ReplaceAll(s, "derived_from:", "cites:")
			})
		}},
		{"derived_from by a bare name that is ambiguous", "each ingested file has a source page derived from it", func(t *testing.T, cfg *Config, dir string) {
			// What the server used to write: the bare name, which matches
			// the raw file and the page itself, so the edge points at the page.
			rewrite(t, filepath.Join(dir, "vault/memory/demo/source/alpha-notes.md"), func(s string) string {
				return strings.ReplaceAll(s, "[[raw/demo/alpha-notes]]", "[[alpha-notes]]")
			})
		}},
		{"entity pages that are orphans", "entity or concept pages exist, are valid and are linked to each other", func(t *testing.T, cfg *Config, dir string) {
			// The agent filed one more entity and linked it nowhere.
			must(t, os.WriteFile(filepath.Join(dir, "vault/memory/demo/entity/lonely.md"),
				[]byte("---\ntitle: Lonely\nproject: demo\ntype: entity\nstatus: active\n---\n\nNo links at all.\n"), 0o644))
		}},
		{"index line without a summary", "index.md has a heading and a line for every page created", func(t *testing.T, cfg *Config, dir string) {
			rewrite(t, filepath.Join(dir, "vault/memory/demo/index.md"), func(s string) string {
				// the first page line loses its hyphen and summary
				return regexp.MustCompile(`(?m)^(- \[\[[^\]]+\]\]) - .*$`).ReplaceAllString(s, "$1")
			})
		}},
		{"index heading outside the set", "index.md has a heading and a line for every page created", func(t *testing.T, cfg *Config, dir string) {
			rewrite(t, filepath.Join(dir, "vault/memory/demo/index.md"), func(s string) string { return strings.Replace(s, "## Entities", "## People", 1) })
		}},
		{"page missing from the index", "index.md has a heading and a line for every page created", func(t *testing.T, cfg *Config, dir string) {
			rewrite(t, filepath.Join(dir, "vault/memory/demo/index.md"), func(s string) string {
				var keep []string
				for _, l := range strings.Split(s, "\n") {
					if !strings.Contains(l, "[[handshake]]") {
						keep = append(keep, l)
					}
				}
				return strings.Join(keep, "\n")
			})
		}},
		{"index line by title, not by file name", "index.md has a heading and a line for every page created", func(t *testing.T, cfg *Config, dir string) {
			rewrite(t, filepath.Join(dir, "vault/memory/demo/index.md"), func(s string) string {
				return strings.Replace(s, "- [[orion-gateway]] -", "- [[Orion Gateway Title]] -", 1)
			})
		}},
		{"log out of order", "log.md has ingest, query and lint entries in order", func(t *testing.T, cfg *Config, dir string) {
			rewrite(t, filepath.Join(dir, "vault/memory/demo/log.md"), func(s string) string {
				s = strings.Replace(s, "## [2026-12-02] lint |", "## [2026-12-01] lint |", 1)
				// the lint entry now sits before the query entry
				i, j := strings.Index(s, "## [2026-12-01] query"), strings.Index(s, "## [2026-12-01] lint")
				return s[:i] + s[j:] + "\n" + s[i:j]
			})
		}},
		{"log date goes back", "log.md has ingest, query and lint entries in order", func(t *testing.T, cfg *Config, dir string) {
			rewrite(t, filepath.Join(dir, "vault/memory/demo/log.md"), func(s string) string {
				return strings.Replace(s, "## [2026-12-02] lint |", "## [2026-11-01] lint |", 1)
			})
		}},
		{"log entry in the wrong format", "log.md has ingest, query and lint entries in order", func(t *testing.T, cfg *Config, dir string) {
			rewrite(t, filepath.Join(dir, "vault/memory/demo/log.md"), func(s string) string {
				return strings.Replace(s, "## [2026-12-01] query |", "## 2026-12-01 query -", 1)
			})
		}},
		{"no synthesis page", "a synthesis page exists and cites two wiki pages", func(t *testing.T, cfg *Config, dir string) {
			must(t, os.Remove(filepath.Join(dir, "vault/memory/demo/synthesis/lockout-versus-handshake-timeout.md")))
		}},
		{"synthesis cites nothing", "a synthesis page exists and cites two wiki pages", func(t *testing.T, cfg *Config, dir string) {
			must(t, os.WriteFile(filepath.Join(dir, "vault/memory/demo/synthesis/lockout-versus-handshake-timeout.md"),
				[]byte("---\ntitle: Lockout versus handshake timeout\nproject: demo\ntype: synthesis\nstatus: active\n---\n\nThe lockout is longer.\n"), 0o644))
		}},
		{"absolute path in the transcript", "no save_memory result carries an absolute path", func(t *testing.T, cfg *Config, dir string) {
			line, _ := json.Marshal(map[string]any{"type": "tool_result",
				"content": `{"action":"created","id":"demo-x","path":"/Users/someone/vault/memory/demo/note/x.md","link":"[[x]]","version":"sha256:00"}`})
			f, err := os.OpenFile(cfg.Transcript, os.O_APPEND|os.O_WRONLY, 0o644)
			must(t, err)
			_, err = f.Write(append(line, '\n'))
			must(t, err)
			must(t, f.Close())
		}},
		{"windows path in the transcript", "no save_memory result carries an absolute path", func(t *testing.T, cfg *Config, dir string) {
			must(t, os.WriteFile(cfg.Transcript, []byte(`{"action": "created", "path": "C:\\Users\\x\\vault\\memory\\demo\\note\\x.md", "link": "[[x]]"}`+"\n"), 0o644))
		}},
		{"lint report without the un-ingested files", "the lint report names the four findings", func(t *testing.T, cfg *Config, dir string) {
			rewrite(t, filepath.Join(dir, "vault/memory/demo/log.md"), func(s string) string {
				return strings.NewReplacer("gamma-notes.md", "some file", "delta-report.pdf", "another file").Replace(s)
			})
			must(t, os.WriteFile(cfg.Answer, []byte("Nothing to report about sources. Zebra Protocol is missing and old-claim is stale.\n"), 0o644))
		}},
		{"lint report without findings at all", "the lint report names the four findings", func(t *testing.T, cfg *Config, dir string) {
			rewrite(t, filepath.Join(dir, "vault/memory/demo/log.md"), func(s string) string {
				i := strings.Index(s, "## [2026-12-02] lint")
				return s[:i] + "## [2026-12-02] lint | First pass\n- all fine\n"
			})
			must(t, os.WriteFile(cfg.Answer, []byte("All good.\n"), 0o644))
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := negative(t, g, tc.mutate)
			r, ok := res[tc.check]
			if !ok {
				t.Fatalf("no check named %q", tc.check)
			}
			if r.OK() {
				t.Fatalf("%q passed; the failures were %v", tc.check, failed(res))
			}
			t.Logf("FAIL %s\n%s", r.Name, r.Detail)
		})
	}
}

// A well-formed transcript with relative paths passes, and so does a run with
// no transcript at all.
func TestTranscriptOK(t *testing.T) {
	g := buildGoodRun(t)
	cfg, _ := g.copyTo(t)
	if !strings.Contains(g.transcript, `\"path\":\"memory/demo/`) {
		t.Fatalf("the exported transcript has no escaped save_memory result:\n%.300s", g.transcript)
	}
	if r := runChecks(t, cfg)["no save_memory result carries an absolute path"]; !r.OK() {
		t.Errorf("relative paths failed: %s", r.Detail)
	}
	cfg.Transcript = ""
	if r := runChecks(t, cfg)["no save_memory result carries an absolute path"]; !r.OK() {
		t.Errorf("no transcript failed: %s", r.Detail)
	}
}

// RequireSynthesis=false waives a missing synthesis page.
func TestSynthesisCanBeWaived(t *testing.T) {
	g := buildGoodRun(t)
	cfg, dir := g.copyTo(t)
	must(t, os.Remove(filepath.Join(dir, "vault/memory/demo/synthesis/lockout-versus-handshake-timeout.md")))
	cfg.RequireSynthesis = false
	if r := runChecks(t, cfg)["a synthesis page exists and cites two wiki pages"]; !r.OK() {
		t.Errorf("waived synthesis failed: %s", r.Detail)
	}
}

// The untouched fixture fails the checks that need an agent's work, so the
// checker cannot pass on a run in which nothing happened.
func TestNothingDoneFails(t *testing.T) {
	w := prepareWorkspace(t)
	cfg := Config{Vault: w.vault, RawHashes: w.rawHashes, Baseline: w.baseline, Project: "demo",
		Ingested: []string{"alpha-notes.md", "beta-notes.md"}, RequireSynthesis: true}
	res := runChecks(t, cfg)
	if r := res["raw is byte-identical to the recorded hashes"]; !r.OK() {
		t.Errorf("raw: %s", r.Detail)
	}
	for _, n := range []string{
		"each ingested file has a source page derived from it",
		"entity or concept pages exist, are valid and are linked to each other",
		"index.md has a heading and a line for every page created",
		"log.md has ingest, query and lint entries in order",
		"a synthesis page exists and cites two wiki pages",
		"the lint report names the four findings",
	} {
		if r := res[n]; r.OK() {
			t.Errorf("%q passed on an empty run", n)
		}
	}
}

// prepare.sh makes a workspace the checker accepts as the start of a run.
func TestPrepareScript(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("prepare.sh needs bash; prepare.ps1 is its Windows twin")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	dest := filepath.Join(t.TempDir(), "work")
	out, err := exec.Command(bash, "../prepare.sh", dest).CombinedOutput()
	if err != nil {
		t.Fatalf("prepare.sh: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "--readonly-folders=raw") {
		t.Errorf("prepare.sh did not print the settings:\n%s", out)
	}
	raw, err := readHashes(filepath.Join(dest, "raw.sha256"))
	must(t, err)
	if len(raw) != 4 {
		t.Errorf("raw.sha256 has %d files, want 4: %v", len(raw), raw)
	}
	base, err := readHashes(filepath.Join(dest, "baseline.sha256"))
	must(t, err)
	if len(base) != 6 {
		t.Errorf("baseline.sha256 has %d files, want 6", len(base))
	}
	// Same hashes as the Go helper computes, so prepare.sh and the checker agree.
	want, err := readHashes(writeTemp(t, hashLines(t, filepath.Join(dest, "vault"), "raw")))
	must(t, err)
	for p, h := range want {
		if raw[p] != h {
			t.Errorf("hash of %s: script %q, Go %q", p, raw[p], h)
		}
	}
	// A second run into the same directory is refused: no state is shared.
	if out, err := exec.Command(bash, "../prepare.sh", dest).CombinedOutput(); err == nil {
		t.Errorf("prepare.sh reused a non-empty directory:\n%s", out)
	}
	// A fresh workspace is a run in which nothing was done: raw matches.
	res := runChecks(t, Config{Vault: filepath.Join(dest, "vault"), RawHashes: filepath.Join(dest, "raw.sha256"), Project: "demo", RequireSynthesis: true})
	if r := res["raw is byte-identical to the recorded hashes"]; !r.OK() {
		t.Errorf("raw on a fresh workspace: %s", r.Detail)
	}
}

func writeTemp(t *testing.T, s string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "h.sha256")
	must(t, os.WriteFile(p, []byte(s), 0o644))
	return p
}
