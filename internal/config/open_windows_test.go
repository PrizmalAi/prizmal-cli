//go:build windows

package config

import (
	"os"
	"testing"

	"golang.org/x/sys/windows"
)

// TestPlainOpenBlocksTheReplace is the premise openConfig rests on, checked on
// the platform that needs it: a handle from os.Open does not share delete, so
// the rename Update performs fails while the handle is held. If this test ever
// fails, Go changed os.Open's share mode and openConfig can go.
func TestPlainOpenBlocksTheReplace(t *testing.T) {
	useTempHome(t)
	if _, err := Update(func(c *Config, _ bool) error {
		c.DefaultModel = "old"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	p, err := Path()
	if err != nil {
		t.Fatal(err)
	}
	held, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Close() }()
	if _, err := held.Read(make([]byte, 1)); err != nil {
		t.Fatal(err)
	}

	if _, err := Update(func(c *Config, _ bool) error { return nil }); err == nil {
		t.Fatal("os.Open now shares delete, so the Windows helper is no longer needed")
	}
}

// TestReplaceRetryable pins which rename failures a retry can clear: the two a
// file scanner produces while it holds the bytes it just saw written.
func TestReplaceRetryable(t *testing.T) {
	cases := []struct {
		err  error
		want bool
	}{
		{&os.LinkError{Op: "replace", Old: "a", New: "b", Err: windows.ERROR_ACCESS_DENIED}, true},
		{&os.LinkError{Op: "replace", Old: "a", New: "b", Err: windows.ERROR_SHARING_VIOLATION}, true},
		{&os.LinkError{Op: "replace", Old: "a", New: "b", Err: windows.ERROR_FILE_NOT_FOUND}, false},
		{os.ErrNotExist, false},
	}
	for _, tc := range cases {
		if got := replaceRetryable(tc.err); got != tc.want {
			t.Errorf("replaceRetryable(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}
