package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PrizmalAi/prizmal-cli/internal/config"
	"github.com/PrizmalAi/prizmal-cli/internal/envconfig"
)

// plantConfig writes body to the config path in the temp home. A test that
// needs a member this build cannot build, such as an env-form api_key inside a
// profile, writes the file the way a newer build or a hand edit would.
func plantConfig(t *testing.T, body string) {
	t.Helper()
	p, err := config.Path()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

const profileFile = `{
  "version": 1,
  "base_url": "https://api.prizmal.ai",
  "api_key": "sk-invented-default",
  "default_model": "claude-tier-opus",
  "harnesses": {"claude": {"args": "--default-only"}},
  "active_profile": "staging",
  "profiles": {
    "staging": {
      "base_url": "https://api.staging.prizmal.ai",
      "device_login": true,
      "default_model": "claude-tier-sonnet",
      "harnesses": {"claude": {"args": "--staging-only"}}
    },
    "sandbox": {
      "base_url": "http://127.0.0.1:8080",
      "api_key": {"env": "SANDBOX_SWITCH_KEY"}
    }
  }
}`

func TestProfileListPrintsNameURLAndCredential(t *testing.T) {
	useTempHome(t)
	plantConfig(t, profileFile)

	out, err := captureStdout(t, func() error { return cmdProfileList(nil, nil) })
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("profile list printed %d lines, want 3:\n%s", len(lines), out)
	}
	// The default profile comes first and the named ones in name order; the
	// star and the name lead each line, and the padding between the columns is
	// not what this test is about.
	want := []struct{ prefix, url, credential string }{
		{"  default  ", "https://api.prizmal.ai", "switch key"},
		{"  sandbox  ", "http://127.0.0.1:8080", "switch key from $SANDBOX_SWITCH_KEY"},
		{"* staging  ", "https://api.staging.prizmal.ai", "device login"},
	}
	for i, w := range want {
		if !strings.HasPrefix(lines[i], w.prefix) ||
			!strings.Contains(lines[i], w.url) ||
			!strings.HasSuffix(lines[i], w.credential) {
			t.Errorf("line %d = %q\nwant prefix %q, URL %q and credential %q", i, lines[i], w.prefix, w.url, w.credential)
		}
	}
	if strings.Contains(out, "sk-invented") {
		t.Error("profile list printed key material")
	}
}

func TestProfileListWithoutAConfigFile(t *testing.T) {
	useTempHome(t)
	out, err := captureStdout(t, func() error { return cmdProfileList(nil, nil) })
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimRight(out, "\n") != "* default  -  no stored credential" {
		t.Fatalf("profile list = %q", out)
	}
}

func TestProfileUseWritesActiveProfile(t *testing.T) {
	useTempHome(t)
	plantConfig(t, profileFile)

	if _, err := captureStderr(t, func() error { return cmdProfileUse(nil, []string{"sandbox"}) }); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ActiveProfile != "sandbox" {
		t.Fatalf("active_profile = %q, want sandbox", cfg.ActiveProfile)
	}

	if _, err := captureStderr(t, func() error { return cmdProfileUse(nil, []string{config.DefaultProfileName}) }); err != nil {
		t.Fatal(err)
	}
	cfg, err = config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ActiveProfile != "" {
		t.Fatalf("active_profile = %q after use default, want the member gone", cfg.ActiveProfile)
	}
}

func TestProfileUseRefusesANameTheFileDoesNotHold(t *testing.T) {
	useTempHome(t)
	plantConfig(t, profileFile)
	if _, err := captureStderr(t, func() error { return cmdProfileUse(nil, []string{"stagng"}) }); err == nil {
		t.Fatal("profile use accepted a name the file does not hold")
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ActiveProfile != "staging" {
		t.Fatalf("a refused use changed active_profile to %q", cfg.ActiveProfile)
	}
}

func TestProfileUseWithoutAConfigFile(t *testing.T) {
	useTempHome(t)
	if _, err := captureStderr(t, func() error { return cmdProfileUse(nil, []string{"staging"}) }); err == nil {
		t.Fatal("profile use ran on a machine with no config file")
	}
}

// TestTheSelectedProfileDrivesTheLaunch pins that a named profile's model and
// harness arguments reach a launch, and that the default profile's do not.
func TestTheSelectedProfileDrivesTheLaunch(t *testing.T) {
	useTempHome(t)
	plantConfig(t, profileFile)
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}

	chosen, _, err := resolveLaunchModel(cfg, "staging", "", askNobody, true)
	if err != nil {
		t.Fatalf("resolveLaunchModel: %v", err)
	}
	if chosen != "claude-tier-sonnet" {
		t.Fatalf("staging launch model = %q, want the profile's default_model", chosen)
	}

	args, err := withConfiguredArgs(cfg.Settings("staging"), "claude", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(args) != 1 || args[0] != "--staging-only" {
		t.Fatalf("staging harness args = %v, want only the profile's", args)
	}
	args, err = withConfiguredArgs(cfg.Settings(config.DefaultProfileName), "claude", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(args) != 1 || args[0] != "--default-only" {
		t.Fatalf("default harness args = %v, want only the top-level ones", args)
	}
}

// TestAProfilesKeyIsAnnouncedAsItsProfile pins the announcement: a key the
// staging profile holds is not announced as the file's key, because the same
// file holds the default profile's key too and the source is what tells the
// operator which Switch the launch will reach.
func TestAProfilesKeyIsAnnouncedAsItsProfile(t *testing.T) {
	useTempHome(t)
	resetDeviceModeState(t)
	plantConfig(t, profileFile)
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	settings := cfg.Settings("staging")
	if settings.APIKey != nil {
		t.Fatalf("staging holds a key in this fixture: %+v", settings.APIKey)
	}

	if _, err := config.Update(func(c *config.Config, _ bool) error {
		return c.SetAPIKey("sandbox", config.NewPlainAPIKey("sk-invented-sandbox"))
	}); err != nil {
		t.Fatal(err)
	}
	cfg, err = config.Load()
	if err != nil {
		t.Fatal(err)
	}
	envconfig.SetConfigAPIKey("")
	t.Cleanup(func() { envconfig.SetConfigAPIKey("") })
	if err := installProfileAPIKey("sandbox", cfg.Settings("sandbox"), ""); err != nil {
		t.Fatalf("installProfileAPIKey: %v", err)
	}
	if got := string(envconfig.APIKeySource()); !strings.Contains(got, `profile "sandbox"`) {
		t.Fatalf("key source = %q, want it to name the sandbox profile", got)
	}
	if got := envconfig.APIKey(); got != "sk-invented-sandbox" {
		t.Fatalf("api key = %q, want the sandbox profile's", got)
	}
}

// TestProfileUseDefaultWithoutAConfigFile pins the no-op: a machine that signed
// in with a device key has no config file, and "use default" names the state
// that already holds, so it succeeds without writing one.
func TestProfileUseDefaultWithoutAConfigFile(t *testing.T) {
	home := useTempHome(t)
	if _, err := captureStderr(t, func() error { return cmdProfileUse(nil, []string{config.DefaultProfileName}) }); err != nil {
		t.Fatalf("profile use default on a machine with no file: %v", err)
	}
	if configFileExists(t, home) {
		t.Fatal("profile use default created a config file")
	}
}

// TestLoginNamesTheProfileKeyPath pins the line a login prints about the key it
// wrote: the directory is the one the key actually landed in, which is
// profiles/<name>/ for a named profile, not the default profile's path.
func TestLoginNamesTheProfileKeyPath(t *testing.T) {
	// Pin HOME at a temp directory and keep the fixtures outside it, so the ~
	// rewrite cannot depend on the machine the test runs on.
	useTempHome(t)
	named := filepath.Join(t.TempDir(), ".prizmal", "profiles", "staging")
	line := loginKeyLine(true, named)
	if !strings.Contains(line, filepath.Join(named, "device.key")) {
		t.Fatalf("login line = %q, want it to name %q", line, filepath.Join(named, "device.key"))
	}
	def := filepath.Join(t.TempDir(), ".prizmal")
	if got := loginKeyLine(true, def); !strings.Contains(got, filepath.Join(def, "device.key")) {
		t.Fatalf("default login line = %q", got)
	}
	if got := loginKeyLine(false, named); !strings.Contains(got, "Re-approving") {
		t.Fatalf("re-approval line = %q", got)
	}
}

// TestInstallProfileAPIKeyTreatsAnEmptyNameAsDefault pins the normalisation an
// empty name needs: the function's own flag check already reads it as the
// default profile, so the announcement must not name `profile ""`.
func TestInstallProfileAPIKeyTreatsAnEmptyNameAsDefault(t *testing.T) {
	useTempHome(t)
	resetDeviceModeState(t)
	plantConfig(t, profileFile)
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	envconfig.SetConfigAPIKey("")
	t.Cleanup(func() { envconfig.SetConfigAPIKey("") })
	if err := installProfileAPIKey("", cfg.Settings(""), ""); err != nil {
		t.Fatalf("installProfileAPIKey: %v", err)
	}
	if got := envconfig.APIKeySource(); got != envconfig.KeySourceConfig {
		t.Fatalf("key source = %q, want %q", got, envconfig.KeySourceConfig)
	}
	if got := envconfig.APIKey(); got != "sk-invented-default" {
		t.Fatalf("api key = %q, want the default profile's", got)
	}
}
