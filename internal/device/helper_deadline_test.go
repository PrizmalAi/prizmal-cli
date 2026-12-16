package device

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// pastDeadlineCache is the cache a launch found after the sign-in deadline: the
// token has most of its ten minutes left, and the deadline its refresh reported
// passed an hour ago.
func pastDeadlineCache(now time.Time) *CachedToken {
	return &CachedToken{
		Token:        "pz-d-dt-past-deadline",
		Expiry:       now.Add(9 * time.Minute),
		LifetimeSecs: 600,
		ReauthBy:     ptr(now.Add(-time.Hour)),
	}
}

// TestHelperAsksTheSwitchOnceTheSignInDeadlinePassed is the launch that ran on
// an expired sign-in. The cached token had most of its life left, so the helper
// printed it without a refresh, and the harness started with a credential that
// stopped working minutes later. A cached token past its deadline is never
// reused: the Switch is asked, and its refusal is the answer.
func TestHelperAsksTheSwitchOnceTheSignInDeadlinePassed(t *testing.T) {
	now := time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)

	var refreshes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		refreshes.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"code":"REAUTH_REQUIRED"}}`))
	}))
	defer srv.Close()

	key, _ := GenerateKey()
	got, _, err := HelperToken(NewClient(srv.URL), key, now,
		TokenCache{Dir: t.TempDir(), Load: func() *CachedToken { return pastDeadlineCache(now) }})
	if !errors.Is(err, ErrReauthRequired) {
		t.Fatalf("token = %q, err = %v; want ErrReauthRequired and no token", got, err)
	}
	if got != "" {
		t.Fatalf("token = %q, want nothing printed past the sign-in deadline", got)
	}
	if n := refreshes.Load(); n != 1 {
		t.Fatalf("refreshes = %d, want 1: the Switch must be asked", n)
	}
}

// A deadline that passed in the cache may have moved since: an approval that
// landed after the login stopped waiting for it. The refresh then succeeds, and
// its token and its later deadline replace the cache.
func TestHelperPastTheDeadlineTakesTheTokenOfAReapprovedDevice(t *testing.T) {
	now := time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)
	later := now.Add(7 * 24 * time.Hour)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"device_token":"pz-d-dt-reapproved","expires_in":600,"reauth_by":"` +
			later.Format(time.RFC3339) + `"}`))
	}))
	defer srv.Close()

	key, _ := GenerateKey()
	got, ct, err := HelperToken(NewClient(srv.URL), key, now,
		TokenCache{Dir: t.TempDir(), Load: func() *CachedToken { return pastDeadlineCache(now) }})
	if err != nil {
		t.Fatalf("HelperToken: %v", err)
	}
	if got != "pz-d-dt-reapproved" {
		t.Fatalf("token = %q, want the one the refresh returned", got)
	}
	if ct.ReauthBy == nil || !ct.ReauthBy.Equal(later) {
		t.Fatalf("cache deadline = %v, want %v", ct.ReauthBy, later)
	}
}

// Past the deadline, only a refresh that succeeds gives a credential. A refresh
// that fails without a verdict leaves the device's own record standing, so the
// helper reports the expired sign-in. It never prints the cached token, and it
// never reports the throttle or the outage as the cause.
func TestHelperPastTheDeadlineNeverPrintsTheCachedToken(t *testing.T) {
	now := time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name   string
		status int
	}{
		{"throttled", http.StatusTooManyRequests},
		{"unavailable", http.StatusServiceUnavailable},
		{"server error", http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
			}))
			defer srv.Close()

			key, _ := GenerateKey()
			got, _, err := HelperToken(NewClient(srv.URL), key, now, TokenCache{
				Dir:   t.TempDir(),
				Load:  func() *CachedToken { return pastDeadlineCache(now) },
				Sleep: func(time.Duration) {},
			})
			if !errors.Is(err, ErrReauthRequired) {
				t.Fatalf("token = %q, err = %v; want ErrReauthRequired", got, err)
			}
			if got != "" {
				t.Fatalf("token = %q, want nothing printed past the sign-in deadline", got)
			}
		})
	}
}

// A Switch that cannot be reached gives no verdict either, and the answer is
// the same: the sign-in expired.
func TestHelperPastTheDeadlineWithNoSwitchReportsTheExpiredSignIn(t *testing.T) {
	now := time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := srv.URL
	srv.Close()

	key, _ := GenerateKey()
	got, _, err := HelperToken(NewClient(url), key, now,
		TokenCache{Dir: t.TempDir(), Load: func() *CachedToken { return pastDeadlineCache(now) }})
	if !errors.Is(err, ErrReauthRequired) || got != "" {
		t.Fatalf("token = %q, err = %v; want ErrReauthRequired and no token", got, err)
	}
}

// The deadline is the first instant the sign-in is expired, the reading auth
// status gives. A deadline still ahead leaves the reuse path as it was: the
// cached token is printed with no refresh.
func TestSignInExpiredAtTheDeadline(t *testing.T) {
	now := time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name     string
		deadline *time.Time
		want     bool
	}{
		{"no deadline", nil, false},
		{"a second ahead", ptr(now.Add(time.Second)), false},
		{"at the deadline", ptr(now), true},
		{"a second past", ptr(now.Add(-time.Second)), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cached := &CachedToken{Token: "pz-d-dt-cached", Expiry: now.Add(9 * time.Minute), ReauthBy: tc.deadline}
			if got := cached.SignInExpired(now); got != tc.want {
				t.Fatalf("SignInExpired = %v, want %v", got, tc.want)
			}

			var refreshes atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				refreshes.Add(1)
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":{"code":"REAUTH_REQUIRED"}}`))
			}))
			defer srv.Close()

			key, _ := GenerateKey()
			got, _, err := HelperToken(NewClient(srv.URL), key, now,
				TokenCache{Dir: t.TempDir(), Load: func() *CachedToken { return cached }})
			if tc.want {
				if !errors.Is(err, ErrReauthRequired) || got != "" {
					t.Fatalf("token = %q, err = %v; want ErrReauthRequired and no token", got, err)
				}
				return
			}
			if err != nil || got != cached.Token || refreshes.Load() != 0 {
				t.Fatalf("token = %q, err = %v, refreshes = %d; want the cached token and no refresh",
					got, err, refreshes.Load())
			}
		})
	}
}

// A nil cache has no sign-in to expire.
func TestSignInExpiredOnANilCache(t *testing.T) {
	var cached *CachedToken
	if cached.SignInExpired(time.Now()) {
		t.Fatal("a nil cache reported an expired sign-in")
	}
}
