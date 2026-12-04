package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func freshConfig(w workspace) Config {
	return Config{Vault: w.vault, RawHashes: w.rawHashes, Baseline: w.baseline, Project: "demo",
		Ingested: []string{"alpha-notes.md", "beta-notes.md"}, RequireSynthesis: true}
}

const rawCheck = "raw is byte-identical to the recorded hashes"

// A name with a control character is printed quoted, never raw: the operator's
// terminal must not see an escape sequence from a file name.
func TestCheckerQuotesFileNames(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows file names cannot hold control characters")
	}
	w := prepareWorkspace(t)
	name := "evil\x1b[31m.md"
	must(t, os.WriteFile(filepath.Join(w.vault, "raw", "demo", name), []byte("x"), 0o644))
	r := runChecks(t, freshConfig(w))[rawCheck]
	if r.OK() {
		t.Fatal("a new file in raw must fail")
	}
	if strings.ContainsRune(r.Detail, 0x1b) {
		t.Errorf("the detail holds a raw ESC byte: %q", r.Detail)
	}
	if !strings.Contains(r.Detail, `\x1b`) {
		t.Errorf("the name is not printed with %%q: %q", r.Detail)
	}
}

// A symlink in raw is not followed: it is skipped and reported, and the hash
// of its target is never taken.
func TestCheckerSkipsSymlinksInRaw(t *testing.T) {
	w := prepareWorkspace(t)
	outside := filepath.Join(t.TempDir(), "outside.md")
	must(t, os.WriteFile(outside, []byte("outside"), 0o644))
	if err := os.Symlink(outside, filepath.Join(w.vault, "raw", "demo", "link.md")); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
	r := runChecks(t, freshConfig(w))[rawCheck]
	if !r.OK() {
		t.Errorf("a skipped symlink is not a failure: %s", r.Detail)
	}
	if len(r.Notes) != 1 || !strings.Contains(r.Notes[0], `"raw/demo/link.md"`) || !strings.Contains(r.Notes[0], "not a regular file") {
		t.Errorf("the skip must be reported by relative, quoted name: %q", r.Notes)
	}
}

// A file over the size cap is a FAIL, found from its size, without reading it.
func TestCheckerSizeCap(t *testing.T) {
	w := prepareWorkspace(t)
	big := filepath.Join(w.vault, "raw", "demo", "big.md")
	f, err := os.Create(big)
	must(t, err)
	must(t, f.Truncate(64<<20+1)) // sparse
	must(t, f.Close())
	r := runChecks(t, freshConfig(w))[rawCheck]
	if r.OK() || !strings.Contains(r.Detail, `"raw/demo/big.md"`) || !strings.Contains(r.Detail, "64 MiB") {
		t.Errorf("an over-cap file must fail naming the limit: %q", r.Detail)
	}
}

// Error lines carry vault-relative paths, never the operator's absolute ones.
func TestCheckerErrorsHaveNoAbsolutePaths(t *testing.T) {
	w := prepareWorkspace(t)
	must(t, os.RemoveAll(filepath.Join(w.vault, "raw")))
	r := runChecks(t, freshConfig(w))[rawCheck]
	if r.OK() {
		t.Fatal("a missing raw folder must fail")
	}
	for _, s := range []string{w.dir, filepath.ToSlash(w.dir)} {
		if strings.Contains(r.Detail, s) {
			t.Errorf("the detail holds the absolute path %q: %s", s, r.Detail)
		}
	}

	cfg := freshConfig(w)
	cfg.RawHashes = filepath.Join(w.dir, "missing.sha256")
	_, err := Run(cfg)
	if err == nil {
		t.Fatal("a missing hash file must be an error")
	}
	if strings.Contains(err.Error(), w.dir) || strings.Contains(err.Error(), filepath.ToSlash(w.dir)) {
		t.Errorf("the error holds the absolute path: %v", err)
	}
}

// prepare.sh follows the checker's rules: a symlink in the fixture is skipped
// and named, quoted, and never hashed.
func TestPrepareSkipsNonRegularFiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("prepare.sh needs bash")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	fix := filepath.Join(t.TempDir(), "fixture")
	copyTree(t, fixtureDir, fix)
	if err := os.Symlink("alpha-notes.md", filepath.Join(fix, "raw", "demo", "link.md")); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
	dest := filepath.Join(t.TempDir(), "work")
	cmd := exec.Command(bash, "../prepare.sh", dest)
	cmd.Env = append(os.Environ(), "WIKI_ACCEPTANCE_FIXTURE="+fix)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if out, err := cmd.Output(); err != nil {
		t.Fatalf("prepare.sh: %v\n%s\n%s", err, out, stderr.String())
	}
	raw, err := readHashes(filepath.Join(dest, "raw.sha256"))
	must(t, err)
	if _, ok := raw["raw/demo/link.md"]; ok || len(raw) != 4 {
		t.Errorf("the symlink must not be hashed: %v", raw)
	}
	if !strings.Contains(stderr.String(), "raw/demo/link.md") || !strings.Contains(stderr.String(), "not a regular file") {
		t.Errorf("the skip must be reported on stderr: %q", stderr.String())
	}
	// The checker agrees: with these hashes the symlink is a note, not a failure.
	cfg := Config{Vault: filepath.Join(dest, "vault"), RawHashes: filepath.Join(dest, "raw.sha256"), Project: "demo", RequireSynthesis: true}
	if r := runChecks(t, cfg)[rawCheck]; !r.OK() || len(r.Notes) != 1 {
		t.Errorf("checker on the prepared workspace: %q notes %q", r.Detail, r.Notes)
	}
}
