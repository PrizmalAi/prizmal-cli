package device

import (
	"errors"
	"fmt"
	"sync"
	"time"
)

// DefaultTokenLifetime is the lifetime assumed for a cached token whose cache
// file predates the recorded lifetime: 10 minutes, what the Config API has
// issued since device tokens shipped. A refresh always records the real value
// from expires_in, so the default only covers an old cache until its next
// refresh.
const DefaultTokenLifetime = 10 * time.Minute

// MinTokenLifetime and MaxTokenLifetime bound the lifetime the CLI trusts from
// expires_in. The Config API throttles a refresh to one per 30 seconds, so a
// shorter lifetime could never be honoured, and a day is far above any
// lifetime issued. The bounds also keep the duration arithmetic from wrapping.
const (
	MinTokenLifetime = 30 * time.Second
	MaxTokenLifetime = 24 * time.Hour
)

// CacheMargin is how much of a cached token's life must remain for the helper
// to reuse it instead of refreshing: half the lifetime. A token with less than
// this left is refreshed, so Claude Code never gets a credential about to
// expire. It follows expires_in, so a shorter lifetime from the Config API
// moves it with no CLI release.
func CacheMargin(lifetime time.Duration) time.Duration { return lifetime / 2 }

// MaxHelperOutput is the most Claude Code accepts from an apiKeyHelper
// command: 16384 printable ASCII characters. A longer or non-printable value
// is refused, so the CLI validates before printing.
const MaxHelperOutput = 16384

// TokenCache is the helper's handle on the on-disk token cache: the directory
// that holds it, and how to read it. HelperToken writes a refreshed token
// itself, under the lock beside the file, so a helper that waited for the lock
// reads what the winner wrote instead of spending another refresh.
//
// Load may be nil, in which case the file in Dir is read; tests inject a load
// to keep a cache in memory, and a caller with a forcing rule (the relay's
// refresh after a 401) passes its own.
//
// Sleep waits out the Switch's refresh throttle, time.Sleep when nil; tests
// inject one so the wait costs nothing.
type TokenCache struct {
	Dir   string
	Load  func() *CachedToken
	Sleep func(time.Duration)
}

// load answers the cached token, or nil when there is none.
func (c TokenCache) load() *CachedToken {
	if c.Load != nil {
		return c.Load()
	}
	ct, err := loadCachedTokenFrom(c.Dir)
	if err != nil {
		return nil
	}
	return ct
}

// sleep waits for d, with time.Sleep unless a test injected its own.
func (c TokenCache) sleep(d time.Duration) {
	if c.Sleep != nil {
		c.Sleep(d)
		return
	}
	time.Sleep(d)
}

// rateLimitWait is how long the helper waits after a 429 before it reads the
// cache again: the refresh that drew the 429 belongs to another process, which
// writes its token within moments. The login loop waits the same second.
const rateLimitWait = time.Second

// save writes a refreshed token into the cache directory.
func (c TokenCache) save(ct *CachedToken) error { return ct.saveTo(c.Dir) }

// HelperToken returns the credential `prizmal auth token` prints, and the
// cache it used.
//
// A cached token with at least CacheMargin of its lifetime left is reused.
// Otherwise the helper refreshes under a lock beside the token file, so
// concurrent helpers on one machine collapse into one refresh: the Config API
// allows one refresh per device per 30 seconds, and N sessions starting
// together would otherwise have N-1 of them refused.
//
// A cached token whose sign-in deadline passed is never reused, whatever life
// it has left: a launch that took it started a harness on a credential the
// next refresh could not renew. The Switch is asked instead. A refresh that
// succeeds means the device was approved again, and its token is the answer.
// Any refresh that fails then reports ErrReauthRequired, because the device's
// own record says the sign-in expired and only a successful refresh overturns
// it.
//
// Before the deadline, a refresh failure that is not a verdict about the
// credential (a 429, a 503, a connection error, a timeout) never fails the
// helper while a cached token has not expired: that token is still a
// credential, so it is printed. Both the deadline and the expiry are read at
// the end of the time a failed refresh can take, because that is when the
// token is used. A verdict (revoked, reauth required, not authorized, not
// enrolled) is returned even with an unexpired cache.
//
// A 429 means another process refreshed within the last 30 seconds, and that
// process writes its token to the cache. The helper waits once, reads the
// cache again and prints that token, so a launch that loses the race does not
// fail.
func HelperToken(client *Client, key *Key, now time.Time, cache TokenCache) (string, *CachedToken, error) {
	// The fast path touches neither the network nor the lock: a token with
	// most of its life left is what the helper is for.
	cached := cache.load()
	if reusable(cached, now) {
		return cached.Token, cached, nil
	}

	// One refresh at a time per token file. A helper that loses the race
	// finds the winner's token below and prints it.
	unlock, lockErr := lockTokenCache(cache.Dir)
	if lockErr != nil {
		// The lock only collapses concurrent refreshes into one; minting a
		// token needs no lock. A cache directory that cannot hold the lock
		// file still lets the device key answer, so the refresh proceeds
		// without it rather than refusing a credential the caller can use.
		unlock = func() {}
	}
	// The 429 path releases the lock before its wait, so a helper queued
	// behind this one is not held for the wait too.
	release := sync.OnceFunc(unlock)
	defer release()

	// A helper that held the lock before this one may have refreshed while
	// this one waited, so the cache is read again under the lock.
	cached = cache.load()
	if reusable(cached, now) {
		return cached.Token, cached, nil
	}

	tok, err := client.Refresh(key, now)
	if err == nil {
		ct := tok.Cached()
		// Write under the lock, before releasing it, so the next helper reads
		// this token rather than spending another refresh. A failed write
		// leaves the token this call obtained valid, so it is still printed:
		// the next helper refreshes on its own, and a refused one falls back
		// to the cache it already holds.
		_ = cache.save(ct)
		return ct.Token, ct, nil
	}

	// A verdict about the credential is the one failure a cache cannot
	// answer. Printing a token past it would keep a revoked or expired
	// credential alive.
	if verdict(err) {
		return "", cached, err
	}

	// The throttle answered because another process refreshed first. Its
	// token lands in the cache, so one wait and one read find it. A second
	// refresh would draw the same 429.
	var waited time.Duration
	if errors.Is(err, ErrRateLimited) {
		release()
		cache.sleep(rateLimitWait)
		waited = rateLimitWait
		if written := cache.load(); reusable(written, now.Add(waited)) {
			return written.Token, written, nil
		}
	}

	// The attempt itself took time, and so did waiting for the lock when
	// another helper held it. The throttle's wait counts too. The cached token
	// is judged at the end of those waits, because that is when it is used: a
	// deadline or an expiry with seconds left at entry passed while the Switch
	// was timing out.
	spent := 2*refreshTimeout + waited

	// Past the sign-in deadline the cached token is no credential, and the
	// Switch did not say the device was approved again. The expired sign-in is
	// what the caller can act on, so it is the error, with the failure kept for
	// a reader who needs it. The throttle and the outage are never the cause
	// named here: signing in again is the fix either way.
	if cached.SignInExpired(now.Add(spent)) {
		return "", cached, fmt.Errorf("%w, and the refresh that could renew it failed: %v", ErrReauthRequired, err)
	}

	// Every other failure says nothing about the credential. A cached token
	// that will still be valid after a refresh attempt is a credential, so the
	// helper prints it instead of failing the session that asked.
	if unexpiredFor(cached, now, spent) {
		return cached.Token, cached, nil
	}
	return "", cached, err
}

// reusable reports whether a cached token may be printed without refreshing:
// it has enough of its lifetime left, and its sign-in deadline has not passed.
// A token past the deadline still carries an expiry in the future, and the
// expiry alone used to pass it.
func reusable(cached *CachedToken, now time.Time) bool {
	return cached != nil && !cached.SignInExpired(now) &&
		!cached.Expiry.Before(now.Add(CacheMargin(cached.Lifetime())))
}

// unexpiredFor reports whether a cached token will still be valid after guard
// has passed. A refresh attempt is bounded by the client's timeout, and a token
// that expires while that attempt runs is no credential to print afterwards.
func unexpiredFor(cached *CachedToken, now time.Time, guard time.Duration) bool {
	return cached != nil && cached.Expiry.After(now.Add(guard))
}

// verdict reports whether err is the Switch's decision about the credential:
// the device is revoked, its sign-in deadline passed, it is not authorized, or
// it is no longer enrolled. A fallback to the cache must never cross one.
func verdict(err error) bool {
	return errors.Is(err, ErrDeviceRevoked) ||
		errors.Is(err, ErrReauthRequired) ||
		errors.Is(err, ErrNotAuthorized) ||
		errors.Is(err, ErrDeviceUnknown)
}

// ValidHelperOutput reports whether a credential may be printed for Claude
// Code: non-empty, no longer than MaxHelperOutput bytes, and printable ASCII.
func ValidHelperOutput(s string) bool {
	if s == "" || len(s) > MaxHelperOutput {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}
