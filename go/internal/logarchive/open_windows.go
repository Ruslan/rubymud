//go:build windows

package logarchive

import (
	"os"
	"syscall"
)

// openShared opens path for reading with FILE_SHARE_DELETE, which os.Open
// does not pass: without it Windows refuses to delete an archive while
// mudhost keeps it open, and deleting an archive file must simply make its
// period disappear.
func openShared(path string) (*os.File, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(h), path), nil
}
