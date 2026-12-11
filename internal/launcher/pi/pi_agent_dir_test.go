package pi

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/PrizmalAi/prizmal-cli/internal/envconfig"
	"github.com/PrizmalAi/prizmal-cli/internal/internaltest"
	launch "github.com/PrizmalAi/prizmal-cli/internal/launcher"
	"github.com/PrizmalAi/prizmal-cli/internal/launcher/launchtest"
)

// piSeedUserAgentDir writes the files a user's own pi keeps and returns their
// paths. The settings differ from anything a launch would write, so a launch
// that changed them shows it.
func piSeedUserAgentDir(t *testing.T, home string) (modelsPath, settingsPath string) {
	t.Helper()
	agentDir := filepath.Join(home, ".pi", "agent")
	for _, dir := range []string{"extensions", "skills"} {
		if err := os.MkdirAll(filepath.Join(agentDir, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	modelsPath = filepath.Join(agentDir, "models.json")
	settingsPath = filepath.Join(agentDir, "settings.json")
	internaltest.SandboxedSeed(t, home, filepath.Join(".pi", "agent", "models.json"),
		`{"providers":{"openrouter":{"baseUrl":"https://openrouter.example.invalid/v1",`+
			`"api":"openai-completions","apiKey":"$OPENROUTER_KEY","models":[{"id":"zeta"}]}}}`)
	internaltest.SandboxedSeed(t, home, filepath.Join(".pi", "agent", "settings.json"),
		`{"theme":"dark","defaultProvider":"openrouter","defaultModel":"zeta"}`)
	internaltest.SandboxedSeed(t, home, filepath.Join(".pi", "agent", "auth.json"), `{"openrouter":{"type":"api_key","key":"their-own-fake-key"}}`)
	if err := os.WriteFile(filepath.Join(agentDir, "extensions", "probe.ts"), []byte("export default function () {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return modelsPath, settingsPath
}

// TestPiLaunchAgentDirLinksWhatTheUserKeeps pins the overlay: the launch's
// agent directory exposes the user's own entries — their extensions, skills,
// their sessions — through the paths Pi already reads, so a launch changes none
// of them.
func TestPiLaunchAgentDirLinksWhatTheUserKeeps(t *testing.T) {
	launchtest.WithDeviceMode(t)
	home := internaltest.SandboxedHome(t)
	piSeedUserAgentDir(t, home)

	l, err := piLaunchFor("probe-model", []launch.LaunchModel{{Name: "probe-model"}})
	if err != nil {
		t.Fatalf("piLaunchFor: %v", err)
	}
	t.Cleanup(l.clean)

	userAgentDir := filepath.Join(home, ".pi", "agent")
	for _, name := range []string{"extensions", "skills", "auth.json"} {
		link := filepath.Join(l.agentDir, name)
		target, err := os.Readlink(link)
		if err != nil {
			t.Fatalf("%s is not a link: %v", name, err)
		}
		if want := filepath.Join(userAgentDir, name); target != want {
			t.Errorf("%s links to %q, want %q", name, target, want)
		}
	}
	for _, name := range []string{"trust.json", "models-store.json"} {
		if _, err := os.Lstat(filepath.Join(l.agentDir, name)); err != nil {
			t.Errorf("%s missing from the launch's agent directory: %v", name, err)
		}
	}
}

// TestPiLaunchAgentDirCopiesModelsWithoutThePrizmalProvider pins the copy of
// models.json: every provider the user configured stays, with its fields, and
// the prizmal entry goes, because the launch registers that provider itself and
// Pi validates the file's rows while it does.
func TestPiLaunchAgentDirCopiesModelsWithoutThePrizmalProvider(t *testing.T) {
	launchtest.WithDeviceMode(t)
	home := internaltest.SandboxedHome(t)
	modelsPath, _ := piSeedUserAgentDir(t, home)
	seed := `{"providers":{"prizmal":{"models":[{"id":"handwritten","input":["text"]}]},` +
		`"openrouter":{"baseUrl":"https://openrouter.example.invalid/v1","api":"openai-completions",` +
		`"apiKey":"$OPENROUTER_KEY","models":[{"id":"zeta"}]}}}`
	internaltest.SandboxedSeed(t, home, filepath.Join(".pi", "agent", "models.json"), seed)

	l, err := piLaunchFor("probe-model", nil)
	if err != nil {
		t.Fatalf("piLaunchFor: %v", err)
	}
	t.Cleanup(l.clean)

	link := filepath.Join(l.agentDir, piModelsName)
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("models.json is not a plain file: info = %v, err = %v", info, err)
	}
	config := parseJSON(t, readFile(t, link))
	providers, _ := config["providers"].(map[string]any)
	if _, ok := providers[piProviderID]; ok {
		t.Error("the launch's models.json still holds the prizmal provider")
	}
	openrouter, _ := providers["openrouter"].(map[string]any)
	if got, _ := openrouter["baseUrl"].(string); got != "https://openrouter.example.invalid/v1" {
		t.Errorf("openrouter baseUrl = %q, want it kept", got)
	}
	if after, err := os.ReadFile(modelsPath); err != nil || string(after) != seed {
		t.Fatalf("the user's models.json changed: %s (%v)", after, err)
	}
}

// TestPiLaunchAgentDirCopiesSettings pins the file Pi rewrites: a /model switch
// rewrites settings.json, so the launch's copy is a copy and the user's file
// does not move when Pi writes.
func TestPiLaunchAgentDirCopiesSettings(t *testing.T) {
	launchtest.WithDeviceMode(t)
	home := internaltest.SandboxedHome(t)
	_, settingsPath := piSeedUserAgentDir(t, home)
	before, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}

	l, err := piLaunchFor("probe-model", []launch.LaunchModel{{Name: "probe-model"}})
	if err != nil {
		t.Fatalf("piLaunchFor: %v", err)
	}
	t.Cleanup(l.clean)

	link := filepath.Join(l.agentDir, piSettingsName)
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("settings.json is not a plain file: info = %v, err = %v", info, err)
	}
	copied := parseJSON(t, readFile(t, link))
	if got, _ := copied["theme"].(string); got != "dark" {
		t.Fatalf("the launch's settings lost the user's own keys: %v", copied)
	}
	if got, _ := copied["defaultProvider"].(string); got != piProviderID {
		t.Errorf("defaultProvider = %q, want the launch's provider", got)
	}
	if got, _ := copied["defaultModel"].(string); got != "probe-model" {
		t.Errorf("defaultModel = %q, want the launched model", got)
	}

	// What Pi does on a /model switch: rewrite the file.
	if err := os.WriteFile(link, []byte(`{"theme":"dark","defaultProvider":"prizmal","defaultModel":"switched"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatalf("a write Pi made reached the user's settings.json:\ngot:  %s\nwant: %s", after, before)
	}
}

// TestPiLaunchLeavesTheUserAgentDirByteIdentical pins the launch's central
// promise at the package level: building everything a launch hands Pi reads the
// user's models.json and settings.json without writing a byte to either.
func TestPiLaunchLeavesTheUserAgentDirByteIdentical(t *testing.T) {
	for _, device := range []bool{true, false} {
		name := "switch key"
		if device {
			name = "device"
		}
		t.Run(name, func(t *testing.T) {
			if device {
				launchtest.WithDeviceMode(t)
			} else {
				envconfig.SetDeviceMode(false)
			}
			home := internaltest.SandboxedHome(t)
			modelsPath, settingsPath := piSeedUserAgentDir(t, home)
			internaltest.WithAPIKey(t, internaltest.FakeKeyAtRest)
			before := map[string][]byte{}
			for _, path := range []string{modelsPath, settingsPath} {
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				before[path] = data
			}

			l, err := piLaunchFor("probe-model", launch.LaunchModels("probe-model", piCatalog, true))
			if err != nil {
				t.Fatalf("piLaunchFor: %v", err)
			}
			t.Cleanup(l.clean)

			for _, path := range []string{modelsPath, settingsPath} {
				after, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if string(after) != string(before[path]) {
					t.Fatalf("%s changed\nbefore: %s\nafter:  %s", path, before[path], after)
				}
			}
		})
	}
}

// TestPiLaunchCarriesTheUsersModelRows pins that the extension's provider keeps
// the operator's own entries under the prizmal provider in Pi's picker, beside
// the catalog: Pi replaces a provider's model list with the extension's, and a
// launch that dropped them would hide models the user configured.
func TestPiLaunchCarriesTheUsersModelRows(t *testing.T) {
	home := internaltest.SandboxedHome(t)
	internaltest.SandboxedSeed(t, home, filepath.Join(".pi", "agent", "models.json"), `{"providers":{"prizmal":{`+
		`"baseUrl":"https://switch.example.invalid/v1","api":"openai-completions","apiKey":"$PRIZMAL_SWITCH_KEY",`+
		`"models":[`+
		`{"id":"operator-model","input":["text","image"],"contextWindow":65536,"reasoning":true},`+
		`{"id":"frontier","_launch":true},`+
		`{"note":"an entry pi does not know"}]}}}`)

	rows := piUserProviderModels(piUserAgentDir())
	if len(rows) != 1 {
		t.Fatalf("user rows = %v, want the operator's one entry", rows)
	}

	data, err := piDeviceConfigJSON("frontier", []launch.LaunchModel{{Name: "frontier"}, {Name: "flash"}}, true, rows)
	if err != nil {
		t.Fatal(err)
	}
	var config piDeviceConfig
	if err := json.Unmarshal(data, &config); err != nil {
		t.Fatalf("unmarshal the provider config: %v", err)
	}
	var ids []string
	for _, row := range config.Models {
		ids = append(ids, row.ID)
	}
	if want := []string{"operator-model", "frontier", "flash"}; !slices.Equal(ids, want) {
		t.Fatalf("rows = %v, want %v", ids, want)
	}
	operator := config.Models[0]
	if operator.ContextWindow != 65536 || !operator.Vision || !operator.Reasoning {
		t.Errorf("operator row lost its fields: %+v", operator)
	}
}

// TestPiStaleEntryWarning pins the repair path for an entry an older build
// wrote: a launch says the entry breaks a bare pi and names the command that
// removes it, and a clean entry or no file says nothing.
func TestPiStaleEntryWarning(t *testing.T) {
	for _, tc := range []struct {
		name     string
		models   string
		wantsTip bool
	}{
		{
			name: "an entry an older build wrote",
			models: `{"providers":{"prizmal":{"baseUrl":"https://switch.example/v1","api":"openai-completions",` +
				`"apiKey":"$PRIZMAL_SWITCH_KEY","headers":{"x-prizmal-client-version":"$PRIZMAL_CLIENT_VERSION"},` +
				`"models":[{"id":"frontier","_launch":true}]}}}`,
			wantsTip: true,
		},
		{
			name: "a persisted entry",
			models: `{"providers":{"prizmal":{"baseUrl":"https://switch.example/v1","api":"openai-completions",` +
				`"apiKey":"$PRIZMAL_SWITCH_KEY","models":[{"id":"frontier","_launch":true}]}}}`,
		},
		{name: "no file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := internaltest.SandboxedHome(t)
			if tc.models != "" {
				internaltest.SandboxedSeed(t, home, filepath.Join(".pi", "agent", "models.json"), tc.models)
			}
			var out stringsBuilder
			warnPiStaleLaunchEntry(&out)
			got := out.String()
			if tc.wantsTip {
				if !strings.Contains(got, "prizmal --restore pi") {
					t.Fatalf("warning = %q, want the restore command", got)
				}
				return
			}
			if got != "" {
				t.Fatalf("warning = %q, want none", got)
			}
		})
	}
}

// stringsBuilder is the writer the warning tests capture into.
type stringsBuilder struct{ b []byte }

func (s *stringsBuilder) Write(p []byte) (int, error) {
	s.b = append(s.b, p...)
	return len(p), nil
}

func (s *stringsBuilder) String() string { return string(s.b) }

// TestPiPersistAndRestoreHonourTheAgentDirVariable pins one agent directory for
// everything prizmal reads or writes. A user who runs pi with
// PI_CODING_AGENT_DIR set keeps their config there, so --persist writes there,
// --restore removes it there, and the stale-entry warning reads the same file.
func TestPiPersistAndRestoreHonourTheAgentDirVariable(t *testing.T) {
	home := internaltest.SandboxedHome(t)
	internaltest.WithAPIKey(t, internaltest.FakeKeyAtRest)
	agentDir := filepath.Join(home, "custom-agent")
	t.Setenv(piAgentDirEnv, agentDir)

	p := &Pi{}
	if err := p.Edit([]launch.LaunchModel{{Name: "probe-model"}}); err != nil {
		t.Fatalf("Pi.Edit: %v", err)
	}
	if _, err := os.Stat(filepath.Join(agentDir, piModelsName)); err != nil {
		t.Fatalf("--persist wrote outside %s: %v", agentDir, err)
	}
	if _, err := os.Stat(filepath.Join(home, ".pi", "agent", piModelsName)); !os.IsNotExist(err) {
		t.Fatalf("--persist wrote the default agent directory: err = %v", err)
	}
	if paths := p.Paths(); len(paths) != 2 ||
		paths[0] != filepath.Join(agentDir, piModelsName) || paths[1] != filepath.Join(agentDir, piSettingsName) {
		t.Fatalf("Paths() = %v, want both files in the custom agent directory", paths)
	}

	outcome, err := p.Restore()
	if err != nil {
		t.Fatalf("Pi.Restore: %v", err)
	}
	if !outcome.Removed {
		t.Error("outcome.Removed = false, want true: the persisted provider was in the custom directory")
	}
	providers, _ := internaltest.SandboxedJSON(t, home, filepath.Join("custom-agent", piModelsName))["providers"].(map[string]any)
	if _, ok := providers[piProviderID]; ok {
		t.Error("restore left the prizmal provider in the custom agent directory")
	}
}

// TestPiLaunchSurvivesASettingsFileHoldingNull pins the guard on a settings
// file whose whole content is the JSON literal null. Unmarshalling it into a map
// succeeds and leaves the map nil, so a launch that wrote the default into that
// map would panic instead of starting.
func TestPiLaunchSurvivesASettingsFileHoldingNull(t *testing.T) {
	home := internaltest.SandboxedHome(t)
	agentDir := filepath.Join(home, ".pi", "agent")
	if err := os.MkdirAll(agentDir, 0o700); err != nil {
		t.Fatal(err)
	}
	settingsPath := filepath.Join(agentDir, "settings.json")
	if err := os.WriteFile(settingsPath, []byte("null"), 0o600); err != nil {
		t.Fatal(err)
	}

	l, err := piLaunchFor("probe-model", nil)
	if err != nil {
		t.Fatalf("a launch over a null settings.json: %v", err)
	}
	t.Cleanup(l.clean)

	data, err := os.ReadFile(filepath.Join(l.agentDir, piSettingsName))
	if err != nil {
		t.Fatalf("read the launch's settings: %v", err)
	}
	var settings map[string]any
	if err := json.Unmarshal(data, &settings); err != nil {
		t.Fatalf("the launch's settings are not JSON: %v\n%s", err, data)
	}
	if got := settings["defaultProvider"]; got != piProviderID {
		t.Fatalf("defaultProvider = %v, want %q in\n%s", got, piProviderID, data)
	}
	if got, err := os.ReadFile(settingsPath); err != nil || string(got) != "null" {
		t.Fatalf("the user's settings.json changed: %q, err = %v", got, err)
	}
}

// TestPiLaunchWithNoHomeReadsNoRelativePath pins the guard on a process with no
// resolvable home directory. The user's agent directory resolves to "", and a
// file name joined onto "" is a relative path, so a launch that read it would
// take a models.json from the working directory as the operator's.
func TestPiLaunchWithNoHomeReadsNoRelativePath(t *testing.T) {
	work := t.TempDir()
	t.Chdir(work)
	// A models.json in the working directory, with a model no launch would
	// otherwise carry.
	if err := os.WriteFile(filepath.Join(work, piModelsName), []byte(`{"providers":{"prizmal":{"models":[{"id":"working-directory-model"}]}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := piUserProviderModels(""); len(got) != 0 {
		t.Fatalf("a launch with no home carried %v from the working directory", got)
	}

	// The stale-entry warning reads the same file, and must stay quiet rather
	// than report an entry it found in the working directory.
	var out stringsBuilder
	warnPiStaleLaunchEntryAt(&out, "")
	if out.String() != "" {
		t.Fatalf("the stale-entry warning spoke about a file in the working directory: %q", out.String())
	}
}

// TestPiLaunchScopesThePickerToThePrizmalModels pins the launch's scope: Pi's
// scoped /model tab and Ctrl+P show exactly what enabledModels matches, so the
// launch's copy names the prizmal provider alone, whatever scope the user keeps
// for their own sessions, and the user's file keeps its bytes.
func TestPiLaunchScopesThePickerToThePrizmalModels(t *testing.T) {
	for name, scope := range map[string]string{
		"another provider":     `["openrouter/zeta","anthropic/*"]`,
		"prizmal among others": `["prizmal/flash","openrouter/zeta"]`,
		"empty":                `[]`,
		"absent":               ``,
	} {
		t.Run(name, func(t *testing.T) {
			launchtest.WithDeviceMode(t)
			home := internaltest.SandboxedHome(t)
			seed := `{"theme":"dark","defaultProvider":"openrouter","defaultModel":"zeta"}`
			if scope != "" {
				seed = `{"theme":"dark","defaultProvider":"openrouter","defaultModel":"zeta","enabledModels":` + scope + `}`
			}
			settingsPath := filepath.Join(home, ".pi", "agent", piSettingsName)
			internaltest.SandboxedSeed(t, home, filepath.Join(".pi", "agent", piSettingsName), seed)

			l, err := piLaunchFor("probe-model", []launch.LaunchModel{{Name: "probe-model"}})
			if err != nil {
				t.Fatalf("piLaunchFor: %v", err)
			}
			t.Cleanup(l.clean)

			copied := parseJSON(t, readFile(t, filepath.Join(l.agentDir, piSettingsName)))
			got, _ := json.Marshal(copied["enabledModels"])
			if want := `["prizmal/*"]`; string(got) != want {
				t.Errorf("the launch's enabledModels = %s, want %s", got, want)
			}
			if after, err := os.ReadFile(settingsPath); err != nil || string(after) != seed {
				t.Fatalf("the user's settings.json changed: %s (%v)", after, err)
			}
		})
	}
}

// TestPiLaunchGivesPiTheUsersSessionsDir pins where a launch's transcripts go:
// the directory a bare pi writes for the same working directory, named by the
// variable Pi reads it from. A path inside the launch directory is gone when
// the launch ends, and a resume handed such a path starts an empty session
// instead of finding the one it names.
func TestPiLaunchGivesPiTheUsersSessionsDir(t *testing.T) {
	launchtest.WithDeviceMode(t)
	home := internaltest.SandboxedHome(t)
	piSeedUserAgentDir(t, home)

	l, err := piLaunchFor("probe-model", []launch.LaunchModel{{Name: "probe-model"}})
	if err != nil {
		t.Fatalf("piLaunchFor: %v", err)
	}
	t.Cleanup(l.clean)

	cwd, err := piSessionCwd()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(home, ".pi", "agent", "sessions", piSessionDirName(cwd))
	if l.sessionDir != want {
		t.Fatalf("session dir = %q, want %q", l.sessionDir, want)
	}
	if strings.HasPrefix(l.sessionDir, l.dir) {
		t.Errorf("the session dir %q lives inside the launch directory %q", l.sessionDir, l.dir)
	}
	if _, err := os.Lstat(filepath.Join(l.agentDir, "sessions")); !os.IsNotExist(err) {
		t.Errorf("the launch's agent directory holds a sessions entry (%v); Pi must read the user's", err)
	}
	found := false
	for _, kv := range (&Pi{}).envVars(l) {
		if kv == piSessionsDirEnv+"="+want {
			found = true
		}
	}
	if !found {
		t.Errorf("the child environment carries no %s=%s", piSessionsDirEnv, want)
	}
}

// TestPiLaunchKeepsTheOperatorsSessionDirChoice pins the precedence Pi applies
// itself: --session-dir, then the variable, then the setting. A launch that
// overrode any of the three would move the operator's sessions against their
// choice.
func TestPiLaunchKeepsTheOperatorsSessionDirChoice(t *testing.T) {
	launchtest.WithDeviceMode(t)
	home := internaltest.SandboxedHome(t)
	piSeedUserAgentDir(t, home)
	chosen := filepath.Join(home, "chosen-sessions")

	t.Run("the variable", func(t *testing.T) {
		t.Setenv(piSessionsDirEnv, chosen)
		l, err := piLaunchFor("probe-model", nil)
		if err != nil {
			t.Fatalf("piLaunchFor: %v", err)
		}
		t.Cleanup(l.clean)

		if l.sessionDir != "" {
			t.Fatalf("session dir = %q, want none: the operator set %s", l.sessionDir, piSessionsDirEnv)
		}
		for _, kv := range (&Pi{}).envVars(l) {
			if strings.HasPrefix(kv, piSessionsDirEnv+"=") {
				t.Errorf("the child environment overrides the operator's %s with %s", piSessionsDirEnv, kv)
			}
		}
	})

	t.Run("the flag", func(t *testing.T) {
		l, err := piLaunchFor("probe-model", nil, "--session-dir", chosen)
		if err != nil {
			t.Fatalf("piLaunchFor: %v", err)
		}
		t.Cleanup(l.clean)

		if l.sessionDir != "" {
			t.Fatalf("session dir = %q, want none: the operator passed --session-dir", l.sessionDir)
		}
	})

	t.Run("a value pi would not use", func(t *testing.T) {
		t.Setenv(piSessionsDirEnv, "")
		settingsPath := filepath.Join(home, ".pi", "agent", "settings.json")
		for _, value := range []string{`"",`, `null,`, `false,`} {
			data, err := os.ReadFile(settingsPath)
			if err != nil {
				t.Fatal(err)
			}
			var settings map[string]any
			if err := json.Unmarshal(data, &settings); err != nil {
				t.Fatal(err)
			}
			var replacement map[string]any
			source := `{"sessionDir": ` + strings.TrimSuffix(value, ",") + `}`
			if err := json.Unmarshal([]byte(source), &replacement); err != nil {
				t.Fatal(err)
			}
			for name, v := range replacement {
				settings[name] = v
			}
			updated, err := json.Marshal(settings)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(settingsPath, updated, 0o600); err != nil {
				t.Fatal(err)
			}

			l, err := piLaunchFor("probe-model", nil)
			if err != nil {
				t.Fatalf("piLaunchFor: %v", err)
			}
			if l.sessionDir == "" {
				t.Errorf("sessionDir %s left the session dir unset; the transcript would die with the launch", value)
			}
			l.clean()
		}

		l, err := piLaunchFor("probe-model", nil, "--session-dir", "")
		if err != nil {
			t.Fatalf("piLaunchFor: %v", err)
		}
		t.Cleanup(l.clean)
		if l.sessionDir == "" {
			t.Error("an empty --session-dir left the session dir unset")
		}
	})

	t.Run("the setting", func(t *testing.T) {
		settingsPath := filepath.Join(home, ".pi", "agent", "settings.json")
		data, err := os.ReadFile(settingsPath)
		if err != nil {
			t.Fatal(err)
		}
		var settings map[string]any
		if err := json.Unmarshal(data, &settings); err != nil {
			t.Fatal(err)
		}
		settings["sessionDir"] = chosen
		updated, err := json.Marshal(settings)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(settingsPath, updated, 0o600); err != nil {
			t.Fatal(err)
		}

		l, err := piLaunchFor("probe-model", nil)
		if err != nil {
			t.Fatalf("piLaunchFor: %v", err)
		}
		t.Cleanup(l.clean)

		if l.sessionDir != "" {
			t.Fatalf("session dir = %q, want none: the operator set sessionDir in settings.json", l.sessionDir)
		}
		if _, err := os.Lstat(filepath.Join(l.agentDir, "sessions")); !os.IsNotExist(err) {
			t.Errorf("the launch's agent directory holds a sessions entry (%v); the setting names the only one", err)
		}
	})
}

// TestPiLaunchResolvesARecordedPathUnderADeadLaunchDir pins the resume case a
// launch already left behind: Pi records the session path it resolves, and a
// path under the launch's own directory dies with it. A later --session or
// --fork given that path must open the transcript where it now lives, not
// create an empty session inside a recreated temp directory.
func TestPiLaunchResolvesARecordedPathUnderADeadLaunchDir(t *testing.T) {
	launchtest.WithDeviceMode(t)
	home := internaltest.SandboxedHome(t)
	piSeedUserAgentDir(t, home)

	l, err := piLaunchFor("probe-model", nil)
	if err != nil {
		t.Fatalf("piLaunchFor: %v", err)
	}
	t.Cleanup(l.clean)

	cwdDir := filepath.Base(l.sessionDir)
	const name = "2026-12-09T17-12-33-759Z_01a25bca-e6de-7099-bbb1-a28d046d05ad.jsonl"
	// A launch recorded the path from a working directory, and this launch
	// runs in that one or in another; both resolve to the transcript under the
	// user's sessions directory.
	for _, recordedDir := range []string{cwdDir, "--some-other-project--"} {
		for _, under := range []string{
			filepath.Join(t.TempDir(), "prizmal-pi-123456"),
			// A component that starts with the launch name without being a
			// launch dir, before the real one: the scan must not stop at it.
			filepath.Join(t.TempDir(), "prizmal-pi-cache", "x", "prizmal-pi-123456"),
		} {
			dead := filepath.Join(under, "agent", "sessions", recordedDir)
			recorded := filepath.Join(dead, name)
			want := filepath.Join(filepath.Dir(l.sessionDir), recordedDir, name)

			for _, flag := range []string{"--session", "--fork"} {
				args := piLaunchArgs("probe-model", l, []string{flag, recorded})
				if !slices.Contains(args, want) {
					t.Errorf("%s %s: args %q carry no %q", flag, recorded, args, want)
				}
				if slices.Contains(args, recorded) {
					t.Errorf("%s %s: the dead path survives in %q", flag, recorded, args)
				}
			}
		}
	}

	live := filepath.Join(t.TempDir(), "project", name)
	args := piLaunchArgs("probe-model", l, []string{"--session", live})
	if !slices.Contains(args, live) {
		t.Errorf("a path outside a launch directory changed: %q", args)
	}

	sessionID := "01a25bca"
	args = piLaunchArgs("probe-model", l, []string{"--session", sessionID})
	if !slices.Contains(args, sessionID) {
		t.Errorf("a session id changed: %q", args)
	}
}

// TestPiLaunchNamesTheSessionDirAfterTheResolvedCwd pins the name against the
// path Node reports. Go's os.Getwd prefers $PWD, which a shell keeps logical
// when the directory was reached through a symlink, while Node's process.cwd()
// resolves it; a launch that trusted $PWD would file its sessions under a
// directory a bare pi never reads.
func TestPiLaunchNamesTheSessionDirAfterTheResolvedCwd(t *testing.T) {
	if runtime.GOOS == "windows" {
		// Both programs read GetCurrentDirectoryW there, so there is no
		// resolution to compare; EvalSymlinks reports long names that the
		// directory call need not.
		t.Skip("Windows reports the working directory to both programs the same way")
	}
	realDir := t.TempDir()
	link := filepath.Join(t.TempDir(), "through-a-link")
	if err := os.Symlink(realDir, link); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	t.Chdir(realDir)
	t.Setenv("PWD", link)

	cwd, err := piSessionCwd()
	if err != nil {
		t.Fatalf("piSessionCwd: %v", err)
	}
	resolvedReal, err := filepath.EvalSymlinks(realDir)
	if err != nil {
		t.Fatal(err)
	}
	if cwd != resolvedReal {
		t.Fatalf("session cwd = %q, want the resolved %q", cwd, resolvedReal)
	}
	if got, want := piSessionDirName(cwd), piSessionDirName(resolvedReal); got != want {
		t.Fatalf("session dir name = %q, want %q", got, want)
	}
}

// TestPiLaunchCreatesTheUserAgentDirItLinksInto pins the directory the launch's
// absent-entry links point into: Pi writes auth.json through that link before
// any session runs, and a write through a link into a directory that does not
// exist fails with ENOENT. A bare pi creates the directory on its own first
// run, so the launch leaves it as pi would have.
func TestPiLaunchCreatesTheUserAgentDirItLinksInto(t *testing.T) {
	launchtest.WithDeviceMode(t)
	home := internaltest.SandboxedHome(t)

	l, err := piLaunchFor("probe-model", nil)
	if err != nil {
		t.Fatalf("piLaunchFor: %v", err)
	}
	t.Cleanup(l.clean)

	userAgentDir := filepath.Join(home, ".pi", "agent")
	info, err := os.Stat(userAgentDir)
	if err != nil {
		t.Fatalf("the launch did not create the user's agent directory: %v", err)
	}
	if !info.IsDir() {
		t.Fatalf("%s is not a directory", userAgentDir)
	}
	link := filepath.Join(l.agentDir, "auth.json")
	if target, err := os.Readlink(link); err != nil || target != filepath.Join(userAgentDir, "auth.json") {
		t.Fatalf("auth.json is not linked into the user's agent directory (%q, %v)", target, err)
	}
	if err := os.WriteFile(link, []byte(`{"probe":{"type":"api_key"}}`), 0o600); err != nil {
		t.Fatalf("writing through the auth.json link failed: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(userAgentDir, "auth.json")); err != nil || len(data) == 0 {
		t.Fatalf("the write did not land in the user's auth.json (%q, %v)", data, err)
	}
	entries, err := os.ReadDir(userAgentDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "auth.json" {
		t.Fatalf("the user's agent directory holds %v, want only the file the write created", entries)
	}
}
