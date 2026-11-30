//go:build !windows

package config

import "os"

// replace renames source over target. A rename over an open file is allowed on
// every Unix, so the first error is the answer.
func replace(source, target string) error {
	return os.Rename(source, target)
}
