package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/PrizmalAi/prizmal-cli/internal/config"
	"github.com/PrizmalAi/prizmal-cli/internal/device"
	"github.com/PrizmalAi/prizmal-cli/internal/envconfig"
	launcher "github.com/PrizmalAi/prizmal-cli/internal/launcher"
	"github.com/PrizmalAi/prizmal-cli/internal/launcher/registry"
	"github.com/spf13/cobra"
)

// defaultApprovalURL is the approval page a login uses when the Switch does not
// report one.
const defaultApprovalURL = "https://app.prizmal.ai/cli/authorize"

// approvalURL asks the Switch where a person approves a device. The page
// belongs to the same deployment as the Switch, so the Switch is the one place
// that knows it, and the CLI holds no setting for it. When the Switch cannot
// say (no such route, an empty or invalid answer, a failure, or no answer at
// all) the login uses the default page and says so, so a CLI newer than its
// Switch still signs in.
func approvalURL(client *device.Client, out io.Writer) string {
	url, err := client.ApprovalURL()
	if err != nil {
		_, _ = fmt.Fprintf(out, "The Switch doesn't report an approval page, so using the default approval page.\n")
		return defaultApprovalURL
	}
	return url
}

// prepareLogin does what a login needs before it prints a URL. It settles the
// device key first, and that step tries one refresh with an existing key. When
// the refresh succeeds the device is already approved: prepareLogin returns the
// token, asks for no approval page, and the caller prints no link. Otherwise it
// asks the Switch for the approval page.
func prepareLogin(client *device.Client, out io.Writer) (string, *device.Key, bool, *device.Token, error) {
	key, created, approved, err := ensureDeviceKey(client, out)
	if err != nil {
		return "", nil, false, nil, err
	}
	if approved != nil {
		return "", key, false, approved, nil
	}
	return approvalURL(client, out), key, created, nil, nil
}

// reportAlreadyApproved says that a login found the device already approved,
// with the deadline when one applies. It prints no link: there is nothing to
// approve.
func reportAlreadyApproved(out io.Writer, token *device.Token) {
	if token.ReauthBy != nil {
		_, _ = fmt.Fprintf(out, "%sThis device is already approved until %s.%s\n",
			launcher.AnsiGreen, token.ReauthBy.Format(time.RFC3339), launcher.AnsiReset)
		_, _ = fmt.Fprintf(out, "Run prizmal login --reapprove to extend it now.\n")
		return
	}
	_, _ = fmt.Fprintf(out, "%sThis device is already approved.%s\n", launcher.AnsiGreen, launcher.AnsiReset)
}

// approvedLoginAction is what a login does when its key is still approved.
type approvedLoginAction int

const (
	// actionReportApproved says the device is already approved and stops.
	actionReportApproved approvedLoginAction = iota
	// actionReapprove shows the approval link and waits for a later deadline. It
	// follows only from --reapprove.
	actionReapprove
	// actionNoDeadline says a --reapprove has nothing to extend and stops.
	actionNoDeadline
)

// planApprovedLogin decides what a login does with a key that is still
// approved. Only --reapprove opens the approval flow, and a key with no
// deadline (Directory Sync manages it) has nothing to extend. A plain login
// never starts an approval on its own, whatever time is left: it reports the
// device approved and names --reapprove.
func planApprovedLogin(token *device.Token, reapprove bool) approvedLoginAction {
	switch {
	case !reapprove:
		return actionReportApproved
	case token.ReauthBy == nil:
		return actionNoDeadline
	default:
		return actionReapprove
	}
}

// deviceKeyExists reports whether this machine has an enrolled (or
// re-approvable) device key.
func deviceKeyExists() bool {
	dir, err := device.Dir()
	if err != nil {
		return false
	}
	_, err = os.Stat(filepath.Join(dir, device.KeyFileName))
	return err == nil
}

// deviceLoginApplies decides whether the command about to run may use device
// login. A device token is a credential the CLI refreshes itself, so a --list,
// a bare --pick, and a launch of any harness with a refresh contract may use
// it. A runner without one cannot rotate the token and falls back to its
// ordinary key source. An unknown word is not a harness; the launch fails on it
// later either way.
func deviceLoginApplies(listFlag bool, args []string) bool {
	if listFlag || len(args) == 0 {
		return true
	}
	spec, err := registry.LookupIntegrationSpec(args[0])
	if err != nil {
		return true
	}
	return launcher.SupportsDeviceMode(spec.Runner)
}

// expiredSignInMessage is the error a launch stops with when the device's
// sign-in expired and nobody signed in again. The helper a harness runs for
// its credential fails with the same words, so the reason is the same on both
// sides of a launch.
const expiredSignInMessage = "this device's sign-in expired; run prizmal login to re-approve it"

// enterDeviceMode turns an enrolled device key into the launch's credential:
// it refreshes a device token and puts it in envconfig, where the catalog
// fetch and the launchers read it. It is a no-op when no device key exists.
//
// Device mode is set only once the refresh actually succeeds — never before
// the call, and never left on after a failed one — so a caller that reads
// envconfig.APIKey() here, with device mode still off, sees exactly the
// flag/env/config chain requireCredentialForRemote and announceKeySource see.
//
// An expired sign-in on a terminal shows the first-run Sign in picker, so the
// operator signs in again without leaving the launch: see signInAfterExpiry.
// The sign-in is expired when the Switch refuses the refresh, and when the
// token cache records a deadline that passed: device.HelperToken never hands
// back a cached token past its deadline, so a launch cannot start a harness on
// one.
//
// Any other token that cannot be refreshed, and an expired sign-in with no
// terminal, stops the launch only when there is nothing else to run with. A
// flag, $PRIZMAL_SWITCH_KEY, or the config file's api_key may already have
// resolved a working switch key before this runs (main.go resolves the config
// key first); device mode outranks that key when the device handshake works,
// not when it fails with a usable credential sitting right there. Silently
// proceeding on the fallback, with one warning, beats hard-erroring a launch
// that has a real key in hand.
//
// deviceLoginApplies decides whether this runs at all. A runner that cannot
// refresh a device token falls back to its ordinary key source.
func enterDeviceMode() error {
	return enterDeviceModeWith(stdinIsTerminal(), launcher.PickOption, readSecret, signInBrowser)
}

// enterDeviceModeWith holds the body of enterDeviceMode with its inputs
// supplied: whether anyone is at a terminal, the picker, how a pasted key is
// read, and the browser sign-in. A test supplies fakes for each, so it never
// opens a terminal, a browser or a real Switch.
func enterDeviceModeWith(interactive bool, pick menuPicker, read keyReader, browserSignIn func() error) error {
	if !deviceKeyExists() {
		return nil
	}
	key, err := device.LoadKey()
	if err != nil {
		return err
	}

	dir, err := device.Dir()
	if err != nil {
		return err
	}
	cache := device.TokenCache{Dir: dir, Load: loadCachedToken}
	client := device.NewClient(envconfig.BaseURL())
	token, ct, err := device.HelperToken(client, key, time.Now(), cache)
	if err != nil && interactive && errors.Is(err, device.ErrReauthRequired) {
		signedIn, serr := signInAfterExpiry(pick, read, browserSignIn)
		if serr != nil {
			return serr
		}
		if !signedIn {
			// The operator chose a switch key, which already sits in envconfig.
			return nil
		}
		// The browser sign-in re-approved the same key, so the refresh that
		// failed now returns a token.
		token, ct, err = device.HelperToken(client, key, time.Now(), cache)
		if err != nil {
			return deviceRefreshError(err)
		}
	}
	if err != nil {
		if fallback, src := envconfig.APIKey(), envconfig.APIKeySource(); fallback != "" {
			fmt.Fprintf(os.Stderr, "warning: device key could not refresh (%v); using the switch key from %s instead\n", err, src)
			return nil
		}
		return deviceRefreshError(err)
	}

	envconfig.SetDeviceMode(true)
	envconfig.SetDeviceToken(token)
	// The harness refresh interval follows the lifetime this refresh reported.
	envconfig.SetDeviceTokenLifetime(ct.Lifetime())
	return nil
}

// deviceRefreshError names the cause and the fix for a refresh the Switch
// refused. A launch and the helper both report through it, so an expired
// sign-in reads the same whether it stops a launch or fails a running session.
func deviceRefreshError(err error) error {
	switch {
	case errors.Is(err, device.ErrReauthRequired):
		return errors.New(expiredSignInMessage)
	case errors.Is(err, device.ErrDeviceRevoked):
		return fmt.Errorf("this device was revoked; run prizmal login to enroll a new key")
	case errors.Is(err, device.ErrNotAuthorized) || errors.Is(err, device.ErrDeviceUnknown):
		return fmt.Errorf("device not authorized; run prizmal login to re-approve this device")
	}
	return err
}

// currentKeyOption is the row the expired sign-in picker adds when a flag,
// $PRIZMAL_SWITCH_KEY or the config file already holds a switch key.
const currentKeyOption = "current"

// signInAfterExpiry shows the first-run Sign in picker after the device's
// sign-in expired. It reports true when the browser row re-approved the
// device, so the caller retries the refresh, and false when a switch key will
// carry the launch: a pasted one, saved the way the first run saves it, or the
// one already set, which the picker offers as a third row. A backed-out picker
// or an empty paste stops the launch with expiredSignInMessage, so nothing
// launches on a key the operator did not choose.
func signInAfterExpiry(pick menuPicker, read keyReader, browserSignIn func() error) (bool, error) {
	fmt.Fprintf(os.Stderr, "%sThis device's sign-in expired.%s\n", launcher.AnsiYellow, launcher.AnsiReset)
	// A named profile holds one credential kind. It reads no switch key, so a
	// pasted key would replace the device login it was launched with; the only
	// way back into the same enrollment is the browser.
	options := firstRunSignInOptions()
	if envconfig.Sealed() {
		options = options[:1]
	} else if envconfig.APIKey() != "" {
		options = append(options, launcher.Option{
			Label:       "Use the key already set",
			Value:       currentKeyOption,
			Description: "From " + string(envconfig.APIKeySource()),
		})
	}
	choice, err := pick(firstRunSignInHeading, options)
	if err != nil {
		if errors.Is(err, launcher.ErrCancelled) {
			return false, errors.New(expiredSignInMessage)
		}
		return false, err
	}
	switch choice {
	case "browser":
		return true, browserSignIn()
	case "key":
		cfg, err := configFromPastedKey(read)
		if err != nil {
			return false, err
		}
		if cfg == nil {
			return false, errors.New(expiredSignInMessage)
		}
		resolved, err := cfg.APIKey.Resolve()
		if err != nil {
			return false, err
		}
		// The pasted key carries this launch over $PRIZMAL_SWITCH_KEY, and the
		// launch names it as pasted. The variable still outranks the config
		// file on later launches, so say that it holds the previous key.
		envconfig.SetPastedAPIKey(resolved)
		if envconfig.EnvAPIKey() != "" {
			fmt.Fprintf(os.Stderr, "$%s still holds the previous key, and later launches use it over the key saved now. Unset it to use the saved key.\n", envconfig.KeyEnvVar)
		}
		return false, nil
	case currentKeyOption:
		return false, nil
	default:
		return false, fmt.Errorf("unexpected sign-in choice %q", choice)
	}
}

// warnReauthDeadline prints the sign-in deadline warning when device mode is on
// and the deadline is under a day away. It reads the token cache the refresh
// just wrote, and prints nothing for a member with no deadline.
func warnReauthDeadline(out io.Writer, now time.Time) {
	if !envconfig.DeviceMode() {
		return
	}
	ct, err := device.LoadCachedToken()
	if err != nil || ct == nil {
		return
	}
	if w := device.ReauthWarning(ct.ReauthBy, now); w != "" {
		_, _ = fmt.Fprintf(out, "%s%s%s\n", launcher.AnsiYellow, w, launcher.AnsiReset)
	}
}

// loadCachedToken reads the token cache for HelperToken, returning nil when
// there is none.
func loadCachedToken() *device.CachedToken {
	ct, err := device.LoadCachedToken()
	if err != nil {
		return nil
	}
	return ct
}

// loginKeyLine is the line a login prints about the key it wrote, naming the
// directory the key is in: ~/.prizmal for the default profile, and
// ~/.prizmal/profiles/<name>/ for a named one.
func loginKeyLine(created bool, dir string) string {
	if !created {
		return "Re-approving the device key already on this machine."
	}
	// Write the home directory as ~, the way the rest of the CLI's messages
	// spell it, so the line reads the same on every machine.
	if home, err := os.UserHomeDir(); err == nil && home != "" && strings.HasPrefix(dir, home+string(filepath.Separator)) {
		dir = "~" + strings.TrimPrefix(dir, home)
	}
	return "Generated a new device key at " + filepath.Join(dir, device.KeyFileName)
}

// cmdLogin is `prizmal login`: it enrolls this machine, or re-approves the
// device it already enrolled.
//
// Re-approval is deliberate. The device key is generated once; a login on a
// machine that has one reuses it, so the Config API updates the same device
// row the tenant already trusts and the device id does not change. Minting a
// new key here would silently orphan the old enrollment and leave the operator
// comparing a fingerprint against a device the browser page never showed. The
// one exception is a revoked device, which the Switch refuses for good:
// ensureDeviceKey replaces that key.
func cmdLogin(cmd *cobra.Command, _ []string) error {
	flagURL, _ := cmd.Flags().GetString("url")
	flagKey, _ := cmd.Flags().GetString("api-key")
	flagProfile, _ := cmd.Flags().GetString("profile")
	if _, err := ensureLoginProfile(flagProfile, flagURL, cmd.Flags().Changed("url")); err != nil {
		return err
	}
	profileName, err := applyURLPrecedence(flagProfile, flagURL, flagKey, cmd.Flags().Changed("url"))
	if err != nil {
		return err
	}
	device.SetProfile(profileName)

	// A profile holds one credential kind. A login enrolls a device key, so a
	// profile that names a switch key is refused rather than given a second
	// kind behind the operator's back.
	if err := loginKindRefusal(profileName); err != nil {
		return err
	}

	reapprove, _ := cmd.Flags().GetBool("reapprove")

	client := device.NewClient(envconfig.BaseURL())
	appURL, key, created, approved, err := prepareLogin(client, os.Stderr)
	if err != nil {
		return err
	}
	var reapproveFrom *time.Time
	if approved != nil {
		// A key still inside its approval. Keep the fresh token, then either
		// finish or extend the approval.
		if err := approved.Cached().Save(); err != nil {
			return err
		}
		switch planApprovedLogin(approved, reapprove) {
		case actionNoDeadline:
			fmt.Fprintf(os.Stderr, "This device has no sign-in deadline to extend.\n")
			return nil
		case actionReportApproved:
			reportAlreadyApproved(os.Stderr, approved)
			return nil
		}
		appURL = approvalURL(client, os.Stderr)
		reapproveFrom = approved.ReauthBy
	}

	fmt.Fprintf(os.Stderr, "\nSigning in with your browser...\n")
	dir, err := device.Dir()
	if err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, loginKeyLine(created, dir))

	token, err := device.Login(client, key, device.LoginOptions{
		ApprovalURL: appURL,
		DeviceName:  deviceName(),
		Reapprove:   reapproveFrom,
		Out:         os.Stderr,
	})
	if err != nil {
		return err
	}

	if err := token.Cached().Save(); err != nil {
		return err
	}

	fmt.Fprintf(os.Stderr, "%sThis device is approved.%s\n", launcher.AnsiGreen, launcher.AnsiReset)
	if token.ReauthBy != nil {
		fmt.Fprintf(os.Stderr, "Re-approve before %s.\n", token.ReauthBy.Format(time.RFC3339))
	}
	return nil
}

// cmdAuthToken is `prizmal auth token`, the Claude Code apiKeyHelper. It prints
// one credential on stdout and nothing else: one device token. Claude Code
// captures stdout and rejects anything that is not a single printable-ASCII
// line within its size limit. Every diagnostic goes to stderr.
//
// A failure exits non-zero with its cause and its fix on stderr. A harness
// that gets no credential sends the request anyway and reports whatever the
// Switch answers, so the helper's own words are the only place the real
// reason appears: Claude Code blamed the selected model for a sign-in that had
// expired, because the helper had said only "run prizmal login". The command
// returns every failure as a helperError, which main prints as plain text.
//
// The helper answers for the device sign-in alone, with one exception: a
// switch key the operator set for the session itself, on --api-key or in
// $PRIZMAL_SWITCH_KEY, keeps a running session alive past the sign-in deadline
// and is printed with a warning on stderr. The config file's api_key is the
// profile's stored credential, which the device login outranks at launch, and
// it never stands in for the device token: the helper names the expired sign-in
// and exits non-zero instead, as it does for every other refusal.
func cmdAuthToken(cmd *cobra.Command, _ []string) error {
	flagURL, _ := cmd.Flags().GetString("url")
	flagKey, _ := cmd.Flags().GetString("api-key")
	if _, err := applyURLPrecedence("", flagURL, flagKey, cmd.Flags().Changed("url")); err != nil {
		return err
	}
	profileName := envconfig.Profile()

	// A sealed profile that holds a switch key is served by that key. The
	// device key belongs to another credential, and reading it would fail the
	// helper with "device not authorized" on a Switch that never enrolled it.
	if profileName != config.DefaultProfileName {
		cfg, err := readConfig()
		if err != nil {
			return err
		}
		if key := cfg.Settings(profileName).APIKey; key != nil {
			resolved, err := key.Resolve()
			if err != nil {
				return err
			}
			if !device.ValidHelperOutput(resolved) {
				return fmt.Errorf("the profile's api key is not printable ASCII within Claude Code's limit")
			}
			// stdout carries the key and nothing else.
			_, _ = fmt.Fprintln(os.Stdout, resolved)
			return nil
		}
		if !cfg.Settings(profileName).DeviceLogin {
			return fmt.Errorf("profile %q holds no credential; set api_key or device_login in its entry", profileName)
		}
		// A device login takes the device path below, which reads the key under
		// this profile's directory and refreshes it against this profile's
		// Switch.
	}

	key, err := device.LoadKey()
	if err != nil {
		if errors.Is(err, device.ErrNoDeviceKey) {
			return fmt.Errorf("no device key on this machine; run prizmal login")
		}
		return err
	}

	dir, err := device.Dir()
	if err != nil {
		return err
	}
	client := device.NewClient(envconfig.BaseURL())
	token, _, err := device.HelperToken(client, key, time.Now(), device.TokenCache{Dir: dir, Load: loadCachedToken})
	if err != nil {
		// A running session cannot restart when the device's sign-in deadline
		// passes, so the helper falls back the way the launcher does when the
		// operator set a switch key for this session, on --api-key or in
		// $PRIZMAL_SWITCH_KEY: that key keeps the session alive. The warning
		// goes to stderr, because stdout carries the credential and nothing
		// else. Run prizmal login to go back to the device token; Claude Code
		// runs this helper again on its next refresh.
		//
		// The config file's api_key is not such a key. It is the profile's
		// stored default, which the device login outranks at launch, so
		// printing it in place of the device token would run the session on a
		// durable key beside an expired sign-in nothing re-approved.
		//
		// Only the sign-in deadline falls back to a switch key: a revoked or
		// unknown device keeps failing closed. A throttle, an outage or an
		// unreachable switch is not a verdict, and the helper has already
		// printed the unexpired cached token for those when it held one.
		if fallback, src := envconfig.ExplicitAPIKey(); errors.Is(err, device.ErrReauthRequired) && fallback != "" && device.ValidHelperOutput(fallback) {
			fmt.Fprintf(os.Stderr, "warning: this device's sign-in deadline passed; using the switch key from %s instead. Run prizmal login to sign in again.\n", src)
			_, _ = fmt.Fprintln(os.Stdout, fallback)
			return nil
		}
		// A refusal is named the way a launch names it: the expired sign-in,
		// the revoked device, or the "device not authorized" the Switch sends
		// for every other check, which this never guesses at. Any other
		// failure is the refresh's own error, which names what went wrong.
		return deviceRefreshError(err)
	}
	if !device.ValidHelperOutput(token) {
		return fmt.Errorf("the device token is not printable ASCII within Claude Code's limit")
	}
	// stdout carries the token and nothing else.
	_, _ = fmt.Fprintln(os.Stdout, token)
	return nil
}

// helperError marks a failure of `prizmal auth token`. A harness captures the
// helper's stderr and prints it inside a message of its own, where the colour
// codes main wraps an error in arrive as stray characters. main prints a
// helperError without them.
type helperError struct{ err error }

func (e helperError) Error() string { return e.err.Error() }
func (e helperError) Unwrap() error { return e.err }

// applyURLPrecedence settles the base URL and key the way the root command
// does, for a subcommand that does not go through the root's RunE: --url, then
// $PRIZMAL_SWITCH_URL, then the config file. It never prompts and never writes.
//
// A malformed URL from any of the three is refused before it is applied, for
// the reason the root command refuses one.
//
// A config file that exists but cannot be read is an error, not a fallback to
// the default URL: signing in would otherwise approve a non-production device
// on the production page, the exact wrong answer when the file's base_url was
// unreadable.
func applyURLPrecedence(flagProfile, flagURL, flagKey string, flagURLSet bool) (string, error) {
	cfg, err := readConfig()
	if err != nil {
		return "", fmt.Errorf("could not read the config file: %w", err)
	}
	profileName, err := config.SelectProfile(cfg, flagProfile, os.Getenv(envconfig.ProfileEnvVar))
	if err != nil {
		return "", err
	}
	envconfig.SetProfile(profileName)
	envconfig.SetSealed(profileName != config.DefaultProfileName)
	device.SetProfile(profileName)
	settings := cfg.Settings(profileName)
	if profileName != config.DefaultProfileName && settings.BaseURL == "" {
		return "", fmt.Errorf("profile %q names no Switch: set base_url in its entry in %s", profileName, config.PrizmalFileName)
	}
	if err := checkBaseURLSources(cfg, profileName, flagURLSet, flagURL); err != nil {
		return "", err
	}
	if err := sealProfile(profileName, settings, flagKey != "", flagURLSet, flagURL); err != nil {
		return "", err
	}
	envconfig.SetBaseURL(flagURL)
	envconfig.SetAPIKey(flagKey)
	if settings.BaseURL != "" {
		envconfig.SetConfigBaseURL(settings.BaseURL)
	}
	if err := installProfileAPIKey(profileName, settings, flagKey); err != nil {
		return "", err
	}
	announceProfileSeal(profileName)
	return profileName, nil
}

// deviceName is the label offered to the consent page, from the machine's
// hostname. The page decides the name it enrolls; this is a suggestion.
func deviceName() string {
	host, err := os.Hostname()
	if err != nil || host == "" {
		return "prizmal-cli"
	}
	return host
}

// deviceCommands returns the `login` and `auth` subcommands.
func deviceCommands() []*cobra.Command {
	login := &cobra.Command{
		Use:   "login",
		Short: "Sign in; re-run it to renew an expired sign-in or replace a revoked key",
		Long: `Sign in through your browser to approve this machine.

prizmal generates an ed25519 device key in the selected profile's directory:
~/.prizmal for the default profile, and ~/.prizmal/profiles/NAME/ for a named
one. It prints a URL and a fingerprint. Open the URL on any machine with a
browser, confirm the fingerprint, and allow. There is no localhost listener, so
this works over SSH, and login works on a machine with no browser: open the
printed URL anywhere. The CLI then polls until the approval lands and stores the
first device token.

--profile NAME signs that profile in, creating it when the file does not hold it;
a new profile needs --url or $PRIZMAL_SWITCH_URL. A profile that holds a switch
key refuses a login: one profile holds one credential kind.

Running login again renews a sign-in that expired, and re-approves the device key
this profile already has, so the device id does not change. A device that is
still approved is reported as such, with its sign-in deadline. When the Switch
reports that the key was revoked, login asks whether to back the key up, makes a
new one, and approves that.

--reapprove pushes the deadline back now, and still needs a browser, because the
URL it prints has to be confirmed there.`,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE:          cmdLogin,
	}
	login.Flags().Bool("reapprove", false, "push the sign-in deadline back now; still needs a browser to confirm")
	login.Flags().String("profile", "", "profile to sign in (or $"+envconfig.ProfileEnvVar+")")
	login.Flags().String("url", "", "Switch URL (default "+envconfig.DefaultURL+")")
	login.Flags().String("api-key", "", "provider API key (or $"+envconfig.KeyEnvVar+")")
	auth := &cobra.Command{
		Use:   "auth",
		Short: "Device credential helpers",
		Long: `Device credential helpers.

prizmal login shows the sign-in status and its deadline: it reports a device that
is still approved, and re-approves one that is not. auth status prints the
deadline without contacting the Switch. auth token prints one device token for a
harness to read, and you do not run it by hand.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
	}
	token := &cobra.Command{
		Use:   "token",
		Short: "Print one device token (the Claude Code apiKeyHelper)",
		Long: `Print one device token on stdout and nothing else.

This is the command Claude Code runs as its apiKeyHelper. A cached token with
at least half its life left is printed as is; otherwise the CLI signs a refresh
with the device key and prints the token the Switch returns. Diagnostics go to
stderr; stdout carries only the token, because Claude Code reads stdout as the
credential. A failure exits non-zero and names its cause and its fix on stderr,
as plain text: an expired sign-in says so and says to run prizmal login.

It works on a machine that already ran prizmal login, and reads the selected
profile's device key. A CI machine holds none: give it a switch key in
$` + envconfig.KeyEnvVar + ` instead.`,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := cmdAuthToken(cmd, args); err != nil {
				return helperError{err}
			}
			return nil
		},
	}
	token.Flags().String("url", "", "Switch URL (default "+envconfig.DefaultURL+")")
	token.Flags().String("api-key", "", "provider API key (or $"+envconfig.KeyEnvVar+")")
	auth.AddCommand(token, authStatusCommand())

	return []*cobra.Command{login, auth}
}
