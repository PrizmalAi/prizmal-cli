package config

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
)

// DefaultProfileName is the profile the file's top level holds. Its settings
// are the members an older CLI reads, so a machine that names no profile
// behaves as it always has.
const DefaultProfileName = "default"

// maxProfileNameLength bounds a profile name: it becomes a directory name
// under the config directory, and it has to fit one line of `profile list`.
const maxProfileNameLength = 32

// Profile is one named profile in the file's `profiles` member.
//
// A profile names one Switch and holds one credential: `device_login`, whose
// key and token live under profiles/<name>/, or `api_key`, in the three forms
// the default profile accepts. It carries its own default model and launch
// arguments; nothing is inherited from the default profile.
type Profile struct {
	// BaseURL is the Switch this profile belongs to.
	BaseURL string `json:"base_url,omitempty"`
	// DeviceLogin marks a profile whose credential is its own device key.
	DeviceLogin bool `json:"device_login,omitempty"`
	// APIKey is a stored switch key, in the plain, env or command form.
	APIKey *APIKeyValue `json:"api_key,omitempty"`
	// DefaultModel is the model a bare launch of this profile runs.
	DefaultModel string `json:"default_model,omitempty"`
	// Harnesses holds per-harness launch arguments, keyed by integration name.
	Harnesses map[string]HarnessConfig `json:"harnesses,omitempty"`

	// unknown holds the profile's members this build does not declare.
	// MarshalJSON writes them back, so a build that does not model an option
	// (a newer one's setting, a hand edit) does not delete it.
	unknown map[string]json.RawMessage
}

// UnmarshalJSON reads a profile and keeps the members this build does not
// declare.
func (p *Profile) UnmarshalJSON(data []byte) error {
	type plain Profile
	var known plain
	if err := json.Unmarshal(data, &known); err != nil {
		return err
	}
	*p = Profile(known)
	p.unknown = unknownMembers(data, declaredProfileKeys())
	return nil
}

// MarshalJSON writes the profile with the members it does not model merged
// back over the ones it does.
func (p Profile) MarshalJSON() ([]byte, error) {
	type plain Profile
	data, err := json.Marshal(plain(p))
	if err != nil || len(p.unknown) == 0 {
		return data, err
	}
	var merged map[string]json.RawMessage
	if err := json.Unmarshal(data, &merged); err != nil {
		return nil, err
	}
	for key, val := range p.unknown {
		merged[key] = val
	}
	return json.Marshal(merged)
}

// Describe names the form a stored key takes, never its value: "switch key",
// "switch key from $VAR", or "switch key from a command".
func (a *APIKeyValue) Describe() string {
	if a == nil {
		return ""
	}
	switch a.kind {
	case apiKeyEnv:
		return "switch key from $" + a.Env
	case apiKeyCommand:
		return "switch key from a command"
	case apiKeyUnknown:
		return "switch key in a form this build does not read"
	default:
		return "switch key"
	}
}

// Settings is what a launch takes from the profile it runs.
type Settings struct {
	BaseURL      string
	APIKey       *APIKeyValue
	DeviceLogin  bool
	DefaultModel string
	Harnesses    map[string]HarnessConfig
}

// Settings returns the named profile's launch settings. The default profile's
// settings are the file's top-level members, and an empty name is the default
// profile, which is what a process that has not selected one runs. A name the
// file does not hold gives zero settings; the caller has selected the profile
// first.
func (c *Config) Settings(name string) Settings {
	if c == nil {
		return Settings{}
	}
	if name == "" || name == DefaultProfileName {
		return Settings{
			BaseURL:      c.BaseURL,
			APIKey:       c.APIKey,
			DefaultModel: c.DefaultModel,
			Harnesses:    c.Harnesses,
		}
	}
	p := c.Profiles[name]
	return Settings{
		BaseURL:      p.BaseURL,
		APIKey:       p.APIKey,
		DeviceLogin:  p.DeviceLogin,
		DefaultModel: p.DefaultModel,
		Harnesses:    p.Harnesses,
	}
}

// ValidProfileName reports whether name is a profile name: one lowercase
// letter or digit, then up to 31 lowercase letters, digits or hyphens. A name
// becomes a directory name, so anything else is refused before it is used.
func ValidProfileName(name string) bool {
	if len(name) == 0 || len(name) > maxProfileNameLength {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
		case c == '-' && i > 0:
		default:
			return false
		}
	}
	return true
}

// SelectProfile resolves the profile a command acts for: flag, then env (the
// value of $PRIZMAL_PROFILE), then the file's active_profile, then "default".
// An empty or blank value counts as unset.
//
// A name the file does not hold, or a name that cannot be a profile name, is
// an error that lists the profiles the file holds. A typo therefore stops the
// command instead of running it against another Switch. c may be nil, which
// is a machine with no config file: only the default profile exists there.
func SelectProfile(c *Config, flag, env string) (string, error) {
	name := strings.TrimSpace(flag)
	if name == "" {
		name = strings.TrimSpace(env)
	}
	if name == "" && c != nil {
		name = strings.TrimSpace(c.ActiveProfile)
	}
	if name == "" {
		return DefaultProfileName, nil
	}
	if name == DefaultProfileName {
		return name, nil
	}
	if !ValidProfileName(name) || c == nil || !c.hasProfile(name) {
		return "", noSuchProfile(c, name)
	}
	return name, nil
}

// ProfileNames returns the profiles the file holds, the default first and the
// named ones in name order.
func (c *Config) ProfileNames() []string {
	names := []string{DefaultProfileName}
	if c != nil {
		for name := range c.Profiles {
			// The top level is the default profile, so an entry under that name
			// is shadowed; listing it twice would show two different settings
			// under one name.
			if name == DefaultProfileName {
				continue
			}
			names = append(names, name)
		}
	}
	if len(names) > 1 {
		sort.Strings(names[1:])
	}
	return names
}

// ProfileSummary is one entry of `prizmal profile list`.
type ProfileSummary struct {
	Name        string
	BaseURL     string
	DeviceLogin bool
	APIKey      *APIKeyValue
	// Active marks the profile active_profile names, or the default profile
	// when the member is absent.
	Active bool
}

// ListProfiles returns every profile the file holds, the default first.
func (c *Config) ListProfiles() []ProfileSummary {
	active := ""
	if c != nil {
		active = strings.TrimSpace(c.ActiveProfile)
	}
	if active == "" {
		active = DefaultProfileName
	}
	names := c.ProfileNames()
	out := make([]ProfileSummary, 0, len(names))
	for _, name := range names {
		s := ProfileSummary{Name: name, Active: name == active}
		if name == DefaultProfileName {
			if c != nil {
				s.BaseURL = c.BaseURL
				s.APIKey = c.APIKey
			}
		} else {
			p := c.Profiles[name]
			s.BaseURL = p.BaseURL
			s.DeviceLogin = p.DeviceLogin
			s.APIKey = p.APIKey
		}
		out = append(out, s)
	}
	return out
}

// SetActiveProfile records name as the file's active_profile. The default
// profile is what an absent member means, so naming it removes the member and
// leaves a file an older CLI reads as it wrote it.
func (c *Config) SetActiveProfile(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("no profile name given")
	}
	if name == DefaultProfileName {
		c.ActiveProfile = ""
		return nil
	}
	if err := c.checkProfileName(name); err != nil {
		return err
	}
	c.ActiveProfile = name
	return nil
}

// SetDefaultModel writes model as the named profile's default_model.
func (c *Config) SetDefaultModel(name, model string) error {
	if name == DefaultProfileName {
		c.DefaultModel = model
		return nil
	}
	p, err := c.mutableProfile(name)
	if err != nil {
		return err
	}
	p.DefaultModel = model
	c.Profiles[name] = p
	return nil
}

// SetAPIKey writes key as the named profile's api_key. A profile that already
// holds a device login is refused: a profile holds one credential kind, and
// replacing that kind is a change to the profile, not to a credential.
func (c *Config) SetAPIKey(name string, key *APIKeyValue) error {
	if name == DefaultProfileName {
		c.APIKey = key
		return nil
	}
	p, err := c.mutableProfile(name)
	if err != nil {
		return err
	}
	if p.DeviceLogin {
		return fmt.Errorf("profile %q holds a device login; a profile holds one credential kind", name)
	}
	p.APIKey = key
	c.Profiles[name] = p
	return nil
}

// ProfileDeviceDir returns the profile's directory under the config file's
// directory, or "", nil for the default profile, whose device files live
// beside the config file. A name that is not a profile name is an error, so a
// name read from a file can never name a path outside the config directory.
func ProfileDeviceDir(name string) (string, error) {
	if name == DefaultProfileName {
		return "", nil
	}
	if !ValidProfileName(name) {
		return "", fmt.Errorf("%q is not a profile name", name)
	}
	return filepath.Join("profiles", name), nil
}

// hasProfile reports whether the file holds a named profile.
func (c *Config) hasProfile(name string) bool {
	_, ok := c.Profiles[name]
	return ok
}

// mutableProfile returns a copy of the named profile for a setter to change,
// refusing a name the file does not hold.
func (c *Config) mutableProfile(name string) (Profile, error) {
	if err := c.checkProfileName(name); err != nil {
		return Profile{}, err
	}
	return c.Profiles[name], nil
}

// CheckProfileName refuses a name that cannot be a profile name.
func CheckProfileName(name string) error {
	if !ValidProfileName(name) {
		return fmt.Errorf("%q is not a profile name: use lowercase letters, digits and hyphens, at most %d characters", name, maxProfileNameLength)
	}
	return nil
}

// checkProfileName refuses a name that cannot be a profile name and one the
// file does not hold.
func (c *Config) checkProfileName(name string) error {
	if err := CheckProfileName(name); err != nil {
		return err
	}
	if !c.hasProfile(name) {
		return noSuchProfile(c, name)
	}
	return nil
}

// CreateDeviceProfile adds a named profile whose credential is its own device
// login, which is what a login enrolls. It needs the Switch the profile belongs
// to, because the default host is never assumed for a name the operator typed.
func (c *Config) CreateDeviceProfile(name, baseURL string) error {
	if err := CheckProfileName(name); err != nil {
		return err
	}
	if name == DefaultProfileName {
		return fmt.Errorf("the default profile is the file's top level and is not created")
	}
	if c.hasProfile(name) {
		return fmt.Errorf("profile %q already exists", name)
	}
	if strings.TrimSpace(baseURL) == "" {
		return fmt.Errorf("a new profile needs the Switch it belongs to: set base_url for %q", name)
	}
	if c.Profiles == nil {
		c.Profiles = map[string]Profile{}
	}
	c.Profiles[name] = Profile{BaseURL: baseURL, DeviceLogin: true}
	return nil
}

// RemoveProfile deletes a named profile's entry. The device key and token cache
// are left where they are: deleting an enrolled credential is the operator's
// call, and a command that writes the config file does not reach the
// filesystem of a credential.
func (c *Config) RemoveProfile(name string) error {
	if name == DefaultProfileName {
		return fmt.Errorf("the default profile is the file's top level and cannot be removed")
	}
	if err := c.checkProfileName(name); err != nil {
		return err
	}
	delete(c.Profiles, name)
	if len(c.Profiles) == 0 {
		c.Profiles = nil
	}
	return nil
}

// noSuchProfile names the profiles the file does hold. It reads the same names
// the listing does, so a reserved entry under the default name is not repeated.
func noSuchProfile(c *Config, name string) error {
	return fmt.Errorf("no profile %q in %s; it holds: %s", name, PrizmalFileName, strings.Join(c.ProfileNames(), ", "))
}

// declaredProfileKeys returns the JSON names Profile declares.
func declaredProfileKeys() map[string]struct{} {
	return declaredKeys(reflect.TypeOf(Profile{}))
}

// unknownMembers returns the members of data that declared does not name.
func unknownMembers(data []byte, declared map[string]struct{}) map[string]json.RawMessage {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil || len(raw) == 0 {
		return nil
	}
	unknown := make(map[string]json.RawMessage)
	for key, val := range raw {
		if _, ok := declared[key]; !ok {
			unknown[key] = val
		}
	}
	if len(unknown) == 0 {
		return nil
	}
	return unknown
}
