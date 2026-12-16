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

// expiredSignInSwitch answers every refresh as a Switch whose record of the
// device's sign-in expired, and counts the refreshes it received.
func expiredSignInSwitch(t *testing.T) (url string, refreshes *atomic.Int32) {
	t.Helper()
	refreshes = &atomic.Int32{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		refreshes.Add(1)
		reauthRequired(w)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, refreshes
}

// failingSwitch answers every refresh with status and no verdict about the
// device: a throttle, an outage or a server error.
func failingSwitch(t *testing.T, status int) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// helperTokenWithCache runs HelperToken for a new device key against the Switch
// at url, with cached as what the token cache holds. The wait for the refresh
// throttle returns at once.
func helperTokenWithCache(t *testing.T, url string, now time.Time, cached *CachedToken) (string, *CachedToken, error) {
	t.Helper()
	key, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	return HelperToken(NewClient(url), key, now, TokenCache{
		Dir:   t.TempDir(),
		Load:  func() *CachedToken { return cached },
		Sleep: func(time.Duration) {},
	})
}

// TestHelperAsksTheSwitchOnceTheSignInDeadlinePassed is the launch that ran on
// an expired sign-in. The cached token had most of its life left, so the helper
// printed it without a refresh, and the harness started with a credential that
// stopped working minutes later. A cached token past its deadline is never
// reused: the Switch is asked, and its refusal is the answer.
func TestHelperAsksTheSwitchOnceTheSignInDeadlinePassed(t *testing.T) {
	now := time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)

	url, refreshes := expiredSignInSwitch(t)
	got, _, err := helperTokenWithCache(t, url, now, pastDeadlineCache(now))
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

	got, ct, err := helperTokenWithCache(t, srv.URL, now, pastDeadlineCache(now))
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
			got, _, err := helperTokenWithCache(t, failingSwitch(t, tc.status), now, pastDeadlineCache(now))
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

	got, _, err := helperTokenWithCache(t, url, now, pastDeadlineCache(now))
	if !errors.Is(err, ErrReauthRequired) || got != "" {
		t.Fatalf("token = %q, err = %v; want ErrReauthRequired and no token", got, err)
	}
}

// A refresh attempt takes time, and the deadline can pass while the Switch
// stalls. The cached token is printed at the end of that attempt, so its
// sign-in deadline is read there too, as its expiry is: a deadline inside the
// time a failed refresh can take has passed by the time the token would be
// used.
func TestHelperReadsTheDeadlineAtTheEndOfAFailedRefresh(t *testing.T) {
	now := time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)
	attempt := 2 * refreshTimeout
	for _, tc := range []struct {
		name      string
		deadline  time.Duration
		wantToken bool
	}{
		{"a second ahead", time.Second, false},
		{"at the end of the attempt", attempt, false},
		{"a second after the attempt", attempt + time.Second, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Four minutes of a ten-minute token are left, so the helper asks
			// for a new one and holds this one in case the Switch fails.
			cached := &CachedToken{
				Token:        "pz-d-dt-cached",
				Expiry:       now.Add(4 * time.Minute),
				LifetimeSecs: 600,
				ReauthBy:     ptr(now.Add(tc.deadline)),
			}
			got, _, err := helperTokenWithCache(t, failingSwitch(t, http.StatusServiceUnavailable), now, cached)
			if tc.wantToken {
				if err != nil || got != cached.Token {
					t.Fatalf("token = %q, err = %v; want the cached token", got, err)
				}
				return
			}
			if !errors.Is(err, ErrReauthRequired) || got != "" {
				t.Fatalf("token = %q, err = %v; want ErrReauthRequired and no token", got, err)
			}
		})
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

			url, refreshes := expiredSignInSwitch(t)
			got, _, err := helperTokenWithCache(t, url, now, cached)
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
