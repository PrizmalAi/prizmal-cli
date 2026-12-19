//go:build !windows

package claude

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	launch "github.com/PrizmalAi/prizmal-cli/internal/launcher"
	"github.com/PrizmalAi/prizmal-cli/internal/launcher/launchtest"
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
			// os.UserCacheDir reads HOME on macOS and XDG_CACHE_HOME on
			// Linux, so both point at a folder this test owns.
			cache := t.TempDir()
			t.Setenv("HOME", cache)
			t.Setenv("XDG_CACHE_HOME", cache)
			userCache, err := os.UserCacheDir()
			if err != nil {
				t.Fatalf("UserCacheDir: %v", err)
			}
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
			pattern := filepath.Join(userCache, "prizmal", "prizmal-claude-settings-*.json")
			launchtest.ExpectCleanupAfterSignal(t, sig, started, pattern, done)
		})
	}
}
