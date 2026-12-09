package sync

import (
	"context"

	"github.com/nemesis312/obsidian-mcp/v2/internal/vault"
)

func captureNotes(ctx context.Context, v *vault.Vault, scope vault.SyncScope) ([]Note, error) {
	files, err := v.CaptureShared(ctx, scope, vault.SharedSnapshotLimits{
		Files: maxNotes, FileBytes: maxBlobBytes, TotalBytes: maxTreeBytes, Entries: maxTreePaths,
	})
	if err != nil {
		return nil, err
	}

	notes := make([]Note, 0, len(files))
	paths := pathTable{paths: make(map[string]treePath)}
	for _, file := range files {
		if !paths.add(file.Path, false) {
			return nil, ErrInvalidTree
		}
		notes = append(notes, Note{Path: file.Path, Data: file.Data})
	}
	return notes, nil
}
