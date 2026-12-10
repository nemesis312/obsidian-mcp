//go:build !windows

package vault

import (
	"io/fs"
	"os"
	"syscall"
)

func singleSharedLink(file *os.File, info fs.FileInfo) bool {
	return sharedLinkCount(file, info, 1)
}

func sharedLinkCount(_ *os.File, info fs.FileInfo, want uint32) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && uint64(stat.Nlink) == uint64(want)
}

func flushSharedDirectory(root *os.Root) error {
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
