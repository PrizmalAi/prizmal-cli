package envconfig

import (
	"fmt"
	"strings"
	"testing"
)

// malformedBaseURLs are values an operator can type by mistake: a scheme with
// no host, a host with no scheme, a port with no host, and whitespace inside
// the value. None of them names a host the CLI can dial.
var malformedBaseURLs = []string{
	"http://",
	"https://",
	"http:///v1",
	"http://:8080",
	"switch.example.test",
	"localhost:8080",
	"//switch.example.test",
	"ftp://switch.example.test",
	"https://switch .example.test",
	"https://switch.example.test/v 1",
	"https://switch.example.test?tenant=a",
	"https://switch.example.test#v1",
}

// resetURLs clears every URL source for one test.
func resetURLs(t *testing.T) {
	t.Helper()
	t.Setenv(EnvVar, "")
	SetBaseURL("")
	SetConfigBaseURL("")
	ClearRelay()
	t.Cleanup(func() {
		SetBaseURL("")
		SetConfigBaseURL("")
		ClearRelay()
	})
}

// A URL the operator named never resolves to the production default, from any
// source and through any endpoint shape. The default stands in only when no
// source names a URL. A malformed --url used to keep its rank, beat the
// environment and the config file, and then resolve to the default, so a typo
// sent the operator's key to production.
func TestMalformedBaseURLNeverResolvesToTheDefault(t *testing.T) {
	sources := map[string]func(t *testing.T, v string){
		"--url":       func(_ *testing.T, v string) { SetBaseURL(v) },
		"environment": func(t *testing.T, v string) { t.Setenv(EnvVar, v) },
		"config file": func(_ *testing.T, v string) { SetConfigBaseURL(v) },
	}
	for name, set := range sources {
		for _, raw := range malformedBaseURLs {
			t.Run(name+"/"+raw, func(t *testing.T) {
				resetURLs(t)
				set(t, raw)
				for shape, got := range map[string]string{
					"Host":                Host().String(),
					"ConnectableHost":     ConnectableHost().String(),
					"UnversionedBaseURL":  UnversionedBaseURL(),
					"OpenAIBaseURL":       OpenAIBaseURL(false),
					"OpenAIBaseURL slash": OpenAIBaseURL(true),
					"CatalogURL":          CatalogURL(),
					"Upstream":            UpstreamOpenAIBaseURL(false),
				} {
					if strings.Contains(got, "api.prizmal.ai") {
						t.Errorf("%s = %q: the %s named %q and the endpoint fell back to the default", shape, got, name, raw)
					}
				}
			})
		}
	}
}

// A malformed --url beats a valid $PRIZMAL_SWITCH_URL and config base_url in
// rank, and still never sends a request to the default host.
func TestMalformedFlagOutranksValidSourcesWithoutFallingBack(t *testing.T) {
	resetURLs(t)
	t.Setenv(EnvVar, "http://127.0.0.1:43211")
	SetConfigBaseURL("http://127.0.0.1:43212")
	SetBaseURL("http://")
	if got := OpenAIBaseURL(false); strings.Contains(got, "api.prizmal.ai") {
		t.Fatalf("OpenAIBaseURL() = %q, want anything but the default host", got)
	}
}

// CheckBaseURL refuses each malformed value, and the message names both the
// source and the value, so the operator sees which setting to fix.
func TestCheckBaseURLRefusesMalformedValues(t *testing.T) {
	values := append([]string{"", "   ", "\t"}, malformedBaseURLs...)
	for _, raw := range values {
		t.Run(raw, func(t *testing.T) {
			err := CheckBaseURL(URLSourceFlag, raw)
			if err == nil {
				t.Fatalf("CheckBaseURL(%q) accepted a malformed URL", raw)
			}
			msg := err.Error()
			if !strings.Contains(msg, string(URLSourceFlag)) {
				t.Errorf("error %q does not name the source %q", msg, string(URLSourceFlag))
			}
			if !strings.Contains(msg, fmt.Sprintf("%q", raw)) {
				t.Errorf("error %q does not name the value %q", msg, raw)
			}
		})
	}
}

// A well-formed value passes, and resolves to the host it names. Whitespace
// around the value is trimmed, as every other source of the URL is.
func TestCheckBaseURLAcceptsWellFormedValues(t *testing.T) {
	for _, tc := range []struct{ raw, openAI string }{
		{"https://switch.example.test", "https://switch.example.test/v1"},
		{"https://switch.example.test/", "https://switch.example.test/v1"},
		{"https://switch.example.test/v1", "https://switch.example.test/v1"},
		{"  https://switch.example.test  ", "https://switch.example.test/v1"},
		{"https://switch.example.test\n", "https://switch.example.test/v1"},
		{"HTTPS://switch.example.test", "https://switch.example.test/v1"},
		{"http://localhost:8080", "http://localhost:8080/v1"},
		{"http://127.0.0.1:8080", "http://localhost:8080/v1"},
		{"http://[::1]:8080", "http://[::1]:8080/v1"},
		{"https://switch.example.test/prefix", "https://switch.example.test/prefix/v1"},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			if err := CheckBaseURL(URLSourceEnv, tc.raw); err != nil {
				t.Fatalf("CheckBaseURL(%q) = %v, want it accepted", tc.raw, err)
			}
			resetURLs(t)
			SetBaseURL(tc.raw)
			if got := OpenAIBaseURL(false); got != tc.openAI {
				t.Errorf("OpenAIBaseURL() = %q, want %q", got, tc.openAI)
			}
		})
	}
}

// CheckEnvBaseURL reads $PRIZMAL_SWITCH_URL. An unset or empty variable names
// no URL, which is how a shell unsets one; any other value must be well formed.
func TestCheckEnvBaseURL(t *testing.T) {
	for _, tc := range []struct {
		value string
		ok    bool
	}{
		{"", true},
		{"https://switch.example.test", true},
		{"http://", false},
		{"switch.example.test", false},
		{"   ", false},
	} {
		t.Run(tc.value, func(t *testing.T) {
			t.Setenv(EnvVar, tc.value)
			err := CheckEnvBaseURL()
			if tc.ok && err != nil {
				t.Fatalf("CheckEnvBaseURL() with %q = %v, want nil", tc.value, err)
			}
			if !tc.ok {
				if err == nil {
					t.Fatalf("CheckEnvBaseURL() accepted %q", tc.value)
				}
				if !strings.Contains(err.Error(), string(URLSourceEnv)) {
					t.Errorf("error %q does not name %s", err, URLSourceEnv)
				}
			}
		})
	}
}
