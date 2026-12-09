//go:build windows

package sync

import "os"

func replaceCheckpoint(root *os.Root, from, to string) error {
	return root.Rename(from, to)
}

// The replacement file is flushed before rename. Windows has no equivalent
// directory flush available through os.Root.
func flushCheckpointDir(_ *os.Root) error { return nil }
