package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PrizmalAi/prizmal-cli/internal/config"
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

// TestAuthTokenForADeviceProfileRefusesInsteadOfPrintingTheDefaultToken pins
// the other half of the seal: a named profile whose credential is a device
// login has no device key this build reads, so the helper refuses. It must not
// fall through to the default profile's key, which would hand one Switch's
// token to another.
func TestAuthTokenForADeviceProfileRefusesInsteadOfPrintingTheDefaultToken(t *testing.T) {
	home := useTempHome(t)
	resetDeviceModeState(t)
	srv := stubserver.NewWithDeviceApproval()
	t.Cleanup(srv.Close)
	envconfig.SetBaseURL(srv.URL)
	t.Cleanup(func() { envconfig.SetBaseURL("") })
	plantConfig(t, `{"version":1,"active_profile":"staging","profiles":{"staging":{"base_url":"`+srv.URL+`","device_login":true}}}`)
	writeDeviceKey(t, home) // the default profile's key, which must not be used

	out, err := captureStdout(t, func() error { return cmdAuthToken(authTokenCmd(t), nil) })
	if err == nil {
		t.Fatalf("auth token printed %q for a device profile this build cannot sign in", out)
	}
	if strings.TrimSpace(out) != "" {
		t.Fatalf("auth token printed %q, want nothing", out)
	}
}

// TestLoginRefusesANamedProfile pins the crossing the helper already refuses: a
// login under a named profile would approve the machine's one device key on
// another Switch and cache its token where the default profile reuses it, so
// the production Switch would receive a staging token.
func TestLoginRefusesANamedProfile(t *testing.T) {
	if err := loginProfileRefusal(config.DefaultProfileName); err != nil {
		t.Fatalf("the default profile was refused a login: %v", err)
	}
	err := loginProfileRefusal("staging")
	if err == nil {
		t.Fatal("a login was allowed to approve the shared key on a named profile")
	}
	if !strings.Contains(err.Error(), "profile use default") {
		t.Errorf("refusal does not name the way out: %v", err)
	}
}
