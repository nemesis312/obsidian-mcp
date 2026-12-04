package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/nemesis312/obsidian-mcp/v2/internal/tools"
	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"

	"github.com/mark3labs/mcp-go/server"
)

// Set at build time via -ldflags "-X main.version=... -X main.commit=... -X main.date=...".
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

// Environment variables read by parseConfig. A flag wins over its variable.
const (
	envReadOnlyFolders = "OBSIDIAN_READONLY_FOLDERS"
	envMemoryRoot      = "OBSIDIAN_MEMORY_ROOT"
)

// config is what the command line and the environment say.
type config struct {
	Vault       string
	ShowVersion bool
	// ReadOnly are the read-only folders as vault.NormalizeReadOnly returns
	// them (vault-relative, "/" separators, duplicates collapsed).
	ReadOnly []string
	// MemoryRoot is the normalized vault-relative memory root ("memory" when
	// none is set). It is checked against ReadOnly here and again by vault.New.
	MemoryRoot string
}

// parseConfig reads args (without the program name) and the environment
// through getenv. Each setting comes from its flag, else from its variable;
// an empty flag counts as not given, so a launcher that always passes
// "--readonly-folders=" cannot switch a protection set in the environment
// off. Folders are comma-separated. Any invalid read-only folder, an invalid
// memory root, or a read-only folder that contains the memory root or lies
// inside it is an error.
func parseConfig(args []string, getenv func(string) string) (config, error) {
	fs := flag.NewFlagSet("obsidian-mcp", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	vaultFlag := fs.String("vault", "", "Path to Obsidian vault")
	showVersion := fs.Bool("version", false, "Print version information and exit")
	roFlag := fs.String("readonly-folders", "", "Comma-separated vault-relative folders no write tool may change (env "+envReadOnlyFolders+")")
	memFlag := fs.String("memory-root", "", "Vault-relative folder that holds memories (env "+envMemoryRoot+")")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fs.SetOutput(os.Stderr)
			fmt.Fprintln(os.Stderr, "Usage of obsidian-mcp:")
			fs.PrintDefaults()
		}
		return config{}, err
	}

	cfg := config{Vault: *vaultFlag, ShowVersion: *showVersion}
	if cfg.ShowVersion {
		return cfg, nil // --version never depends on the other settings
	}
	ro := *roFlag
	if strings.TrimSpace(ro) == "" {
		ro = getenv(envReadOnlyFolders)
	}
	mem := *memFlag
	if strings.TrimSpace(mem) == "" {
		mem = getenv(envMemoryRoot)
	}
	memRoot, err := vault.NormalizeMemoryRoot(strings.TrimSpace(mem))
	if err != nil {
		return config{}, err
	}
	cfg.MemoryRoot = memRoot

	var entries []string
	if strings.TrimSpace(ro) != "" {
		entries = strings.Split(ro, ",")
	}
	clean, _, err := vault.NormalizeReadOnly(entries, memRoot)
	if err != nil {
		return config{}, err
	}
	cfg.ReadOnly = clean
	return cfg, nil
}

// startupLines are the lines printed to stderr about the read-only folders
// once the vault is open: a warning for each folder that is not (yet) a
// folder, then the list. Nothing when no folder is set. They hold
// vault-relative names only.
func startupLines(v *vault.Vault) []string {
	folders := v.ReadOnlyFolders()
	if len(folders) == 0 {
		return nil
	}
	var out []string
	for _, w := range v.ReadOnlyWarnings() {
		out = append(out, "obsidian-mcp: warning: "+w)
	}
	return append(out, "obsidian-mcp: read-only folders: "+strings.Join(folders, ", "))
}

func main() {
	cfg, err := parseConfig(os.Args[1:], os.Getenv)
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "obsidian-mcp: %v\n", err)
		os.Exit(1)
	}

	// stdout is reserved for JSON-RPC; this is the only path allowed to print there.
	if cfg.ShowVersion {
		fmt.Printf("obsidian-mcp %s (commit %s, built %s)\n", version, commit, date)
		return
	}

	// 1. Detect vault
	vaultPath, err := vault.DetectVault(cfg.Vault)
	if err != nil {
		fmt.Fprintf(os.Stderr, "obsidian-mcp: %v\n", err)
		fmt.Fprintf(os.Stderr, "Use --vault=/path/to/vault or set OBSIDIAN_VAULT_PATH\n")
		os.Exit(1)
	}

	// 2. Initialize vault
	v, err := vault.New(vaultPath, vault.WithReadOnlyFolders(cfg.ReadOnly), vault.WithMemoryRoot(cfg.MemoryRoot))
	if err != nil {
		fmt.Fprintf(os.Stderr, "obsidian-mcp: failed to initialize vault: %v\n", err)
		os.Exit(1)
	}

	fmt.Fprintf(os.Stderr, "obsidian-mcp: using vault at %s\n", v.Root())
	for _, line := range startupLines(v) {
		fmt.Fprintln(os.Stderr, line)
	}

	// 3. Create MCP server
	// ServerOptions adds server.WithRecovery(): a panic in a handler is
	// answered, not fatal. Every tool also sits behind the response-size guard.
	s := server.NewMCPServer("obsidian-mcp", version, tools.ServerOptions()...)

	// 4. Register every tool (the set of tools lives in the tools package)
	tools.RegisterAll(s, v)

	// 5. Serve via stdio
	if err := server.ServeStdio(s); err != nil {
		fmt.Fprintf(os.Stderr, "obsidian-mcp: server error: %v\n", err)
		os.Exit(1)
	}
}
