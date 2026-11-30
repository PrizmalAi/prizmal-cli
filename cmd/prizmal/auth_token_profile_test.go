package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PrizmalAi/prizmal-cli/internal/config"
	"github.com/spf13/cobra"
)

// authTokenCmd returns the `auth token` command, whose RunE is cmdAuthToken.
func authTokenCmd(t *testing.T) *cobra.Command {
	t.Helper()
	for _, c := range deviceCommands() {
		if c.Name() != "auth" {
			continue
		}
		for _, sub := range c.Commands() {
			if sub.Name() == "token" {
				return sub
			}
		}
	}
	t.Fatal("no auth token command")
	return nil
}

// TestAuthTokenForAKeyProfilePrintsItsKeyAndSkipsTheDeviceKey pins the helper's
// rule for a sealed profile that holds a switch key: the key is the credential,
// so the helper prints it and never reads the device key. The device key here
// is deliberately unreadable: a helper that loads it fails instead of printing.
func TestAuthTokenForAKeyProfilePrintsItsKeyAndSkipsTheDeviceKey(t *testing.T) {
	home := useTempHome(t)
	resetDeviceModeState(t)
	plantConfig(t, `{"version":1,"active_profile":"staging","profiles":{"staging":{"base_url":"https://api.staging.prizmal.ai","api_key":"sk-invented-staging"}}}`)
	dir := filepath.Join(home, config.PrizmalDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "device.key"), []byte("not-a-seed"), 0o600); err != nil {
		t.Fatal(err)
	}

	out, err := captureStdout(t, func() error { return cmdAuthToken(authTokenCmd(t), nil) })
	if err != nil {
		t.Fatalf("auth token under a key profile: %v", err)
	}
	if got := strings.TrimSpace(out); got != "sk-invented-staging" {
		t.Fatalf("auth token printed %q, want the profile's api_key", got)
	}
}
