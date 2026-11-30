// Package config holds the Prizmal CLI's configuration: a single file at
// ~/.prizmal/config.json carrying the Prizmal Switch provider base URL and
// API key.
//
// This package is the file's only reader and its only writer. A second
// module once shared this directory and the same path under a different
// schema ({integrations: {...}}, written 0644), so each Save truncated
// whatever the other had written — a Save of the per-integration shape
// replaced the operator's plaintext api_key with {"integrations":{}} and
// reported no error. One struct owns the file so that cannot come back; a
// new persisted setting becomes a field on Config, which MarshalIndent
// carries and Load reads. A member the struct does not declare is warned
// about and written back unchanged, so a Save never deletes an option this
// build does not model.
//
// The API key is stored as plain text by default, matching how the
// downstream coding harnesses store their own credentials. Three forms are
// supported so operators who prefer not to keep a secret on disk can opt out:
//
//	{ "api_key": "sk-plain-text..." }              // plain (default)
//	{ "api_key": { "env": "PRIZMAL_API_KEY" } }   // read from environment
//	{ "api_key": { "command": "op read op://Vault/item/field" } }  // shell out
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"sync"
)

const (
	// PrizmalDir is the config directory under the user's home directory.
	PrizmalDir = ".prizmal"
	// PrizmalFileName is the name of the Prizmal CLI config file.
	PrizmalFileName = "config.json"
	// PrizmalConfigVersion is the current config file version.
	PrizmalConfigVersion = 1
	// lockFileName is the file Update locks while it reads and replaces the
	// config. A lock held on the config file itself would be dropped by the
	// rename that replaces that file's inode, so the lock has a file of its own.
	lockFileName = "config.lock"
)

// ErrNoConfig is returned by Load when no config file exists yet.
var ErrNoConfig = errors.New("prizmal config file not found")

// Config is the persisted Prizmal CLI configuration.
type Config struct {
	Version int          `json:"version"`
	BaseURL string       `json:"base_url,omitempty"`
	APIKey  *APIKeyValue `json:"api_key,omitempty"`
	// DefaultModel is the model the picker chose last. A launch that names no
	// model sends this one. Only a pick writes it, so passing --model changes
	// one launch without changing what a bare launch does.
	DefaultModel string `json:"default_model,omitempty"`
	// CheckUpdates turns the version check off when false. It is a pointer
	// so an absent field reads as the on default and a saved false is
	// preserved exactly. The check only reads it; nothing else writes it.
	CheckUpdates *bool `json:"check_updates,omitempty"`
	// Harnesses holds per-harness settings, keyed by the integration name
	// typed after `prizmal` (claude, codex, ...).
	Harnesses map[string]HarnessConfig `json:"harnesses,omitempty"`
	// ActiveProfile names the profile a bare command runs. Absent means the
	// default profile, whose settings are this struct's own.
	ActiveProfile string `json:"active_profile,omitempty"`
	// Profiles holds the named profiles, keyed by name. Each one names its own
	// Switch and holds one credential, and nothing in it is inherited from the
	// default profile.
	Profiles map[string]Profile `json:"profiles,omitempty"`

	// unknown holds the file's top-level members that this struct does not
	// declare, keyed by name. Save writes them back value-for-value, so a
	// build that does not model an option (a newer one's setting, a hand
	// edit, a teammate's addition) does not delete it. It is unexported, so
	// it never appears in the marshalled output; Load fills it.
	unknown map[string]json.RawMessage
}

// HarnessConfig is one harness's section of the config file.
type HarnessConfig struct {
	// Args is a free string of command-line arguments added to every launch of
	// the harness, split like a shell line. prizmal does not validate it. A
	// flag the launch already carries is not added again.
	Args string `json:"args,omitempty"`
}

// apiKeyKind discriminates the three accepted api_key forms plus an
// unresolvable unknown form kept for forward compatibility.
type apiKeyKind int

const (
	apiKeyPlain apiKeyKind = iota
	apiKeyEnv
	apiKeyCommand
	apiKeyUnknown
)

// APIKeyValue holds the provider credential. It unmarshals from either a
// JSON string (plain) or a JSON object with "env" or "command".
type APIKeyValue struct {
	Plain   string
	Env     string
	Command string
	kind    apiKeyKind
}

// UnmarshalJSON accepts a JSON string or an object with env/command. Unknown
// object shapes are accepted without error (forward compatibility) but the
// value is held as apiKeyUnknown and Resolve reports it unresolvable.
func (a *APIKeyValue) UnmarshalJSON(data []byte) error {
	var plain string
	if err := json.Unmarshal(data, &plain); err == nil {
		a.kind = apiKeyPlain
		a.Plain = plain
		return nil
	}
	var obj struct {
		Env     string `json:"env"`
		Command string `json:"command"`
	}
	if err := json.Unmarshal(data, &obj); err != nil {
		return fmt.Errorf("api_key must be a string or an object with env/command: %w", err)
	}
	switch {
	case obj.Env != "":
		a.kind = apiKeyEnv
		a.Env = obj.Env
	case obj.Command != "":
		a.kind = apiKeyCommand
		a.Command = obj.Command
	default:
		a.kind = apiKeyUnknown
	}
	return nil
}

// MarshalJSON serializes the api_key back to its original form so Save
// round-trips the operator's chosen representation.
func (a APIKeyValue) MarshalJSON() ([]byte, error) {
	switch a.kind {
	case apiKeyEnv:
		return json.Marshal(map[string]string{"env": a.Env})
	case apiKeyCommand:
		return json.Marshal(map[string]string{"command": a.Command})
	case apiKeyUnknown:
		return json.Marshal(map[string]string{})
	default:
		return json.Marshal(a.Plain)
	}
}

// NewPlainAPIKey returns an APIKeyValue in plain form.
func NewPlainAPIKey(s string) *APIKeyValue {
	return &APIKeyValue{Plain: s, kind: apiKeyPlain}
}

// shellCommand returns the operating system's command interpreter: /bin/sh on
// Unix, %COMSPEC% (cmd.exe) on Windows. The command form of api_key shells out
// through it, so it works on every supported platform.
func shellCommand() string {
	if runtime.GOOS == "windows" {
		if c := os.Getenv("COMSPEC"); c != "" {
			return c
		}
		return "cmd.exe"
	}
	return "/bin/sh"
}

// shellFlag is the "run the following command" flag for the shell: -c on
// Unix, /C on cmd.exe.
func shellFlag() string {
	if runtime.GOOS == "windows" {
		return "/C"
	}
	return "-c"
}

// cleanCommandOutput normalizes a command's stdout into the key value. It
// trims surrounding whitespace and strips one optional layer of surrounding
// quotes, which cmd.exe and some secret tools (op, age) emit.
func cleanCommandOutput(out []byte) string {
	v := strings.TrimSpace(string(out))
	if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
		v = strings.TrimSpace(v[1 : len(v)-1])
	}
	return v
}

// Resolve returns the actual key string for the stored form. It never logs
// or writes the resolved value.
func (a APIKeyValue) Resolve() (string, error) {
	switch a.kind {
	case apiKeyEnv:
		v := os.Getenv(a.Env)
		if v == "" {
			return "", fmt.Errorf("environment variable %q for prizmal api_key is not set", a.Env)
		}
		return v, nil
	case apiKeyCommand:
		out, err := exec.Command(shellCommand(), shellFlag(), a.Command).Output()
		if err != nil {
			return "", fmt.Errorf("prizmal api_key command failed: %w", err)
		}
		v := cleanCommandOutput(out)
		if v == "" {
			return "", fmt.Errorf("prizmal api_key command produced no output")
		}
		return v, nil
	case apiKeyPlain:
		return a.Plain, nil
	default:
		return "", fmt.Errorf("prizmal api_key has an unsupported form and cannot be resolved")
	}
}

// Path returns the absolute path to the Prizmal CLI config file.
func Path() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, PrizmalDir, PrizmalFileName), nil
}

// Load reads the config file. It returns ErrNoConfig when no file exists yet,
// which callers use to decide whether to run the first-run prompt.
//
// Load takes no lock. Update replaces the file with a rename, so a read sees
// the file as it stood before or after a write, never half of one.
func Load() (*Config, error) {
	p, err := Path()
	if err != nil {
		return nil, err
	}
	return load(p)
}

// load is Load for a path already resolved.
func load(p string) (*Config, error) {
	f, err := openConfig(p)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrNoConfig
		}
		return nil, err
	}
	data, err := io.ReadAll(f)
	closeErr := f.Close()
	if err != nil {
		return nil, err
	}
	if closeErr != nil {
		return nil, closeErr
	}
	var c Config
	// A parse failure returns its error and never an empty Config. Swallowing
	// it and handing back a zero value is how a file holding the operator's
	// api_key once got overwritten with `{}` by the next write, with nothing
	// reporting the loss: the caller cannot tell an absent config from a
	// destroyed one.
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, err
	}
	if c.Version == 0 {
		c.Version = PrizmalConfigVersion
	}
	c.unknown = collectUnknownKeys(data)
	warnUnknown(p, c.unknown)
	if _, reserved := c.Profiles[DefaultProfileName]; reserved {
		// The id starts with NUL, which an unknown member's id (path, NUL, key)
		// cannot, so a file that happens to hold a key named reserved-profile
		// does not swallow this warning.
		warnOnce("\x00reserved-profile\x00"+p,
			"warning: %s holds a profile named %q; that name is reserved for the top level, so the entry is ignored\n",
			p, DefaultProfileName)
	}
	return &c, nil
}

// retiredKeys are top-level members an older CLI wrote and this one no longer
// reads. A file that still holds one loads without a warning, the member
// changes nothing, and the next save drops it. app_url named the approval page
// before the Switch began to report it.
var retiredKeys = map[string]struct{}{"app_url": {}}

// collectUnknownKeys returns the file's top-level members that Config does not
// declare, keyed by name. A write merges them back value-for-value, so a
// build that does not model an option (a newer one's setting, a hand
// edit, a teammate's addition) does not delete it. It is unexported, so
// it never appears in the marshalled output; load fills it.
func collectUnknownKeys(data []byte) map[string]json.RawMessage {
	declared := declaredJSONKeys()
	for key := range retiredKeys {
		declared[key] = struct{}{}
	}
	return unknownMembers(data, declared)
}

// warnedUnknown remembers the unknown members already reported in this
// process, by file and by name. A command loads the file and then updates it,
// and the second read would otherwise repeat the first read's warning.
var (
	warnedMu      sync.Mutex
	warnedUnknown = map[string]struct{}{}
)

// warnOnce prints a warning the first time this process sees its id, so a
// command that loads the file and then updates it says each thing once.
func warnOnce(id, format string, args ...any) {
	warnedMu.Lock()
	_, seen := warnedUnknown[id]
	warnedUnknown[id] = struct{}{}
	warnedMu.Unlock()
	if seen {
		return
	}
	fmt.Fprintf(os.Stderr, format, args...)
}

// warnUnknown prints one warning per unknown member, in name order.
func warnUnknown(path string, unknown map[string]json.RawMessage) {
	if len(unknown) == 0 {
		return
	}
	keys := make([]string, 0, len(unknown))
	for key := range unknown {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		warnOnce(path+"\x00"+key, "warning: ignoring unrecognized option %q in %s; it is kept in the file\n", key, path)
	}
}

// declaredJSONKeys returns the top-level JSON names Config declares, read from
// its tags so a field added later is recognized without a second list to keep
// in step.
func declaredJSONKeys() map[string]struct{} {
	return declaredKeys(reflect.TypeOf(Config{}))
}

// declaredKeys returns the JSON names t declares.
func declaredKeys(t reflect.Type) map[string]struct{} {
	keys := make(map[string]struct{}, t.NumField())
	for i := 0; i < t.NumField(); i++ {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}
		keys[name] = struct{}{}
	}
	return keys
}

// Update applies change to the config file under an exclusive lock and writes
// the result atomically. It is the file's only writer.
//
// The lock is held from the read the change is built on until the rename that
// publishes it, so two commands that change different members keep both
// changes. The write goes to a temporary file beside the target and is renamed
// into place, so a reader sees the file as it stood before or after the write,
// never half of one. A change that returns an error writes nothing.
//
// A file that does not exist is created from a version-1 Config with every
// other member zero, and change is told so it can seed the members a first
// write owns. A file that exists and cannot be parsed is an error, never a
// zero Config: writing over a file this build could not read is how a stored
// key goes missing without a word.
func Update(change func(c *Config, created bool) error) (*Config, error) {
	p, err := Path()
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	release, err := lockDir(dir)
	if err != nil {
		return nil, err
	}
	defer release()

	c, err := load(p)
	created := false
	if errors.Is(err, ErrNoConfig) {
		c = &Config{Version: PrizmalConfigVersion}
		created = true
		err = nil
	}
	if err != nil {
		return nil, err
	}
	if err := change(c, created); err != nil {
		return nil, err
	}
	if err := c.write(p); err != nil {
		return nil, err
	}
	return c, nil
}

// write marshals c and replaces p, creating the file with 0600. The caller
// holds the lock.
func (c *Config) write(p string) error {
	if c.Version == 0 {
		c.Version = PrizmalConfigVersion
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if len(c.unknown) > 0 {
		// The struct alone would drop the members it does not model, so the
		// write merges the file's unknown members back over it.
		var merged map[string]json.RawMessage
		if err := json.Unmarshal(data, &merged); err != nil {
			return err
		}
		for key, val := range c.unknown {
			merged[key] = val
		}
		data, err = json.MarshalIndent(merged, "", "  ")
		if err != nil {
			return err
		}
	}
	data = append(data, '\n')
	return writeAtomic(p, data)
}

// writeAtomic writes data to p through a temporary file in the same directory
// and renames it into place. The temporary file is removed on every failure,
// so a write that cannot finish leaves the directory as it found it.
func writeAtomic(p string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(p), ".config-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	done := false
	defer func() {
		if !done {
			_ = f.Close()
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := replace(tmp, p); err != nil {
		return err
	}
	done = true
	return nil
}

// lockDir takes the config lock in dir and returns the function that releases
// it.
func lockDir(dir string) (func(), error) {
	f, err := os.OpenFile(filepath.Join(dir, lockFileName), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := lockFile(f); err != nil {
		_ = f.Close()
		return nil, err
	}
	return func() {
		_ = unlockFile(f)
		_ = f.Close()
	}, nil
}
