package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/PrizmalAi/prizmal-cli/internal/config"
	"github.com/PrizmalAi/prizmal-cli/internal/device"
	"github.com/PrizmalAi/prizmal-cli/internal/envconfig"
	launcher "github.com/PrizmalAi/prizmal-cli/internal/launcher"
	"github.com/PrizmalAi/prizmal-cli/internal/update"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// updateUI is everything the update prompt touches, so a test drives each
// answer without a terminal, a package manager or a re-exec.
type updateUI struct {
	interactive bool
	pick        func(heading string, options []launcher.Option) (string, error)
	upgrade     func(update.Install, string) error
	relaunch    func(path string, args []string) error
	snooze      func(update.Outcome)
	out         io.Writer
	args        []string
}

// checkForUpdate runs before a launch. It never fails the launch: only the
// operator choosing Exit ends it.
func checkForUpdate() error {
	o := update.RunCheck(time.Now(), update.Current(version), updateSwitch())
	if o.Action == update.None {
		return nil
	}
	ui := updateUI{
		interactive: !yes && updateTerminal(),
		pick:        launcher.PickOption,
		upgrade: func(i update.Install, latest string) error {
			return update.Upgrade(i, latest, os.Stderr, os.Stderr)
		},
		relaunch: relaunchSelf,
		snooze:   func(o update.Outcome) { _ = update.Snooze(time.Now(), o) },
		out:      os.Stderr,
		args:     os.Args[1:],
	}
	return ui.handle(o)
}

// reportVersionNotice answers the other half of `prizmal --version`: whether
// the Switch offers this caller a newer release. The version line cobra
// printed stays the whole of stdout, and the notice goes to stderr, where the
// launch prompt writes. It runs no menu and records no snooze, so a script may
// ask as often as it likes, and it never changes the exit code: a failed or
// slow query leaves the run exactly as it was.
func reportVersionNotice(cmd *cobra.Command) {
	sw, ok := versionSwitch(cmd)
	if !ok {
		return
	}
	o := update.Query(time.Now(), update.Current(version), sw)
	if o.Action == update.None {
		return
	}
	ui := updateUI{out: os.Stderr}
	ui.say("%sprizmal %s is available. You have %s.%s\n", launcher.AnsiYellow, o.Latest, o.Install.Version, launcher.AnsiReset)
	if o.Action == update.Offer {
		ui.say("%sUpgrade with: %s%s\n", launcher.AnsiYellow, strings.Join(o.Install.UpgradeCommand(o.Latest), " "), launcher.AnsiReset)
		return
	}
	ui.say("%s%s%s\n", launcher.AnsiYellow, updateAdvice(o), launcher.AnsiReset)
}

// versionSwitch resolves the profile this run asks as, the way a launch does,
// so a canary profile hears about the release its own credential is offered.
// A selection or a URL a launch would refuse is no reason for a version ask to
// fail, so a refusal leaves the notice off and the version line stands alone.
func versionSwitch(cmd *cobra.Command) (update.Switch, bool) {
	cfg, err := readConfig()
	if err != nil {
		return update.Switch{}, false
	}
	profileName, err := selectedProfile(cfg, profile, false)
	if err != nil {
		return update.Switch{}, false
	}
	envconfig.SetProfile(profileName)
	envconfig.SetSealed(profileName != config.DefaultProfileName)
	device.SetProfile(profileName)
	if profileName != config.DefaultProfileName && cfg.Settings(profileName).BaseURL == "" {
		return update.Switch{}, false
	}
	if err := checkBaseURLSources(cfg, profileName, cmd.Flags().Changed("url"), url); err != nil {
		return update.Switch{}, false
	}
	return updateSwitch(), true
}

// updateSwitch is the Switch the check asks which release this install may be
// offered, and the credential it sends. The check runs after the profile
// selection, so this resolves the URL the way the launch will: the flag, then
// $PRIZMAL_SWITCH_URL, then the selected profile's base_url, then the default.
// It never prompts and never fails the launch.
//
// The credential is the device token this machine mints from its device key
// for the default profile, else a switch key from the flag, the environment or
// the selected profile. It is looked up only when the check is due, so a day's
// second launch reads neither a config command nor the Switch. With neither a
// device nor a key, the check asks as an anonymous caller.
func updateSwitch() update.Switch {
	// The launch sets the same URL moments later, so setting it here changes
	// nothing it reads. The check asks the Switch itself, so it reads the
	// upstream URL: a relay's loopback address is never where it asks.
	envconfig.SetBaseURL(url)
	cfg, err := config.Load()
	if err != nil {
		cfg = nil
	}
	if settings := cfg.Settings(envconfig.Profile()); settings.BaseURL != "" {
		envconfig.SetConfigBaseURL(settings.BaseURL)
	}
	base := envconfig.UpstreamBaseURL()
	return update.Switch{
		BaseURL: base,
		Credential: func() string {
			return updateCredential(cfg, base)
		},
	}
}

// updateCredential returns the credential for the update check, or "" for none.
//
// It follows a launch. For the default profile, a machine with a device key
// signs in as that device, and the device token outranks every switch key, so
// the switch key never leaves a machine whose device can speak for it. A device
// that cannot refresh leaves the switch key in place, as a launch falls back to
// it. A named profile never sends the machine's device token: the token belongs
// to another Switch, and the check asks this profile's Switch.
//
// It reads each switch key source itself and never calls envconfig.APIKey. That
// function answers a device-mode or loopback-relay placeholder first, and a
// placeholder is not a credential the Switch accepts.
func updateCredential(cfg *config.Config, base string) string {
	if envconfig.Sealed() {
		// A named profile's credential is the one its entry holds. The flag,
		// the environment and this machine's device token all belong to the
		// default profile's Switch, so none of them is read here.
		if key := cfg.Settings(envconfig.Profile()).APIKey; key != nil {
			if v, err := key.Resolve(); err == nil && strings.TrimSpace(v) != "" {
				return v
			}
		}
		return ""
	}
	// An unselected process runs the default profile, so the empty name takes
	// the default chain too; the check must not fall through to an anonymous
	// request on a machine configured only with the top level.
	if profile := envconfig.Profile(); profile == "" || profile == config.DefaultProfileName {
		if token := updateDeviceToken(base); token != "" {
			return token
		}
	}
	if key := strings.TrimSpace(apiKey); key != "" {
		return key
	}
	if key := envconfig.EnvAPIKey(); key != "" {
		return key
	}
	if key := cfg.Settings(envconfig.Profile()).APIKey; key != nil {
		if v, err := key.Resolve(); err == nil && strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// updateDeviceToken mints, or reuses from the cache, the device token for this
// machine's device key. It returns "" when there is no device key or the device
// cannot refresh.
func updateDeviceToken(base string) string {
	if !deviceKeyExists() {
		return ""
	}
	key, err := device.LoadKey()
	if err != nil {
		return ""
	}
	dir, err := device.Dir()
	if err != nil {
		return ""
	}
	// The helper writes a refreshed token under its lock, so the launch that
	// follows reads this cache instead of refreshing again inside the
	// Switch's refresh throttle.
	token, _, err := device.HelperToken(device.NewClient(base), key, time.Now(),
		device.TokenCache{Dir: dir, Load: loadCachedToken})
	if err != nil {
		return ""
	}
	return token
}

// updateTerminal reports whether prizmal can ask: a person on stdin, and a
// terminal for the menu. A launch piped through another command only warns.
var updateTerminal = func() bool {
	return launcher.StdinIsTerminal() && term.IsTerminal(int(os.Stdout.Fd()))
}

const updateHeading = "Update available"

const (
	choiceUpgrade  = "upgrade"
	choiceContinue = "continue"
	choiceExit     = "exit"
)

func (ui updateUI) handle(o update.Outcome) error {
	have := o.Install.Version
	cmd := strings.Join(o.Install.UpgradeCommand(o.Latest), " ")

	if o.Action == update.Offer {
		ui.say("%sprizmal %s is available. You have %s.%s\n", launcher.AnsiYellow, o.Latest, have, launcher.AnsiReset)
		if !ui.interactive {
			ui.say("%sUpgrade with: %s%s\n", launcher.AnsiYellow, cmd, launcher.AnsiReset)
			return nil
		}
		choice, err := ui.pick(updateHeading, []launcher.Option{
			{Label: "Upgrade now", Value: choiceUpgrade, Description: cmd},
			{Label: "Not now", Value: choiceContinue, Description: "Continue with " + have},
		})
		switch {
		case errors.Is(err, launcher.ErrCancelled):
			// Esc leaves, as it does in every other menu.
			return launcher.ErrCancelled
		case err != nil || choice != choiceUpgrade:
			ui.snooze(o)
			return nil
		}
		return ui.upgradeAndRelaunch(o)
	}

	ui.say("%sprizmal %s is available. You have %s.%s\n", launcher.AnsiYellow, o.Latest, have, launcher.AnsiReset)
	ui.say("%s%s%s\n", launcher.AnsiYellow, updateAdvice(o), launcher.AnsiReset)
	if !ui.interactive {
		return nil
	}
	choice, err := ui.pick(updateHeading, []launcher.Option{
		{Label: "Continue", Value: choiceContinue, Description: "Run " + have},
		{Label: "Exit", Value: choiceExit},
	})
	switch {
	case errors.Is(err, launcher.ErrCancelled), err == nil && choice == choiceExit:
		return launcher.ErrCancelled
	}
	// Any other menu failure continues on the current version, as the offer
	// above does.
	ui.snooze(o)
	return nil
}

// updateAdvice is how this install gets the release, for the installs prizmal
// cannot run an upgrade for.
func updateAdvice(o update.Outcome) string {
	switch o.Install.Method {
	case update.GoInstall:
		return "Upgrade with: " + strings.Join(o.Install.UpgradeCommand(o.Latest), " ")
	case update.Source:
		return "Pull the latest source and rebuild."
	default:
		return "Download it from https://github.com/" + update.RepoPath + "/releases/latest"
	}
}

func (ui updateUI) upgradeAndRelaunch(o update.Outcome) error {
	have := o.Install.Version
	// Snooze first: a relaunch that is still the old binary must not ask again.
	ui.snooze(o)
	if err := ui.upgrade(o.Install, o.Latest); err != nil {
		ui.say("%sUpgrade failed: %v. Continuing with %s.%s\n", launcher.AnsiYellow, err, have, launcher.AnsiReset)
		return nil
	}
	ui.say("%sUpgraded prizmal to %s. Restarting.%s\n", launcher.AnsiGreen, o.Latest, launcher.AnsiReset)
	if err := ui.relaunch(relaunchPath(o.Install), ui.args); err != nil {
		ui.say("%sCould not restart: %v. Continuing with %s.%s\n", launcher.AnsiYellow, err, have, launcher.AnsiReset)
	}
	return nil
}

// relaunchPath is where the new binary lives. Homebrew deletes the old
// Caskroom directory, so its link in <prefix>/bin is the path that still works.
func relaunchPath(i update.Install) string {
	if i.Method == update.Homebrew {
		return i.BrewLink()
	}
	return i.Exe
}

// relaunchSelf replaces this process with the binary at path. It returns only
// when the exec failed.
var relaunchSelf = func(path string, args []string) error {
	if runtime.GOOS == "windows" {
		return fmt.Errorf("a running binary cannot be replaced on Windows")
	}
	return execProcess(path, args, os.Environ())
}

// say writes to the prompt's output. A closed stderr is no reason to stop the
// launch, so the write error is dropped.
func (ui updateUI) say(format string, a ...any) { _, _ = fmt.Fprintf(ui.out, format, a...) }
