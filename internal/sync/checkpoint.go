package sync

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"time"

	"github.com/nemesis312/obsidian-mcp/v2/internal/syncperm"
	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"
)

const checkpointFormat = 2

// A journal can hold the prior base, the input from each replica and the
// reconciled version. Allow for JSON's binary encoding as well as metadata.
const maxCheckpointBytes = 420 << 20

var errCheckpoint = errors.New("sync: invalid or inaccessible checkpoint")

type reconciled struct {
	Version *Version
	Remote  Commit
}

type operation struct {
	Identity string
	Before   *Version
	After    *Version
}

type journal struct {
	Recovery   string
	Base       Commit
	Candidate  Commit
	Operations []operation
}

type checkpoint struct {
	Initialized  bool
	Replica      string
	Revision     uint64
	LastSuccess  *time.Time
	Format       int
	Binding      string
	Fetched      Commit
	Acknowledged Commit
	Bases        map[string]reconciled
	Conflicts    map[string]conflict
	Pending      *journal
}

type checkpointStore struct {
	dir     string
	binding string
	scope   vault.SyncScope
}

// newCheckpointStore binds local state to a single vault, scope and remote.
// Only a digest of that configuration is persisted. The owner of the sync
// lock must serialize read/modify/write transactions.
func newCheckpointStore(dir, vaultPath, remote, branch string, scope vault.SyncScope) (checkpointStore, error) {
	dir, err := storeOutsideVault(dir, vaultPath)
	if err != nil || scope.Root() == "" || !ValidBranch(branch) || !ValidRemote(remote) {
		return checkpointStore{}, errCheckpoint
	}
	binding, _ := json.Marshal([4]string{vaultPath, scope.Root(), remote, branch})
	sum := sha256.Sum256(binding)
	return checkpointStore{dir: dir, binding: hex.EncodeToString(sum[:]), scope: scope}, nil
}

func (s checkpointStore) open() (*os.Root, error) {
	if err := os.Mkdir(s.dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, errCheckpoint
	}
	info, err := os.Lstat(s.dir)
	if err != nil || !info.IsDir() {
		return nil, errCheckpoint
	}
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return nil, errCheckpoint
	}
	actual, err := root.Stat(".")
	if err != nil || !os.SameFile(info, actual) || !privatePath(s.dir, info) {
		root.Close()
		return nil, errCheckpoint
	}
	return root, nil
}

func (s checkpointStore) load() (checkpoint, error) {
	root, err := s.open()
	if err != nil {
		return checkpoint{}, err
	}
	defer root.Close()
	const name = "checkpoint.json"
	info, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		entries, readErr := fs.ReadDir(root.FS(), ".")
		if readErr != nil {
			return checkpoint{}, errCheckpoint
		}
		// A failed first atomic write is recoverable. Any other unknown
		// content suggests a wrong store or lost state and stops bootstrap.
		for _, entry := range entries {
			if !checkpointTempName(entry.Name()) {
				return checkpoint{}, errCheckpoint
			}
		}
		return checkpoint{Format: checkpointFormat, Binding: s.binding, Bases: make(map[string]reconciled), Conflicts: make(map[string]conflict)}, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxCheckpointBytes {
		return checkpoint{}, errCheckpoint
	}
	f, err := root.Open(name)
	if err != nil {
		return checkpoint{}, errCheckpoint
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) || !syncperm.Private(f) {
		return checkpoint{}, errCheckpoint
	}
	data, err := io.ReadAll(io.LimitReader(f, maxCheckpointBytes+1))
	var state checkpoint
	if err != nil || len(data) > maxCheckpointBytes || json.Unmarshal(data, &state) != nil || !s.valid(state) {
		return checkpoint{}, errCheckpoint
	}
	return state, nil
}

func (s checkpointStore) save(state checkpoint) error {
	if !s.valid(state) {
		return errCheckpoint
	}
	data, err := json.Marshal(state)
	if err != nil || len(data) > maxCheckpointBytes {
		return errCheckpoint
	}
	root, err := s.open()
	if err != nil {
		return err
	}
	defer root.Close()
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return errCheckpoint
	}
	temp := ".checkpoint-" + hex.EncodeToString(nonce[:])
	f, err := root.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return errCheckpoint
	}
	defer root.Remove(temp)
	if !syncperm.Private(f) {
		f.Close()
		return errCheckpoint
	}
	_, writeErr := f.Write(data)
	syncErr := f.Sync()
	closeErr := f.Close()
	if writeErr != nil || syncErr != nil || closeErr != nil {
		return errCheckpoint
	}
	if err := replaceCheckpoint(root, temp, "checkpoint.json"); err != nil {
		return errCheckpoint
	}
	if err := flushCheckpointDir(root); err != nil {
		return errCheckpoint
	}
	return nil
}

func checkpointTempName(name string) bool {
	const prefix = ".checkpoint-"
	if len(name) != len(prefix)+24 || name[:len(prefix)] != prefix {
		return false
	}
	_, err := hex.DecodeString(name[len(prefix):])
	return err == nil
}

func (s checkpointStore) valid(state checkpoint) bool {
	if state.Format != checkpointFormat || state.Binding != s.binding || state.Bases == nil || state.Conflicts == nil ||
		len(state.Bases) > maxNotes || state.Revision > maxConflictRevision ||
		state.Initialized && state.Replica == "" || state.Replica != "" && !validReplica(state.Replica) || !validOptionalCommit(state.Fetched) || !validOptionalCommit(state.Acknowledged) {
		return false
	}
	if !state.Initialized && (state.LastSuccess != nil || state.Fetched != "" || state.Acknowledged != "" ||
		state.Revision != 0 || len(state.Bases)+len(state.Conflicts) != 0 || state.Pending != nil) {
		return false
	}
	total := 0
	checkVersion := func(id string, version *Version) bool {
		if version == nil {
			return true
		}
		total += len(version.Data)
		if total > 8*maxTreeBytes || len(version.Data) > maxBlobBytes ||
			!s.scope.AllowsMarkdown(version.Path, 0o644) || sha256.Sum256(version.Data) != version.Hash {
			return false
		}
		key, trusted := noteIdentity(version.Note)
		return trusted && key == id
	}
	for id, base := range state.Bases {
		if id == "" || base.Version == nil || !validOptionalCommit(base.Remote) || !checkVersion(id, base.Version) {
			return false
		}
	}
	if len(state.Conflicts) > maxNotes {
		return false
	}
	for id, item := range state.Conflicts {
		if item.ID != id || id != conflictKey(item.Identity) || item.Revision == 0 || item.Revision > state.Revision ||
			!validOptionalCommit(item.Tip) || !checkVersion(item.Identity, item.Base) ||
			!validResolution(item.Resolution) || item.Resolution != nil && !checkVersion(item.Identity, item.Resolution.Custom) {
			return false
		}
		for _, variants := range [][]*Version{item.Local, item.Remote, item.OriginalLocal, item.OriginalRemote} {
			for _, version := range variants {
				if version == nil || len(version.Data) > maxBlobBytes ||
					!s.scope.AllowsMarkdown(version.Path, 0o644) || sha256.Sum256(version.Data) != version.Hash {
					return false
				}
				total += len(version.Data)
				if total > 8*maxTreeBytes {
					return false
				}
			}
		}
	}
	if state.Pending == nil {
		return true
	}
	pending := state.Pending
	if !validReplica(pending.Recovery) || !validOptionalCommit(pending.Base) || !validOptionalCommit(pending.Candidate) || len(pending.Operations) > 2*maxNotes {
		return false
	}
	seen := make(map[string]bool, len(pending.Operations))
	for _, op := range pending.Operations {
		if op.Identity == "" || seen[op.Identity] || !checkVersion(op.Identity, op.Before) || !checkVersion(op.Identity, op.After) {
			return false
		}
		seen[op.Identity] = true
	}
	return true
}

func validOptionalCommit(commit Commit) bool {
	return commit == "" || validCommit(commit)
}

func validReplica(id string) bool {
	_, err := hex.DecodeString(id)
	return len(id) == 64 && err == nil
}
