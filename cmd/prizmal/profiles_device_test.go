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
)

// TestEnsureLoginProfileCreatesANamedProfile pins the one command that adds a
// Switch: login --profile NAME --url URL writes a device profile for that
// Switch, and a second login returns the profile it found.
func TestEnsureLoginProfileCreatesANamedProfile(t *testing.T) {
	useTempHome(t)
	name, err := ensureLoginProfile("staging", "https://api.staging.prizmal.ai", true)
	if err != nil || name != "staging" {
		t.Fatalf("ensureLoginProfile = %q, %v", name, err)
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	p, ok := cfg.Profiles["staging"]
	if !ok || !p.DeviceLogin || p.BaseURL != "https://api.staging.prizmal.ai" {
		t.Fatalf("staging = %+v", p)
	}
	if name, err := ensureLoginProfile("staging", "", false); err != nil || name != "staging" {
		t.Fatalf("a second login = %q, %v; want the existing profile", name, err)
	}
}

func TestEnsureLoginProfileNeedsASwitch(t *testing.T) {
	useTempHome(t)
	_, err := ensureLoginProfile("staging", "", false)
	if err == nil {
		t.Fatal("a login created a profile without naming its Switch")
	}
	for _, want := range []string{"--url", envconfig.EnvVar} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal does not name %q: %v", want, err)
		}
	}
}

func TestEnsureLoginProfileTakesTheURLFromTheEnvironment(t *testing.T) {
	useTempHome(t)
	t.Setenv(envconfig.EnvVar, "https://api.staging.prizmal.ai")
	if name, err := ensureLoginProfile("staging", "", false); err != nil || name != "staging" {
		t.Fatalf("ensureLoginProfile = %q, %v", name, err)
	}
}

func TestEnsureLoginProfileDoesNotCreateFromAVariable(t *testing.T) {
	useTempHome(t)
	t.Setenv(envconfig.ProfileEnvVar, "staging")
	if _, err := ensureLoginProfile("", "", false); err == nil {
		t.Fatal("a variable named a profile that no file holds, and a login created it")
	}
}

func TestProfileRemoveDeletesTheEntryAndKeepsTheDeviceDirectory(t *testing.T) {
	home := useTempHome(t)
	plantConfig(t, profileFile)
	dir := filepath.Join(home, config.PrizmalDir, "profiles", "sandbox")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}

	out, err := captureStderr(t, func() error { return cmdProfileRemove(nil, []string{"sandbox"}) })
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.Profiles["sandbox"]; ok {
		t.Fatal("remove kept the profile's entry")
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("remove deleted the device directory: %v", err)
	}
	if !strings.Contains(out, dir) {
		t.Fatalf("remove did not name the device directory it left: %q", out)
	}
}

func TestProfileRemoveRefusesTheActiveAndDefaultProfiles(t *testing.T) {
	useTempHome(t)
	plantConfig(t, profileFile) // active_profile is staging
	if _, err := captureStderr(t, func() error { return cmdProfileRemove(nil, []string{"staging"}) }); err == nil {
		t.Fatal("remove took the active profile")
	}
	if _, err := captureStderr(t, func() error { return cmdProfileRemove(nil, []string{config.DefaultProfileName}) }); err == nil {
		t.Fatal("remove took the default profile")
	}
	if _, err := captureStderr(t, func() error { return cmdProfileRemove(nil, []string{"nope"}) }); err == nil {
		t.Fatal("remove took a profile that does not exist")
	}
}

// TestDeviceModeUsesTheProfilesOwnKey is the crossing this change removes: a
// named device profile refreshes the key under profiles/<name>/, and the
// default profile's device never speaks for it.
func TestDeviceModeUsesTheProfilesOwnKey(t *testing.T) {
	home := useTempHome(t)
	resetDeviceModeState(t)
	srv := stubserver.NewWithDeviceApproval()
	t.Cleanup(srv.Close)
	envconfig.SetBaseURL(srv.URL)
	t.Cleanup(func() {
		envconfig.SetBaseURL("")
		envconfig.SetProfile("")
		envconfig.SetSealed(false)
		device.SetProfile("")
	})

	plantConfig(t, `{"version":1,"active_profile":"staging","profiles":{"staging":{"base_url":"`+srv.URL+`","device_login":true}}}`)
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	profileName, err := config.SelectProfile(cfg, "", "")
	if err != nil {
		t.Fatal(err)
	}
	envconfig.SetProfile(profileName)
	envconfig.SetSealed(true)
	device.SetProfile(profileName)

	key, err := device.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, config.PrizmalDir, "profiles", "staging")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := key.WriteKeyFile(dir); err != nil {
		t.Fatal(err)
	}

	if err := enterDeviceModeWith(false, noPicker(t), scriptedReader(""), noBrowser(t)); err != nil {
		t.Fatalf("enterDeviceMode: %v", err)
	}
	if !envconfig.DeviceMode() {
		t.Fatal("device mode is off; the named profile has no credential")
	}
	if envconfig.APIKey() == "" {
		t.Fatal("the profile's device login produced no token")
	}
	if _, err := os.Stat(filepath.Join(dir, "token.json")); err != nil {
		t.Fatalf("the token is not in the profile's directory: %v", err)
	}
	device.SetProfile("")
	if deviceKeyExists() {
		t.Error("the staging login wrote the default profile's device key")
	}
}

// TestLoginRefusesAProfileThatHoldsAKey keeps a profile at one credential kind:
// a login would otherwise add a device key to an api_key profile.
func TestLoginRefusesAProfileThatHoldsAKey(t *testing.T) {
	useTempHome(t)
	plantConfig(t, `{"version":1,"profiles":{"team-a":{"base_url":"https://api.example.test","api_key":"sk-invented"}}}`)
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Settings("team-a").APIKey == nil {
		t.Fatal("the fixture holds no key")
	}
	err = loginKindRefusal("team-a")
	if err == nil {
		t.Fatal("a login was allowed to add a device login to a key profile")
	}
	if !strings.Contains(err.Error(), "profile use default") {
		t.Errorf("refusal does not name the way out: %v", err)
	}
	if err := loginKindRefusal(config.DefaultProfileName); err != nil {
		t.Fatalf("the default profile was refused: %v", err)
	}
}
