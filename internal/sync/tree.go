package sync

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"
)

const (
	maxNotes     = 4096
	maxTreePaths = 8192 // files and implied directories
	maxBlobBytes = 2 << 20
	maxTreeBytes = 32 << 20
	maxTreeList  = 8 << 20
)

type treePath struct {
	name string
	dir  bool
}

type pathTable struct {
	paths    map[string]treePath
	listSize int
}

func (t *pathTable) add(rel string, dir bool) bool {
	parts := strings.Split(rel, "/")
	var key, name string
	for i, part := range parts {
		key += "/" + vault.SyncPathKey(part)
		name += "/" + part
		isDir := dir || i < len(parts)-1
		entry, exists := t.paths[key]
		if exists && (entry.name != name || entry.dir != isDir || !isDir) {
			return false
		}
		if !exists {
			t.paths[key] = treePath{name, isDir}
			t.listSize += len(name) + 96 // conservative upper bound on ls-tree metadata
			if len(t.paths) > maxTreePaths || t.listSize > maxTreeList {
				return false
			}
		}
	}
	return true
}

type blob struct {
	id   string
	path string
	size int
}

func (p *GitProvider) readTree(ctx context.Context, tip Commit, includeBytes bool) ([]Note, error) {
	out, err := p.run(ctx, nil, maxTreeList, "ls-tree", "-r", "-t", "-l", "-z", string(tip)+"^{tree}")
	if err != nil {
		return nil, operationError(ctx, err, ErrInvalidTree)
	}
	blobs, total, err := p.parseTree(out)
	if err != nil || !includeBytes || len(blobs) == 0 {
		return nil, err
	}
	var input strings.Builder
	for _, entry := range blobs {
		input.WriteString(entry.id + "\n")
	}
	out, err = p.run(ctx, strings.NewReader(input.String()), total+100*len(blobs), "cat-file", "--batch")
	if err != nil {
		return nil, operationError(ctx, err, ErrInvalidTree)
	}
	notes := make([]Note, 0, len(blobs))
	for _, entry := range blobs {
		header, remainder, ok := bytes.Cut(out, []byte{'\n'})
		want := entry.id + " blob " + strconv.Itoa(entry.size)
		if !ok || string(header) != want || len(remainder) <= entry.size || remainder[entry.size] != '\n' {
			return nil, ErrInvalidTree
		}
		notes = append(notes, Note{Path: entry.path, Data: remainder[:entry.size:entry.size]})
		out = remainder[entry.size+1:]
	}
	if len(out) != 0 {
		return nil, ErrInvalidTree
	}
	return notes, nil
}

func (p *GitProvider) parseTree(out []byte) ([]blob, int, error) {
	paths := pathTable{paths: make(map[string]treePath)}
	total := 0
	var blobs []blob
	for len(out) > 0 {
		record, remainder, ok := bytes.Cut(out, []byte{0})
		if !ok {
			return nil, 0, ErrInvalidTree
		}
		out = remainder
		meta, path, ok := strings.Cut(string(record), "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != 4 || !validCommit(Commit(fields[2])) {
			return nil, 0, ErrInvalidTree
		}
		switch {
		case fields[0] == "040000" && fields[1] == "tree":
			if !p.scope.AllowsDirectory(path) || !paths.add(path, true) {
				return nil, 0, ErrInvalidTree
			}
		case fields[0] == "100644" && fields[1] == "blob":
			if !p.scope.AllowsMarkdown(path, 0o644) || !paths.add(path, false) || len(blobs) >= maxNotes {
				return nil, 0, ErrInvalidTree
			}
			size, err := strconv.Atoi(fields[3])
			if err != nil || size < 0 || size > maxBlobBytes || size > maxTreeBytes-total {
				return nil, 0, ErrInvalidTree
			}
			total += size
			blobs = append(blobs, blob{id: fields[2], path: path, size: size})
		default:
			return nil, 0, ErrInvalidTree
		}
	}
	return blobs, total, nil
}

// Stage turns a complete validated snapshot into a single-parent candidate.
// It constructs the tree through a private index without a Git checkout.
func (p *GitProvider) Stage(ctx context.Context, base Commit, notes []Note) (Commit, error) {
	ctx, release, err := p.begin(ctx)
	if err != nil {
		return "", err
	}
	defer release()
	if !p.validNotes(notes) {
		return "", ErrInvalidTree
	}
	if base != "" {
		if !validCommit(base) {
			return "", ErrInvalidCommit
		}
		if _, err := p.readTree(ctx, base, false); err != nil {
			return "", err
		}
	}
	tmp, err := os.MkdirTemp(p.dir, "stage-")
	if err != nil {
		return "", ErrStore
	}
	defer os.RemoveAll(tmp)
	tree, err := p.buildTree(ctx, tmp, notes)
	if err != nil {
		return "", err
	}
	args := []string{"commit-tree", string(tree), "-m", "Sync shared Markdown"}
	if base != "" {
		args = append(args, "-p", string(base))
	}
	out, err := p.run(ctx, nil, 128, args...)
	candidate := Commit(strings.TrimSpace(string(out)))
	if err != nil || !validCommit(candidate) {
		return "", operationError(ctx, err, ErrGit)
	}
	if _, err := p.run(ctx, nil, 128, "update-ref", candidateRefs+string(candidate), string(candidate)); err != nil {
		return "", operationError(ctx, err, ErrGit)
	}
	return candidate, nil
}

func (p *GitProvider) validNotes(notes []Note) bool {
	if len(notes) > maxNotes {
		return false
	}
	paths := pathTable{paths: make(map[string]treePath)}
	total := 0
	for _, note := range notes {
		if len(note.Data) > maxBlobBytes || len(note.Data) > maxTreeBytes-total ||
			!p.scope.AllowsMarkdown(note.Path, 0o644) || !paths.add(note.Path, false) {
			return false
		}
		total += len(note.Data)
	}
	return true
}

func (p *GitProvider) buildTree(ctx context.Context, tmp string, notes []Note) (Commit, error) {
	var fileList strings.Builder
	for i, note := range notes {
		name := strconv.Itoa(i)
		if err := ctx.Err(); err != nil {
			return "", operationError(ctx, err, ErrGit)
		}
		if err := os.WriteFile(filepath.Join(tmp, name), note.Data, 0o600); err != nil {
			return "", ErrStore
		}
		// Only provider-generated names are passed to hash-object.
		fileList.WriteString(filepath.Base(tmp) + "/" + name + "\n")
	}
	out, err := p.run(ctx, strings.NewReader(fileList.String()), 41*len(notes), "hash-object", "-w", "--no-filters", "--stdin-paths")
	ids := strings.Fields(string(out))
	if err != nil || len(ids) != len(notes) {
		return "", operationError(ctx, err, ErrGit)
	}
	var entries strings.Builder
	for i, note := range notes {
		if !validCommit(Commit(ids[i])) {
			return "", ErrGit
		}
		fmt.Fprintf(&entries, "100644 %s\t%s%c", ids[i], note.Path, 0)
	}
	index := filepath.Join(tmp, "index")
	if len(notes) > 0 {
		if _, err := p.runWithIndex(ctx, strings.NewReader(entries.String()), 128, index, "update-index", "-z", "--index-info"); err != nil {
			return "", operationError(ctx, err, ErrGit)
		}
	}
	out, err = p.runWithIndex(ctx, nil, 128, index, "write-tree")
	tree := Commit(strings.TrimSpace(string(out)))
	if err != nil || !validCommit(tree) {
		return "", operationError(ctx, err, ErrGit)
	}
	return tree, nil
}
