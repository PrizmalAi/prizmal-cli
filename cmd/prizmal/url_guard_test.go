package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

// TestMalformedURLSendsNoRequest is the regression for the defect that sent an
// operator's key to production: `--url http://` is a typo, it keeps its rank
// above $PRIZMAL_SWITCH_URL and the config file, and the endpoint shapes then
// fell back to the default host. So the CLI dialed production while the
// operator believed they had named a Switch.
//
// The subprocess gets a valid $PRIZMAL_SWITCH_URL on a stub server, a
// malformed --url, and a recording proxy in HTTPS_PROXY. Every request the
// binary makes to a non-loopback host goes through that proxy, so a request
// that reaches it is a request that did not go where the operator said.
// Nothing here reaches production: no request may be made at all.
func TestMalformedURLSendsNoRequest(t *testing.T) {
	if testing.Short() {
		t.Skip("subprocess test in short mode")
	}
	if runtime.GOOS == "windows" {
		t.Skip("the harness recorder is a POSIX shell script")
	}
	prizmalBin := buildPrizmalTestBinary(t)

	var proxied, stubbed atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxied.Add(1)
		http.Error(w, "no request may leave this machine", http.StatusForbidden)
	}))
	t.Cleanup(proxy.Close)
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		stubbed.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"gpt-oss:20b"}]}`))
	}))
	t.Cleanup(stub.Close)

	cases := []struct {
		name       string
		args       []string
		flagURL    string
		envURL     string
		configURL  string
		wantSource string
		wantValue  string
	}{
		// The malformed flag outranks a valid $PRIZMAL_SWITCH_URL here, which
		// is the precedence that made the defect silent.
		{name: "flag list", flagURL: "http://", args: []string{"--list"}, wantSource: "--url", wantValue: `"http://"`},
		{name: "flag launch", flagURL: "http://", args: []string{"--yes", "--model", "gpt-oss:20b", "claude"}, wantSource: "--url", wantValue: `"http://"`},
		{name: "environment", envURL: "http://", args: []string{"--list"}, wantSource: "$PRIZMAL_SWITCH_URL", wantValue: `"http://"`},
		{name: "config file", configURL: "switch.example.test", args: []string{"--list"}, wantSource: "base_url", wantValue: `"switch.example.test"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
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
			if tc.configURL != "" {
				writePrizmalBaseURL(t, home, tc.configURL)
			}

			args := tc.args
			if tc.flagURL != "" {
				args = append([]string{"--url", tc.flagURL}, args...)
			}
			cmd := exec.Command(prizmalBin, args...)
			cmd.Env = []string{
				"HOME=" + home,
				"PATH=" + strings.Join([]string{binDir, "/usr/bin", "/bin"}, string(filepath.ListSeparator)),
				"GATE_EXP_DIR=" + expDir,
				// The update check asks no non-loopback Switch under test, so
				// the only request this run can make is the one the defect
				// made, through the proxy.
				"PRIZMAL_ENV=testing",
				"PRIZMAL_SWITCH_URL=" + firstNonEmpty(tc.envURL, stub.URL),
				"PRIZMAL_SWITCH_KEY=sk-from-test",
				"HTTPS_PROXY=" + proxy.URL,
				"HTTP_PROXY=" + proxy.URL,
				"NO_PROXY=",
			}

			var stdout, stderr strings.Builder
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			err := cmd.Run()
			exitCode := 0
			if err != nil {
				exitErr, ok := err.(*exec.ExitError)
				if !ok {
					t.Fatalf("failed to run prizmal: %v", err)
				}
				exitCode = exitErr.ExitCode()
			}

			if exitCode == 0 {
				t.Errorf("a malformed --url must fail; prizmal exited 0\nstdout: %s\nstderr: %s", stdout.String(), stderr.String())
			}
			if !strings.Contains(stderr.String(), tc.wantValue) {
				t.Errorf("the refusal must name the value it refused\nstderr: %s", stderr.String())
			}
			if !strings.Contains(stderr.String(), tc.wantSource) {
				t.Errorf("the refusal must name %s as the source\nstderr: %s", tc.wantSource, stderr.String())
			}
			if got := proxied.Load(); got != 0 {
				t.Errorf("%d request(s) left for a host the operator did not name", got)
			}
			if got := stubbed.Load(); got != 0 {
				t.Errorf("%d request(s) reached the named Switch after the launch was refused", got)
			}
			if _, err := os.Stat(filepath.Join(expDir, "claude.called")); err == nil {
				t.Errorf("the harness ran after a refused URL")
			}
		})
	}
}

// writePrizmalBaseURL writes a config file that names a Switch URL, the source
// a malformed value can also arrive from.
func writePrizmalBaseURL(t *testing.T, home, baseURL string) {
	t.Helper()
	dir := filepath.Join(home, ".prizmal")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	data := []byte(`{"version":1,"base_url":"` + baseURL + `"}`)
	if err := os.WriteFile(filepath.Join(dir, "config.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// firstNonEmpty returns first when it is set, second otherwise.
func firstNonEmpty(first, second string) string {
	if first != "" {
		return first
	}
	return second
}

// The subcommands that do not go through the root command's RunE settle the
// URL themselves, and refuse a malformed --url the same way.
func TestApplyURLPrecedenceRefusesMalformedFlag(t *testing.T) {
	useTempHome(t)
	err := applyURLPrecedence("http://", "", true)
	if err == nil {
		t.Fatal("applyURLPrecedence accepted a malformed --url")
	}
	if !strings.Contains(err.Error(), "--url") || !strings.Contains(err.Error(), `"http://"`) {
		t.Fatalf("error = %q, want it to name --url and its value", err)
	}
	// A flag nobody set is not checked, so the environment and config file
	// still decide the URL.
	if err := applyURLPrecedence("", "", false); err != nil {
		t.Fatalf("applyURLPrecedence with no --url = %v, want nil", err)
	}
}
