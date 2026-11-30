package main

import (
	"testing"

	"github.com/PrizmalAi/prizmal-cli/internal/config"
	"github.com/PrizmalAi/prizmal-cli/internal/envconfig"
)

// TestRestoreDoesNotNeedAUsableProfile pins the exemption: --restore writes a
// harness configuration and dials nothing, so a broken profile selection must
// not stop it. The same file must still stop a launch.
func TestRestoreDoesNotNeedAUsableProfile(t *testing.T) {
	t.Setenv(envconfig.ProfileEnvVar, "")
	cfg := &config.Config{ActiveProfile: "gone"}

	name, err := selectedProfile(cfg, "", true)
	if err != nil || name != config.DefaultProfileName {
		t.Fatalf("a restore selected %q, %v; want the default profile and no error", name, err)
	}
	if _, err := selectedProfile(cfg, "", false); err == nil {
		t.Fatal("a launch accepted a profile the file does not hold")
	}
	if _, err := selectedProfile(cfg, "staging", true); err != nil {
		t.Fatalf("a restore was refused for a flag it does not read: %v", err)
	}
}
