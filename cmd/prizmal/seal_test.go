package main

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/PrizmalAi/prizmal-cli/internal/config"
	"github.com/PrizmalAi/prizmal-cli/internal/envconfig"
)

func namedSettings() config.Settings {
	return config.Settings{BaseURL: "https://api.staging.prizmal.ai", DeviceLogin: true}
}

// TestSealProfileRefusesTheFlagsThatWouldCrossProfiles pins the rule a named
// profile lives by: it holds one credential and belongs to one Switch, so a
// command line cannot replace either.
func TestSealProfileRefusesTheFlagsThatWouldCrossProfiles(t *testing.T) {
	cases := []struct {
		name    string
		profile string
		keySet  bool
		url     string
		urlSet  bool
		envURL  string
		wantErr string
	}{
		{name: "the default profile keeps its overrides", profile: config.DefaultProfileName, keySet: true, url: "https://api.example.test", urlSet: true},
		{name: "a named profile refuses --api-key", profile: "staging", keySet: true, wantErr: "--profile default"},
		{name: "a named profile allows its own URL", profile: "staging", url: "https://api.staging.prizmal.ai", urlSet: true},
		{name: "a trailing slash is the same Switch", profile: "staging", url: "https://api.staging.prizmal.ai/", urlSet: true},
		{name: "another Switch is refused", profile: "staging", url: "https://api.prizmal.ai", urlSet: true, wantErr: "api.prizmal.ai"},
		{name: "the variable is refused too", profile: "staging", envURL: "https://api.prizmal.ai", wantErr: "$" + envconfig.EnvVar},
		{name: "the variable may name the same Switch", profile: "staging", envURL: "https://api.staging.prizmal.ai"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(envconfig.EnvVar, tc.envURL)
			if tc.envURL == "" {
				t.Setenv(envconfig.EnvVar, "")
			}
			err := sealProfile(tc.profile, namedSettings(), tc.keySet, tc.urlSet, tc.url)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("sealProfile refused a legal command: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("sealProfile accepted a value that would cross profiles")
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("refusal = %v, want it to name %q", err, tc.wantErr)
			}
			if !strings.Contains(err.Error(), "--profile default") {
				t.Errorf("refusal does not name the way out: %v", err)
			}
		})
	}
}

// TestSealProfileKeepsTheDefaultProfilesOverrides covers the empty name: it is
// the default profile, and the default profile keeps --api-key and --url.
func TestSealProfileKeepsTheDefaultProfilesOverrides(t *testing.T) {
	if err := sealProfile("", config.Settings{}, true, true, "https://api.prizmal.ai"); err != nil {
		t.Fatalf("sealProfile refused the default profile: %v", err)
	}
}

// TestSealEndpointTreatsAnEmptyNameAsTheDefault keeps the two halves of the
// seal in step with sealProfile: the empty name is the default profile, which
// may name no Switch.
func TestSealEndpointTreatsAnEmptyNameAsTheDefault(t *testing.T) {
	if err := sealEndpoint("", config.Settings{}, false, ""); err != nil {
		t.Fatalf("sealEndpoint refused the default profile: %v", err)
	}
	if err := sealCredential("", true); err != nil {
		t.Fatalf("sealCredential refused the default profile: %v", err)
	}
}

// TestSealProfileWithoutAProfileURL covers a named profile whose entry has no
// base_url: selection already refuses it, so the seal reports the Switch it
// cannot compare rather than accepting the flag.
func TestSealProfileWithoutAProfileURL(t *testing.T) {
	err := sealProfile("staging", config.Settings{}, false, true, "https://api.prizmal.ai")
	if err == nil {
		t.Fatal("sealProfile accepted --url for a profile with no base_url")
	}
}

// TestANamedProfileRefusesTheApiKeyFlagBeforeDialing runs the binary with a
// staged config and --api-key, and expects the refusal to reach the operator
// before anything asks the Switch. The harness is a name this test never
// installs, so a run that got that far would fail differently.
func TestANamedProfileRefusesTheApiKeyFlagBeforeDialing(t *testing.T) {
	if testing.Short() {
		t.Skip("subprocess test in short mode")
	}
	if runtime.GOOS == "windows" {
		t.Skip("the subprocess environment here is POSIX; the seal is platform-independent")
	}
	bin := buildPrizmalTestBinary(t)
	home := t.TempDir()
	writeUpdateConfig(t, home, map[string]any{
		"version": 1,
		"profiles": map[string]any{
			"staging": map[string]any{
				"base_url": "https://api.staging.prizmal.ai",
				"api_key":  map[string]any{"env": "STAGING_SWITCH_KEY"},
			},
		},
	})

	cmd := exec.Command(bin, "--profile", "staging", "--api-key", "sk-invented", "--model", "m", "claude")
	cmd.Env = []string{
		"HOME=" + home,
		"PATH=" + strings.Join([]string{"/usr/bin", "/bin"}, string(filepath.ListSeparator)),
		"PRIZMAL_ENV=testing",
	}
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("a named profile accepted --api-key:\n%s", out)
	}
	if !strings.Contains(string(out), "--profile default") {
		t.Fatalf("refusal does not name the way out:\n%s", out)
	}
}
