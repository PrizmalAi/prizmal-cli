//go:build !windows

package claude

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	launch "github.com/PrizmalAi/prizmal-cli/internal/launcher"
)

// A launch that merges the caller's settings writes them to a file in the user
// cache directory and removes it when Claude Code exits. A SIGTERM or SIGHUP to
// prizmal, which is what closing a terminal pane sends, used to end the process
// before the removal ran. Nothing purges that directory, so each closed session
// left a copy of the caller's settings behind. The launch now passes the signal
// to Claude Code, waits for it to exit, and then cleans up.
func TestClaudeLaunchRemovesMergedSettingsOnTerminationSignals(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(sig.String(), func(t *testing.T) {
			cache := t.TempDir()
			t.Setenv("XDG_CACHE_HOME", cache)
			userCache, err := os.UserCacheDir()
			if err != nil {
				t.Fatalf("UserCacheDir: %v", err)
			}
			pattern := filepath.Join(userCache, "prizmal", "prizmal-claude-settings-*.json")
			started := filepath.Join(t.TempDir(), "started")
			caller := writeSettingsFile(t, `{"theme":"dark"}`)

			bin := t.TempDir()
			script := "#!/bin/sh\ntrap 'exit 0' TERM HUP\n: > '" + started + "'\nwhile :; do /bin/sleep 0.05; done\n"
			if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin)

			done := make(chan error, 1)
			go func() {
				done <- (&Claude{}).Run("smart", []launch.LaunchModel{{Name: "smart"}}, []string{"--settings", caller})
			}()

			waitForFile(t, started, done)
			files, globErr := filepath.Glob(pattern)
			if globErr != nil {
				t.Fatal(globErr)
			}
			if len(files) != 1 {
				t.Fatalf("merged settings files while Claude Code runs = %v, want 1", files)
			}

			if err := syscall.Kill(os.Getpid(), sig); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				// The launch ended because this test signalled it. What this
				// test checks is the cleanup below, not the exit status.
				t.Logf("the launch returned after %s: %v", sig, err)
			case <-time.After(10 * time.Second):
				t.Fatal("the launch did not return after the signal")
			}
			files, globErr = filepath.Glob(pattern)
			if globErr != nil {
				t.Fatal(globErr)
			}
			if len(files) != 0 {
				t.Fatalf("the launch left %v behind after %s", files, sig)
			}
		})
	}
}

// waitForFile waits until the fake Claude Code has started, and fails when the
// launch returns first.
func waitForFile(t *testing.T, path string, done <-chan error) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case err := <-done:
			t.Fatalf("the launch returned before Claude Code started: %v", err)
		default:
		}
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("timed out waiting for the fake Claude Code to start")
}
