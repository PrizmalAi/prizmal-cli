//go:build windows

package config

import (
	"os"

	"golang.org/x/sys/windows"
)

// openConfig opens the config file for reading with FILE_SHARE_DELETE, which
// Go's os.Open does not request. Update publishes a new file by renaming it
// over the old one, and Windows refuses a rename whose target another process
// holds open without the delete share: the writer fails with
// ERROR_SHARING_VIOLATION while a reader is in the middle of a Load.
func openConfig(path string) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	h, err := windows.CreateFile(
		name,
		windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(h), path), nil
}
