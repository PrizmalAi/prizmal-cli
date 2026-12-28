package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/PrizmalAi/prizmal-cli/internal/stubserver"
)

// inlineConfigHarnesses are the harnesses whose launch passes the provider in
// an inline config, and whose own model picker lists that provider's models.
var inlineConfigHarnesses = map[string]string{
	"kilo":     "KILO_CONFIG_CONTENT",
	"opencode": "OPENCODE_CONFIG_CONTENT",
}

// inlineConfigModels is the part of the inline config that decides which models
// the harness lists and which one it starts on.
type inlineConfigModels struct {
	Model    string `json:"model"`
	Provider map[string]struct {
		Models map[string]struct {
			Limit struct {
				Context int `json:"context"`
				Output  int `json:"output"`
			} `json:"limit"`
			Modalities struct {
				Input []string `json:"input"`
			} `json:"modalities"`
		} `json:"models"`
	} `json:"provider"`
}

// TestLaunchListsEveryModelAndSelectsItsOwn runs Kilo and OpenCode through the
// real binary against the stub's catalog. However the launch names its model,
// the inline config lists every model the Switch serves, each with its own
// input modalities and limits, and selects the launch's model. The launch model
// is not the catalog's first entry, so a launch that selected the first one
// fails.
func TestLaunchListsEveryModelAndSelectsItsOwn(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping subprocess test in short mode")
	}
	prizmalBin := buildPrizmalForMock(t)
	mockBin := buildMockBinary(t)

	const chosen = "prizmal/stub-file"
	catalog := map[string][2]string{
		// The inputs each entry declares: OpenCode's, then Kilo's. Only a model
		// the Switch says nothing about differs between the two.
		"prizmal/stub":         {"text", "text"},
		"prizmal/stub-vision":  {"text,image", "text,image"},
		"prizmal/stub-file":    {"text,pdf", "text,pdf"},
		"prizmal/stub-unknown": {"text,image,pdf", "text,image"},
	}

	for harness, configEnv := range inlineConfigHarnesses {
		for _, tc := range []struct {
			name         string
			prizmalFlags []string
			harnessArgs  []string
			want         string
			unlisted     bool
		}{
			{name: "model flag", prizmalFlags: []string{"--model", chosen}, want: chosen},
			{name: "model flag and run", prizmalFlags: []string{"--model", chosen}, harnessArgs: []string{"run", "hi"}, want: chosen},
			{name: "saved default", want: mockLaunchModel},
			{name: "name outside the catalog", prizmalFlags: []string{"--model", "alias-x"}, want: "alias-x", unlisted: true},
		} {
			t.Run(harness+"/"+tc.name, func(t *testing.T) {
				home, expDir, _ := setupMockEnv(t, func() string { return mockBin }, harnessExpectation{
					name: harness, binaryNames: []string{harness},
				})
				flags := append([]string{"--yes"}, tc.prizmalFlags...)
				exitCode, _, stderr := runPrizmalLaunch(t, prizmalBin, home, expDir, harness, flags, tc.harnessArgs)
				if exitCode != 0 {
					t.Fatalf("prizmal %s exited %d: %s", harness, exitCode, stderr)
				}

				envDump, args := readMockInvocation(t, expDir, harness)
				var config inlineConfigModels
				if err := json.Unmarshal([]byte(envDumpValue(envDump, configEnv)), &config); err != nil {
					t.Fatalf("parse %s: %v", configEnv, err)
				}
				if want := "prizmal/" + tc.want; config.Model != want {
					t.Errorf("config model = %q, want %q", config.Model, want)
				}
				// Kilo gets --model on every launch, and OpenCode only on a run.
				if harness == "kilo" || len(tc.harnessArgs) > 0 {
					if !strings.Contains(strings.Join(strings.Fields(args), " "), "--model prizmal/"+tc.want) {
						t.Errorf("args = %q, want --model prizmal/%s", args, tc.want)
					}
				}

				entries := config.Provider["prizmal"].Models
				wantCount := len(catalog)
				if tc.unlisted {
					wantCount++
					if _, ok := entries[tc.want]; !ok {
						t.Errorf("the config lacks the launch's own model %q", tc.want)
					}
				}
				if len(entries) != wantCount {
					t.Errorf("the config lists %d models, want %d", len(entries), wantCount)
				}
				for name, inputs := range catalog {
					entry, ok := entries[name]
					if !ok {
						t.Errorf("the config lacks %q, which the Switch serves", name)
						continue
					}
					want := inputs[0]
					if harness == "kilo" {
						want = inputs[1]
					}
					if got := strings.Join(entry.Modalities.Input, ","); got != want {
						t.Errorf("%s inputs = %s, want its own %s", name, got, want)
					}
					if entry.Limit.Context != 1_000_000 || entry.Limit.Output != 32_000 {
						t.Errorf("%s limit = %+v, want a 1000000 window and 32000 output", name, entry.Limit)
					}
				}
			})
		}
	}
}

// harnessListCatalog is a tenant whose other models have names a harness could
// prefer for its small jobs, such as a session title. The launch's model is not
// the first one.
var harnessListCatalog = []string{"claude-haiku-4-5", "gpt-5-nano", "gemini-3-flash", harnessLaunchModel}

// assertListsWholeCatalog fails unless the output of a harness's own listing
// command names exactly the models of harnessListCatalog under prizmal.
func assertListsWholeCatalog(t *testing.T, stdout, stderr string, runErr error) {
	t.Helper()
	var listed []string
	for _, word := range strings.Fields(stdout) {
		if name, ok := strings.CutPrefix(word, "prizmal/"); ok {
			listed = append(listed, name)
		}
	}
	got, want := slices.Sorted(slices.Values(listed)), slices.Sorted(slices.Values(harnessListCatalog))
	if !slices.Equal(got, want) {
		t.Errorf("the harness lists %q, want %q (run error: %v)\n--- stdout ---\n%s\n--- stderr ---\n%s",
			got, want, runErr, tail(stdout, 50), tail(stderr, 50))
	}
}

// assertRunStaysOnItsModel runs the harness's one-shot case on a tenant with
// several models, and fails unless every request it sends, the session title
// included, names the launch's model.
func assertRunStaysOnItsModel(t *testing.T, recorder *stubserver.Recorder, prizmalBin, home, project, harnessPath, harness string) {
	t.Helper()
	stdout, stderr, timedOut, runErr := runHarnessCommand(t, prizmalBin, home, project, harnessPath, harness, harnessLaunchCases[harness].args)
	if !strings.Contains(stdout, stubserver.Reply) {
		t.Fatalf("%s did not answer (run error: %v, timed out: %v)\n--- stdout ---\n%s\n--- stderr ---\n%s",
			harness, runErr, timedOut, tail(stdout, 50), tail(stderr, 50))
	}
	assertServed(t, recorder)
	served := modelsOf(recorder)
	t.Logf("%s sent requests on %q", harness, served)
	for _, name := range served {
		if name != harnessLaunchModel {
			t.Errorf("%s sent a request on %q, want only the launch's model %q", harness, name, harnessLaunchModel)
		}
	}
}

// TestHarnessModelListOpencode runs the real OpenCode on a tenant with several
// models: it lists them all, and a run stays on the launch's own.
func TestHarnessModelListOpencode(t *testing.T) {
	skipHarnessLaunchInShortMode(t)
	harnessPath := harnessLaunchOnPath(t, "opencode")
	recorder := &stubserver.Recorder{}
	srv := stubserver.NewServer(stubserver.WithModels(harnessListCatalog...), stubserver.WithRecorder(recorder))
	t.Cleanup(srv.Close)
	prizmalBin, home, project := harnessLaunchSandbox(t, srv.URL, false)

	stdout, stderr, _, runErr := runHarnessCommand(t, prizmalBin, home, project, harnessPath, "opencode", []string{"models", "--standalone"})
	assertListsWholeCatalog(t, stdout, stderr, runErr)
	assertRunStaysOnItsModel(t, recorder, prizmalBin, home, project, harnessPath, "opencode")
}

// TestHarnessModelListKilo does the same with the real Kilo. A launch puts
// --model before any subcommand but run, and Kilo's models subcommand refuses
// it, so the listing runs Kilo itself on the inline config a launch built,
// which a stand-in kilo captured.
func TestHarnessModelListKilo(t *testing.T) {
	skipHarnessLaunchInShortMode(t)
	harnessPath := harnessLaunchOnPath(t, "kilo")
	recorder := &stubserver.Recorder{}
	srv := stubserver.NewServer(stubserver.WithModels(harnessListCatalog...), stubserver.WithRecorder(recorder))
	t.Cleanup(srv.Close)
	prizmalBin, home, project := harnessLaunchSandbox(t, srv.URL, false)

	mockBin := buildMockBinary(t)
	mockHome, expDir, _ := setupMockEnv(t, func() string { return mockBin }, harnessExpectation{name: "kilo", binaryNames: []string{"kilo"}})
	exitCode, _, launchErr := runPrizmalLaunch(t, prizmalBin, mockHome, expDir, "kilo",
		[]string{"--yes", "--url", srv.URL, "--api-key", stubserver.StubKey, "--model", harnessLaunchModel}, nil)
	if exitCode != 0 {
		t.Fatalf("prizmal kilo exited %d: %s", exitCode, launchErr)
	}
	envDump, _ := readMockInvocation(t, expDir, "kilo")

	cmd := exec.Command(harnessPath, "models", "prizmal")
	cmd.Dir = project
	cmd.Env = append(homeEnv(home),
		"PATH="+filepath.Dir(harnessPath)+string(filepath.ListSeparator)+os.Getenv("PATH"),
		"KILO_CONFIG_CONTENT="+envDumpValue(envDump, "KILO_CONFIG_CONTENT"))
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	runErr := cmd.Run()
	assertListsWholeCatalog(t, stdout.String(), stderr.String(), runErr)
	assertRunStaysOnItsModel(t, recorder, prizmalBin, home, project, harnessPath, "kilo")
}
