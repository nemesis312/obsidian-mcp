package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	memorysync "github.com/nemesis312/obsidian-mcp/v2/internal/sync"
	"github.com/nemesis312/obsidian-mcp/v2/internal/tools"
	"github.com/nemesis312/obsidian-mcp/v2/internal/update"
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
	// envNoUpdateCheck set to 1 stops get_server_version from making its
	// one request. --check-update ignores it: a person asked.
	envNoUpdateCheck = "OBSIDIAN_MCP_NO_UPDATE_CHECK"
)

// config is what the command line and the environment say.
type config struct {
	Vault       string
	ShowVersion bool
	// CheckUpdate asks for one request to the releases API, then exit.
	CheckUpdate bool
	// NoUpdateCheck is OBSIDIAN_MCP_NO_UPDATE_CHECK=1.
	NoUpdateCheck bool
	// ReadOnly are the read-only folders as vault.NormalizeReadOnly returns
	// them (vault-relative, "/" separators, duplicates collapsed).
	ReadOnly []string
	// MemoryRoot is the normalized vault-relative memory root ("memory" when
	// none is set). It is checked against ReadOnly here and again by vault.New.
	MemoryRoot string
	// Sync is nil unless explicitly enabled by trusted startup settings.
	Sync *syncConfig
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
	checkUpdateFlag := fs.Bool("check-update", false, "Print the version, ask GitHub for the latest release once, and exit (the only network request this program makes besides get_server_version check_latest)")
	roFlag := fs.String("readonly-folders", "", "Comma-separated vault-relative folders no write tool may change (env "+envReadOnlyFolders+")")
	memFlag := fs.String("memory-root", "", "Vault-relative folder that holds memories (env "+envMemoryRoot+")")
	syncOptions := addSyncFlags(fs)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fs.SetOutput(os.Stderr)
			fmt.Fprintln(os.Stderr, "Usage of obsidian-mcp:")
			fs.PrintDefaults()
		}
		return config{}, err
	}

	cfg := config{Vault: *vaultFlag, ShowVersion: *showVersion, CheckUpdate: *checkUpdateFlag}
	switch strings.ToLower(strings.TrimSpace(getenv(envNoUpdateCheck))) {
	case "1", "true", "yes":
		cfg.NoUpdateCheck = true
	}
	if cfg.ShowVersion || cfg.CheckUpdate {
		return cfg, nil // these never depend on the other settings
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
	cfg.Sync, err = syncOptions.config(getenv)
	if err != nil {
		return config{}, err
	}
	if cfg.Sync != nil {
		if cfg.Vault == "" {
			cfg.Vault = getenv("OBSIDIAN_VAULT_PATH")
		}
		if !filepath.IsAbs(cfg.Vault) || strings.HasPrefix(cfg.Vault, `\\`) || strings.HasPrefix(cfg.Vault, "//") {
			return config{}, errors.New("sync: --vault or OBSIDIAN_VAULT_PATH must explicitly name a local vault with an absolute path")
		}
	}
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

// versionLine is the line --version and --check-update print first.
func versionLine(info update.Info) string {
	return fmt.Sprintf("obsidian-mcp %s (commit %s, built %s)", info.Version, info.Commit, info.Date)
}

// checkTimeout bounds --check-update.
const checkTimeout = 5 * time.Second

// checkUpdate prints the version line and the latest-release line to w. It
// always succeeds: an unknown latest release is a line, not an error.
func checkUpdate(ctx context.Context, w io.Writer, info update.Info, check func(context.Context, update.Info) update.Report) {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	rep := check(ctx, info)
	fmt.Fprintln(w, versionLine(info))
	switch {
	case rep.Latest == "unknown":
		fmt.Fprintf(w, "latest release: unknown (%s)\n", rep.Reason)
	case rep.UpdateAvailable == nil:
		fmt.Fprintf(w, "latest release: %s (%s), see %s\n", rep.Latest, rep.Reason, rep.ReleaseURL)
	case *rep.UpdateAvailable:
		fmt.Fprintf(w, "latest release: %s, update available: %s\n", rep.Latest, rep.ReleaseURL)
	default:
		fmt.Fprintf(w, "latest release: %s, up to date\n", rep.Latest)
	}
}

// newMCPServer is the server with its name and canonical version. Every
// tool sits behind the recovery and response-size guards of ServerOptions.
func newMCPServer(info update.Info) *server.MCPServer {
	return server.NewMCPServer("obsidian-mcp", info.Version, tools.ServerOptions()...)
}

// serveStdio is server.ServeStdio with its answers written through
// tools.HintRemovedTools, so a call to a removed v1 tool name is answered with
// its replacement. ServeStdio writes to os.Stdout and offers no way to wrap it,
// so this builds the same StdioServer (default options, error logger on stderr)
// and calls Listen with the wrapped writer. SIGINT and SIGTERM cancel the
// context, Listen then returns context.Canceled, and shutdownError treats that
// as a clean exit. Stdin EOF makes Listen return nil. stdout carries only
// JSON-RPC.
func serveStdio(s *server.MCPServer, worker *memorysync.Worker) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if worker != nil {
		done := make(chan struct{})
		go func() {
			defer close(done)
			worker.Run(ctx)
		}()
		defer func() {
			stop()
			<-done
		}()
	}
	return shutdownError(server.NewStdioServer(s).Listen(ctx, os.Stdin, tools.HintRemovedTools(os.Stdout)))
}

// shutdownError maps what Listen returns to what main reports: a cancelled
// context is a signal-driven shutdown, not a failure.
func shutdownError(err error) error {
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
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

	info := update.Resolve(version, commit, date, debug.ReadBuildInfo)

	// stdout is reserved for JSON-RPC; these are the only paths allowed to print there.
	if cfg.ShowVersion {
		fmt.Println(versionLine(info))
		return
	}
	if cfg.CheckUpdate {
		checker := update.NewChecker()
		checkUpdate(context.Background(), os.Stdout, info, func(ctx context.Context, cur update.Info) update.Report {
			return update.Check(ctx, cur, checker)
		})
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

	var worker *memorysync.Worker
	if cfg.Sync != nil {
		if err := v.ValidateSyncScope(cfg.Sync.Scope); err != nil {
			fmt.Fprintf(os.Stderr, "obsidian-mcp: %v\n", err)
			os.Exit(1)
		}
		worker, err = memorysync.NewWorker(v, memorysync.WorkerConfig{
			Remote: cfg.Sync.Repo, Branch: cfg.Sync.Branch, Scope: cfg.Sync.Scope, Interval: cfg.Sync.Interval,
			Jitter: cfg.Sync.Jitter, CredentialHelper: cfg.Sync.CredentialHelper,
		})
		if err != nil {
			fmt.Fprintln(os.Stderr, "obsidian-mcp: shared sync state could not be initialized")
			os.Exit(1)
		}
		v.SetContextSyncScope(cfg.Sync.Scope)
		fmt.Fprintln(os.Stderr, "obsidian-mcp: shared sync configuration validated and worker enabled")
	}

	fmt.Fprintf(os.Stderr, "obsidian-mcp: using vault at %s\n", v.Root())
	for _, line := range startupLines(v) {
		fmt.Fprintln(os.Stderr, line)
	}

	// 3. Create MCP server
	// ServerOptions adds server.WithRecovery(): a panic in a handler is
	// answered, not fatal. Every tool also sits behind the response-size guard.
	s := newMCPServer(info)

	tools.SetBuildInfo(info)
	tools.DisableUpdateCheck(cfg.NoUpdateCheck)

	// 4. Register every tool (the set of tools lives in the tools package)
	tools.RegisterAll(s, v)
	tools.RegisterSharedSync(s, v, worker)

	// 5. Serve via stdio
	if err := serveStdio(s, worker); err != nil {
		fmt.Fprintf(os.Stderr, "obsidian-mcp: server error: %v\n", err)
		os.Exit(1)
	}
}
