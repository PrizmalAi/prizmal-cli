package main

import (
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PrizmalAi/prizmal-cli/internal/device"
	"github.com/PrizmalAi/prizmal-cli/internal/envconfig"
	"github.com/PrizmalAi/prizmal-cli/internal/stubserver"
)

// writePastDeadlineToken writes the token cache a machine holds just after its
// sign-in deadline: the token has most of its ten minutes left, and the
// deadline its refresh reported passed an hour ago.
func writePastDeadlineToken(t *testing.T, home string) {
	t.Helper()
	now := time.Now()
	deadline := now.Add(-time.Hour)
	data, err := json.Marshal(&device.CachedToken{
		Token:        "pz-d-dt-past-deadline",
		Expiry:       now.Add(9 * time.Minute),
		LifetimeSecs: 600,
		ReauthBy:     &deadline,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".prizmal", device.TokenFileName), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// A launch with no terminal and no switch key stops on a cached token whose
// sign-in deadline passed. The token had most of its life left, so the launch
// used to take it without asking the Switch, enter device mode and start the
// harness on a credential the helper could not renew.
func TestEnterDeviceModeStopsOnACachedTokenPastTheSignInDeadline(t *testing.T) {
	home := useTempHome(t)
	resetDeviceModeState(t)
	writeDeviceKey(t, home)
	writePastDeadlineToken(t, home)
	useExpiredSwitch(t)

	err := enterDeviceModeWith(false, noPicker(t), scriptedReader(""), noBrowser(t))
	if err == nil || err.Error() != expiredSignInMessage {
		t.Fatalf("enterDeviceMode: %v, want %q", err, expiredSignInMessage)
	}
	if envconfig.DeviceMode() {
		t.Error("device mode is on after the launch stopped")
	}
	if got := envconfig.APIKey(); got != "" {
		t.Errorf("the launch holds a credential after it stopped")
	}
}

// On a terminal the same cache opens the Sign in picker, as a refused refresh
// does, and the browser row carries the launch on the token the retried refresh
// returns.
func TestEnterDeviceModeCachedTokenPastTheDeadlineShowsSignInPicker(t *testing.T) {
	home := useTempHome(t)
	resetDeviceModeState(t)
	writeDeviceKey(t, home)
	writePastDeadlineToken(t, home)
	useExpiredSwitch(t)
	pick, seen := pickerReturns("browser")

	var signedIn bool
	err := enterDeviceModeWith(true, pick, scriptedReader(""), func() error {
		signedIn = true
		return nil
	})
	if err != nil {
		t.Fatalf("enterDeviceMode: %v", err)
	}
	if seen.heading != firstRunSignInHeading || !signedIn {
		t.Fatalf("picker heading = %q, signed in = %v; want the Sign in picker and the browser sign-in", seen.heading, signedIn)
	}
	if !envconfig.DeviceMode() || envconfig.APIKey() != stubserver.DeviceToken {
		t.Fatal("the launch is not on the token the retried refresh returned")
	}
}

// With a switch key in hand and no terminal, the launch runs on that key, as it
// does when the Switch refuses the refresh. It never runs on the cached token.
func TestEnterDeviceModeCachedTokenPastTheDeadlineFallsBackToTheSwitchKey(t *testing.T) {
	home := useTempHome(t)
	resetDeviceModeState(t)
	writeDeviceKey(t, home)
	writePastDeadlineToken(t, home)
	t.Setenv(envconfig.KeyEnvVar, "sk-fallback-from-env")
	useExpiredSwitch(t)

	stderr, err := captureStderr(t, func() error {
		return enterDeviceModeWith(false, noPicker(t), scriptedReader(""), noBrowser(t))
	})
	if err != nil {
		t.Fatalf("enterDeviceMode: %v", err)
	}
	if envconfig.DeviceMode() {
		t.Error("device mode is on, want the launch on the switch key")
	}
	if got := envconfig.APIKey(); got != "sk-fallback-from-env" {
		t.Fatal("APIKey() does not resolve to the env key")
	}
	if !strings.Contains(stderr, "warning: device key could not refresh") {
		t.Errorf("stderr = %q, want the fallback warning", stderr)
	}
}

// The helper on the same cache prints nothing on stdout and names the expired
// sign-in, where it used to print the cached token.
func TestAuthTokenCachedTokenPastTheDeadlineNamesTheExpiredSignIn(t *testing.T) {
	home := useTempHome(t)
	writeDeviceKey(t, home)
	writePastDeadlineToken(t, home)
	t.Setenv(envconfig.KeyEnvVar, "")
	envconfig.SetAPIKey("")
	envconfig.SetConfigAPIKey("")
	srv := stubserver.NewServer(stubserver.WithDeviceSignInExpired())
	t.Cleanup(srv.Close)

	out, err := runAuthToken(t, srv.URL)
	if err == nil || err.Error() != expiredSignInMessage {
		t.Fatalf("stdout = %q, err = %v; want %q", out, err, expiredSignInMessage)
	}
	if out != "" {
		t.Fatalf("stdout = %q, want nothing: the harness reads it as the credential", out)
	}
}

// expiredSignInSandbox builds a home that holds a device key and a token cache
// past its sign-in deadline, with no switch key anywhere, and a stub Switch
// that refuses every refresh as the Switch does once the deadline has passed.
// It returns the home, the stub's URL and the count of refreshes the stub saw.
func expiredSignInSandbox(t *testing.T) (home, switchURL string, refreshes *atomic.Int32) {
	t.Helper()
	home = t.TempDir()
	writeDeviceKey(t, home)
	writePastDeadlineToken(t, home)
	refreshes = &atomic.Int32{}
	srv := stubserver.NewServer(
		stubserver.WithDeviceSignInExpired(),
		stubserver.WithRequestLog(func(r stubserver.Request) {
			if r.Path == "/v1/cli/token" {
				refreshes.Add(1)
			}
		}),
	)
	t.Cleanup(srv.Close)
	return home, srv.URL, refreshes
}

// runPrizmalWithHome runs the built binary with home as its home and nothing
// else inherited: no switch key, no Switch URL and no terminal on stdin.
func runPrizmalWithHome(t *testing.T, prizmalBin, home string, extraEnv []string, args ...string) (exitCode int, stdout, stderr string) {
	t.Helper()
	cmd := exec.Command(prizmalBin, args...)
	cmd.Stdin = nil
	cmd.Env = append(append(homeEnv(home), "PATH="+os.Getenv("PATH"), "PRIZMAL_ENV=testing"), extraEnv...)
	var out, errOut strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &errOut
	if err := cmd.Run(); err != nil {
		exitErr, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatalf("run prizmal: %v", err)
		}
		exitCode = exitErr.ExitCode()
	}
	return exitCode, out.String(), errOut.String()
}

// TestExpiredSignInStopsTheLaunchBeforeTheHarness is the report. A launch found
// a cached token with most of its life left and a sign-in deadline already
// passed. It started Claude Code, the helper then failed on every refresh, and
// Claude Code blamed the selected model. The launch must ask the Switch, stop on
// its refusal, name the expired sign-in, and never start the harness.
func TestExpiredSignInStopsTheLaunchBeforeTheHarness(t *testing.T) {
	if testing.Short() {
		t.Skip("subprocess test in short mode")
	}
	if runtime.GOOS == "windows" {
		t.Skip("recorder is a POSIX shell script")
	}
	prizmalBin := buildPrizmalTestBinary(t)
	home, switchURL, refreshes := expiredSignInSandbox(t)

	binDir := filepath.Join(home, "bin")
	expDir := filepath.Join(home, "expectations")
	for _, dir := range []string{binDir, expDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(binDir, "claude"), recorderScriptBytes, 0o755); err != nil {
		t.Fatal(err)
	}

	exitCode, stdout, stderr := runPrizmalWithHome(t, prizmalBin, home,
		[]string{
			"PATH=" + binDir + string(filepath.ListSeparator) + os.Getenv("PATH"),
			"GATE_EXP_DIR=" + expDir,
		},
		"--yes", "--url", switchURL, "--model", "frontier", "claude", "-p", "hello")

	if _, err := os.Stat(filepath.Join(expDir, "claude.called")); err == nil {
		t.Errorf("the harness started on an expired sign-in\nstdout: %s\nstderr: %s", stdout, stderr)
	}
	if exitCode == 0 {
		t.Errorf("the launch exited 0 on an expired sign-in\nstdout: %s\nstderr: %s", stdout, stderr)
	}
	if !strings.Contains(stderr, "error: "+expiredSignInMessage) {
		t.Errorf("stderr must name the expired sign-in and prizmal login\nstderr: %s", stderr)
	}
	if refreshes.Load() == 0 {
		t.Error("the launch never asked the Switch for a token: it took the cached one")
	}
}

// TestAuthTokenFailuresNameTheCauseOnStderr runs the helper the way a harness
// does, as a process whose stdout is the credential, for every way it can fail.
// Each failure exits non-zero, prints nothing on stdout, and names its cause and
// its fix on stderr as one plain line. A harness prints that line inside its
// own helper-failed message, where a colour code arrives as stray characters.
func TestAuthTokenFailuresNameTheCauseOnStderr(t *testing.T) {
	if testing.Short() {
		t.Skip("subprocess test in short mode")
	}
	prizmalBin := buildPrizmalTestBinary(t)

	// A port nothing listens on, for the Switch that cannot be reached.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	unreachable := "http://" + listener.Addr().String()
	_ = listener.Close()

	for _, tc := range []struct {
		name string
		// sandbox returns the home and the Switch URL the helper runs against.
		sandbox func(t *testing.T) (home, switchURL string)
		want    []string
	}{
		{
			name: "cached token past the sign-in deadline",
			sandbox: func(t *testing.T) (string, string) {
				home, url, _ := expiredSignInSandbox(t)
				return home, url
			},
			want: []string{"sign-in expired", "prizmal login"},
		},
		{
			name: "the Switch answers REAUTH_REQUIRED",
			sandbox: func(t *testing.T) (string, string) {
				home := t.TempDir()
				writeDeviceKey(t, home)
				srv := stubserver.NewServer(stubserver.WithDeviceSignInExpired())
				t.Cleanup(srv.Close)
				return home, srv.URL
			},
			want: []string{"sign-in expired", "prizmal login"},
		},
		{
			name: "revoked device",
			sandbox: func(t *testing.T) (string, string) {
				home := t.TempDir()
				writeDeviceKey(t, home)
				srv := stubserver.NewServer(stubserver.WithDeviceRevokedFirst())
				t.Cleanup(srv.Close)
				return home, srv.URL
			},
			want: []string{"revoked", "prizmal login"},
		},
		{
			name: "device the Switch does not know",
			sandbox: func(t *testing.T) (string, string) {
				home := t.TempDir()
				writeDeviceKey(t, home)
				srv := stubserver.NewServer()
				t.Cleanup(srv.Close)
				return home, srv.URL
			},
			want: []string{"not authorized", "prizmal login"},
		},
		{
			name: "no device key",
			sandbox: func(t *testing.T) (string, string) {
				return t.TempDir(), unreachable
			},
			want: []string{"no device key", "prizmal login"},
		},
		{
			name: "Switch that cannot be reached",
			sandbox: func(t *testing.T) (string, string) {
				home := t.TempDir()
				writeDeviceKey(t, home)
				return home, unreachable
			},
			want: []string{"refresh device token"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, switchURL := tc.sandbox(t)
			exitCode, stdout, stderr := runPrizmalWithHome(t, prizmalBin, home, nil, "auth", "token", "--url", switchURL)
			t.Logf("exit %d, stderr: %s", exitCode, strings.TrimSpace(stderr))
			if exitCode == 0 {
				t.Errorf("the helper exited 0")
			}
			if stdout != "" {
				t.Errorf("stdout = %q, want nothing: the harness reads it as the credential", stdout)
			}
			if !strings.HasPrefix(stderr, "error: ") || strings.Count(stderr, "\n") != 1 || strings.Contains(stderr, "\x1b") {
				t.Errorf("stderr = %q, want one plain line that starts with \"error: \"", stderr)
			}
			for _, want := range tc.want {
				if !strings.Contains(stderr, want) {
					t.Errorf("stderr must contain %q\nstderr: %s", want, stderr)
				}
			}
		})
	}
}
