package device

import (
	"fmt"
	"os"
	"path/filepath"
)

// lockTokenCache takes the exclusive lock that serialises refreshes of one
// profile's token cache, and returns the function that releases it.
//
// The lock file sits beside token.json, so two processes that share a cache
// share its lock. The lock belongs to the open file, so it goes when the
// process dies, including a killed helper.
func lockTokenCache(dir string) (func(), error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, TokenFileName+".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open the device token lock: %w", err)
	}
	if err := lockFile(f); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("lock the device token cache: %w", err)
	}
	return func() {
		_ = unlockFile(f)
		_ = f.Close()
	}, nil
}
