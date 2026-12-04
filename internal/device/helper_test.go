package device

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestHelperReusesCachedTokenWithFiveMinutesLeft(t *testing.T) {
	now := time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)
	// At least CacheMargin(DefaultTokenLifetime), 5m, remains.
	cached := &CachedToken{Token: "pz-d-dt-cached", Expiry: now.Add(5*time.Minute + time.Second)}

	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	key, _ := GenerateKey()
	got, out, err := HelperToken(NewClient(srv.URL), key, now,
		TokenCache{Dir: t.TempDir(), Load: func() *CachedToken { return cached }})
	if err != nil {
		t.Fatalf("HelperToken: %v", err)
	}
	if got != cached.Token {
		t.Fatalf("token = %q, want the cached one", got)
	}
	if out != cached {
		t.Fatal("the cache was replaced")
	}
	if hits != 0 {
		t.Fatalf("refreshed %d times despite a valid cached token", hits)
	}
}

func TestHelperRefreshesWhenTokenNearlyExpired(t *testing.T) {
	now := time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)
	cached := &CachedToken{Token: "pz-d-dt-old", Expiry: now.Add(4 * time.Minute)}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"device_token":"pz-d-dt-fresh","expires_in":600}`))
	}))
	defer srv.Close()

	key, _ := GenerateKey()
	got, ct, err := HelperToken(NewClient(srv.URL), key, now,
		TokenCache{Dir: t.TempDir(), Load: func() *CachedToken { return cached }})
	if err != nil {
		t.Fatalf("HelperToken: %v", err)
	}
	if got != "pz-d-dt-fresh" {
		t.Fatalf("token = %q, want the fresh one", got)
	}
	if ct.Token != "pz-d-dt-fresh" || !ct.Expiry.Equal(now.Add(10*time.Minute)) {
		t.Fatalf("cache = %+v, want the fresh token and expiry", ct)
	}
}

func TestHelper503FallsBackToUnexpiredCache(t *testing.T) {
	now := time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)
	// Less than the margin left, so the helper tries to refresh...
	cached := &CachedToken{Token: "pz-d-dt-still-good", Expiry: now.Add(2 * time.Minute)}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":{"code":"UNAVAILABLE"}}`))
	}))
	defer srv.Close()

	key, _ := GenerateKey()
	got, _, err := HelperToken(NewClient(srv.URL), key, now,
		TokenCache{Dir: t.TempDir(), Load: func() *CachedToken { return cached }})
	if err != nil {
		t.Fatalf("HelperToken: %v", err)
	}
	// ...but it has not expired, so the helper prints it rather than break.
	if got != cached.Token {
		t.Fatalf("token = %q, want the still-valid cached token", got)
	}
}

func TestHelperPropagatesReauthRequired(t *testing.T) {
	now := time.Now()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"code":"REAUTH_REQUIRED"}}`))
	}))
	defer srv.Close()

	key, _ := GenerateKey()
	_, _, err := HelperToken(NewClient(srv.URL), key, now,
		TokenCache{Dir: t.TempDir(), Load: func() *CachedToken { return nil }})
	if err != ErrReauthRequired {
		t.Fatalf("err = %v, want ErrReauthRequired", err)
	}
}

func TestValidHelperOutput(t *testing.T) {
	if !ValidHelperOutput("pz-d-dt-abc.def") {
		t.Fatal("a normal token was refused")
	}
	if ValidHelperOutput("") {
		t.Fatal("an empty token was accepted")
	}
	if ValidHelperOutput("has\nnewline") {
		t.Fatal("a non-printable token was accepted")
	}
	if ValidHelperOutput(strings.Repeat("a", MaxHelperOutput+1)) {
		t.Fatal("a token over the 16384-character limit was accepted")
	}
	if !ValidHelperOutput(strings.Repeat("a", MaxHelperOutput)) {
		t.Fatal("a token exactly at the limit was refused")
	}
}

func TestReauthWarning(t *testing.T) {
	now := time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)
	if got := ReauthWarning(nil, now); got != "" {
		t.Fatalf("a nil deadline warned: %q", got)
	}
	if got := ReauthWarning(ptr(now.Add(48*time.Hour)), now); got != "" {
		t.Fatalf("a deadline 48h out warned too early: %q", got)
	}
	deadline := now.Add(20 * time.Hour)
	if got := ReauthWarning(&deadline, now); !strings.Contains(got, deadline.UTC().Format("2006-01-02 15:04 UTC")) {
		t.Errorf("warning %q does not name the deadline", got)
	}
	if got := ReauthWarning(ptr(now.Add(20*time.Hour)), now); !strings.Contains(got, "prizmal login") {
		t.Fatalf("a deadline 20h out did not warn: %q", got)
	}
	if got := ReauthWarning(ptr(now.Add(90*time.Minute)), now); !strings.Contains(got, "1 hour") {
		t.Fatalf("a 90-minute deadline = %q, want an hours count", got)
	}
	// A deadline already past gets its own sentence: "expires in less than an
	// hour (already due)" contradicts itself, so the expired case says due
	// outright.
	if got := ReauthWarning(ptr(now.Add(-time.Hour)), now); !strings.Contains(got, "past its deadline") || strings.Contains(got, "expires in") {
		t.Fatalf("an expired deadline = %q, want the due sentence without the expiry phrasing", got)
	}
}

func ptr(t time.Time) *time.Time { return &t }

func TestReauthWarningNamesReapprove(t *testing.T) {
	now := time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)
	for _, deadline := range []time.Time{now.Add(20 * time.Hour), now.Add(-time.Hour)} {
		if got := ReauthWarning(ptr(deadline), now); !strings.Contains(got, "prizmal login --reapprove") {
			t.Fatalf("warning for %v does not name prizmal login --reapprove: %q", deadline, got)
		}
	}
}

// The reuse margin is half the token's own lifetime, read from expires_in, so a
// shorter or longer lifetime moves it. The cache records the lifetime the last
// refresh reported.
func TestHelperMarginFollowsTheCachedLifetime(t *testing.T) {
	now := time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"device_token":"pz-d-dt-fresh","expires_in":120}`))
	}))
	defer srv.Close()
	key, _ := GenerateKey()

	cases := []struct {
		name        string
		lifetimeSec int64
		left        time.Duration
		wantReuse   bool
	}{
		{"120s token with 61s left is reused", 120, 61 * time.Second, true},
		{"120s token with 59s left is refreshed", 120, 59 * time.Second, false},
		{"1200s token with 599s left is refreshed", 1200, 599 * time.Second, false},
		{"1200s token with 601s left is reused", 1200, 601 * time.Second, true},
		{"a cache with no lifetime keeps the 10 minute default", 0, 5*time.Minute + time.Second, true},
		{"a cache with no lifetime refreshes under half of 10 minutes", 0, 4 * time.Minute, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cached := &CachedToken{Token: "pz-d-dt-cached", Expiry: now.Add(tc.left), LifetimeSecs: tc.lifetimeSec}
			got, _, err := HelperToken(NewClient(srv.URL), key, now,
				TokenCache{Dir: t.TempDir(), Load: func() *CachedToken { return cached }})
			if err != nil {
				t.Fatalf("HelperToken: %v", err)
			}
			if reused := got == cached.Token; reused != tc.wantReuse {
				t.Fatalf("reused = %v, want %v (token %q)", reused, tc.wantReuse, got)
			}
		})
	}
}

func TestHelperRecordsTheLifetimeTheServerReports(t *testing.T) {
	now := time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"device_token":"pz-d-dt-fresh","expires_in":300}`))
	}))
	defer srv.Close()
	key, _ := GenerateKey()

	_, ct, err := HelperToken(NewClient(srv.URL), key, now,
		TokenCache{Dir: t.TempDir(), Load: func() *CachedToken { return nil }})
	if err != nil {
		t.Fatalf("HelperToken: %v", err)
	}
	if ct.Lifetime() != 5*time.Minute {
		t.Fatalf("cached lifetime = %v, want 5m0s from expires_in", ct.Lifetime())
	}
	if (&CachedToken{}).Lifetime() != DefaultTokenLifetime {
		t.Fatalf("a cache with no recorded lifetime must report DefaultTokenLifetime")
	}
}

// A hostile or buggy expires_in cannot wrap a duration or shrink the harness
// interval below what the 30-second refresh throttle allows.
func TestLifetimeIsClamped(t *testing.T) {
	cases := []struct {
		secs int64
		want time.Duration
	}{
		{0, DefaultTokenLifetime},
		{-5, DefaultTokenLifetime},
		{2, MinTokenLifetime},
		{600, 10 * time.Minute},
		{10_000_000_000, MaxTokenLifetime},
	}
	for _, tc := range cases {
		if got := (&CachedToken{LifetimeSecs: tc.secs}).Lifetime(); got != tc.want {
			t.Errorf("Lifetime() for lifetime_secs %d = %v, want %v", tc.secs, got, tc.want)
		}
	}
}

func TestRefreshCapsAnAbsurdExpiresIn(t *testing.T) {
	now := time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"device_token":"pz-d-dt-fresh","expires_in":20000000000}`))
	}))
	defer srv.Close()
	key, _ := GenerateKey()

	tok, err := NewClient(srv.URL).Refresh(key, now)
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if tok.ExpiresIn != MaxTokenLifetime || !tok.Expiry.Equal(now.Add(MaxTokenLifetime)) {
		t.Fatalf("token = %+v, want the lifetime capped at %v", tok, MaxTokenLifetime)
	}
}

// Every writer of the token cache records the lifetime, so a login token is
// sized the same way a refreshed one is.
func TestTokenCachedKeepsTheLifetime(t *testing.T) {
	now := time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)
	tok := &Token{Value: "pz-d-dt-x", ExpiresIn: 2 * time.Minute, Expiry: now.Add(2 * time.Minute)}
	ct := tok.Cached()
	if ct.Token != tok.Value || !ct.Expiry.Equal(tok.Expiry) || ct.Lifetime() != 2*time.Minute {
		t.Fatalf("Cached() = %+v, want the token, its expiry and a 2 minute lifetime", ct)
	}
}

// TestHelperConcurrentRefreshesShareOneToken is the failure seen on a machine
// where several sessions ask for their key at once: the switch grants one
// refresh per 30 seconds, the winner's response is still in flight past a
// loser's one-second wait, and every loser must still print the winner's
// token rather than exit.
func TestHelperConcurrentRefreshesShareOneToken(t *testing.T) {
	now := time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)
	var attempts, wins atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) > 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"code":"CONFLICT"}}`))
			return
		}
		// The winner stays in flight past a loser's one-second sleep, so a
		// loser cannot see the cache unless refreshes are serialised.
		time.Sleep(2 * time.Second)
		wins.Add(1)
		_, _ = w.Write([]byte(`{"device_token":"pz-d-dt-winner","expires_in":600}`))
	}))
	defer srv.Close()

	dir := t.TempDir()
	load := func() *CachedToken {
		ct, err := loadCachedTokenFrom(dir)
		if err != nil {
			return nil
		}
		return ct
	}
	key, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	client := NewClient(srv.URL)

	const helpers = 4
	tokens := make([]string, helpers)
	errs := make([]error, helpers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < helpers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			tok, _, err := HelperToken(client, key, now, TokenCache{Dir: dir, Load: load})
			tokens[i], errs[i] = tok, err
		}(i)
	}
	close(start)
	wg.Wait()

	for i := range tokens {
		if errs[i] != nil {
			t.Fatalf("helper %d failed with a usable token in flight: %v", i, errs[i])
		}
		if tokens[i] != "pz-d-dt-winner" {
			t.Fatalf("helper %d printed %q, want the winner's token", i, tokens[i])
		}
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("the switch saw %d refreshes, want 1", got)
	}
	if got := wins.Load(); got != 1 {
		t.Fatalf("the switch granted %d refreshes, want 1", got)
	}
}

// TestHelperConnectionErrorFallsBackToUnexpiredCache pins the other half of
// the failure: an unreachable Switch is no verdict about the credential, so a
// cached token that has not expired is printed instead of breaking the
// session.
func TestHelperConnectionErrorFallsBackToUnexpiredCache(t *testing.T) {
	now := time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)
	// Under the reuse margin, so the helper tries to refresh...
	cached := &CachedToken{Token: "pz-d-dt-still-good", Expiry: now.Add(2 * time.Minute)}

	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := srv.URL
	srv.Close() // every request fails to connect

	key, _ := GenerateKey()
	got, _, err := HelperToken(NewClient(url), key, now,
		TokenCache{Dir: t.TempDir(), Load: func() *CachedToken { return cached }})
	if err != nil {
		t.Fatalf("HelperToken: %v", err)
	}
	// ...but it has not expired, so it is still a credential.
	if got != cached.Token {
		t.Fatalf("token = %q, want the unexpired cached token", got)
	}
}

// TestHelper429FallsBackToUnexpiredCache keeps the throttle covered: the
// switch is not judging the credential, so a token that has not expired is
// printed.
func TestHelper429FallsBackToUnexpiredCache(t *testing.T) {
	now := time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)
	cached := &CachedToken{Token: "pz-d-dt-still-good", Expiry: now.Add(2 * time.Minute)}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"code":"CONFLICT"}}`))
	}))
	defer srv.Close()

	key, _ := GenerateKey()
	got, _, err := HelperToken(NewClient(srv.URL), key, now, TokenCache{
		Dir:   t.TempDir(),
		Load:  func() *CachedToken { return cached },
		Sleep: func(time.Duration) {},
	})
	if err != nil {
		t.Fatalf("HelperToken: %v", err)
	}
	if got != cached.Token {
		t.Fatalf("token = %q, want the unexpired cached token", got)
	}
}

// TestHelperRevokedFailsWithUnexpiredCache is the boundary the fallback must
// not cross: a revoked device is a verdict about the credential, so an
// unexpired cached token must not be printed.
func TestHelperRevokedFailsWithUnexpiredCache(t *testing.T) {
	now := time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)
	// Under the reuse margin, so the helper refreshes, and unexpired, so a
	// fallback would print it if the verdict were not respected.
	cached := &CachedToken{Token: "pz-d-dt-revoked", Expiry: now.Add(2 * time.Minute)}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"code":"DEVICE_REVOKED"}}`))
	}))
	defer srv.Close()

	key, _ := GenerateKey()
	got, _, err := HelperToken(NewClient(srv.URL), key, now,
		TokenCache{Dir: t.TempDir(), Load: func() *CachedToken { return cached }})
	if !errors.Is(err, ErrDeviceRevoked) {
		t.Fatalf("err = %v, want ErrDeviceRevoked", err)
	}
	if got != "" {
		t.Fatalf("token = %q, want nothing printed for a revoked device", got)
	}
}

// TestHelperRefreshesWithNoCacheOrAnExpiredOne keeps the fallback from turning
// into a way to print a stale credential: with nothing cached or an expired
// cache, the helper must refresh or fail.
func TestHelperRefreshesWithNoCacheOrAnExpiredOne(t *testing.T) {
	now := time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)
	for _, cached := range []*CachedToken{nil, {Token: "pz-d-dt-expired", Expiry: now.Add(-time.Minute)}} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"device_token":"pz-d-dt-fresh","expires_in":600}`))
		}))
		key, _ := GenerateKey()
		got, _, err := HelperToken(NewClient(srv.URL), key, now,
			TokenCache{Dir: t.TempDir(), Load: func() *CachedToken { return cached }})
		srv.Close()
		if err != nil {
			t.Fatalf("cached %+v: HelperToken: %v", cached, err)
		}
		if got != "pz-d-dt-fresh" {
			t.Fatalf("cached %+v: token = %q, want the refreshed one", cached, got)
		}
	}
}

// TestHelperDoesNotFallBackToATokenThatExpiresDuringTheRefresh pins the
// fallback's clock: a token with seconds left when the refresh starts has
// expired by the time the refresh times out, so printing it hands the harness a
// credential the Switch will refuse.
func TestHelperDoesNotFallBackToATokenThatExpiresDuringTheRefresh(t *testing.T) {
	now := time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)
	// Under the guard the fallback needs, and under the reuse margin, so the
	// helper tries to refresh.
	cached := &CachedToken{Token: "pz-d-dt-about-to-die", Expiry: now.Add(10 * time.Second)}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Longer than the client's timeout, so the refresh fails on time.
		time.Sleep(300 * time.Millisecond)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	key, _ := GenerateKey()
	client := &Client{BaseURL: srv.URL, HTTP: &http.Client{Timeout: 100 * time.Millisecond}}
	got, _, err := HelperToken(client, key, now,
		TokenCache{Dir: t.TempDir(), Load: func() *CachedToken { return cached }})
	if err == nil {
		t.Fatalf("HelperToken printed %q, a token that expired during the refresh", got)
	}
	if got != "" {
		t.Fatalf("token = %q, want nothing printed", got)
	}
}

// TestHelperRefreshesWhenTheCacheCannotBeLocked pins the lock's status as an
// optimisation: a directory that refuses the lock file but holds a writable
// token cache still gets a freshly minted token.
func TestHelperRefreshesWhenTheCacheCannotBeLocked(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the permission bits this test relies on are POSIX")
	}
	now := time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"device_token":"pz-d-dt-minted","expires_in":600}`))
	}))
	defer srv.Close()

	dir := t.TempDir()
	// A cache the helper can read, and no way to create the lock beside it.
	old, err := json.Marshal(CachedToken{Token: "pz-d-dt-old", Expiry: now.Add(-time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, TokenFileName), old, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	key, _ := GenerateKey()
	got, _, err := HelperToken(NewClient(srv.URL), key, now, TokenCache{Dir: dir})
	if err != nil {
		t.Fatalf("HelperToken: %v", err)
	}
	if got != "pz-d-dt-minted" {
		t.Fatalf("token = %q, want the token the device key minted", got)
	}
}

// TestHelper429ReadsTheTokenAParallelRefreshWrote covers a launch that loses
// the refresh race: another process refreshed first, so the Switch answers 429,
// and the token that process wrote lands in the cache after this helper read
// it. The helper waits once and reads the cache again rather than failing the
// launch.
func TestHelper429ReadsTheTokenAParallelRefreshWrote(t *testing.T) {
	now := time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)
	// Expired, so neither the reuse path nor the fallback can print it.
	stale := &CachedToken{Token: "pz-d-dt-stale", Expiry: now.Add(-time.Minute)}
	fresh := &CachedToken{Token: "pz-d-dt-parallel", Expiry: now.Add(10 * time.Minute)}

	var refreshes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		refreshes.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"code":"CONFLICT"}}`))
	}))
	defer srv.Close()

	// The parallel refresher writes its token while this helper sleeps out
	// the throttle, after both of its reads before the refresh.
	var current atomic.Pointer[CachedToken]
	current.Store(stale)
	var slept []time.Duration
	cache := TokenCache{
		Dir:  t.TempDir(),
		Load: func() *CachedToken { return current.Load() },
		Sleep: func(d time.Duration) {
			slept = append(slept, d)
			current.Store(fresh)
		},
	}

	key, _ := GenerateKey()
	got, ct, err := HelperToken(NewClient(srv.URL), key, now, cache)
	if err != nil {
		t.Fatalf("HelperToken: %v", err)
	}
	if got != fresh.Token || ct != fresh {
		t.Fatalf("token = %q, want the token the parallel refresh wrote", got)
	}
	if n := refreshes.Load(); n != 1 {
		t.Fatalf("refreshes = %d, want 1: the re-read must not spend another", n)
	}
	if len(slept) != 1 || slept[0] != time.Second {
		t.Fatalf("slept %v, want one wait of a second", slept)
	}
}

// TestHelper429FailsWhenNoParallelTokenArrives bounds the wait: one re-read,
// then the throttle is the answer.
func TestHelper429FailsWhenNoParallelTokenArrives(t *testing.T) {
	now := time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)
	stale := &CachedToken{Token: "pz-d-dt-stale", Expiry: now.Add(-time.Minute)}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"code":"CONFLICT"}}`))
	}))
	defer srv.Close()

	waits := 0
	cache := TokenCache{
		Dir:   t.TempDir(),
		Load:  func() *CachedToken { return stale },
		Sleep: func(time.Duration) { waits++ },
	}
	key, _ := GenerateKey()
	got, _, err := HelperToken(NewClient(srv.URL), key, now, cache)
	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("err = %v, want ErrRateLimited", err)
	}
	if got != "" {
		t.Fatalf("token = %q, want nothing printed", got)
	}
	if waits != 1 {
		t.Fatalf("waits = %d, want exactly one", waits)
	}
}
