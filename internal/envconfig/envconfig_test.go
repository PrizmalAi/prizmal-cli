package envconfig

import (
	"testing"
	"time"
)

// resetSources clears every key and URL source for one test, so a value one
// test sets cannot decide what the next one resolves.
func resetSources(t *testing.T) {
	t.Helper()
	reset := func() {
		SetBaseURL("")
		SetConfigBaseURL("")
		ClearRelay()
		SetAPIKey("")
		SetPastedAPIKey("")
		SetConfigAPIKey("")
	}
	t.Setenv(EnvVar, "")
	t.Setenv(KeyEnvVar, "")
	reset()
	t.Cleanup(reset)
}

// The key resolves in the order the URL does: --api-key, then
// $PRIZMAL_SWITCH_KEY, then the config file, and APIKeySource names the
// source that won. A key pasted at the sign-in picker sits between --api-key
// and $PRIZMAL_SWITCH_KEY: the operator typed it for this launch.
func TestAPIKeyPrecedence(t *testing.T) {
	cases := []struct {
		name              string
		flag, env, config string
		pasted            string
		wantKey           string
		wantSource        KeySource
	}{
		{name: "nothing set", wantSource: KeySourceNone},
		{name: "config only", config: "sk-config", wantKey: "sk-config", wantSource: KeySourceConfig},
		{name: "env only", env: "sk-env", wantKey: "sk-env", wantSource: KeySourceEnv},
		{name: "env outranks config", env: "sk-env", config: "sk-config", wantKey: "sk-env", wantSource: KeySourceEnv},
		{name: "flag outranks env and config", flag: "sk-flag", env: "sk-env", config: "sk-config", wantKey: "sk-flag", wantSource: KeySourceFlag},
		{name: "env equal to config still names env", env: "sk-same", config: "sk-same", wantKey: "sk-same", wantSource: KeySourceEnv},
		{name: "pasted outranks env and config", pasted: "sk-pasted", env: "sk-env", config: "sk-config", wantKey: "sk-pasted", wantSource: KeySourcePasted},
		{name: "flag outranks pasted", flag: "sk-flag", pasted: "sk-pasted", env: "sk-env", wantKey: "sk-flag", wantSource: KeySourceFlag},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resetSources(t)
			t.Setenv(KeyEnvVar, tc.env)
			SetAPIKey(tc.flag)
			SetPastedAPIKey(tc.pasted)
			SetConfigAPIKey(tc.config)
			if got := APIKey(); got != tc.wantKey {
				t.Errorf("APIKey() returned the wrong key for %s", tc.name)
			}
			if got := APIKeySource(); got != tc.wantSource {
				t.Errorf("APIKeySource() = %q, want %q", got, tc.wantSource)
			}
		})
	}
}

// TestDeviceModeOutranksSwitchKeySources pins the device-mode precedence: the
// enrolled device's token is the credential, and a switch key exported in the
// shell (or the config file) does not take its place. That is what makes the
// launcher's device-mode env filtering coherent: the child gets the device
// token, not a key the operator forgot was exported.
func TestDeviceModeOutranksSwitchKeySources(t *testing.T) {
	t.Setenv(KeyEnvVar, "sk-from-env")
	SetAPIKey("sk-from-flag")
	SetConfigAPIKey("sk-from-config")
	SetDeviceMode(true)
	SetDeviceToken("pz-s-dt-a-token")
	t.Cleanup(func() {
		SetAPIKey("")
		SetConfigAPIKey("")
		SetDeviceMode(false)
		SetDeviceToken("")
	})

	if got, src := APIKey(), APIKeySource(); got != "pz-s-dt-a-token" || src != KeySourceDevice {
		t.Fatalf("device mode key = %q from %q, want the device token from %q", got, src, KeySourceDevice)
	}

	// With no token yet, device mode reports no credential rather than
	// falling through to a switch key.
	SetDeviceToken("")
	if got, src := APIKey(), APIKeySource(); got != "" || src != KeySourceNone {
		t.Fatalf("device mode with no token = %q from %q, want empty", got, src)
	}
}

func TestRelayOverridesURLAndEveryCredentialSourceUntilCleared(t *testing.T) {
	t.Setenv(KeyEnvVar, "sk-from-env")
	t.Setenv(EnvVar, "https://env.example.test")
	SetAPIKey("sk-from-flag")
	SetConfigAPIKey("sk-from-config")
	SetBaseURL("https://flag.example.test")
	SetConfigBaseURL("https://config.example.test")
	SetDeviceMode(true)
	SetDeviceToken("pz-s-dt-from-device")
	t.Cleanup(func() {
		ClearRelay()
		SetAPIKey("")
		SetConfigAPIKey("")
		SetBaseURL("")
		SetConfigBaseURL("")
		SetDeviceMode(false)
		SetDeviceToken("")
	})

	SetRelay("http://127.0.0.1:43210/v1", "relay-placeholder")
	if got := BaseURL(); got != "http://127.0.0.1:43210/v1" {
		t.Fatalf("BaseURL() = %q, want the relay URL", got)
	}
	if got, src := APIKey(), APIKeySource(); got != "relay-placeholder" || src != KeySourceRelay {
		t.Fatalf("APIKey() = %q from %q, want the relay placeholder", got, src)
	}
	if got := UpstreamBaseURL(); got != "https://flag.example.test" {
		t.Fatalf("UpstreamBaseURL() = %q, want the direct flag URL", got)
	}

	ClearRelay()
	if got := BaseURL(); got != "https://flag.example.test" {
		t.Fatalf("BaseURL() after ClearRelay = %q, want the flag URL", got)
	}
	if got, src := APIKey(), APIKeySource(); got != "pz-s-dt-from-device" || src != KeySourceDevice {
		t.Fatalf("APIKey() after ClearRelay = %q from %q, want device precedence restored", got, src)
	}
}

func TestDeviceTokenLifetimeDefaultsToTenMinutesAndFollowsTheRefresh(t *testing.T) {
	SetDeviceTokenLifetime(0)
	if got := DeviceTokenLifetime(); got != DefaultDeviceTokenLifetime {
		t.Fatalf("default lifetime = %v, want 10m0s", got)
	}
	SetDeviceTokenLifetime(5 * time.Minute)
	t.Cleanup(func() { SetDeviceTokenLifetime(0) })
	if got := DeviceTokenLifetime(); got != 5*time.Minute {
		t.Fatalf("lifetime = %v, want 5m0s", got)
	}
}

func TestSameBaseURL(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"https://api.example.test", "https://api.example.test/", true},
		{"https://API.example.test", "https://api.example.test", true},
		{"https://api.example.test:443", "https://api.example.test", true},
		{"http://api.example.test:80", "http://api.example.test", true},
		{"https://api.example.test/v1", "https://api.example.test", false},
		{"http://api.example.test", "https://api.example.test", false},
		{"https://api.example.test", "https://api.example.test:8443", false},
		{"", "https://api.example.test", false},
		{"not a url", "not a url", false},
	}
	for _, tc := range cases {
		if got := SameBaseURL(tc.a, tc.b); got != tc.want {
			t.Errorf("SameBaseURL(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

// TestSealedProfileReadsOnlyItsOwnKey pins the seal: while a named profile
// runs, the flag, a pasted key and $PRIZMAL_SWITCH_KEY are not read, and the
// profile's stored key is the only credential.
func TestSealedProfileReadsOnlyItsOwnKey(t *testing.T) {
	SetSealed(false)
	SetDeviceMode(false)
	t.Cleanup(func() {
		SetSealed(false)
		SetConfigAPIKey("")
		SetAPIKey("")
	})
	t.Setenv(KeyEnvVar, "sk-from-the-shell")
	SetAPIKey("sk-from-the-flag")
	SetConfigAPIKeyFrom("sk-from-the-profile", KeySource(`profile "staging" in config.json`))
	SetSealed(true)

	if got := APIKey(); got != "sk-from-the-profile" {
		t.Fatalf("APIKey = %q, want the profile's key", got)
	}
	if got := string(APIKeySource()); got != `profile "staging" in config.json` {
		t.Fatalf("APIKeySource = %q", got)
	}

	SetConfigAPIKeyFrom("", KeySource(`profile "staging" in config.json`))
	if got := APIKey(); got != "" {
		t.Fatalf("APIKey = %q with no stored key, want nothing", got)
	}
	if got := string(APIKeySource()); got != string(KeySourceNone) {
		t.Fatalf("APIKeySource = %q, want none", got)
	}
}

// ExplicitAPIKey returns only the switch key the operator set for this process
// on --api-key or in $PRIZMAL_SWITCH_KEY. The config file's api_key, a key
// pasted at the sign-in picker and a named profile's key are stored
// credentials and never resolve here.
func TestExplicitAPIKeyLeavesOutStoredCredentials(t *testing.T) {
	cases := []struct {
		name              string
		flag, env, config string
		pasted            string
		sealed            bool
		wantKey           string
		wantSource        KeySource
	}{
		{name: "nothing set", wantSource: KeySourceNone},
		{name: "config only", config: "sk-config", wantSource: KeySourceNone},
		{name: "pasted only", pasted: "sk-pasted", wantSource: KeySourceNone},
		{name: "env only", env: "sk-env", wantKey: "sk-env", wantSource: KeySourceEnv},
		{name: "flag only", flag: "sk-flag", wantKey: "sk-flag", wantSource: KeySourceFlag},
		{name: "env outranks config", env: "sk-env", config: "sk-config", wantKey: "sk-env", wantSource: KeySourceEnv},
		{name: "flag outranks env and config", flag: "sk-flag", env: "sk-env", config: "sk-config", wantKey: "sk-flag", wantSource: KeySourceFlag},
		{name: "pasted outranks env", pasted: "sk-pasted", env: "sk-env", wantSource: KeySourceNone},
		{name: "sealed profile reads neither", flag: "sk-flag", env: "sk-env", config: "sk-profile", sealed: true, wantSource: KeySourceNone},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resetSources(t)
			t.Setenv(KeyEnvVar, tc.env)
			SetAPIKey(tc.flag)
			SetPastedAPIKey(tc.pasted)
			SetConfigAPIKey(tc.config)
			SetSealed(tc.sealed)
			t.Cleanup(func() { SetSealed(false) })
			got, src := ExplicitAPIKey()
			if got != tc.wantKey || src != tc.wantSource {
				t.Fatalf("ExplicitAPIKey() = %q from %q, want %q from %q", got, src, tc.wantKey, tc.wantSource)
			}
		})
	}
}
