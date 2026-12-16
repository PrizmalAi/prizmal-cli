//go:build !windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// The screens prizmal draws for its own commands live under
// testdata/terminal/prizmal.

// prizmalBaselineDir holds the screens prizmal's own subcommands draw: the help
// text, the first-run prompt and the device-login flow. They come from the real
// prizmal binary and the stub switch, with no harness involved.
const prizmalBaselineDir = "testdata/terminal/prizmal"

// The login and first-run screens carry values that change per run and per
// machine, so the comparison replaces each with a placeholder. The values are
// still drawn correctly; only the baseline is made stable.
//
// Two of them are long enough to wrap at 100 columns, and where they wrap
// depends on the machine (a temp path) or the hostname. So each is normalized
// as the whole block between two stable lines, not as a token: a token match
// would leave the wrapped continuation behind, and its position would differ
// between the recorder's machine and the CI runner.
//
//   - The consent URL holds a freshly generated ed25519 public key (per run)
//     and the machine's hostname.
//   - The first-run screen prints the config path under the run's temp HOME.
//   - The device fingerprint is derived from the key, so it changes too, but it
//     is short and stays on one line.
var (
	baselineConsentURLPattern = regexp.MustCompile(`(?s)(To approve this device, open:\n\n).*?(\n\nDevice fingerprint: )`)
	// baselineConfigPathPattern matches the config path the first-run screen
	// prints. It ends on the stable ".prizmal/config.json" suffix rather than on
	// the next line's text, because in the colour capture that line opens with a
	// style escape the plain capture does not carry.
	baselineConfigPathPattern = regexp.MustCompile(`(?s)(No configuration found at ).*?\.prizmal/config\.json`)
	// baselineBackupPath matches the path the revoked-key flow prints for the
	// backup: a temp HOME plus a timestamp, both different on every run, and
	// long enough to wrap, so the whole block up to the next stable line goes.
	baselineBackupPath = regexp.MustCompile(`(?s)(Moved the revoked key to ).*?(\n\nSigning in with your browser)`)
	// baselineSwitchURL matches the stub switch's address in an error line. The
	// stub listens on a different port every run.
	baselineSwitchURL   = regexp.MustCompile(`http://127\.0\.0\.1:[0-9]+`)
	baselineFingerprint = regexp.MustCompile(`Device fingerprint: [0-9a-f]{4}-[0-9a-f]{4}`)
	// The doctor's switch line puts the stub's URL in its subject column, and
	// that column is padded to a fixed width, so the port becomes # characters
	// rather than a shorter token: a shorter one would move the line's detail
	// out of the column the rest of the report uses, and digits would match the
	// generic URL pattern below and be replaced anyway.
	baselineDoctorSwitchURL = regexp.MustCompile(`(?m)^switch\s+http://127\.0\.0\.1:\d+\s*`)
	// The doctor's round trip is the Switch's own answer time, which moves with
	// the machine. It ends the line, so its length changes nothing else.
	baselineDoctorLatency = regexp.MustCompile(`(ok, )\d+ ms`)
	// A refused connection names the address the resolver picked, which is
	// 127.0.0.1 on one machine and ::1 on another.
	baselineDoctorDialAddr = regexp.MustCompile(`dial tcp \S+`)

	// baselineBrowserFailure matches the parenthetical reason the login prints
	// when it cannot open a browser. In a baseline run the reason is always the
	// testing guard, which is an artifact of the harness and differs on a real
	// host, so the line is normalized to its stable prefix.
	baselineBrowserFailure = regexp.MustCompile(`Could not open a browser automatically \([^)]*\)\.`)
)

// withStableDeviceValues replaces the per-run values on the login and first-run
// screens with placeholders, so their baselines do not depend on the generated
// key, the machine's hostname, or the temp directory of the run.
func withStableDeviceValues(screen string) string {
	screen = baselineConsentURLPattern.ReplaceAllString(screen, "${1}<consent-url>${2}")
	screen = baselineConfigPathPattern.ReplaceAllString(screen, "${1}<config-path>${2}")
	screen = baselineBackupPath.ReplaceAllString(screen, "${1}<backup-path>${2}")
	// The whole prefix is rebuilt at a fixed width: replacing only the port's
	// digits would leave the line's own padding to depend on how many digits the
	// stub's ephemeral port happened to have that run.
	screen = baselineDoctorSwitchURL.ReplaceAllString(screen,
		fmt.Sprintf("%-10s  %-30s  ", "switch", "http://127.0.0.1:#####"))
	screen = baselineSwitchURL.ReplaceAllString(screen, "<switch-url>")
	screen = baselineDoctorLatency.ReplaceAllString(screen, "${1}<n> ms")
	screen = baselineDoctorDialAddr.ReplaceAllString(screen, "dial tcp <addr>:")
	screen = baselineFingerprint.ReplaceAllString(screen, "Device fingerprint: <fp>")
	screen = baselineBrowserFailure.ReplaceAllString(screen, "Could not open a browser automatically.")

	return screen
}

// prizmalBaselineCases are the screens prizmal draws for its own commands: the
// help text, the first-run prompt and the device-login flow. They run the real
// prizmal binary against the stub switch with no harness, so a stand-in claude
// keeps the first-run case from offering an install.
//
// The stub reports a non-routable approval page, so even a stray window reaches
// nothing, and PRIZMAL_ENV=testing already refuses to open a browser. The stub
// decides pending (404) versus approved (200), so neither needs the polling loop
// to advance.
var prizmalBaselineCases = []baselineCase{
	// The help screen, which is where an operator learns the config file holds
	// anything beyond a key and which credential a launch uses. The pane is taller
	// than the text on purpose: the slack keeps a help text that grows by a few
	// lines from scrolling its own first line, the quick start, out of the
	// baseline. It outgrew the 90-row pane, and then the 110-row one the profile
	// selection added to, so the pane grew with it rather than the reviewed lines
	// being cut.
	{
		name: "help-100x120", cols: 100, rows: 120,
		args:  []string{"--help"},
		steps: []baselineStep{{waitFor: "[prizmal exited 0]"}},
	},
	// The doctor on a clean machine: every line ok or not applicable, so the
	// report ends at exit 0. The saved default names a model the stub tenant
	// serves, which is what makes the default line ok rather than a warning.
	{
		name: "doctor-clean-140x30", cols: 140, rows: 30,
		args:        []string{"doctor"},
		configExtra: map[string]any{"default_model": "smart"},
		steps:       []baselineStep{{waitFor: "[prizmal exited"}},
	},
	// A codex profile file an older build wrote, naming another Switch. This is
	// the drift the command exists for: the codex line warns, and the report
	// ends at exit 1.
	{
		name: "doctor-codex-drift-140x30", cols: 140, rows: 30,
		args:        []string{"doctor"},
		configExtra: map[string]any{"default_model": "smart"},
		setup: func(t *testing.T, home, _ string) {
			t.Helper()
			path := filepath.Join(home, ".codex", "prizmal.config.toml")
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			file := "[model_providers.prizmal]\nbase_url = \"https://api.staging.example/v1/\"\n"
			if err := os.WriteFile(path, []byte(file), 0o644); err != nil {
				t.Fatal(err)
			}
		},
		steps: []baselineStep{{waitFor: "[prizmal exited"}},
	},
	// A Switch that is not there: the switch line fails with what it saw, and
	// the report ends at exit 2.
	{
		name: "doctor-unreachable-140x30", cols: 140, rows: 30,
		args:        []string{"doctor"},
		configExtra: map[string]any{"base_url": "http://127.0.0.1:1"},
		steps:       []baselineStep{{waitFor: "[prizmal exited"}},
	},
	// A profile the file does not hold: no check ran, so the report ends at
	// exit 3 and the profile line names the profiles the file does hold.
	{
		name: "doctor-unknown-profile-140x30", cols: 140, rows: 30,
		args:  []string{"doctor", "--profile", "staging"},
		steps: []baselineStep{{waitFor: "[prizmal exited"}},
	},
	// The first-run menu. The config file is absent, so ensureConfig prompts with
	// the shared picker: the two ways to sign in, under the "Sign in" heading.
	{
		name: "firstrun-menu-100x30", cols: 100, rows: 30,
		args:      []string{"--model", "smart"},
		argsAfter: []string{"claude"},
		noConfig:  true,
		steps:     []baselineStep{{waitFor: "Paste a key"}},
	},
	// The browser login while the tenant has not approved yet. The login
	// polls from the moment it prints the URL and opens a browser only on Enter,
	// so the case presses it; the stub answers the refresh 404, so the flow stays
	// at "Waiting for approval..." and the wait is stable to capture.
	{
		name: "login-pending-100x30", cols: 100, rows: 30,
		args: []string{"login"},
		steps: []baselineStep{
			{waitFor: "Press Enter to open the browser"},
			{key: "Enter", waitFor: "Could not open a browser"},
		},
	},
	// The login approved in another browser. Nobody presses Enter: the poll
	// starts when the URL prints, so the stub's 200 ends the wait, takes the
	// prompt off the screen and shows the success line and the deadline.
	{
		name: "login-approved-100x30", cols: 100, rows: 30,
		args:                []string{"login"},
		deviceApprovedAfter: 2,
		steps:               []baselineStep{{waitFor: "This device is approved"}},
	},
	// The operator presses Enter while the approval is still pending, then the
	// approval lands: the screen keeps the browser line Enter produced.
	{
		name: "login-enter-then-approved-100x30", cols: 100, rows: 30,
		args:                []string{"login"},
		deviceApprovedAfter: 4,
		steps: []baselineStep{
			{waitFor: "Press Enter to open the browser"},
			{key: "Enter", waitFor: "This device is approved"},
		},
	},
	// A key that is still inside its approval. The
	// first refresh succeeds, so the login says so, prints no link, names
	// --reapprove and exits 0.
	{
		name: "login-already-approved-100x30", cols: 100, rows: 30,
		args:           []string{"login"},
		deviceKey:      true,
		deviceApproved: true,
		deviceReauthBy: "2099-01-08T00:00:00Z",
		steps:          []baselineStep{{waitFor: "--reapprove"}},
	},
	// --reapprove on a key that is still approved: the link prints anyway, the
	// refreshes keep succeeding with the old deadline, and the wait ends when one
	// reports a later deadline.
	{
		name: "login-reapprove-flag-100x30", cols: 100, rows: 30,
		args:                  []string{"login", "--reapprove"},
		deviceKey:             true,
		deviceApproved:        true,
		deviceReauthBy:        "2099-01-08T00:00:00Z",
		deviceReapprovalAfter: 3,
		steps:                 []baselineStep{{waitFor: "This device is approved"}},
	},
	// A plain login on a key with an hour left still only reports the device
	// approved and names --reapprove: it prints no link and opens no flow. The
	// stub's default deadline is already past, as far under a day as fixed text
	// can say.
	{
		name: "login-already-approved-soon-100x30", cols: 100, rows: 30,
		args:           []string{"login"},
		deviceKey:      true,
		deviceApproved: true,
		steps:          []baselineStep{{waitFor: "--reapprove"}},
	},
	// --reapprove on a key whose directory manages the sign-in: no deadline, so
	// nothing to extend.
	{
		name: "login-reapprove-no-deadline-100x30", cols: 100, rows: 30,
		args:           []string{"login", "--reapprove"},
		deviceKey:      true,
		deviceApproved: true,
		deviceReauthBy: "none",
		steps:          []baselineStep{{waitFor: "no sign-in deadline"}},
	},
	// A key whose sign-in expired: the first refresh is refused, so the login
	// re-approves the same key, shows the link, waits, and then the approval
	// lands.
	{
		name: "login-reapprove-100x30", cols: 100, rows: 30,
		args:                []string{"login"},
		deviceKey:           true,
		deviceReauthFirst:   true,
		deviceApprovedAfter: 2,
		steps:               []baselineStep{{waitFor: "This device is approved"}},
	},
	// The Sign in picker an expired sign-in shows, with a third row for the
	// switch key the config file already holds.
	expiredSignInCase("expired-signin-menu-100x30"),
	// The same picker backed out: the launch stops with the expired sign-in
	// error rather than run on the key the operator did not choose.
	expiredSignInCase("expired-signin-escape-100x30", baselineStep{key: "Escape", waitFor: "[prizmal exited"}),
	// The browser row re-approves the same key: the login shows its link,
	// the approval lands, and the launch goes on in device mode.
	func() baselineCase {
		c := expiredSignInCase("expired-signin-browser-100x30", baselineStep{key: "Enter", waitFor: "[prizmal exited"})
		c.deviceApprovedAfter = 3
		c.deviceReauthBy = "2099-01-08T00:00:00Z"
		return c
	}(),
	// The same picker from a token cache alone: the cached token has decades
	// of life left and a sign-in deadline long past. The launch used to take
	// that token without asking the Switch and start the harness on it. It asks,
	// the stub refuses, and the picker is the screen.
	func() baselineCase {
		c := expiredSignInCase("expired-signin-cached-token-100x30")
		c.setup = func(t *testing.T, home, _ string) {
			t.Helper()
			writeJSONFile(t, filepath.Join(home, ".prizmal", "token.json"), map[string]any{
				"token": "pz-d-dt-baseline", "expiry": "2099-01-08T00:00:00Z", "reauth_by": "2020-01-01T00:00:00Z",
			})
		}
		return c
	}(),
	// A machine whose device key was revoked. The stub answers the first refresh
	// as the Switch answers a revoked key; the login says so, asks about a
	// backup, and goes on with a new key, which the next refresh approves. The
	// baseline run has a terminal, so the prompt is drawn.
	{
		name: "login-revoked-backup-100x30", cols: 100, rows: 30,
		args:                []string{"login"},
		deviceKey:           true,
		deviceApprovedAfter: 2,
		deviceRevokedFirst:  true,
		steps: []baselineStep{
			{waitFor: "Back up the revoked key"},
			{key: "Enter", waitFor: "This device is approved"},
		},
	},
	// The same login where the operator declines the backup: the key is replaced
	// and no file is kept.
	{
		name: "login-revoked-replace-100x30", cols: 100, rows: 30,
		args:                []string{"login"},
		deviceKey:           true,
		deviceApprovedAfter: 2,
		deviceRevokedFirst:  true,
		steps: []baselineStep{
			{waitFor: "Back up the revoked key"},
			{key: "n"},
			{key: "Enter", waitFor: "This device is approved"},
		},
	},
	// A Switch that does not report an approval page. The login says it uses the
	// default page and goes on to the same screen as any other login.
	{
		name: "login-approval-page-fallback-100x30", cols: 100, rows: 30,
		args:                []string{"login"},
		noApprovalPage:      true,
		deviceApprovedAfter: 2,
		steps:               []baselineStep{{waitFor: "This device is approved"}},
	},
	// Codex missing from PATH with npm present: the launch offers to install
	// it, as it does for the other npm-installed harnesses.
	{
		name: "codex-install-prompt-100x30", cols: 100, rows: 30,
		args:     []string{"--model", "smart", "codex"},
		standIns: []string{"npm"},
		steps:    []baselineStep{{waitFor: "Install with npm?"}},
	},
	// A --model the tenant's list does not carry, such as the legacy
	// claude-tier-opus alias of a config listed under its own name. The launch
	// warns and then starts the harness with the name as given, because the
	// Switch routes aliases its list leaves out.
	{
		name: "model-unlisted-warning-100x30", cols: 100, rows: 30,
		args:  []string{"--model", "claude-tier-opus", "claude"},
		steps: []baselineStep{stepPrizmalExit},
	},
	// `auth token` with no device key is the only screen it draws: its success
	// path prints the token to stdout and nothing else.
	{
		name: "auth-token-no-key-100x30", cols: 100, rows: 30,
		args:  []string{"auth", "token"},
		steps: []baselineStep{{waitFor: "run prizmal login"}},
	},
	// `auth token` on a device whose sign-in expired, with no switch key to
	// fall back to: the stub refuses the refresh, and the helper names the
	// cause and the fix in one plain line. A harness prints that line inside
	// its own helper-failed message.
	{
		name: "auth-token-expired-100x30", cols: 100, rows: 30,
		args:              []string{"auth", "token"},
		deviceKey:         true,
		deviceReauthFirst: true,
		configExtra:       map[string]any{"api_key": nil},
		steps:             []baselineStep{{waitFor: "[prizmal exited 1]"}},
	},
	// `auth status` on an approved device: the deadline line a script reads,
	// with the deadline the seeded token cache holds. The Switch is reachable
	// in the baseline and must stay untouched: the command makes no request.
	{
		name: "auth-status-approved-100x30", cols: 100, rows: 30,
		args:      []string{"auth", "status"},
		deviceKey: true,
		setup: func(t *testing.T, home, _ string) {
			t.Helper()
			writeJSONFile(t, filepath.Join(home, ".prizmal", "token.json"), map[string]any{
				"token": "pz-d-dt-baseline", "expiry": "2099-01-08T00:00:00Z", "reauth_by": "2099-01-08T00:00:00Z",
			})
		},
		steps: []baselineStep{{waitFor: "[prizmal exited 0]"}},
	},
	// The same state as one JSON object, the shape the help text documents.
	// (no baseline: seconds_remaining makes each capture differ)
	// A deadline in the past: the line says when it expired, and the command
	// exits 2.
	{
		name: "auth-status-expired-100x30", cols: 100, rows: 30,
		args:      []string{"auth", "status"},
		deviceKey: true,
		setup: func(t *testing.T, home, _ string) {
			t.Helper()
			writeJSONFile(t, filepath.Join(home, ".prizmal", "token.json"), map[string]any{
				"token": "pz-d-dt-baseline", "expiry": "2099-01-08T00:00:00Z", "reauth_by": "2020-01-01T00:00:00Z",
			})
		},
		steps: []baselineStep{{waitFor: "[prizmal exited 2]"}},
	},
	// No device key at all: the command names the repair and exits 2.
	{
		name: "auth-status-no-key-100x30", cols: 100, rows: 30,
		args:  []string{"auth", "status"},
		steps: []baselineStep{{waitFor: "Run prizmal login to sign in"}},
	},
}

// expiredSignInCase is a launch whose device sign-in expired, on a machine
// whose config file also holds a switch key. The stub refuses the first
// refresh, so the launch shows the Sign in picker; steps run after the picker
// is drawn. The update check is off, because it would spend the stub's one
// refused refresh before the launch reaches the device sign-in.
func expiredSignInCase(name string, steps ...baselineStep) baselineCase {
	return baselineCase{
		name: name, cols: 100, rows: 30,
		args:              []string{"--model", "smart", "claude"},
		deviceKey:         true,
		deviceReauthFirst: true,
		configExtra:       map[string]any{"check_updates": false},
		steps:             append([]baselineStep{{waitFor: "Use the key already set"}}, steps...),
	}
}

// TestTerminalBaselinesPrizmal renders the screens prizmal draws itself: the
// help text, the first-run prompt and the device-login flow. It needs no
// harness, so it runs wherever tmux is, and its screens live under
// testdata/terminal/prizmal.
func TestTerminalBaselinesPrizmal(t *testing.T) {
	runBaselineCases(t, append(append([]baselineCase{}, prizmalBaselineCases...), updateBaselineCases...), prizmalBaselineDir)
}

// updateBaselineCases are the screens of the update check. Each case poses as
// release 0.1.2 on an install method, against a release host that serves 0.2.0.
// The stubs stand in for brew and go, so the upgrade and the relaunch run for
// real, and the final screen shows the launch that follows.
var updateBaselineCases = func() []baselineCase {
	const latest = "v0.2.0"
	launch := []string{"-m", "smart", "claude"}
	offer := func(name, install string) baselineCase {
		return baselineCase{name: name, cols: 100, rows: 30, args: launch,
			update: &updateScenario{install: install, latest: latest},
			steps:  []baselineStep{{waitFor: "Upgrade now"}}}
	}
	upgrade := func(name, install string, fail bool) baselineCase {
		return baselineCase{name: name, cols: 100, rows: 30, args: launch,
			update: &updateScenario{install: install, latest: latest, failUpgrade: fail},
			steps:  []baselineStep{{waitFor: "Upgrade now"}, {key: "Enter", waitFor: "[prizmal exited"}}}
	}
	warn := func(name, install string) baselineCase {
		return baselineCase{name: name, cols: 100, rows: 30, args: launch,
			update: &updateScenario{install: install, latest: latest},
			steps:  []baselineStep{{waitFor: "Continue"}}}
	}
	// version is `prizmal --version`, which carries the same notice after the
	// version line for the install it poses as.
	version := func(name, install, newest string) baselineCase {
		return baselineCase{name: name, cols: 100, rows: 30, args: []string{"--version"},
			update: &updateScenario{install: install, latest: newest},
			steps:  []baselineStep{stepPrizmalExit}}
	}
	return []baselineCase{
		offer("update-offer-homebrew-100x30", "homebrew"),
		offer("update-offer-go-install-100x30", "go-install"),
		upgrade("update-upgrade-homebrew-100x30", "homebrew", false),
		upgrade("update-upgrade-go-install-100x30", "go-install", false),
		upgrade("update-upgrade-homebrew-failed-100x30", "homebrew", true),
		upgrade("update-upgrade-go-install-failed-100x30", "go-install", true),
		{name: "update-declined-100x30", cols: 100, rows: 30, args: launch,
			update: &updateScenario{install: "homebrew", latest: latest},
			steps: []baselineStep{{waitFor: "Upgrade now"}, {key: "Down", waitFor: "Not now"},
				{key: "Enter", waitFor: "[prizmal exited"}}},
		{name: "update-offer-escape-100x30", cols: 100, rows: 30, args: launch,
			update: &updateScenario{install: "homebrew", latest: latest},
			steps:  []baselineStep{{waitFor: "Upgrade now"}, {key: "Escape", waitFor: "[prizmal exited"}}},
		version("version-current-100x30", "archive", "v0.1.2"),
		version("version-newer-archive-100x30", "archive", latest),
		version("version-newer-homebrew-100x30", "homebrew", latest),
		warn("update-warning-archive-100x30", "archive"),
		warn("update-warning-source-100x30", "source"),
		{name: "update-warning-continue-100x30", cols: 100, rows: 30, args: launch,
			update: &updateScenario{install: "archive", latest: latest},
			steps:  []baselineStep{{waitFor: "Continue"}, {key: "Enter", waitFor: "[prizmal exited"}}},
		{name: "update-warning-exit-100x30", cols: 100, rows: 30, args: launch,
			update: &updateScenario{install: "archive", latest: latest},
			steps: []baselineStep{{waitFor: "Continue"}, {key: "Down", waitFor: "Exit"},
				{key: "Enter", waitFor: "[prizmal exited"}}},
		{name: "update-noninteractive-homebrew-100x30", cols: 100, rows: 30, args: launch,
			update: &updateScenario{install: "homebrew", latest: latest, noStdin: true},
			steps:  []baselineStep{stepPrizmalExit}},
		{name: "update-noninteractive-archive-100x30", cols: 100, rows: 30, args: launch,
			update: &updateScenario{install: "archive", latest: latest, noStdin: true},
			steps:  []baselineStep{stepPrizmalExit}},
		{name: "update-yes-100x30", cols: 100, rows: 30, args: append([]string{"--yes"}, launch...),
			update: &updateScenario{install: "homebrew", latest: latest},
			steps:  []baselineStep{stepPrizmalExit}},
		{name: "update-disabled-100x30", cols: 100, rows: 30, args: launch,
			update:      &updateScenario{install: "homebrew", latest: latest},
			configExtra: map[string]any{"check_updates": false},
			steps:       []baselineStep{stepPrizmalExit}},
	}
}()
