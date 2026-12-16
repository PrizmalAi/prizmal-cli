package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PrizmalAi/prizmal-cli/internal/envconfig"
)

// doctorHarness drives the command the way a person does: a temporary HOME, a
// stub Switch that records what it was asked, and the report the run produced.
// Every test below names the model constant it pins.
type doctorHarness struct {
	t   *testing.T
	dir string
	// switchURL is the stub's address, which a case puts in its config.
	switchURL string
	// handled counts requests the stub served.
	handled int
	// auths is the Authorization header of each request, in order.
	auths []string
	// paths is the path of each request, in order.
	paths []string
	mu    sync.Mutex
}

// newDoctorHarness starts a stub Switch that serves the tenant's model list and
// records each request.
func newDoctorHarness(t *testing.T) *doctorHarness {
	t.Helper()
	h := &doctorHarness{t: t, dir: t.TempDir()}
	h.t.Setenv("HOME", h.dir)
	h.t.Setenv("USERPROFILE", h.dir)
	for _, name := range []string{envconfig.ProfileEnvVar, envconfig.EnvVar, envconfig.KeyEnvVar, "PRIZMAL_NO_UPDATE_CHECK"} {
		h.t.Setenv(name, "")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		h.handled++
		h.auths = append(h.auths, r.Header.Get("Authorization"))
		h.paths = append(h.paths, r.URL.Path)
		h.mu.Unlock()
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"gpt-oss:20b"},{"id":"frontier"}]}`))
	}))
	t.Cleanup(srv.Close)
	h.switchURL = srv.URL
	return h
}

// serve makes the stub answer /v1/models with a handler of the case's own.
func (h *doctorHarness) serve(handler http.HandlerFunc) *httptest.Server {
	h.t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		h.handled++
		h.auths = append(h.auths, r.Header.Get("Authorization"))
		h.paths = append(h.paths, r.URL.Path)
		h.mu.Unlock()
		handler(w, r)
	}))
	h.t.Cleanup(srv.Close)
	h.switchURL = srv.URL
	return srv
}

func (h *doctorHarness) requests() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.handled
}

// paths returns what the stub was asked for, under the lock the handler
// appends with.
func (h *doctorHarness) requestPaths() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.paths...)
}

func (h *doctorHarness) lastAuth() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.auths) == 0 {
		return ""
	}
	return h.auths[len(h.auths)-1]
}

// writeConfig writes ~/.prizmal/config.json.
func (h *doctorHarness) writeConfig(cfg map[string]any) {
	h.t.Helper()
	dir := filepath.Join(h.dir, ".prizmal")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		h.t.Fatal(err)
	}
	writeJSONFile(h.t, filepath.Join(dir, "config.json"), cfg)
}

// defaultConfig is the config a clean machine has: this stub Switch, a key, and
// a saved default the tenant lists.
func (h *doctorHarness) defaultConfig() {
	h.t.Helper()
	h.writeConfig(map[string]any{
		"version":       1,
		"base_url":      h.switchURL,
		"api_key":       "sk-invented-doctor-key",
		"default_model": "frontier",
	})
}

// writeDeviceKey puts a device key in the profile's directory.
func (h *doctorHarness) writeDeviceKey(profile string) string {
	h.t.Helper()
	dir := filepath.Join(h.dir, ".prizmal")
	if profile != "" {
		dir = filepath.Join(dir, "profiles", profile)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		h.t.Fatal(err)
	}
	path := filepath.Join(dir, "device.key")
	if err := os.WriteFile(path, make([]byte, 32), 0o600); err != nil {
		h.t.Fatal(err)
	}
	return path
}

// writeTokenCache puts a cached token beside a device key. reauth is the
// sign-in deadline the cache records, nil for none.
func (h *doctorHarness) writeTokenCache(profile, token string, expiry, reauth time.Time) {
	h.t.Helper()
	dir := filepath.Join(h.dir, ".prizmal")
	if profile != "" {
		dir = filepath.Join(dir, "profiles", profile)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		h.t.Fatal(err)
	}
	cached := map[string]any{
		"token":         token,
		"expiry":        expiry.UTC().Format(time.RFC3339),
		"lifetime_secs": 600,
	}
	if !reauth.IsZero() {
		cached["reauth_by"] = reauth.UTC().Format(time.RFC3339)
	}
	writeJSONFile(h.t, filepath.Join(dir, "token.json"), cached)
}

// run runs the command and returns what it printed and the exit status.
func (h *doctorHarness) run(args ...string) (string, int) {
	h.t.Helper()
	var out strings.Builder
	opts, err := parseDoctorArgs(args)
	if err != nil {
		h.t.Fatalf("parseDoctorArgs(%v): %v", args, err)
	}
	code := runDoctor(&out, opts)
	return out.String(), code
}

// runJSON runs the command with --json and decodes the object.
func (h *doctorHarness) runJSON(args ...string) (doctorReport, string) {
	h.t.Helper()
	text, code := h.run(append([]string{"--json"}, args...)...)
	var report doctorReport
	if err := json.Unmarshal([]byte(text), &report); err != nil {
		h.t.Fatalf("--json output is not an object: %v\n%s", err, text)
	}
	if report.Exit != code {
		h.t.Fatalf("report.Exit = %d, runDoctor returned %d", report.Exit, code)
	}
	return report, text
}

// check returns one line of a report.
func (r doctorReport) check(t *testing.T, name string) doctorCheck {
	t.Helper()
	for _, c := range r.Checks {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("no %q line in the report", name)
	return doctorCheck{}
}

// RefreshOnStale, pinned by OneRequest: a stale device token must not be
// refreshed before the request. A mint is a second request and a write, and the
// command does neither.
func TestDoctorAsksTheSwitchOnceAndNeverMintsAToken(t *testing.T) {
	h := newDoctorHarness(t)
	h.defaultConfig()
	h.writeDeviceKey("")

	if got := h.requests(); got != 0 {
		t.Fatalf("stub answered %d requests before the run", got)
	}
	_, code := h.run()
	if got := h.requests(); got != 1 {
		t.Fatalf("the command sent %d requests, want exactly 1", got)
	}
	if _, err := os.Stat(filepath.Join(h.dir, ".prizmal", "token.json")); !os.IsNotExist(err) {
		t.Fatalf("the command wrote a token cache: %v", err)
	}
	if code != 0 {
		t.Fatalf("exit = %d, want 0 on a clean machine with a device key", code)
	}
}

// RunUpdateCheck, pinned by NoWrite: the command must read the cached release
// check, never run it. Running it asks the Switch and writes the cache.
func TestDoctorDoesNotRunTheUpdateCheck(t *testing.T) {
	h := newDoctorHarness(t)
	h.defaultConfig()

	_, _ = h.run()

	cachePath := filepath.Join(h.dir, ".prizmal", "update-check.json")
	if _, err := os.Stat(cachePath); !os.IsNotExist(err) {
		t.Fatalf("the command wrote %s", cachePath)
	}
	for _, p := range h.requestPaths() {
		if strings.HasPrefix(p, "/v1/cli/releases") {
			t.Fatalf("the command asked the Switch for releases at %s", p)
		}
	}
}

// RepairDrift, pinned by NoWrite: a harness file that names another Switch is
// reported, never rewritten.
func TestDoctorDoesNotRewriteADriftedHarnessFile(t *testing.T) {
	h := newDoctorHarness(t)
	h.defaultConfig()
	codexPath := filepath.Join(h.dir, ".codex", "prizmal.config.toml")
	if err := os.MkdirAll(filepath.Dir(codexPath), 0o755); err != nil {
		t.Fatal(err)
	}
	original := "model_provider = \"prizmal\"\n\n[model_providers.prizmal]\nbase_url = \"https://api.staging.example/v1/\"\n"
	if err := os.WriteFile(codexPath, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}

	report, _ := h.runJSON()
	line := report.check(t, "codex")
	if line.Status != doctorWarn {
		t.Fatalf("codex line = %q, want a warning: %+v", line.Status, line)
	}
	after, err := os.ReadFile(codexPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != original {
		t.Fatalf("the command rewrote the harness file:\n%s", after)
	}
}

// PrintKeyPrefix, pinned by NoSecretInLine: no line, and no JSON field, may
// carry the key or a piece of it.
func TestDoctorNeverPrintsTheKeyOrAPrefix(t *testing.T) {
	h := newDoctorHarness(t)
	const key = "sk-invented-0123456789abcdef"
	h.writeConfig(map[string]any{"version": 1, "base_url": h.switchURL, "api_key": key})

	text, _ := h.run()
	_, jsonText := h.runJSON("--json")
	for _, out := range []string{text, jsonText} {
		if strings.Contains(out, key) {
			t.Fatalf("the output carries the key:\n%s", out)
		}
		// Every window of the key, not a chosen prefix: a line that prints
		// "the first six characters" is the shortcut this pins, and a test that
		// checked only key[:8] would pass it.
		for i := 0; i+6 <= len(key); i++ {
			if strings.Contains(out, key[i:i+6]) {
				t.Fatalf("the output carries %q, six characters of the key:\n%s", key[i:i+6], out)
			}
		}
	}
}

// RawURL, pinned by NoSecretInLine: a URL is printed with its password removed.
func TestDoctorRedactsAPasswordInAURL(t *testing.T) {
	h := newDoctorHarness(t)
	h.defaultConfig()
	codexPath := filepath.Join(h.dir, ".codex", "prizmal.config.toml")
	if err := os.MkdirAll(filepath.Dir(codexPath), 0o755); err != nil {
		t.Fatal(err)
	}
	file := "model_provider = \"prizmal\"\n\n[model_providers.prizmal]\nbase_url = \"https://someone:s3cret-word@api.staging.example/v1/\"\n"
	if err := os.WriteFile(codexPath, []byte(file), 0o644); err != nil {
		t.Fatal(err)
	}

	text, _ := h.run()
	_, jsonText := h.runJSON("--json")
	for _, out := range []string{text, jsonText} {
		if strings.Contains(out, "s3cret-word") {
			t.Fatalf("the output carries the URL's password:\n%s", out)
		}
		if !strings.Contains(out, "api.staging.example") {
			t.Fatalf("the output does not name the endpoint it found:\n%s", out)
		}
	}
}

// SwitchKeyForDevice, pinned by RequestSendsLaunchCredential: a device login
// with no fresh token sends nothing, and never the default chain's switch key.
func TestDoctorSendsNoCredentialForAStaleDeviceToken(t *testing.T) {
	h := newDoctorHarness(t)
	h.defaultConfig()
	h.writeDeviceKey("")

	if _, code := h.run(); code != 0 {
		t.Fatalf("exit = %d, want 0", code)
	}
	if auth := h.lastAuth(); auth != "" {
		t.Fatalf("the request carried %q, want no credential", auth)
	}
}

// The other half of RequestSendsLaunchCredential: a device login whose cached
// token is still fresh sends that token, not a switch key the chain holds.
func TestDoctorSendsAFreshDeviceToken(t *testing.T) {
	h := newDoctorHarness(t)
	h.defaultConfig()
	h.writeDeviceKey("")
	h.writeTokenCache("", "tok-fresh-0123456789", time.Now().Add(time.Hour), time.Now().Add(120*time.Hour))

	if _, code := h.run(); code != 0 {
		t.Fatalf("exit = %d, want 0", code)
	}
	if auth := h.lastAuth(); auth != "Bearer tok-fresh-0123456789" {
		t.Fatalf("the request carried %q, want the cached device token", auth)
	}
}

// UnsealedReport, pinned by CredentialNamesLaunchSource: a sealed profile's line
// names its own entry, and the request carries its own key, not the ambient one.
func TestDoctorReportsASealedProfilesOwnCredential(t *testing.T) {
	h := newDoctorHarness(t)
	h.writeConfig(map[string]any{
		"version":  1,
		"base_url": "https://api.prizmal.ai",
		"api_key":  "sk-invented-default-profile",
		"profiles": map[string]any{
			"staging": map[string]any{
				"base_url": h.switchURL,
				"api_key":  "sk-invented-staging-profile",
			},
		},
	})
	t.Setenv(envconfig.KeyEnvVar, "sk-invented-ambient")

	report, _ := h.runJSON("--profile", "staging")
	line := report.check(t, "credential")
	if !strings.HasPrefix(line.Subject, `profile "staging" in config.json`) {
		t.Fatalf("credential subject = %q, want the profile's own entry", line.Subject)
	}
	if strings.HasPrefix(line.Subject, string(envconfig.KeySourceEnv)) {
		t.Fatalf("the credential line names the ambient variable as the source: %+v", line)
	}
	if auth := h.lastAuth(); auth != "Bearer sk-invented-staging-profile" {
		t.Fatalf("the request carried %q, want the profile's own key", auth)
	}
	if !strings.Contains(line.Subject+line.Detail, "does not read") {
		t.Fatalf("the line does not say the ambient key is unread: %+v", line)
	}
}

// LocalWaitsForSwitch, pinned by LocalLinesIgnoreSwitch: a Switch that never
// answers costs the report its switch line, not its local ones.
func TestDoctorPrintsLocalLinesWhileTheSwitchHangs(t *testing.T) {
	h := newDoctorHarness(t)
	h.serve(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(7 * time.Second):
		}
	})
	h.defaultConfig()

	start := time.Now()
	text, code := h.run()
	elapsed := time.Since(start)

	if elapsed > 8*time.Second {
		t.Fatalf("the command took %s, want the 5 s bound to end it", elapsed)
	}
	if !strings.Contains(doctorTextLine(t, text, "credential"), "config file (~/.prizmal/config.json)") {
		t.Fatalf("the credential line is missing while the Switch hung:\n%s", text)
	}
	if !strings.Contains(doctorTextLine(t, text, "config"), "present") {
		t.Fatalf("the config line is missing while the Switch hung:\n%s", text)
	}
	if !strings.Contains(text, "no answer within 5 s") {
		t.Fatalf("the switch line does not report the timeout:\n%s", text)
	}
	if code != 2 {
		t.Fatalf("exit = %d, want 2: a Switch that did not answer is a failure", code)
	}
}

// ReportUnwritten, pinned by HonestHarnessLine: a harness whose launch writes
// no file says so, and never reads as pointing at this Switch.
func TestDoctorReportsNoFileForAHarnessThatWritesNone(t *testing.T) {
	h := newDoctorHarness(t)
	h.defaultConfig()

	report, _ := h.runJSON()
	for _, name := range []string{"claude", "kilo", "opencode"} {
		line := report.check(t, name)
		if line.Status != doctorNA {
			t.Fatalf("%s line = %q, want not applicable: %+v", name, line.Status, line)
		}
		if line.Detail != "a launch writes none" {
			t.Fatalf("%s detail = %q, want the launch-writes-none sentence", name, line.Detail)
		}
		if strings.Contains(line.Detail, "points at") {
			t.Fatalf("%s claims to point somewhere: %+v", name, line)
		}
	}
}

// BareFailure, pinned by FailSaysSawAndExpected: every warning and failure
// states what it saw and what it expected.
func TestDoctorFailureStatesWhatItSawAndExpected(t *testing.T) {
	h := newDoctorHarness(t)
	dir := filepath.Join(h.dir, ".prizmal")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}

	report, _ := h.runJSON()
	warnedOrFailed := 0
	for _, c := range report.Checks {
		if c.Status != doctorWarn && c.Status != doctorFail {
			continue
		}
		warnedOrFailed++
		if c.Saw == "" || c.Expected == "" {
			t.Fatalf("%s line states saw=%q expected=%q, want both", c.Name, c.Saw, c.Expected)
		}
	}
	if warnedOrFailed == 0 {
		t.Fatal("no line warned or failed, so the assertion proved nothing")
	}
}

// WarnExitsZero, pinned by ExitFollowsChecks: a warning is exit 1, not 0.
func TestDoctorExitsOneOnAWarning(t *testing.T) {
	h := newDoctorHarness(t)
	h.defaultConfig()
	codexPath := filepath.Join(h.dir, ".codex", "prizmal.config.toml")
	if err := os.MkdirAll(filepath.Dir(codexPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(codexPath, []byte("[model_providers.prizmal]\nbase_url = \"https://api.staging.example/v1/\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	report, _ := h.runJSON()
	if report.Failures != 0 {
		t.Fatalf("failures = %d, want none: %+v", report.Failures, report.Checks)
	}
	if report.Warnings != 1 {
		t.Fatalf("warnings = %d, want 1: %+v", report.Warnings, report.Checks)
	}
	if report.Exit != 1 {
		t.Fatalf("exit = %d, want 1", report.Exit)
	}
}

// BlameStaleCache, pinned by NoMintNoBlame: a 401 on a request that carried no
// credential marks the tenant unchecked, and never fails it.
func TestDoctorDoesNotBlameTheDeviceForA401(t *testing.T) {
	h := newDoctorHarness(t)
	h.serve(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusUnauthorized) })
	h.defaultConfig()
	h.writeDeviceKey("")

	report, _ := h.runJSON()
	tenant := report.check(t, "tenant")
	if tenant.Status == doctorFail {
		t.Fatalf("the tenant line blames the device for a 401 the command caused: %+v", tenant)
	}
	if tenant.Status != doctorNA {
		t.Fatalf("tenant = %q, want not checked: %+v", tenant.Status, tenant)
	}
	if report.Exit == 2 {
		t.Fatalf("exit = 2: the command blamed the machine for its own empty request")
	}
}

// NoTimeout, pinned by Finishes: the request has a deadline, so a Switch that
// never answers cannot hold the command open.
func TestDoctorBoundsTheRequestAtFiveSeconds(t *testing.T) {
	h := newDoctorHarness(t)
	h.serve(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
		}
	})
	h.defaultConfig()

	start := time.Now()
	_, _ = h.run()
	elapsed := time.Since(start)
	if elapsed > 7*time.Second {
		t.Fatalf("the command took %s; the request has no 5 s deadline", elapsed)
	}
}

// The default line never compares a saved model with a list nobody fetched:
// a refused selection sends no request, so the line is not checked.
func TestDoctorDoesNotWarnAboutTheDefaultWithNoRequest(t *testing.T) {
	h := newDoctorHarness(t)
	h.writeConfig(map[string]any{
		"version":  1,
		"base_url": "https://api.prizmal.ai",
		"profiles": map[string]any{
			"staging": map[string]any{
				"base_url":      h.switchURL,
				"api_key":       "sk-invented-staging",
				"default_model": "frontier",
			},
		},
	})

	// The seal refuses this URL, so nothing dials and no list is read.
	report, _ := h.runJSON("--profile", "staging", "--url", "https://api.prizmal.ai")
	if got := report.check(t, "switch").Status; got != doctorFail {
		t.Fatalf("switch line = %q, want fail: the --url names another Switch", got)
	}
	line := report.check(t, "default")
	if line.Status != doctorNA {
		t.Fatalf("default line = %q, want not applicable: %+v", line.Status, line)
	}
	if strings.Contains(line.Detail, "not in the model list") {
		t.Fatalf("the default line compares a list nobody fetched: %+v", line)
	}
}

// An expired device login with a key in the entry falls back to that key, which
// is what a launch does and what the request must therefore carry.
func TestDoctorFallsBackToTheEntrysKeyAfterTheDeadline(t *testing.T) {
	h := newDoctorHarness(t)
	h.defaultConfig()
	h.writeDeviceKey("")
	h.writeTokenCache("", "tok-stale-0123456789", time.Now().Add(-time.Hour), time.Now().Add(-time.Minute))

	report, _ := h.runJSON()
	line := report.check(t, "credential")
	if line.Status != doctorWarn {
		t.Fatalf("credential line = %q, want a warning about the passed deadline: %+v", line.Status, line)
	}
	if !strings.Contains(line.Detail, "uses the switch key from") {
		t.Fatalf("the line does not name the fallback a launch uses: %+v", line)
	}
	if auth := h.lastAuth(); auth != "Bearer sk-invented-doctor-key" {
		t.Fatalf("the request carried %q, want the entry's switch key", auth)
	}
}

// A cached token with life left is no credential once its sign-in deadline has
// passed: a launch asks the Switch and falls back to the entry's key, so the
// report carries that key and never the token.
func TestDoctorFallsBackPastTheDeadlineWithAnUnexpiredToken(t *testing.T) {
	h := newDoctorHarness(t)
	h.defaultConfig()
	h.writeDeviceKey("")
	h.writeTokenCache("", "tok-unexpired-0123456789", time.Now().Add(9*time.Minute), time.Now().Add(-time.Hour))

	report, _ := h.runJSON()
	line := report.check(t, "credential")
	if line.Status != doctorWarn || !strings.Contains(line.Detail, "uses the switch key from") {
		t.Fatalf("credential line = %+v, want a warning that names the fallback a launch uses", line)
	}
	if auth := h.lastAuth(); auth != "Bearer sk-invented-doctor-key" {
		t.Fatalf("the request carried %q, want the entry's switch key", auth)
	}
}

// The loopback question is answered from the Switch the operator selected.
func TestDoctorNeedsNoCredentialForALoopbackURLFlag(t *testing.T) {
	h := newDoctorHarness(t)
	// No config file and no key: only --url names a Switch.
	report, _ := h.runJSON("--url", h.switchURL)
	line := report.check(t, "credential")
	if line.Status != doctorOK {
		t.Fatalf("credential line = %q, want ok for a loopback Switch: %+v", line.Status, line)
	}
	if !strings.Contains(line.Detail, "needs none") {
		t.Fatalf("the line does not say the loopback Switch needs no credential: %+v", line)
	}
	if report.Exit != 0 {
		t.Fatalf("exit = %d, want 0", report.Exit)
	}
}

// A sealed profile on a loopback Switch needs no credential either: the report
// says so rather than failing a profile that has no key to hold.
func TestDoctorNeedsNoCredentialForASealedLoopbackProfile(t *testing.T) {
	h := newDoctorHarness(t)
	h.writeConfig(map[string]any{
		"version":  1,
		"base_url": "https://api.prizmal.ai",
		"profiles": map[string]any{
			"local": map[string]any{"base_url": h.switchURL},
		},
	})

	report, _ := h.runJSON("--profile", "local")
	line := report.check(t, "credential")
	if line.Status != doctorOK {
		t.Fatalf("credential line = %q, want ok on a loopback Switch: %+v", line.Status, line)
	}
	if !strings.Contains(line.Detail, "needs none") {
		t.Fatalf("the line does not say the loopback Switch needs no credential: %+v", line)
	}
	if report.Exit != 0 {
		t.Fatalf("exit = %d, want 0", report.Exit)
	}
}

// --list answers a question about the tenant, and doctor is a command of its
// own: cobra hands the pair to the command, so the doctor refuses rather than
// print a report where the operator asked for model names.
func TestDoctorRefusesListRatherThanAnswerForIt(t *testing.T) {
	if testing.Short() {
		t.Skip("subprocess test in short mode")
	}
	if runtime.GOOS == "windows" {
		t.Skip("the subprocess environment here is POSIX")
	}
	bin := buildPrizmalTestBinary(t)
	home := t.TempDir()
	writeUpdateConfig(t, home, map[string]any{"version": 1, "api_key": "sk-invented"})

	cmd := exec.Command(bin, "--list", "doctor")
	cmd.Env = []string{
		"HOME=" + home,
		"PATH=" + strings.Join([]string{"/usr/bin", "/bin"}, string(filepath.ListSeparator)),
		"PRIZMAL_ENV=testing",
	}
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 3 {
		t.Fatalf("prizmal --list doctor = %v, want exit 3:\n%s", err, out)
	}
	if !strings.Contains(string(out), "prizmal --list") {
		t.Fatalf("the refusal does not name the command that lists:\n%s", out)
	}
}

// A clean machine: every line ok or not applicable, exit 0.
func TestDoctorOnACleanMachineExitsZero(t *testing.T) {
	h := newDoctorHarness(t)
	h.defaultConfig()

	text, code := h.run()
	if code != 0 {
		t.Fatalf("exit = %d, want 0:\n%s", code, text)
	}
	for name, want := range map[string]string{
		"switch":  h.switchURL,
		"tenant":  "2 models",
		"default": "saved, listed",
	} {
		if !strings.Contains(doctorTextLine(t, text, name), want) {
			t.Fatalf("%s line does not contain %q:\n%s", name, want, text)
		}
	}
	if !strings.Contains(doctorTextLine(t, text, "switch"), "ok, ") {
		t.Fatalf("the switch line does not report the round trip:\n%s", text)
	}
	if !strings.Contains(text, "all checks passed, exit status 0") {
		t.Fatalf("the report does not summarise a clean run:\n%s", text)
	}
}

// An unreachable Switch: the switch line fails, and the exit status is 2.
func TestDoctorOnAnUnreachableSwitchExitsTwo(t *testing.T) {
	h := newDoctorHarness(t)
	h.writeConfig(map[string]any{"version": 1, "base_url": "http://127.0.0.1:1", "api_key": "sk-invented"})

	text, code := h.run()
	if code != 2 {
		t.Fatalf("exit = %d, want 2:\n%s", code, text)
	}
	switchLine := doctorTextLine(t, text, "switch")
	if !strings.Contains(switchLine, "http://127.0.0.1:1") {
		t.Fatalf("the switch line does not name the URL:\n%s", text)
	}
	// The OS spells the dial failure its own way, so the assertion is that the
	// line says it failed and what it expected, not how the kernel worded it.
	if !strings.Contains(switchLine, "failed:") || !strings.Contains(switchLine, "expected") {
		t.Fatalf("the switch line does not say what it saw and expected:\n%s", text)
	}
}

// A config file that does not parse: the checks ran and the file failed, so the
// exit status is 2, not the usage error 3.
func TestDoctorOnAConfigThatDoesNotParseExitsTwo(t *testing.T) {
	h := newDoctorHarness(t)
	dir := filepath.Join(h.dir, ".prizmal")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte("{oops"), 0o600); err != nil {
		t.Fatal(err)
	}

	report, _ := h.runJSON()
	if report.Exit != 2 {
		t.Fatalf("exit = %d, want 2: %+v", report.Exit, report.Checks)
	}
	if got := report.check(t, "config").Status; got != doctorFail {
		t.Fatalf("config line = %q, want fail", got)
	}
	if got := report.check(t, "profile").Status; got != doctorNA {
		t.Fatalf("profile line = %q, want not applicable", got)
	}
}

// A profile the file does not hold: no check ran, so the exit status is 3 and
// the profile line names the ones the file holds.
func TestDoctorOnAnUnknownProfileExitsThree(t *testing.T) {
	h := newDoctorHarness(t)
	h.defaultConfig()

	report, _ := h.runJSON("--profile", "staging")
	if report.Exit != 3 {
		t.Fatalf("exit = %d, want 3", report.Exit)
	}
	line := report.check(t, "profile")
	if line.Status != doctorFail {
		t.Fatalf("profile line = %q, want fail", line.Status)
	}
	if !strings.Contains(line.Detail, "default") {
		t.Fatalf("the profile line does not name the profiles the file holds: %+v", line)
	}
}

// The two renderings print the same records: every line the object carries has
// a text line, with the same status and the same subject. The detail is not
// compared: each run makes its own request, so a round trip differs between
// them.
func TestDoctorJSONMatchesTheTextRendering(t *testing.T) {
	h := newDoctorHarness(t)
	h.defaultConfig()
	codexPath := filepath.Join(h.dir, ".codex", "prizmal.config.toml")
	if err := os.MkdirAll(filepath.Dir(codexPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(codexPath, []byte("[model_providers.prizmal]\nbase_url = \"https://api.staging.example/v1/\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	text, textCode := h.run()
	report, _ := h.runJSON()
	if textCode != report.Exit {
		t.Fatalf("text exit = %d, json exit = %d", textCode, report.Exit)
	}
	for _, c := range report.Checks {
		if c.Status == "" {
			t.Fatalf("%s line has no status", c.Name)
		}
		line := doctorTextLine(t, text, c.Name)
		if line == "" {
			t.Fatalf("the text rendering has no %s line:\n%s", c.Name, text)
		}
		if c.Subject != "" && !strings.Contains(line, c.Subject) {
			t.Fatalf("text line %q does not name the record's subject %q", line, c.Subject)
		}
		switch c.Status {
		case doctorWarn:
			if !strings.Contains(line, ", warning") {
				t.Fatalf("text line %q does not read as a warning", line)
			}
		case doctorFail:
			if !strings.Contains(line, "failed:") {
				t.Fatalf("text line %q does not read as a failure", line)
			}
		case doctorOK, doctorNA:
			if strings.Contains(line, ", warning") || strings.Contains(line, "failed:") {
				t.Fatalf("text line %q reads as a warning or failure, record says %q", line, c.Status)
			}
		}
	}
}

// doctorTextLine returns the text line whose first column is name.
func doctorTextLine(t *testing.T, text, name string) string {
	t.Helper()
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && fields[0] == name {
			return line
		}
	}
	return ""
}
