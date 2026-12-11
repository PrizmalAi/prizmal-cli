package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/PrizmalAi/prizmal-cli/internal/device"
	"github.com/PrizmalAi/prizmal-cli/internal/envconfig"
)

var statusNow = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

// seedApproval writes a device key and a token cache whose sign-in deadline is
// d away from statusNow. A zero d with none set writes a cache with no deadline.
func seedApproval(t *testing.T, home string, deadline *time.Time) {
	t.Helper()
	writeDeviceKey(t, home)
	ct := &device.CachedToken{Token: "pz-d-dt-status", Expiry: statusNow.Add(10 * time.Minute), ReauthBy: deadline}
	if err := ct.Save(); err != nil {
		t.Fatal(err)
	}
}

func runStatus(t *testing.T, profile string, asJSON bool) (string, int) {
	t.Helper()
	var out, errOut strings.Builder
	code := runAuthStatus(&out, &errOut, authStatusOptions{profile: profile, json: asJSON, now: statusNow})
	return out.String(), code
}

// The deadline parses from the token cache and prints, in RFC 3339 like the
// "Re-approve before" line a login prints.
func TestAuthStatusPrintsTheDeadline(t *testing.T) {
	home := useTempHome(t)
	deadline := statusNow.Add(72 * time.Hour)
	seedApproval(t, home, &deadline)

	out, code := runStatus(t, "", false)
	if code != 0 {
		t.Fatalf("exit = %d, want 0; output:\n%s", code, out)
	}
	if !strings.Contains(out, "This device is approved until 2026-12-13T12:00:00Z.") {
		t.Fatalf("output does not carry the deadline:\n%s", out)
	}
	if strings.Contains(out, "\x1b[") {
		t.Fatalf("output carries colour codes, which a script cannot read:\n%q", out)
	}
}

// The documented JSON object: a stable approved_until field for the deadline,
// the state, the profile and the seconds left.
func TestAuthStatusJSONFields(t *testing.T) {
	home := useTempHome(t)
	deadline := statusNow.Add(72*time.Hour + 30*time.Second)
	seedApproval(t, home, &deadline)

	out, code := runStatus(t, "", true)
	if code != 0 {
		t.Fatalf("exit = %d, want 0; output:\n%s", code, out)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("output is not one JSON object: %v\n%s", err, out)
	}
	want := map[string]any{
		"profile":           "default",
		"state":             "approved",
		"approved_until":    "2026-12-13T12:00:30Z",
		"seconds_remaining": float64(72*3600 + 30),
	}
	if len(got) != len(want) {
		t.Fatalf("fields = %v, want exactly %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %v, want %v", k, got[k], v)
		}
	}
}

// A sign-in the directory manages has no deadline: approved, with null fields.
func TestAuthStatusWithoutADeadline(t *testing.T) {
	home := useTempHome(t)
	seedApproval(t, home, nil)

	out, code := runStatus(t, "", false)
	if code != 0 || !strings.Contains(out, "no sign-in deadline") {
		t.Fatalf("exit = %d, output:\n%s", code, out)
	}
	out, code = runStatus(t, "", true)
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil || code != 0 {
		t.Fatalf("exit = %d, err = %v, output:\n%s", code, err, out)
	}
	if got["state"] != "approved" || got["approved_until"] != nil || got["seconds_remaining"] != nil {
		t.Fatalf("fields = %v, want approved with null deadline fields", got)
	}
}

// With no stored approval the command says so, exits 2 (doctor's failure code)
// and still prints the JSON object, so a script reads the state either way.
func TestAuthStatusWithNoApproval(t *testing.T) {
	useTempHome(t)

	out, code := runStatus(t, "", false)
	if code != 2 {
		t.Fatalf("exit = %d, want 2", code)
	}
	if !strings.Contains(out, "no approved device sign-in") || !strings.Contains(out, "prizmal login") {
		t.Fatalf("output does not say so and name the repair:\n%s", out)
	}

	out, code = runStatus(t, "", true)
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, out)
	}
	if code != 2 || got["state"] != "not_signed_in" || got["approved_until"] != nil {
		t.Fatalf("exit = %d, fields = %v", code, got)
	}
}

// A key with no token cache was never approved here: the same answer.
func TestAuthStatusKeyWithoutAToken(t *testing.T) {
	home := useTempHome(t)
	writeDeviceKey(t, home)
	if _, code := runStatus(t, "", false); code != 2 {
		t.Fatalf("exit = %d, want 2", code)
	}
}

// A deadline in the past is reported as expired, with the deadline, and exits 2.
func TestAuthStatusExpired(t *testing.T) {
	home := useTempHome(t)
	deadline := statusNow.Add(-2 * time.Hour)
	seedApproval(t, home, &deadline)

	out, code := runStatus(t, "", false)
	if code != 2 || !strings.Contains(out, "expired at 2026-12-10T10:00:00Z") || !strings.Contains(out, "prizmal login --reapprove") {
		t.Fatalf("exit = %d, output:\n%s", code, out)
	}
	out, _ = runStatus(t, "", true)
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if got["state"] != "expired" || got["approved_until"] != "2026-12-10T10:00:00Z" || got["seconds_remaining"] != float64(-7200) {
		t.Fatalf("fields = %v", got)
	}
}

// A profile the file does not hold means no check ran: exit 3, nothing on stdout.
func TestAuthStatusUnknownProfile(t *testing.T) {
	useTempHome(t)
	out, code := runStatus(t, "staging", true)
	if code != 3 || out != "" {
		t.Fatalf("exit = %d, stdout = %q, want 3 and nothing", code, out)
	}
}

// An unreadable token cache is exit 3 as well: the command cannot say.
func TestAuthStatusUnreadableCache(t *testing.T) {
	home := useTempHome(t)
	writeDeviceKey(t, home)
	if err := os.WriteFile(filepath.Join(home, ".prizmal", device.TokenFileName), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, code := runStatus(t, "", true); code != 3 || out != "" {
		t.Fatalf("exit = %d, stdout = %q, want 3 and nothing", code, out)
	}
}

// The command is a pure read: it dials nothing even when the Switch is
// reachable and the token is stale, it mints no key, and it leaves every file
// as it found it.
func TestAuthStatusIsAPureRead(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits++ }))
	defer srv.Close()

	for _, tc := range []struct {
		name string
		seed func(home string)
	}{
		{"no key", func(string) {}},
		{"expired token", func(home string) {
			d := statusNow.Add(-time.Hour)
			seedApproval(t, home, &d)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := useTempHome(t)
			t.Setenv(envconfig.EnvVar, srv.URL)
			tc.seed(home)
			before := snapshotDir(t, filepath.Join(home, ".prizmal"))

			runStatus(t, "", false)
			runStatus(t, "", true)

			if hits != 0 {
				t.Fatalf("the command sent %d requests to the Switch", hits)
			}
			if after := snapshotDir(t, filepath.Join(home, ".prizmal")); after != before {
				t.Fatalf("the command changed ~/.prizmal:\nbefore:\n%s\nafter:\n%s", before, after)
			}
		})
	}
}

// snapshotDir lists every file under dir with its content, so a test can prove
// a command left a directory as it was. A missing directory snapshots empty.
func snapshotDir(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	_ = filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		data, _ := os.ReadFile(path)
		b.WriteString(path + "\n" + string(data) + "\n")
		return nil
	})
	return b.String()
}

// The command registers under auth, takes --json and --profile, and its help
// says what the exit codes mean.
func TestAuthStatusIsRegistered(t *testing.T) {
	auth := deviceCommands()[1]
	status, _, err := auth.Find([]string{"status"})
	if err != nil || status.Name() != "status" {
		t.Fatalf("auth has no status command: %v", err)
	}
	for _, flag := range []string{"json", "profile"} {
		if status.Flags().Lookup(flag) == nil {
			t.Errorf("auth status does not register --%s", flag)
		}
	}
	for _, want := range []string{"approved_until", "no network", "browser", "exits 0", "2", "3"} {
		if !strings.Contains(status.Long, want) {
			t.Errorf("auth status help does not say %q:\n%s", want, status.Long)
		}
	}
}
