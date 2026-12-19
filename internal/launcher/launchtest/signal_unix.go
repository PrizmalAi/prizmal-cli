//go:build !windows

package launchtest

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// WaitForStart waits until a harness stand-in has created started, and fails
// when the launch returns on done first.
func WaitForStart(t *testing.T, started string, done <-chan error) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case err := <-done:
			t.Fatalf("the launch returned before the harness started: %v", err)
		default:
		}
		if _, err := os.Stat(started); err == nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("timed out waiting for the harness to start")
}

// ExpectCleanupAfterSignal checks that a launch removes what it wrote when
// prizmal gets sig. It waits for the harness stand-in to create started,
// checks that exactly one path matches pattern while the harness runs, sends
// sig to this process, and fails unless the launch returns on done within 10
// seconds with nothing left that matches pattern.
func ExpectCleanupAfterSignal(t *testing.T, sig syscall.Signal, started, pattern string, done <-chan error) {
	t.Helper()
	WaitForStart(t, started, done)
	if got := globOrFail(t, pattern); len(got) != 1 {
		t.Fatalf("paths matching %s while the harness runs = %v, want 1", pattern, got)
	}
	if err := syscall.Kill(os.Getpid(), sig); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		// The launch ended because the test signalled it, so the exit
		// status names the signal. Recorded rather than asserted: what
		// this checks is the cleanup below.
		t.Logf("the launch returned after %s: %v", sig, err)
	case <-time.After(10 * time.Second):
		t.Fatal("the launch did not return after the signal")
	}
	if got := globOrFail(t, pattern); len(got) != 0 {
		t.Fatalf("the launch left %v behind after %s", got, sig)
	}
}

func globOrFail(t *testing.T, pattern string) []string {
	t.Helper()
	got, err := filepath.Glob(pattern)
	if err != nil {
		t.Fatal(err)
	}
	return got
}
