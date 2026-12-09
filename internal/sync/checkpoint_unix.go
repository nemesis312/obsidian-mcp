//go:build !windows

package sync

import "os"

func replaceCheckpoint(root *os.Root, from, to string) error {
	return root.Rename(from, to)
}

func flushCheckpointDir(root *os.Root) error {
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
