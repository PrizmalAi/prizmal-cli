package main

import (
	"testing"

	"github.com/PrizmalAi/prizmal-cli/internal/envconfig"
	"github.com/PrizmalAi/prizmal-cli/internal/stubserver"
)

// TestUpdateCheckTreatsAnUnsetProfileAsTheDefault pins the empty selection: a
// machine that names no profile has envconfig.Profile() == "", and the check
// must still use the file's top-level settings and this machine's device token,
// not fall through to the production host with no credential.
func TestUpdateCheckTreatsAnUnsetProfileAsTheDefault(t *testing.T) {
	home := useTempHome(t)
	resetDeviceModeState(t)
	envconfig.SetProfile("")
	envconfig.SetBaseURL("")
	t.Setenv(envconfig.EnvVar, "")
	t.Cleanup(func() {
		envconfig.SetProfile("")
		envconfig.SetBaseURL("")
	})

	srv := stubserver.NewWithDeviceApproval()
	t.Cleanup(srv.Close)
	writeUpdateConfig(t, home, map[string]any{"version": 1, "base_url": srv.URL})
	writeDeviceKey(t, home)

	sw := updateSwitch()
	if sw.BaseURL != srv.URL {
		t.Fatalf("update check URL = %q, want the config's base_url %q", sw.BaseURL, srv.URL)
	}
	if got := sw.Credential(); got == "" {
		t.Fatal("the update check sent no credential; the default profile's device token was skipped")
	}
}
