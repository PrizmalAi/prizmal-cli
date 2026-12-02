package update

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/PrizmalAi/prizmal-cli/internal/config"
)

// OffEnv turns the check off when set to anything but 0, false, no or off.
// The config file's check_updates does the same.
const OffEnv = "PRIZMAL_NO_UPDATE_CHECK"

const (
	stateFile     = "update-check.json"
	checkInterval = 24 * time.Hour // between version queries, and between prompts
	retryInterval = time.Hour      // before a failed query runs again
	maxCheckDelay = 3 * time.Second
)

// Action is what a check asks the caller to do.
type Action int

const (
	// None: nothing to show.
	None Action = iota
	// Offer: a newer release exists and this install can replace itself.
	Offer
	// Warn: a newer release exists and this install cannot replace itself.
	Warn
)

// Outcome is one check's answer.
type Outcome struct {
	Action  Action
	Install Install
	Latest  string
}

type cached struct {
	Current    string `json:"current"`
	Checked    int64  `json:"checked"`
	Latest     string `json:"latest,omitempty"`
	Snoozed    int64  `json:"snoozed,omitempty"`
	SnoozedFor string `json:"snoozed_for,omitempty"`
}

func (c cached) due(now time.Time) bool {
	return !now.Before(time.Unix(c.Checked, 0).Add(checkInterval))
}

type stateStore struct{ dir string }

func (s stateStore) path() string { return filepath.Join(s.dir, stateFile) }

// read returns the cache, or a zero value when it is missing or unreadable.
func (s stateStore) read() cached {
	var c cached
	if data, err := os.ReadFile(s.path()); err == nil {
		_ = json.Unmarshal(data, &c)
	}
	return c
}

func (s stateStore) write(c cached) error {
	if s.dir == "" {
		return errors.New("no state directory")
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(s.path(), append(data, '\n'), 0o600)
}

// defaultState keeps the cache beside the config file.
func defaultState() stateStore {
	p, err := config.Path()
	if err != nil {
		return stateStore{}
	}
	return stateStore{dir: filepath.Dir(p)}
}

// Disabled reports whether the operator turned the check off, by the
// environment or by check_updates in the config file.
func Disabled() bool {
	switch strings.ToLower(os.Getenv(OffEnv)) {
	case "":
		// Unset: the config file decides.
	case "0", "false", "no", "off":
		return false
	default:
		return true
	}
	cfg, err := config.Load()
	return err == nil && cfg.CheckUpdates != nil && !*cfg.CheckUpdates
}

// CanUpgrade reports whether this install can run its own upgrade. Windows
// cannot replace a running binary, and a go install binary outside GOBIN would
// leave the old one running.
func (i Install) CanUpgrade() bool {
	if runtime.GOOS == "windows" {
		return false
	}
	switch i.Method {
	case Homebrew:
		return true
	case GoInstall:
		bin, err := goBinDir()
		return err == nil && filepath.Dir(i.Exe) == bin
	}
	return false
}

// goBinDir is where `go install` writes: $GOBIN, else $GOPATH/bin.
var goBinDir = func() (string, error) {
	// Run outside any module with the local toolchain: from a project whose
	// go.mod names a newer toolchain, `go env` would download it and outlast
	// the check's deadline.
	cmd := exec.Command("go", "env", "GOBIN", "GOPATH")
	cmd.Dir = os.TempDir()
	cmd.Env = append(os.Environ(), "GOTOOLCHAIN=local")
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) != 2 {
		return "", errors.New("unexpected go env output")
	}
	if gobin := strings.TrimSpace(lines[0]); gobin != "" {
		return gobin, nil
	}
	if gopath := strings.TrimSpace(lines[1]); gopath != "" {
		return filepath.Join(gopath, "bin"), nil
	}
	return "", errors.New("go env has no GOBIN or GOPATH")
}

// RunCheck asks the Switch whether a newer release exists, at most once a day
// and for at most maxCheckDelay. Every failure answers None: the check never blocks or
// fails a launch.
func RunCheck(now time.Time, inst Install, sw Switch) Outcome {
	if !testHost(sw) {
		return Outcome{}
	}
	return runCheck(now, inst, defaultState(), LatestFor(inst, sw), maxCheckDelay)
}

// Query answers an explicit version question: is this build current? It asks
// every time, because the asker is asking now and yesterday's cached answer is
// not this one, and it neither reads nor writes the launch's record, so a
// release the operator put off at a launch is still reported here and no
// snooze is recorded. Its wait is bounded the way the launch check's is, and
// every failure answers None.
func Query(now time.Time, inst Install, sw Switch) Outcome {
	if !testHost(sw) || Disabled() || inst.Method == Unknown || inst.Version == "" {
		return Outcome{}
	}
	return query(now, inst, LatestFor(inst, sw), maxCheckDelay)
}

// query asks latest once and turns its answer into an outcome that knows
// nothing of a snooze, so no cached decision can suppress what it found.
func query(now time.Time, inst Install, latest func() (string, error), deadline time.Duration) Outcome {
	return within(deadline, func() Outcome {
		tag, err := latest()
		if err != nil || !ValidTag(tag) {
			return Outcome{}
		}
		return decide(now, inst, cached{Latest: tag})
	})
}

// testHost reports whether this process may dial. A test run reaches a stub
// host or nothing, never a real one: it has a host when it names a release
// host, or a Switch on this machine.
func testHost(sw Switch) bool {
	return !underTest() || baseURL("") != "" || switchBase(sw.BaseURL) != ""
}

func runCheck(now time.Time, inst Install, state stateStore, latest func() (string, error), deadline time.Duration) Outcome {
	return within(deadline, func() Outcome { return check(now, inst, state, latest) })
}

// within runs work and answers None when it outlasts deadline, so neither
// check can hold a command longer than the wait it budgets.
func within(deadline time.Duration, work func() Outcome) Outcome {
	done := make(chan Outcome, 1)
	go func() { done <- work() }()
	select {
	case o := <-done:
		return o
	case <-time.After(deadline):
		return Outcome{}
	}
}

func check(now time.Time, inst Install, state stateStore, latest func() (string, error)) Outcome {
	if Disabled() || inst.Method == Unknown || inst.Version == "" {
		return Outcome{}
	}
	c := state.read()
	if c.Current != inst.Version || c.due(now) {
		fresh := cached{Current: inst.Version, Checked: now.Unix()}
		tag, err := latest()
		if err != nil || !ValidTag(tag) {
			// Back-date the record so the daily interval runs out in an
			// hour: due is Checked+checkInterval, which is now+retryInterval.
			fresh.Checked = now.Add(-(checkInterval - retryInterval)).Unix()
		} else {
			fresh.Latest = tag
		}
		if c.Current == inst.Version && c.SnoozedFor == fresh.Latest {
			fresh.Snoozed, fresh.SnoozedFor = c.Snoozed, c.SnoozedFor
		}
		_ = state.write(fresh)
		c = fresh
	}
	return decide(now, inst, c)
}

func decide(now time.Time, inst Install, c cached) Outcome {
	if c.Latest == "" {
		return Outcome{}
	}
	if newer, err := IsNewer(inst.Version, c.Latest); err != nil || !newer {
		return Outcome{}
	}
	if c.SnoozedFor == c.Latest && now.Before(time.Unix(c.Snoozed, 0).Add(checkInterval)) {
		return Outcome{}
	}
	action := Warn
	if inst.CanUpgrade() {
		action = Offer
	}
	return Outcome{Action: action, Install: inst, Latest: c.Latest}
}

// Snooze records that the operator answered for o, so the next prompt for the
// same release waits a day. It also stops a relaunch after an upgrade that did
// not change the binary from asking again.
func Snooze(now time.Time, o Outcome) error { return snooze(defaultState(), now, o) }

func snooze(state stateStore, now time.Time, o Outcome) error {
	c := state.read()
	if c.Current != o.Install.Version {
		c = cached{Current: o.Install.Version, Checked: now.Unix(), Latest: o.Latest}
	}
	c.Snoozed, c.SnoozedFor = now.Unix(), o.Latest
	return state.write(c)
}
