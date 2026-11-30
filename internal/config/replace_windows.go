//go:build windows

package config

import (
	"errors"
	"os"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// replaceRetries and replaceBackoff bound the retry a Windows replace needs.
// The window is short: an antivirus scanner reads the bytes it just saw written
// and releases the file in milliseconds.
const (
	replaceRetries = 10
	replaceBackoff = 10 * time.Millisecond
)

// replaceFileIgnoreMergeErrors is REPLACEFILE_IGNORE_MERGE_ERRORS: a failure to
// merge the replaced file's attributes or ACLs into the replacement must not
// fail a config write, whose bytes are what matter.
const replaceFileIgnoreMergeErrors = 0x00000002

// replaceFile is ReplaceFileW, which kernel32 exports and package windows does
// not wrap.
var replaceFile = windows.NewLazySystemDLL("kernel32.dll").NewProc("ReplaceFileW")

// replace publishes source as target.
//
// os.Rename uses MoveFileEx, which refuses to replace a target that another
// process holds open at all, even when that holder shares delete. ReplaceFile
// is the API for replacing a file that is in use: it gives the target the
// replacement's bytes and identity while readers keep their handle, which is
// what a rename does on Unix. When the target does not exist yet, ReplaceFile
// has nothing to replace and the plain rename is the right call.
//
// A scanner that holds the file it just saw written can refuse either call for
// a few milliseconds, so the two refusals a scan causes are retried.
func replace(source, target string) error {
	from, err := windows.UTF16PtrFromString(source)
	if err != nil {
		return &os.LinkError{Op: "replace", Old: source, New: target, Err: err}
	}
	to, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return &os.LinkError{Op: "replace", Old: source, New: target, Err: err}
	}

	var lastErr error
	for attempt := 0; attempt < replaceRetries; attempt++ {
		lastErr = replaceOnce(from, to, source, target)
		if lastErr == nil || !replaceRetryable(lastErr) {
			return lastErr
		}
		time.Sleep(time.Duration(attempt+1) * replaceBackoff)
	}
	return lastErr
}

// replaceOnce makes one attempt: ReplaceFile over an existing target, and a
// plain rename when there is no target to replace.
func replaceOnce(from, to *uint16, source, target string) error {
	ok, _, callErr := replaceFile.Call(
		uintptr(unsafe.Pointer(to)),
		uintptr(unsafe.Pointer(from)),
		0,
		replaceFileIgnoreMergeErrors,
		0,
		0,
	)
	if ok != 0 {
		return nil
	}
	if callErr == windows.Errno(0) {
		callErr = errors.New("ReplaceFile failed without an error")
	}
	if errors.Is(callErr, windows.ERROR_FILE_NOT_FOUND) || errors.Is(callErr, windows.ERROR_PATH_NOT_FOUND) {
		if renameErr := os.Rename(source, target); renameErr != nil {
			return renameErr
		}
		return nil
	}
	return &os.LinkError{Op: "replace", Old: source, New: target, Err: callErr}
}

// replaceRetryable reports whether a replace failed for a reason a retry can
// clear.
func replaceRetryable(err error) bool {
	var link *os.LinkError
	if !errors.As(err, &link) {
		return false
	}
	return errors.Is(link.Err, windows.ERROR_ACCESS_DENIED) ||
		errors.Is(link.Err, windows.ERROR_SHARING_VIOLATION)
}
