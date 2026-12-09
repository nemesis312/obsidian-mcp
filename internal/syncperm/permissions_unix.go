//go:build !windows

package syncperm

import (
	"os"
	"syscall"
)

func Private(file *os.File) bool {
	info, err := file.Stat()
	if err != nil {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Geteuid() && info.Mode().Perm()&0o077 == 0
}

func Same(original, replacement *os.File) bool {
	a, err := original.Stat()
	if err != nil {
		return false
	}
	b, err := replacement.Stat()
	if err != nil {
		return false
	}
	old, oldOK := a.Sys().(*syscall.Stat_t)
	next, nextOK := b.Sys().(*syscall.Stat_t)
	return oldOK && nextOK && old.Uid == next.Uid && old.Gid == next.Gid && a.Mode().Perm() == b.Mode().Perm()
}
