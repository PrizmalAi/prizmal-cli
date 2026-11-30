package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PrizmalAi/prizmal-cli/internal/config"
	"github.com/PrizmalAi/prizmal-cli/internal/device"
	"github.com/PrizmalAi/prizmal-cli/internal/envconfig"
	"github.com/PrizmalAi/prizmal-cli/internal/stubserver"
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

// TestAuthTokenForADeviceProfileUsesItsOwnKey pins the other half of the seal:
// a named profile whose credential is a device login refreshes the key under
// profiles/<name>/ and never the default profile's key, which belongs to
// another Switch. The default key here is unreadable, so a helper that loaded
// it would fail instead of printing.
func TestAuthTokenForADeviceProfileUsesItsOwnKey(t *testing.T) {
	home := useTempHome(t)
	resetDeviceModeState(t)
	srv := stubserver.NewWithDeviceApproval()
	t.Cleanup(srv.Close)
	envconfig.SetBaseURL(srv.URL)
	t.Cleanup(func() {
		envconfig.SetBaseURL("")
		device.SetProfile("")
	})
	plantConfig(t, `{"version":1,"active_profile":"staging","profiles":{"staging":{"base_url":"`+srv.URL+`","device_login":true}}}`)

	// The default profile's key cannot be read.
	dir := filepath.Join(home, config.PrizmalDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "device.key"), []byte("not-a-seed"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The staging profile's key is real.
	key, err := device.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	profileDir := filepath.Join(dir, "profiles", "staging")
	if err := os.MkdirAll(profileDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := key.WriteKeyFile(profileDir); err != nil {
		t.Fatal(err)
	}

	out, err := captureStdout(t, func() error { return cmdAuthToken(authTokenCmd(t), nil) })
	if err != nil {
		t.Fatalf("auth token under a device profile: %v", err)
	}
	if strings.TrimSpace(out) == "" {
		t.Fatal("auth token printed nothing")
	}
	if _, err := os.Stat(filepath.Join(profileDir, "token.json")); err != nil {
		t.Fatalf("the token is not in the profile's directory: %v", err)
	}
}
