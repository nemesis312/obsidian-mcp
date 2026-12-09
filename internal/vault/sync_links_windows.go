//go:build windows

package vault

import (
	"io/fs"
	"os"

	"golang.org/x/sys/windows"
)

func singleSharedLink(file *os.File, info fs.FileInfo) bool {
	return sharedLinkCount(file, info, 1)
}

func sharedLinkCount(file *os.File, _ fs.FileInfo, want uint32) bool {
	var info windows.ByHandleFileInformation
	return windows.GetFileInformationByHandle(windows.Handle(file.Fd()), &info) == nil && info.NumberOfLinks == want
}

// File data is flushed before replacement. os.Root does not provide an
// equivalent flush for Windows directory metadata.
func flushSharedDirectory(_ *os.Root) error { return nil }
