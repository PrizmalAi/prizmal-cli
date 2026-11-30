//go:build !windows

package config

import "os"

// openConfig opens the config file for reading. A rename over a file another
// process holds open is allowed on every Unix, so a plain open is enough here;
// Windows needs open_windows.go.
func openConfig(path string) (*os.File, error) {
	return os.Open(path)
}
