// Package envconfig resolves the provider base URL that launched harnesses
// are pointed at: from --url or $PRIZMAL_SWITCH_URL, else the PrizmalSwitch
// production API.
package envconfig

import (
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// EnvVar is the environment variable consulted for the provider URL.
	EnvVar = "PRIZMAL_SWITCH_URL"

	// KeyEnvVar is the environment variable for the provider API key.
	KeyEnvVar = "PRIZMAL_SWITCH_KEY"

	// ProfileEnvVar names the launcher profile a command runs. A launch also
	// pins the profile it selected under this name in the harness
	// environment, so the session's credential helper resolves the same
	// profile after the operator switches the active one.
	ProfileEnvVar = "PRIZMAL_PROFILE"

	// DefaultURL is used when neither the flag, the environment, nor the
	// config file is set. It points at the PrizmalSwitch production API.
	DefaultURL = "https://api.prizmal.ai"
)

var (
	mu           sync.RWMutex
	override     string
	configURL    string
	keyOverride  string
	pastedKey    string
	configKey    string
	deviceToken  string
	deviceMode   bool
	deviceLife   time.Duration
	relayURL     string
	relayKey     string
	profile      string
	sealed       bool
	configSource = KeySourceConfig
)

// KeySource names where the provider API key came from. The names are printed
// verbatim on stderr, and they carry no key material.
type KeySource string

const (
	// KeySourceFlag means --api-key set the key.
	KeySourceFlag KeySource = "--api-key"
	// KeySourcePasted means the operator pasted the key at the sign-in picker
	// an expired device sign-in shows, for this launch.
	KeySourcePasted KeySource = "the key you pasted"
	// KeySourceEnv means $PRIZMAL_SWITCH_KEY set the key.
	KeySourceEnv KeySource = "$" + KeyEnvVar
	// KeySourceConfig means the config file's api_key set the key.
	KeySourceConfig KeySource = "config file (~/.prizmal/config.json)"
	// KeySourceDevice means an enrolled device produced the credential: the
	// CLI refreshes a device token from ~/.prizmal/device.key and hands it to
	// the launch instead of a switch key.
	KeySourceDevice KeySource = "device login (~/.prizmal/device.key)"
	// KeySourceRelay means the launched harness holds the relay's per-launch
	// placeholder. The relay substitutes the real credential upstream.
	KeySourceRelay KeySource = "loopback relay placeholder"
	// KeySourceNone means no source produced a key. The wording stays neutral
	// between an unauthenticated launch and an unauthenticated listing, which
	// share this announcement.
	KeySourceNone KeySource = "none (unauthenticated)"
)

// SetDeviceMode marks this process as running from an enrolled device. In
// device mode the credential is a device token (a signed, short-lived bearer),
// not a switch key, and the launchers that cannot refresh one refuse to run.
func SetDeviceMode(on bool) {
	mu.Lock()
	defer mu.Unlock()
	deviceMode = on
}

// SetDeviceTokenLifetime records the lifetime the Config API reported for the
// device token in hand (expires_in). Zero clears it.
func SetDeviceTokenLifetime(d time.Duration) {
	mu.Lock()
	defer mu.Unlock()
	deviceLife = d
}

// DefaultDeviceTokenLifetime is the lifetime assumed before any refresh has
// reported one: 10 minutes, what the Config API has issued since device tokens
// shipped.
const DefaultDeviceTokenLifetime = 10 * time.Minute

// DeviceTokenLifetime is the device token's lifetime from the last refresh, or
// DefaultDeviceTokenLifetime when none has reported one.
func DeviceTokenLifetime() time.Duration {
	mu.RLock()
	defer mu.RUnlock()
	if deviceLife <= 0 {
		return DefaultDeviceTokenLifetime
	}
	return deviceLife
}

// DeviceMode reports whether this process runs in device mode.
func DeviceMode() bool {
	mu.RLock()
	defer mu.RUnlock()
	return deviceMode
}

// SetRelay enables the process-wide loopback relay override. While it is set,
// BaseURL returns baseURL and APIKey returns placeholder ahead of every other
// source. The values live only in memory.
func SetRelay(baseURL, placeholder string) {
	mu.Lock()
	defer mu.Unlock()
	relayURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	relayKey = strings.TrimSpace(placeholder)
}

// ClearRelay removes the loopback overrides and restores the ordinary URL and
// credential precedence.
func ClearRelay() {
	mu.Lock()
	defer mu.Unlock()
	relayURL = ""
	relayKey = ""
}

// SetProfile records the profile this command runs. It is read by every child
// environment a launch builds, so the session's helper resolves the profile
// the launch selected.
func SetProfile(name string) {
	mu.Lock()
	defer mu.Unlock()
	profile = strings.TrimSpace(name)
}

// Profile returns the profile this command runs, or "" before a command
// selects one.
func Profile() string {
	mu.RLock()
	defer mu.RUnlock()
	return profile
}

// SetSealed marks the process as running a named profile, whose credential is
// its own. While it is on, the flag, a pasted key and $PRIZMAL_SWITCH_KEY are
// not read: a key exported for one deployment must not authenticate a launch
// aimed at another.
func SetSealed(on bool) {
	mu.Lock()
	defer mu.Unlock()
	sealed = on
}

// Sealed reports whether the process runs a named profile.
func Sealed() bool {
	mu.RLock()
	defer mu.RUnlock()
	return sealed
}

// RelayMode reports whether harness-facing URL and key reads use the relay.
func RelayMode() bool {
	mu.RLock()
	defer mu.RUnlock()
	return relayURL != ""
}

// SetDeviceToken sets the device token a device-mode process holds. It is used
// for the catalog fetch, which authenticates with the same bearer the harness
// will send.
func SetDeviceToken(tok string) {
	mu.Lock()
	defer mu.Unlock()
	deviceToken = strings.TrimSpace(tok)
}

// SetConfigBaseURL records the provider URL read from the config file. It sits
// below the --url flag and $PRIZMAL_SWITCH_URL in precedence.
func SetConfigBaseURL(u string) {
	mu.Lock()
	defer mu.Unlock()
	configURL = strings.TrimRight(strings.TrimSpace(u), "/")
}

// ConfigBaseURL returns the switch URL the config file names, empty when it
// names none.
func ConfigBaseURL() string {
	mu.RLock()
	defer mu.RUnlock()
	return configURL
}

// SetAPIKey sets the process-wide provider API key (used by the --api-key flag).
func SetAPIKey(k string) {
	mu.Lock()
	defer mu.Unlock()
	keyOverride = strings.TrimSpace(k)
}

// SetPastedAPIKey records a key the operator pasted at the sign-in picker. It
// sits below the --api-key flag and above $PRIZMAL_SWITCH_KEY: the operator
// typed it for this launch, while the variable may hold a key set long ago.
func SetPastedAPIKey(k string) {
	mu.Lock()
	defer mu.Unlock()
	pastedKey = strings.TrimSpace(k)
}

// SetConfigAPIKey records the resolved api_key from the config file. It sits
// below the --api-key flag and $PRIZMAL_SWITCH_KEY in precedence, the same
// place the config file's base_url sits for the URL.
func SetConfigAPIKey(k string) {
	SetConfigAPIKeyFrom(k, KeySourceConfig)
}

// SetConfigAPIKeyFrom records the resolved api_key and names where it came
// from, so a key a named profile holds is announced as that profile's rather
// than as the file's.
func SetConfigAPIKeyFrom(k string, source KeySource) {
	mu.Lock()
	defer mu.Unlock()
	configKey = strings.TrimSpace(k)
	if source == "" {
		source = KeySourceConfig
	}
	configSource = source
}

// APIKey returns the configured provider API key. A loopback relay placeholder
// outranks every other source; otherwise device mode, the flag override, a
// pasted key, $PRIZMAL_SWITCH_KEY, and the config file follow in that order.
func APIKey() string {
	k, _ := resolveAPIKey()
	return k
}

// APIKeySource names the source APIKey resolves from, never the key itself.
func APIKeySource() KeySource {
	_, source := resolveAPIKey()
	return source
}

// ExplicitAPIKey returns the switch key the operator set for this process, on
// --api-key or in $PRIZMAL_SWITCH_KEY, and names which of the two set it. It
// returns nothing and KeySourceNone when neither did.
//
// It leaves out every stored credential: the config file's api_key, a key
// pasted at the sign-in picker and a named profile's entry belong to the
// profile, not to the session. The device token helper falls back to this key
// when the sign-in deadline has passed, and never to a stored one.
func ExplicitAPIKey() (string, KeySource) {
	k, source := resolveAPIKey()
	if source == KeySourceFlag || source == KeySourceEnv {
		return k, source
	}
	return "", KeySourceNone
}

func resolveAPIKey() (string, KeySource) {
	mu.RLock()
	flag, pasted, cfg, devTok, dev := keyOverride, pastedKey, configKey, deviceToken, deviceMode
	cfgSource := configSource
	relay, relayActive := relayKey, relayURL != ""
	mu.RUnlock()
	if relayActive {
		return relay, KeySourceRelay
	}
	// Device mode outranks every switch-key source. An enrolled device is the
	// credential the tenant approved; a stale $PRIZMAL_SWITCH_KEY exported in
	// the shell must not silently take its place and route the session under a
	// key the operator forgot about. A named profile's device mode is its own
	// key, under profiles/<name>/, so the token it holds is that profile's.
	if dev {
		if devTok != "" {
			return devTok, KeySourceDevice
		}
		return "", KeySourceNone
	}
	// A named profile without a device login reads the credential its entry
	// holds, and nothing else: the flag and the environment were refused, so
	// only the profile's own key can answer here.
	if sealed {
		if cfg != "" {
			return cfg, cfgSource
		}
		return "", KeySourceNone
	}
	if flag != "" {
		return flag, KeySourceFlag
	}
	if pasted != "" {
		return pasted, KeySourcePasted
	}
	if v := EnvAPIKey(); v != "" {
		return v, KeySourceEnv
	}
	if cfg != "" {
		return cfg, cfgSource
	}
	return "", KeySourceNone
}

// EnvAPIKey returns $PRIZMAL_SWITCH_KEY, trimmed.
func EnvAPIKey() string {
	return strings.TrimSpace(os.Getenv(KeyEnvVar))
}

// SetBaseURL sets the process-wide provider base URL (used by the --url flag).
func SetBaseURL(u string) {
	mu.Lock()
	defer mu.Unlock()
	override = strings.TrimRight(strings.TrimSpace(u), "/")
}

// BaseURL returns the configured provider base URL. A loopback relay URL
// outranks every other source; otherwise the flag override,
// $PRIZMAL_SWITCH_URL, config-file base_url, and DefaultURL follow.
func BaseURL() string {
	return baseURL(true)
}

// UpstreamBaseURL returns the direct Switch base the relay forwards to,
// ignoring the relay override but keeping every other URL source unchanged.
func UpstreamBaseURL() string {
	return baseURL(false)
}

func baseURL(useRelay bool) string {
	mu.RLock()
	o := override
	cfg := configURL
	relay := relayURL
	mu.RUnlock()
	if useRelay && relay != "" {
		return relay
	}
	if o != "" {
		return o
	}
	if v := strings.TrimSpace(os.Getenv(EnvVar)); v != "" {
		return strings.TrimRight(v, "/")
	}
	if cfg != "" {
		return cfg
	}
	return DefaultURL
}

// SameBaseURL reports whether a and b name the same Switch. The comparison
// ignores a trailing slash, the case of the scheme and host, and the default
// port for the scheme, so a value the operator spelled slightly differently
// still counts as the profile's own endpoint.
func SameBaseURL(a, b string) bool {
	ua, err := parseBase(a)
	if err != nil {
		return false
	}
	ub, err := parseBase(b)
	if err != nil {
		return false
	}
	return sameSwitch(ua, ub)
}

// sameSwitch compares two parsed Switch URLs by the parts that name a
// deployment: scheme, host, port and path.
func sameSwitch(a, b *url.URL) bool {
	if !strings.EqualFold(a.Scheme, b.Scheme) || !strings.EqualFold(a.Hostname(), b.Hostname()) {
		return false
	}
	if effectivePort(a) != effectivePort(b) {
		return false
	}
	return strings.TrimRight(a.Path, "/") == strings.TrimRight(b.Path, "/")
}

// effectivePort is the port that tells two deployments apart, with the default
// port of the scheme written as none.
func effectivePort(u *url.URL) string {
	port := u.Port()
	if (strings.EqualFold(u.Scheme, "https") && port == "443") ||
		(strings.EqualFold(u.Scheme, "http") && port == "80") {
		return ""
	}
	return port
}

// Host returns the provider base URL as a *url.URL. CheckBaseURL refuses a
// value that is not a URL before anything but a test reaches this, so a
// malformed one is returned as the operator spelled it and fails to dial. It
// is never replaced with DefaultURL: that fallback sent a request to the
// production Switch under a URL the operator had named for another host.
func Host() *url.URL {
	raw := BaseURL()
	u, err := parseBase(raw)
	if err != nil {
		return &url.URL{Opaque: strings.TrimSpace(raw)}
	}
	return u
}

// ConnectableHost returns the base URL rewritten so loopback addresses use
// "localhost".
func ConnectableHost() *url.URL {
	return loopbackToLocalhost(Host())
}

// ContextLength returns $HARNESS_CONTEXT_LENGTH (or 0 when unset).
func ContextLength() int {
	n, _ := strconv.Atoi(strings.TrimSpace(os.Getenv("HARNESS_CONTEXT_LENGTH")))
	return n
}
