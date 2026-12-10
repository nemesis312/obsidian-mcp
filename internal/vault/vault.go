package vault

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/index"
)

// Vault represents an Obsidian vault with secure file operations
type Vault struct {
	root     string
	rawRoot  string // absolute root as given, before resolving symlinks
	security *SecurityLayer
	// guard serializes writes to this vault across goroutines and processes.
	guard            *writeGuard
	contextSyncScope atomic.Pointer[SyncScope]

	// The link index is built lazily on the first graph call. idx is nil
	// until a Build succeeds; writers update it only once it exists. idxMu
	// serializes Build attempts; a failed attempt is not remembered.
	idxMu sync.Mutex
	idx   atomic.Pointer[index.Index]

	// readOnly are the folders no write method may change (see
	// WithReadOnlyFolders); empty by default. optErr is an invalid option,
	// reported by New.
	readOnly  []roFolder
	roEntries []string // the settings the options gave, normalized by New
	optErr    error

	// memRoot is the normalized memory root (see WithMemoryRoot) and now the
	// clock SaveMemory stamps notes with; both are set once, by New.
	memRootSetting string
	memRoot        string
	now            func() time.Time
}

// New opens the vault at root. With no option it behaves as it always did.
func New(root string, opts ...Option) (*Vault, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("invalid vault path: %w", err)
	}

	resolved, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return nil, fmt.Errorf("invalid vault path: %w", err)
	}

	v := &Vault{
		root:     resolved,
		rawRoot:  absRoot,
		security: NewSecurityLayer(resolved),
		guard:    newWriteGuard(resolved, defaultLockTimeout),
	}
	for _, opt := range opts {
		opt(v)
	}
	if v.optErr != nil {
		return nil, v.optErr
	}
	// The one place the memory root is validated: a bad --memory-root stops
	// the server instead of silently falling back to the default. The root
	// (the default when none was given) is always checked against the
	// read-only folders, and has one spelling from here on.
	mr, err := NormalizeMemoryRoot(v.memRootSetting)
	if err != nil {
		return nil, err
	}
	v.memRoot = mr
	if v.now == nil {
		v.now = time.Now
	}
	clean, _, err := NormalizeReadOnly(v.roEntries, v.memRoot)
	if err != nil {
		return nil, err
	}
	v.readOnly = make([]roFolder, len(clean))
	for i, c := range clean {
		v.readOnly[i] = roFolder{name: c, fold: foldKeys(strings.Split(c, "/"))}
	}
	if err := v.checkMemoryRootIdentity(); err != nil {
		return nil, err
	}
	return v, nil
}

// WithMemoryRoot sets the vault-relative folder save_memory files new notes
// under (default "memory"). New validates it with NormalizeMemoryRoot and
// fails on an error; a read-only folder that contains it, or lies inside it,
// is a New error too.
func WithMemoryRoot(root string) Option {
	return func(v *Vault) { v.memRootSetting = root }
}

// WithClock replaces the clock SaveMemory stamps notes with (tests).
func WithClock(now func() time.Time) Option {
	return func(v *Vault) { v.now = now }
}

// MemoryRoot returns the normalized memory root.
func (v *Vault) MemoryRoot() string { return v.memRoot }

func (v *Vault) Root() string {
	return v.root
}
