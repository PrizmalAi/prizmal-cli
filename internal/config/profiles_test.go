package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fileWithProfiles is a file that holds the default profile at the top level
// and three named ones.
func fileWithProfiles() *Config {
	return &Config{
		Version:      1,
		BaseURL:      "https://api.prizmal.ai",
		DefaultModel: "claude-tier-opus",
		// The default profile holds a harness so a named profile that inherited
		// it would show one; the inheritance assertion below depends on it.
		Harnesses:     map[string]HarnessConfig{"claude": {Args: "--top-level"}},
		ActiveProfile: "staging",
		Profiles: map[string]Profile{
			"staging": {
				BaseURL:      "https://api.staging.prizmal.ai",
				DeviceLogin:  true,
				DefaultModel: "claude-tier-sonnet",
			},
			"sandbox": {
				BaseURL: "http://127.0.0.1:8080",
				APIKey:  &APIKeyValue{Env: "SANDBOX_SWITCH_KEY", kind: apiKeyEnv},
			},
			"team-a": {
				BaseURL:   "https://api.example.test",
				Harnesses: map[string]HarnessConfig{"codex": {Args: "--sandbox workspace-write"}},
			},
		},
	}
}

func TestSelectProfilePrecedence(t *testing.T) {
	cfg := fileWithProfiles()
	cases := []struct {
		name     string
		flag     string
		env      string
		wantName string
	}{
		{"--profile wins over the variable and the file", "sandbox", "team-a", "sandbox"},
		{"the variable wins over active_profile", "", "team-a", "team-a"},
		{"active_profile is the fallback", "", "", "staging"},
		{"an empty variable counts as unset", "", "  ", "staging"},
		{"an explicit default is a name like any other", "default", "team-a", "default"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := SelectProfile(cfg, tc.flag, tc.env)
			if err != nil {
				t.Fatalf("SelectProfile: %v", err)
			}
			if got != tc.wantName {
				t.Fatalf("SelectProfile = %q, want %q", got, tc.wantName)
			}
		})
	}
}

func TestSelectProfileWithoutAFile(t *testing.T) {
	got, err := SelectProfile(nil, "", "")
	if err != nil || got != DefaultProfileName {
		t.Fatalf("SelectProfile(nil) = %q, %v; want %q", got, err, DefaultProfileName)
	}
	if _, err := SelectProfile(nil, "", "staging"); err == nil {
		t.Fatal("a profile named with no config file was accepted")
	}
}

// TestSelectProfileRefusesANameTheFileDoesNotHold covers both a typo and an
// active_profile a hand edit left behind: a name the file does not hold stops
// the command and names the ones it does.
func TestSelectProfileRefusesANameTheFileDoesNotHold(t *testing.T) {
	cases := []struct {
		name string
		cfg  *Config
		flag string
		env  string
	}{
		{"a typo in the flag", fileWithProfiles(), "stagng", ""},
		{"a typo in the variable", fileWithProfiles(), "", "stagng"},
		{"active_profile names a removed profile", &Config{ActiveProfile: "gone"}, "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := SelectProfile(tc.cfg, tc.flag, tc.env)
			if err == nil {
				t.Fatal("an unknown profile was accepted")
			}
			for _, want := range []string{"default", "staging", "sandbox", "team-a"} {
				if tc.cfg == nil || tc.cfg.Profiles[want].BaseURL != "" || want == DefaultProfileName {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("refusal does not name %q: %v", want, err)
					}
				}
			}
		})
	}
}

func TestSelectProfileRefusesAnInvalidName(t *testing.T) {
	cfg := fileWithProfiles()
	cfg.Profiles["../evil"] = Profile{BaseURL: "https://api.example.test"}
	for _, name := range []string{"../evil", "Upper", "with space", "under_score", "-lead", strings.Repeat("a", 33)} {
		if _, err := SelectProfile(cfg, name, ""); err == nil {
			t.Errorf("SelectProfile accepted the invalid name %q", name)
		}
	}
	if !ValidProfileName("team-a-2") {
		t.Error("ValidProfileName rejected team-a-2")
	}
	if ValidProfileName("") || ValidProfileName("Team") || ValidProfileName("a/b") {
		t.Error("ValidProfileName accepted a name it should refuse")
	}
}

func TestProfileSettings(t *testing.T) {
	cfg := fileWithProfiles()

	staging := cfg.Settings("staging")
	if staging.BaseURL != "https://api.staging.prizmal.ai" || staging.DefaultModel != "claude-tier-sonnet" || !staging.DeviceLogin {
		t.Fatalf("staging settings = %+v", staging)
	}
	if got := staging.Harnesses["claude"].Args; got != "" {
		t.Errorf("staging inherited the default profile's harness args: %q", got)
	}

	def := cfg.Settings(DefaultProfileName)
	if def.BaseURL != "https://api.prizmal.ai" || def.DefaultModel != "claude-tier-opus" {
		t.Fatalf("default settings = %+v, want the top-level members", def)
	}
	if def.Harnesses["claude"].Args != "--top-level" {
		t.Fatalf("default harness args = %q, want the fixture's", def.Harnesses["claude"].Args)
	}

	var nilCfg *Config
	if got := nilCfg.Settings(DefaultProfileName); got.BaseURL != "" || got.DefaultModel != "" || got.APIKey != nil {
		t.Fatalf("nil config settings = %+v, want zero", got)
	}
}

func TestProfilesRoundTrip(t *testing.T) {
	useTempHome(t)
	in := fileWithProfiles()
	in.CheckUpdates = nil
	writeConfig(t, in)

	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got.ActiveProfile != "staging" {
		t.Errorf("active_profile = %q, want staging", got.ActiveProfile)
	}
	if len(got.Profiles) != 3 {
		t.Fatalf("profiles = %+v, want three", got.Profiles)
	}
	if p := got.Profiles["staging"]; p.BaseURL != "https://api.staging.prizmal.ai" || !p.DeviceLogin || p.DefaultModel != "claude-tier-sonnet" {
		t.Errorf("staging = %+v", p)
	}
	if p := got.Profiles["sandbox"]; p.APIKey == nil || p.APIKey.Env != "SANDBOX_SWITCH_KEY" || p.APIKey.kind != apiKeyEnv {
		t.Errorf("sandbox api_key = %+v", p.APIKey)
	}
	if p := got.Profiles["team-a"]; p.Harnesses["codex"].Args != "--sandbox workspace-write" {
		t.Errorf("team-a harnesses = %+v", p.Harnesses)
	}
}

// TestProfileKeepsUnknownMembers is the top-level rule one level down: a
// profile written by a newer build, or edited by hand, keeps the members this
// build does not model when a command writes another member.
func TestProfileKeepsUnknownMembers(t *testing.T) {
	useTempHome(t)
	p, err := Path()
	if err != nil {
		t.Fatal(err)
	}
	writeRaw(t, p, `{
  "version": 1,
  "base_url": "https://api.prizmal.ai",
  "profiles": {
    "staging": {
      "base_url": "https://api.staging.prizmal.ai",
      "device_login": true,
      "future_option": {"keep": true}
    }
  }
}`)

	if _, err := Update(func(c *Config, _ bool) error {
		return c.SetDefaultModel("staging", "claude-tier-sonnet")
	}); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var raw struct {
		Profiles map[string]map[string]json.RawMessage `json:"profiles"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("saved file is not JSON: %v\n%s", err, data)
	}
	if _, ok := raw.Profiles["staging"]["future_option"]; !ok {
		t.Fatalf("a profile write dropped a member this build does not model: %s", data)
	}
	var model string
	if err := json.Unmarshal(raw.Profiles["staging"]["default_model"], &model); err != nil || model != "claude-tier-sonnet" {
		t.Fatalf("default_model = %s, want claude-tier-sonnet", raw.Profiles["staging"]["default_model"])
	}
}

// TestAFileWithoutProfilesWritesNoneBack is the old-file half of the
// compatibility contract: a machine that adds no profile never grows a
// `profiles` or `active_profile` member.
func TestAFileWithoutProfilesWritesNoneBack(t *testing.T) {
	useTempHome(t)
	if _, err := Update(func(c *Config, _ bool) error {
		c.BaseURL = "https://api.prizmal.ai"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	p, _ := Path()
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, member := range []string{"profiles", "active_profile"} {
		if strings.Contains(string(data), member) {
			t.Errorf("an update added %q to a file that had no profiles: %s", member, data)
		}
	}
}

func TestSetActiveProfile(t *testing.T) {
	cfg := fileWithProfiles()
	if err := cfg.SetActiveProfile("sandbox"); err != nil {
		t.Fatal(err)
	}
	if cfg.ActiveProfile != "sandbox" {
		t.Fatalf("active_profile = %q, want sandbox", cfg.ActiveProfile)
	}
	if err := cfg.SetActiveProfile(DefaultProfileName); err != nil {
		t.Fatal(err)
	}
	if cfg.ActiveProfile != "" {
		t.Fatalf("active_profile = %q after use default, want it cleared", cfg.ActiveProfile)
	}
	if err := cfg.SetActiveProfile("nope"); err == nil {
		t.Fatal("SetActiveProfile accepted a missing profile")
	}
	if err := cfg.SetActiveProfile("../evil"); err == nil {
		t.Fatal("SetActiveProfile accepted an invalid name")
	}
}

func TestSetDefaultModelNamesTheProfile(t *testing.T) {
	cfg := fileWithProfiles()
	if err := cfg.SetDefaultModel("staging", "claude-tier-haiku"); err != nil {
		t.Fatal(err)
	}
	if got := cfg.Profiles["staging"].DefaultModel; got != "claude-tier-haiku" {
		t.Fatalf("staging default_model = %q", got)
	}
	if got := cfg.DefaultModel; got != "claude-tier-opus" {
		t.Fatalf("the default profile's model changed: %q", got)
	}
	if err := cfg.SetDefaultModel("nope", "x"); err == nil {
		t.Fatal("SetDefaultModel accepted a missing profile")
	}
}

// TestSetAPIKeyRefusesASecondCredentialKind keeps the one-kind rule while the
// profile schema lands: a device-login profile cannot also hold a key.
func TestSetAPIKeyRefusesASecondCredentialKind(t *testing.T) {
	cfg := fileWithProfiles()
	err := cfg.SetAPIKey("staging", NewPlainAPIKey("sk-invented"))
	if err == nil {
		t.Fatal("SetAPIKey gave a device-login profile a second credential kind")
	}
	if got := cfg.Profiles["staging"].APIKey; got != nil {
		t.Fatalf("staging api_key = %+v, want it unchanged", got)
	}
	if err := cfg.SetAPIKey("sandbox", NewPlainAPIKey("sk-invented")); err != nil {
		t.Fatal(err)
	}
	if got := cfg.Profiles["sandbox"].APIKey; got == nil || got.Plain != "sk-invented" {
		t.Fatalf("sandbox api_key = %+v", got)
	}
}

func TestListProfilesPutsDefaultFirst(t *testing.T) {
	cfg := fileWithProfiles()
	got := cfg.ListProfiles()
	names := make([]string, len(got))
	for i, p := range got {
		names[i] = p.Name
	}
	want := []string{"default", "sandbox", "staging", "team-a"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("profile order = %v, want %v", names, want)
	}
	if got[0].Active {
		t.Error("default is marked active, though active_profile is staging")
	}
	if !got[2].Active {
		t.Error("staging is not marked active")
	}
	if got[2].DeviceLogin != true || got[2].BaseURL != "https://api.staging.prizmal.ai" {
		t.Errorf("staging summary = %+v", got[2])
	}
}

// TestActiveProfileSurvivesAHandWrittenFile pins that a file can select a
// profile without any command having run: the member is read as written.
func TestActiveProfileSurvivesAHandWrittenFile(t *testing.T) {
	useTempHome(t)
	p, _ := Path()
	writeRaw(t, p, `{"version":1,"active_profile":"staging","profiles":{"staging":{"base_url":"https://api.staging.prizmal.ai","device_login":true}}}`)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	name, err := SelectProfile(cfg, "", "")
	if err != nil || name != "staging" {
		t.Fatalf("SelectProfile = %q, %v; want staging", name, err)
	}
}

func TestProfileDirectoryName(t *testing.T) {
	if got, err := ProfileDeviceDir(DefaultProfileName); err != nil || got != "" {
		t.Fatalf("the default profile's device directory = %q, %v; want the config directory itself", got, err)
	}
	if got, err := ProfileDeviceDir("staging"); err != nil || got != filepath.Join("profiles", "staging") {
		t.Fatalf("staging device directory = %q, %v", got, err)
	}
	if _, err := ProfileDeviceDir("../evil"); err == nil {
		t.Fatal("ProfileDeviceDir accepted a name that leaves the config directory")
	}
}

// TestAReservedDefaultEntryIsListedOnceAndIgnored pins the reserved name: the
// top level is the default profile, so an entry under "default" is shadowed.
// The listing shows one default row and the loader says once that the entry is
// ignored, rather than printing the same name twice.
func TestAReservedDefaultEntryIsListedOnceAndIgnored(t *testing.T) {
	useTempHome(t)
	p, err := Path()
	if err != nil {
		t.Fatal(err)
	}
	writeRaw(t, p, `{"version":1,"base_url":"https://api.prizmal.ai","profiles":{"default":{"base_url":"https://api.example.test"}}}`)

	var cfg *Config
	var loadErr error
	out := captureStderr(t, func() { cfg, loadErr = Load() })
	if loadErr != nil {
		t.Fatal(loadErr)
	}

	if names := cfg.ProfileNames(); len(names) != 1 || names[0] != DefaultProfileName {
		t.Fatalf("ProfileNames = %v, want one %q", names, DefaultProfileName)
	}
	list := cfg.ListProfiles()
	if len(list) != 1 || list[0].BaseURL != "https://api.prizmal.ai" {
		t.Fatalf("ListProfiles = %+v, want one row from the top level", list)
	}
	if got := cfg.Settings(DefaultProfileName).BaseURL; got != "https://api.prizmal.ai" {
		t.Fatalf("Settings(default) = %q, want the top-level base_url", got)
	}
	if !strings.Contains(out, "reserved") || !strings.Contains(out, DefaultProfileName) {
		t.Fatalf("the loader did not say the reserved entry is ignored: %q", out)
	}
}

// TestNoSuchProfileListsTheReservedNameOnce pins the refusal's list: it reads
// the same names the listing does, so a file holding a reserved default entry
// does not make the message say "default, default".
func TestNoSuchProfileListsTheReservedNameOnce(t *testing.T) {
	useTempHome(t)
	p, err := Path()
	if err != nil {
		t.Fatal(err)
	}
	writeRaw(t, p, `{"version":1,"profiles":{"default":{"base_url":"https://api.example.test"},"staging":{"base_url":"https://api.staging.prizmal.ai","device_login":true}}}`)

	var cfg *Config
	captureStderr(t, func() { cfg, err = Load() })
	if err != nil {
		t.Fatal(err)
	}
	_, err = SelectProfile(cfg, "nope", "")
	if err == nil {
		t.Fatal("SelectProfile accepted a name the file does not hold")
	}
	if strings.Count(err.Error(), "default") != 1 {
		t.Fatalf("refusal lists the reserved name more than once: %v", err)
	}
	for _, want := range []string{"default", "staging"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal does not name %q: %v", want, err)
		}
	}
}

// TestTheReservedWarningSurvivesAnUnknownKeyNamedLikeIt pins the warning ids:
// the reserved-profile warning must not share an id with an unknown member
// that happens to be called reserved-profile, or one of the two is lost.
func TestTheReservedWarningSurvivesAnUnknownKeyNamedLikeIt(t *testing.T) {
	useTempHome(t)
	p, err := Path()
	if err != nil {
		t.Fatal(err)
	}
	writeRaw(t, p, `{"version":1,"profiles":{"default":{"base_url":"https://api.example.test"}},"reserved-profile":true}`)

	out := captureStderr(t, func() {
		if _, err := Load(); err != nil {
			t.Fatal(err)
		}
	})
	for _, want := range []string{"reserved-profile", "reserved for the top level"} {
		if !strings.Contains(out, want) {
			t.Errorf("a warning is missing (%q): %q", want, out)
		}
	}
}

func TestCreateDeviceProfile(t *testing.T) {
	cfg := &Config{}
	if err := cfg.CreateDeviceProfile("staging", "https://api.staging.prizmal.ai"); err != nil {
		t.Fatal(err)
	}
	p, ok := cfg.Profiles["staging"]
	if !ok || !p.DeviceLogin || p.BaseURL != "https://api.staging.prizmal.ai" {
		t.Fatalf("created profile = %+v", p)
	}
	if err := cfg.CreateDeviceProfile("staging", "https://api.staging.prizmal.ai"); err == nil {
		t.Fatal("CreateDeviceProfile replaced an existing profile")
	}
	if err := cfg.CreateDeviceProfile("Sandbox", "https://api.example.test"); err == nil {
		t.Fatal("CreateDeviceProfile accepted an invalid name")
	}
	if err := cfg.CreateDeviceProfile("sandbox", ""); err == nil {
		t.Fatal("CreateDeviceProfile accepted a profile with no Switch")
	}
	if err := cfg.CreateDeviceProfile(DefaultProfileName, "https://api.example.test"); err == nil {
		t.Fatal("CreateDeviceProfile accepted the default profile")
	}
}

func TestRemoveProfile(t *testing.T) {
	cfg := fileWithProfiles()
	if err := cfg.RemoveProfile("sandbox"); err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.Profiles["sandbox"]; ok {
		t.Fatal("RemoveProfile kept the profile")
	}
	if err := cfg.RemoveProfile("sandbox"); err == nil {
		t.Fatal("RemoveProfile removed a profile that was already gone")
	}
	if err := cfg.RemoveProfile(DefaultProfileName); err == nil {
		t.Fatal("RemoveProfile removed the default profile")
	}
}

// TestSettingsAnEmptyNameIsTheDefaultProfile pins the rule a process that has
// not selected a profile relies on: no selection means the default profile, the
// same one SelectProfile answers.
func TestSettingsAnEmptyNameIsTheDefaultProfile(t *testing.T) {
	cfg := fileWithProfiles()
	got, want := cfg.Settings(""), cfg.Settings(DefaultProfileName)
	if got.BaseURL != want.BaseURL || got.DefaultModel != want.DefaultModel || got.APIKey != want.APIKey {
		t.Fatalf("Settings(\"\") = %+v, want the default profile %+v", got, want)
	}
}
