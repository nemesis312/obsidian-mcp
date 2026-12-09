//go:build windows

package vault

import (
	"io/fs"
	"os"

	"golang.org/x/sys/windows"
)

func singleSharedLink(file *os.File, _ fs.FileInfo) bool {
	var info windows.ByHandleFileInformation
	return windows.GetFileInformationByHandle(windows.Handle(file.Fd()), &info) == nil && info.NumberOfLinks == 1
}

// File data is flushed before replacement. os.Root does not provide an
// equivalent flush for Windows directory metadata.
func flushSharedDirectory(_ *os.Root) error { return nil }
