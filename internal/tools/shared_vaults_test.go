package tools_test

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/mark3labs/mcp-go/server"

	"github.com/nemesis312/obsidian-mcp/v2/internal/testvault"
	"github.com/nemesis312/obsidian-mcp/v2/internal/tools"
	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"
)

// Generating a vault of 10,000 notes (or the adversarial one) is the single
// most expensive step of this package's tests, so every read-only test shares
// one copy of each: it is built the first time a test asks for it and removed
// when the package's tests end. A test that writes uses copyOf10k, never the
// shared directory.
// sharedVault is one generated vault with the server and the vault object
// (so the index, built by the first call) that every read-only test of it
// shares. env binds it to the test that asks.
type sharedVault struct {
	once    sync.Once
	oracleO sync.Once
	dir     string
	err     error
	s       *server.MCPServer
	v       *vault.Vault
	oracle  *vault.Vault
	stats   testvault.Stats
	cases   []testvault.Case
	opts    []vault.Option // options of the vault object (read-only folders)
}

// open creates the vault with gen the first time, and returns an env on it for
// t. gen fills the directory it is given.
func (sv *sharedVault) open(t testing.TB, prefix string, gen func(dir string)) *env {
	t.Helper()
	sv.once.Do(func() {
		sv.dir, sv.err = os.MkdirTemp("", prefix)
		if sv.err != nil {
			return
		}
		gen(sv.dir)
		sv.v, sv.err = vault.New(sv.dir, sv.opts...)
		if sv.err != nil {
			return
		}
		sv.s = server.NewMCPServer("test", "0", tools.ServerOptions()...)
		tools.RegisterAll(sv.s, sv.v)
	})
	if sv.err != nil {
		t.Fatal(sv.err)
	}
	return &env{t: t.(*testing.T), s: sv.s, root: sv.v.Root()}
}

// oracleVault returns a second vault object on the same directory, with its own
// index, for tests that compare a tool with the vault's own answer. It is
// shared too.
func (sv *sharedVault) oracleOf(t testing.TB) *vault.Vault {
	t.Helper()
	sv.oracleO.Do(func() {
		var err error
		if sv.oracle, err = vault.New(sv.dir); err != nil {
			t.Fatal(err)
		}
	})
	return sv.oracle
}

var (
	shared10k           sharedVault                                                                                     // 10,000 notes, 100 folders, seed 7, plus zz-cap/big.canvas
	sharedAdv           sharedVault                                                                                     // testvault.Adversarial plus zz-cap/big.canvas
	shared1500          sharedVault                                                                                     // 1,500 notes, 10 folders, seed 7
	sharedHostile       sharedVault                                                                                     // seedHostileVault with 60 notes (61 notes in all)
	sharedHostileSeeded = sharedVault{opts: []vault.Option{vault.WithReadOnlyFolders([]string{hostileReadOnlyFolder})}} // sharedHostile plus every declared Seed, with one read-only folder
)

// sharedVault10k returns the root of the shared 10,000-note vault and its
// stats. Read only.
func sharedVault10k(t testing.TB) (string, testvault.Stats) {
	t.Helper()
	e := shared10kEnv(t)
	return e.root, shared10k.stats
}

// shared10kEnv is an env on the shared 10,000-note vault. Read only.
func shared10kEnv(t testing.TB) *env {
	t.Helper()
	return shared10k.open(t, "obsidian-mcp-10k-", func(dir string) {
		shared10k.stats = testvault.Generate(t, dir, testvault.Options{Notes: 10000, Folders: 100, Seed: 7, Linked: true})
		writeBigCanvas(t, dir)
	})
}

// shared1500Env is an env on the shared 1,500-note vault (10 folders, seed 7,
// linked): large enough to page, small enough that a stat walk is cheap. Read
// only.
func shared1500Env(t testing.TB) *env {
	t.Helper()
	return shared1500.open(t, "obsidian-mcp-1500-", func(dir string) {
		shared1500.stats = testvault.Generate(t, dir, testvault.Options{Notes: 1500, Folders: 10, Seed: 7, Linked: true})
	})
}

// sharedAdversarialVault returns the root of the shared adversarial vault and
// its cases. Read only.
func sharedAdversarialVault(t testing.TB) (string, []testvault.Case) {
	t.Helper()
	e := sharedAdversarialEnv(t)
	return e.root, sharedAdv.cases
}

// sharedAdversarialEnv is an env on the shared adversarial vault. Read only.
func sharedAdversarialEnv(t testing.TB) *env {
	t.Helper()
	return sharedAdv.open(t, "obsidian-mcp-adv-", func(dir string) {
		sharedAdv.cases = testvault.Adversarial(t, dir)
		writeBigCanvas(t, dir)
	})
}

// sharedHostileEnv is an env on the shared hostile vault: seedHostileVault with
// 60 notes (61 with hub.md). Its first call builds an index of notes full of
// huge tags, which costs seconds under the race detector, so the tests that
// only read it share it. Read only.
func sharedHostileEnv(t *testing.T) *env {
	t.Helper()
	return sharedHostile.open(t, "obsidian-mcp-hostile-", func(dir string) {
		seedHostileVault(t, &env{t: t, root: dir}, 60)
	})
}

// sharedHostileSeededEnv is sharedHostileEnv plus what every tool's declared
// Seed adds (orphans, a note with many links), for the paging chains. Read
// only.
func sharedHostileSeededEnv(t *testing.T) *env {
	t.Helper()
	return sharedHostileSeeded.open(t, "obsidian-mcp-hostile-seeded-", func(dir string) {
		e := &env{t: t, root: dir}
		seedHostileVault(t, e, 60)
		done := map[uintptr]bool{}
		for _, name := range declaredSweepTools() {
			if f := sweepDecl[name].Seed; f != nil && !done[reflect.ValueOf(f).Pointer()] {
				done[reflect.ValueOf(f).Pointer()] = true
				f(t, e)
			}
		}
	})
}

// copyOfVault copies the vault at root into a directory of t, for a test that
// writes.
func copyOfVault(t *testing.T, root string) string {
	t.Helper()
	dst := t.TempDir()
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.Create(target)
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			out.Close()
			return err
		}
		return out.Close()
	})
	if err != nil {
		t.Fatal(err)
	}
	return dst
}

func TestMain(m *testing.M) {
	// The suite never reaches the network: get_server_version's check is
	// replaced by one that answers "unknown" (see failingCheck).
	restore := tools.SetLatestCheckForTest(failingCheck)
	code := m.Run()
	restore()
	for _, d := range []string{shared1500.dir, shared10k.dir, sharedAdv.dir, sharedHostile.dir, sharedHostileSeeded.dir} {
		if d != "" {
			os.RemoveAll(d)
		}
	}
	os.Exit(code)
}

// writeBigCanvas writes a canvas of 1,000 text nodes of 2,000 bytes into dir.
func writeBigCanvas(t testing.TB, dir string) {
	t.Helper()
	type node struct {
		ID     string `json:"id"`
		Type   string `json:"type"`
		Text   string `json:"text"`
		X      int    `json:"x"`
		Y      int    `json:"y"`
		Width  int    `json:"width"`
		Height int    `json:"height"`
	}
	var nodes []node
	for i := 0; i < 1000; i++ {
		nodes = append(nodes, node{ID: fmt.Sprintf("n%04d", i), Type: "text", Text: strings.Repeat("canvas text ", 170), X: i * 10, Y: i, Width: 200, Height: 100})
	}
	b, err := json.Marshal(map[string]any{"nodes": nodes, "edges": []any{}})
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "zz-cap", "big.canvas")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
}
