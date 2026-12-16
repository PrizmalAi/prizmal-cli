package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	neturl "net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/PrizmalAi/prizmal-cli/internal/config"
	"github.com/PrizmalAi/prizmal-cli/internal/device"
	"github.com/PrizmalAi/prizmal-cli/internal/envconfig"
	launcher "github.com/PrizmalAi/prizmal-cli/internal/launcher"
	"github.com/PrizmalAi/prizmal-cli/internal/launcher/registry"
	"github.com/PrizmalAi/prizmal-cli/internal/update"
)

// doctorStatus is one line's state: the four the model defines.
type doctorStatus string

const (
	doctorOK   doctorStatus = "ok"
	doctorWarn doctorStatus = "warn"
	doctorFail doctorStatus = "fail"
	doctorNA   doctorStatus = "na"
)

// doctorCheck is one line of the report. The text rendering and the JSON object
// print the same record, so a rule about what a line may carry holds for both.
type doctorCheck struct {
	Name     string       `json:"name"`
	Status   doctorStatus `json:"status"`
	Subject  string       `json:"subject,omitempty"`
	Detail   string       `json:"detail,omitempty"`
	Saw      string       `json:"saw,omitempty"`
	Expected string       `json:"expected,omitempty"`
}

// doctorReport is the whole answer: one record per check, the counts, and the
// exit status they produce.
type doctorReport struct {
	Profile  string        `json:"profile"`
	Checks   []doctorCheck `json:"checks"`
	Warnings int           `json:"warnings"`
	Failures int           `json:"failures"`
	Exit     int           `json:"exit"`
}

// doctorCheckOrder is the order the report prints: the two cached lines frame
// it, the file and the profile open it, and the harness lines sit before the
// update cache the way a person reads a machine from the outside in.
var doctorCheckOrder = []string{
	"prizmal", "config", "profile", "switch", "credential", "tenant", "default",
	"claude", "codex", "cline", "kilo", "opencode", "pi", "updates",
}

// doctorOptions is what the command line and the environment decided before any
// check ran.
type doctorOptions struct {
	json    bool
	url     string
	key     string
	profile string
	urlSet  bool
	keySet  bool
	now     time.Time
}

// doctorCommand returns `prizmal doctor`. It parses its own flags because a
// flag the command does not know is exit 3, and the root command's error path
// exits 1 for every parse failure.
func doctorCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Report whether this machine can launch a harness against the Switch",
		Long: `Report one line per check: this build and the release it was told about, the
config file, the profile, the Switch, the credential source, the tenant's model
count, the saved default, one line per harness whose configuration names a
Switch, and the release-check cache.

The command sends one request, GET <switch>/v1/models, with the credential a
launch would send, and writes nothing. It exits 0 when every check passes or is
not applicable, 1 on a warning, 2 on a failure, and 3 when it could not run its
checks: a profile the file does not hold, or a flag it does not know.

--json prints one object instead of the aligned text, with the same records.`,
		DisableFlagParsing: true,
		RunE:               cmdDoctor,
	}
}

// cmdDoctor parses doctor's own flags, prints the report, and exits with the
// status the checks produced.
func cmdDoctor(cmd *cobra.Command, args []string) error {
	// cobra hands a subcommand the rest of the line, so `prizmal --list doctor`
	// arrives here as an unknown flag. --list answers a question about the
	// tenant and doctor is a command of its own, so the refusal names the
	// command that answers it instead of a bare parse error.
	if listFlag || slices.Contains(args, "--list") || slices.Contains(args, "-l") {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "error: --list prints this key's model names and does not run a command; run `prizmal --list`")
		os.Exit(3)
	}
	opts, err := parseDoctorArgs(args)
	if errors.Is(err, pflag.ErrHelp) {
		return cmd.Help()
	}
	if err != nil {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "error: %v\n", err)
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "usage: prizmal doctor [--json] [--profile NAME] [--url URL] [--api-key KEY]\n")
		os.Exit(3)
	}
	if code := runDoctor(cmd.OutOrStdout(), opts); code != 0 {
		os.Exit(code)
	}
	return nil
}

// parseDoctorArgs reads doctor's flags. It takes them itself rather than
// through cobra so an unknown flag reaches the operator as exit 3 with doctor's
// own usage line.
func parseDoctorArgs(args []string) (doctorOptions, error) {
	fs := pflag.NewFlagSet("doctor", pflag.ContinueOnError)
	fs.SetOutput(io.Discard)
	opts := doctorOptions{now: time.Now()}
	fs.BoolVar(&opts.json, "json", false, "print one JSON object instead of the report")
	fs.StringVar(&opts.profile, "profile", "", "profile to report on (or $"+envconfig.ProfileEnvVar+")")
	fs.StringVarP(&opts.url, "url", "u", "", "provider base URL (or $"+envconfig.EnvVar+")")
	fs.StringVarP(&opts.key, "api-key", "k", "", "provider API key (or $"+envconfig.KeyEnvVar+")")
	if err := fs.Parse(args); err != nil {
		return opts, err
	}
	opts.urlSet = fs.Changed("url")
	opts.keySet = fs.Changed("api-key")
	if rest := fs.Args(); len(rest) > 0 {
		return opts, fmt.Errorf("doctor takes no arguments; got %q", rest[0])
	}
	return opts, nil
}

// runDoctor builds the report, prints it, and answers the exit status.
func runDoctor(w io.Writer, opts doctorOptions) int {
	// The command resolves the profile through the same process-wide state a
	// launch uses, so it puts that state back before it returns: a caller that
	// runs more than one command in a process must not inherit this one's
	// Switch.
	defer resetDoctorState()
	report := buildDoctorReport(opts)
	if opts.json {
		renderDoctorJSON(w, report)
	} else {
		renderDoctorText(w, report)
	}
	return report.Exit
}

// buildDoctorReport runs the checks in the order the report prints.
func buildDoctorReport(opts doctorOptions) doctorReport {
	resetDoctorState()
	checks := map[string]doctorCheck{}

	cached := update.ReadCachedCheck()
	checks["prizmal"] = doctorPrizmalLine(cached)
	checks["updates"] = doctorUpdatesLine(cached, opts.now)

	cfgPath, _ := config.Path()
	cfg, cfgErr := loadDoctorConfig()
	checks["config"] = doctorConfigLine(cfgPath, cfgErr)

	profileName, reason, profileErr := doctorProfile(cfg, cfgErr, opts.profile)
	if cfgErr != nil {
		profileErr = nil
		checks["profile"] = doctorCheck{Name: "profile", Status: doctorNA, Detail: "not checked: the config file does not parse"}
	} else {
		checks["profile"] = doctorProfileLine(profileName, reason, profileErr)
	}

	// Every line below describes one profile. A file the command cannot read,
	// or a name the file does not hold, leaves them with nothing to report.
	resolved := cfgErr == nil && profileErr == nil
	envconfig.SetProfile(profileName)
	envconfig.SetSealed(profileName != config.DefaultProfileName)
	device.SetProfile(profileName)
	var settings config.Settings
	if cfgErr == nil {
		settings = cfg.Settings(profileName)
		if settings.BaseURL != "" {
			envconfig.SetConfigBaseURL(settings.BaseURL)
		}
	}

	endpoint, switchErr := doctorEndpoint(profileName, cfg, settings, opts, resolved)
	credential := doctorCredential(profileName, settings, opts, resolved)
	checks["credential"] = doctorCredentialLine(profileName, credential, opts, resolved)
	outcome := doctorRequestResult{}
	if resolved && switchErr == nil {
		envconfig.SetBaseURL(opts.url)
		outcome = doctorRequest(endpoint, credential.bearer)
	}
	checks["switch"] = doctorSwitchLine(endpoint, outcome, switchErr, resolved)
	checks["tenant"] = doctorTenantLine(outcome, credential, resolved)
	checks["default"] = doctorDefaultLine(settings, outcome, resolved)

	for _, spec := range registry.ListVisibleIntegrationSpecs() {
		checks[spec.Name] = doctorHarnessLine(spec.Name, spec.Runner, endpoint, resolved)
	}

	report := doctorReport{Profile: profileName}
	for _, name := range doctorCheckOrder {
		check, ok := checks[name]
		if !ok {
			continue
		}
		report.Checks = append(report.Checks, check)
		switch check.Status {
		case doctorWarn:
			report.Warnings++
		case doctorFail:
			report.Failures++
		}
	}
	report.Exit = doctorExit(report, profileErr)
	return report
}

func doctorExit(report doctorReport, profileErr error) int {
	if profileErr != nil {
		return 3
	}
	switch {
	case report.Failures > 0:
		return 2
	case report.Warnings > 0:
		return 1
	default:
		return 0
	}
}

// resetDoctorState clears the process-wide resolution state, so a second run in
// the same process reports what the files say rather than what the first run
// left there.
func resetDoctorState() {
	envconfig.SetProfile("")
	envconfig.SetSealed(false)
	envconfig.SetBaseURL("")
	envconfig.SetAPIKey("")
	envconfig.SetConfigBaseURL("")
	envconfig.SetConfigAPIKeyFrom("", envconfig.KeySourceConfig)
	envconfig.SetDeviceMode(false)
	envconfig.SetDeviceToken("")
	launcher.ResetModelCatalog()
}

// doctorPrizmalLine is this build and the newest release it was told about. It
// reads the cache the launch's check writes; it never runs the check, which
// would ask the network and write that cache.
func doctorPrizmalLine(cached update.CachedCheck) doctorCheck {
	current := resolveVersion(version)
	line := doctorCheck{Name: "prizmal", Subject: current}
	switch {
	case update.Disabled():
		line.Status, line.Detail = doctorNA, "the update check is off"
	case current == "" || current == "dev":
		line.Status, line.Detail = doctorNA, "not checked: a build with no release version"
	case !cached.Present || cached.Latest == "":
		line.Status, line.Detail = doctorNA, "no release answer recorded"
	case cached.Current != current:
		line.Status, line.Detail = doctorNA, "not checked since this version was installed"
	default:
		newer, err := update.IsNewer(current, cached.Latest)
		if err == nil && newer {
			line.Status = doctorWarn
			line.Detail = "latest " + cached.Latest
			line.Saw, line.Expected = current, cached.Latest
			break
		}
		line.Status, line.Detail = doctorOK, "latest "+cached.Latest
	}
	return line
}

// doctorUpdatesLine says when the release check last ran, from the cache.
func doctorUpdatesLine(cached update.CachedCheck, now time.Time) doctorCheck {
	line := doctorCheck{Name: "updates"}
	current := resolveVersion(version)
	switch {
	case update.Disabled():
		line.Status, line.Detail = doctorNA, "off"
	case !cached.Present || cached.Checked.IsZero():
		line.Status, line.Detail = doctorNA, "no check recorded"
	case cached.Current != current:
		line.Status, line.Detail = doctorNA, "not checked since this version was installed"
	default:
		line.Status = doctorOK
		line.Detail = "checked " + doctorAgo(now.Sub(cached.Checked))
	}
	return line
}

// doctorAgo spells how long ago a check ran, in the largest whole unit that
// fits, which is what a person reads off a cache's timestamp.
func doctorAgo(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d minutes ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d hours ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%d days ago", int(d.Hours()/24))
	}
}

// loadDoctorConfig reads the config file. An absent file is a machine with the
// default profile alone, not an error; a file that does not parse is one.
func loadDoctorConfig() (*config.Config, error) {
	cfg, err := config.Load()
	if errors.Is(err, config.ErrNoConfig) {
		return nil, nil
	}
	return cfg, err
}

func doctorConfigLine(path string, cfgErr error) doctorCheck {
	line := doctorCheck{Name: "config", Subject: shortHome(path)}
	switch {
	case cfgErr != nil:
		line.Status = doctorFail
		line.Detail = cfgErr.Error()
		line.Saw = path
		line.Expected = "a config file this CLI can read"
	case path == "":
		line.Status, line.Detail = doctorNA, "no home directory"
	default:
		if _, err := os.Stat(path); err != nil {
			line.Status, line.Detail = doctorOK, "no file"
			return line
		}
		line.Status, line.Detail = doctorOK, "present"
	}
	return line
}

// doctorProfile selects the profile exactly as a launch does, and says why it
// selected the one it did.
func doctorProfile(cfg *config.Config, cfgErr error, flag string) (string, string, error) {
	if cfgErr != nil {
		return config.DefaultProfileName, "", nil
	}
	fromEnv := strings.TrimSpace(os.Getenv(envconfig.ProfileEnvVar))
	name, err := config.SelectProfile(cfg, flag, fromEnv)
	if err != nil {
		requested := strings.TrimSpace(flag)
		if requested == "" {
			requested = fromEnv
		}
		return requested, "", err
	}
	switch {
	case strings.TrimSpace(flag) != "":
		return name, "--profile", nil
	case fromEnv != "":
		return name, "$" + envconfig.ProfileEnvVar, nil
	case cfg != nil && strings.TrimSpace(cfg.ActiveProfile) != "":
		return name, "the file's active profile", nil
	default:
		return name, "the default profile", nil
	}
}

func doctorProfileLine(name, reason string, err error) doctorCheck {
	line := doctorCheck{Name: "profile"}
	if err != nil {
		line.Status = doctorFail
		line.Subject = name
		line.Detail = err.Error()
		line.Saw = name
		line.Expected = "a profile the file holds"
		return line
	}
	line.Status, line.Subject, line.Detail = doctorOK, name, reason
	return line
}

// doctorCredentialState is the profile's credential as the command reads it:
// the source a launch would announce, the file a device login reads, the
// deadline its cache records, and the bearer the request carries.
type doctorCredentialState struct {
	device   bool
	hasKey   bool
	keyFile  string
	reauth   *time.Time
	bearer   string
	fallback string
	source   string
	err      error
	expected string
}

// doctorCredential resolves the credential the way a launch does, without
// minting a device token: the token is the cached one when it is still fresh
// and its sign-in deadline has not passed, and the switch key the default
// profile's chain holds when the deadline has passed.
func doctorCredential(profileName string, settings config.Settings, opts doctorOptions, resolved bool) doctorCredentialState {
	var state doctorCredentialState
	if !resolved {
		return state
	}
	sealed := profileName != config.DefaultProfileName
	if sealed && opts.keySet {
		state.err = &sealRefusal{kind: sealKindCredential, msg: fmt.Sprintf("profile %q reads only its own credential, so it refuses --api-key. Drop the flag, or pass --profile %s to launch with a key",
			profileName, config.DefaultProfileName)}
		state.source = string(envconfig.KeySourceFlag)
		state.expected = "the profile's own credential"
		return state
	}

	dir, _ := device.Dir()
	keyFile := ""
	hasKey := false
	if dir != "" {
		keyFile = filepath.Join(dir, device.KeyFileName)
		if _, err := os.Stat(keyFile); err == nil {
			hasKey = true
		}
	}

	useDevice := settings.DeviceLogin
	if !sealed {
		useDevice = hasKey && !opts.keySet
	}
	if useDevice {
		state.device, state.hasKey, state.keyFile = true, hasKey, keyFile
		state.source = "device login"
		if !hasKey {
			state.err = fmt.Errorf("no key at %s", keyFile)
			state.expected = doctorLoginFix(profileName)
			return state
		}
		ct, _ := device.LoadCachedTokenFrom(dir)
		if ct != nil {
			state.reauth = ct.ReauthBy
			if !ct.SignInExpired(opts.now) && !ct.Expiry.Before(opts.now.Add(device.CacheMargin(ct.Lifetime()))) {
				state.bearer = ct.Token
				return state
			}
		}
		// No token a launch would reuse, and the command does not mint one. Past
		// the deadline, the default profile's launch falls back to a switch key
		// it holds.
		if ct.SignInExpired(opts.now) && !sealed {
			if key, source, err := doctorChainKey(profileName, settings, opts); err == nil && key != "" {
				state.bearer, state.fallback = key, source
			}
		}
		return state
	}

	key, source, err := doctorChainKey(profileName, settings, opts)
	state.source = source
	if err != nil {
		state.err = err
		state.expected = "a credential the profile can read"
		return state
	}
	state.bearer = key
	return state
}

// doctorLoginFix is what the operator types to give a profile its device key.
func doctorLoginFix(profileName string) string {
	if profileName == "" || profileName == config.DefaultProfileName {
		return "prizmal login"
	}
	return "prizmal login --profile " + profileName
}

// doctorChainKey resolves the switch key a profile holds: the flag, then the
// variable, then the entry, for the default profile; the entry alone for a
// sealed one.
func doctorChainKey(profileName string, settings config.Settings, opts doctorOptions) (string, string, error) {
	if profileName != config.DefaultProfileName {
		if settings.APIKey == nil {
			return "", "no stored credential", nil
		}
		key, err := settings.APIKey.Resolve()
		if err != nil {
			return "", string(configKeySource(profileName)), err
		}
		return strings.TrimSpace(key), string(configKeySource(profileName)), nil
	}
	if opts.keySet && strings.TrimSpace(opts.key) != "" {
		return strings.TrimSpace(opts.key), string(envconfig.KeySourceFlag), nil
	}
	if env := envconfig.EnvAPIKey(); env != "" {
		return env, string(envconfig.KeySourceEnv), nil
	}
	if settings.APIKey != nil {
		key, err := settings.APIKey.Resolve()
		if err != nil {
			return "", string(envconfig.KeySourceConfig), err
		}
		return strings.TrimSpace(key), string(envconfig.KeySourceConfig), nil
	}
	return "", "no credential", nil
}

// doctorCredentialLine prints the source, never the value, and adds the day
// count only a device login has.
func doctorCredentialLine(profileName string, state doctorCredentialState, opts doctorOptions, resolved bool) doctorCheck {
	line := doctorCheck{Name: "credential"}
	if !resolved {
		line.Status, line.Detail = doctorNA, "not checked: the profile is not resolved"
		return line
	}
	if state.err != nil {
		line.Status = doctorFail
		line.Subject = state.source
		line.Detail = state.err.Error()
		line.Saw = state.source
		line.Expected = state.expected
		return line
	}
	if state.device {
		line.Subject = doctorSealNote(profileName, "device login, "+state.keyFile)
		switch {
		case state.reauth != nil && state.fallback != "":
			line.Status = doctorWarn
			line.Detail = "expired; a launch uses the switch key from " + state.fallback
			line.Saw = state.keyFile
			line.Expected = "a sign-in deadline in the future"
		case state.reauth != nil && !state.reauth.After(opts.now):
			line.Status = doctorFail
			line.Detail = "expired"
			line.Saw = state.keyFile
			line.Expected = doctorLoginFix(profileName) + ", or a switch key in the entry"
		case state.reauth != nil:
			remaining := state.reauth.Sub(opts.now)
			if remaining <= 24*time.Hour {
				line.Status = doctorWarn
				line.Saw = state.keyFile
				line.Expected = "a sign-in deadline more than a day away"
			} else {
				line.Status = doctorOK
			}
			line.Detail = "expires in " + doctorRemaining(remaining)
		default:
			line.Status, line.Detail = doctorOK, "no sign-in deadline"
		}
		return line
	}
	if state.bearer == "" {
		line.Subject = doctorSealNote(profileName, state.source)
		// A loopback Switch needs no credential at all, and that is true of a
		// sealed profile as much as of the default one.
		if isLoopbackHost() {
			line.Subject = "no credential"
			line.Status, line.Detail = doctorOK, "this Switch needs none"
			return line
		}
		if state.source == "no stored credential" {
			line.Status = doctorFail
			line.Detail = "the profile holds no key"
			line.Saw = profileName
			line.Expected = "api_key or device_login in its entry"
			return line
		}
		line.Subject = state.source
		if isLoopbackHost() {
			line.Status, line.Detail = doctorOK, "this Switch needs none"
			return line
		}
		line.Status = doctorFail
		line.Detail = "no credential for a remote Switch"
		line.Saw = "no key from the flag, the variable or the file"
		line.Expected = "prizmal login, --api-key, $" + envconfig.KeyEnvVar + " or api_key in the config file"
		return line
	}
	line.Status = doctorOK
	line.Subject = doctorSealNote(profileName, state.source)
	return line
}

// doctorSealNote says, on the credential line, that a sealed profile does not
// read the ambient switch key. Silence would leave the operator wondering why
// the key they exported had no effect.
func doctorSealNote(profileName, subject string) string {
	if profileName == config.DefaultProfileName || envconfig.EnvAPIKey() == "" {
		return subject
	}
	return subject + fmt.Sprintf("; it does not read $%s", envconfig.KeyEnvVar)
}

// doctorRemaining spells a deadline the way device.ReauthWarning does: whole
// days or hours, floored, and "less than an hour" below that.
func doctorRemaining(d time.Duration) string {
	switch {
	case d >= 24*time.Hour:
		return fmt.Sprintf("%d days", int(d.Hours()/24))
	case d >= time.Hour:
		return fmt.Sprintf("%d hours", int(d.Hours()))
	default:
		return "less than an hour"
	}
}

// doctorEndpoint resolves the Switch URL and refuses a selection that names
// none, or that names another Switch than a sealed profile's.
func doctorEndpoint(profileName string, cfg *config.Config, settings config.Settings, opts doctorOptions, resolved bool) (string, error) {
	if !resolved {
		return "", nil
	}
	envconfig.SetBaseURL(opts.url)
	envconfig.SetConfigBaseURL(settings.BaseURL)
	if err := sealEndpoint(profileName, settings, opts.urlSet, opts.url); err != nil {
		return redactURL(envconfig.BaseURL()), err
	}
	if err := checkBaseURLSources(cfg, profileName, opts.urlSet, opts.url); err != nil {
		return redactURL(doctorNamedURL(opts.url, settings.BaseURL)), err
	}
	return redactURL(envconfig.BaseURL()), nil
}

// doctorNamedURL is the value the selection named, for a line that says what it
// saw: the flag when it was given, the variable when it names any, and the
// profile's own base_url otherwise.
func doctorNamedURL(flagURL, profileURL string) string {
	if strings.TrimSpace(flagURL) != "" {
		return flagURL
	}
	if env := strings.TrimSpace(os.Getenv(envconfig.EnvVar)); env != "" {
		return env
	}
	return profileURL
}

// doctorRequestResult is the one request's outcome, which three lines read.
type doctorRequestResult struct {
	sent    bool
	names   []string
	status  int
	latency time.Duration
	empty   bool
	err     error
}

// doctorRequest sends the one request: the tenant's model list, with the
// credential doctor resolved.
func doctorRequest(base, bearer string) doctorRequestResult {
	start := time.Now()
	names, err := launcher.ListSwitchModelsWith(context.Background(), base, bearer)
	return doctorRequestResult{
		sent:    true,
		names:   names,
		latency: time.Since(start),
		empty:   errors.Is(err, launcher.ErrNoModels),
		status:  doctorHTTPStatus(err),
		err:     err,
	}
}

// doctorHTTPStatus reads the Switch's status out of a failed request, zero when
// the request never got an answer.
func doctorHTTPStatus(err error) int {
	var httpErr *launcher.CatalogHTTPError
	if errors.As(err, &httpErr) {
		return httpErr.Status
	}
	return 0
}

// doctorSwitchLine is the one switch line: the URL, and what came back. A
// Switch that answered is ok even when the answer was a 401 or a 404, because
// reachability is what this line asserts; a 5xx, a refused connection and a
// timeout are failures.
func doctorSwitchLine(endpoint string, res doctorRequestResult, switchErr error, resolved bool) doctorCheck {
	line := doctorCheck{Name: "switch", Subject: endpoint}
	if !resolved {
		line.Status, line.Detail = doctorNA, "not checked: the profile is not resolved"
		return line
	}
	if switchErr != nil {
		line.Status = doctorFail
		line.Detail = switchErr.Error()
		line.Saw = endpoint
		line.Expected = "a Switch URL this CLI can dial"
		if kind, ok := refusalKind(switchErr); ok && kind == sealKindEndpoint {
			line.Expected = "the profile's own Switch"
		}
		return line
	}
	elapsed := fmt.Sprintf("%d ms", res.latency.Milliseconds())
	switch {
	case res.err == nil || res.empty:
		line.Status, line.Detail = doctorOK, "ok, "+elapsed
	case res.status >= 500:
		line.Status = doctorFail
		line.Detail = fmt.Sprintf("HTTP %d", res.status)
		line.Saw = fmt.Sprintf("HTTP %d in %s", res.status, elapsed)
		line.Expected = "an answer from the Switch"
	case res.status != 0:
		line.Status, line.Detail = doctorOK, fmt.Sprintf("ok, %s, HTTP %d", elapsed, res.status)
	case isTimeout(res.err):
		line.Status = doctorFail
		line.Detail = "no answer within 5 s"
		line.Saw, line.Expected = endpoint, "an answer from the Switch"
	default:
		line.Status = doctorFail
		line.Detail = doctorDialReason(res.err)
		line.Saw, line.Expected = endpoint, "an answer from the Switch"
	}
	return line
}

// doctorDialReason trims the request line Go repeats from a dial failure, so
// the reason fits on one line.
func doctorDialReason(err error) string {
	msg := err.Error()
	if i := strings.Index(msg, `": `); strings.HasPrefix(msg, `Get "`) && i > 0 {
		return msg[i+3:]
	}
	return msg
}

func isTimeout(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr interface{ Timeout() bool }
	return errors.As(err, &netErr) && netErr.Timeout()
}

func doctorTenantLine(res doctorRequestResult, credential doctorCredentialState, resolved bool) doctorCheck {
	line := doctorCheck{Name: "tenant"}
	if !resolved {
		line.Status, line.Detail = doctorNA, "not checked: the profile is not resolved"
		return line
	}
	if !res.sent {
		line.Status = doctorNA
		return line
	}
	switch {
	case res.err == nil:
		line.Status = doctorOK
		line.Subject = fmt.Sprintf("%d models", len(res.names))
	case res.empty:
		line.Status = doctorWarn
		line.Subject = "0 models"
		line.Detail = "the tenant serves none, so a picker has nothing to offer"
		line.Saw, line.Expected = "an empty model list", "at least one model"
	case res.status == 404:
		line.Status = doctorWarn
		line.Subject = "HTTP 404"
		line.Detail = "this Switch has no model list; a launch still works"
		line.Saw, line.Expected = "HTTP 404", "a model list"
	case res.status == 401 && credential.bearer == "":
		line.Status = doctorNA
		line.Detail = "not checked: the request carried no credential, and the next launch refreshes one"
	case res.status == 401:
		line.Status = doctorFail
		line.Subject = "HTTP 401"
		line.Detail = "the Switch refused the credential"
		line.Saw, line.Expected = "a credential from "+credential.source, "a credential this Switch accepts"
	case res.status != 0:
		line.Status = doctorNA
		line.Detail = fmt.Sprintf("not checked: the Switch answered HTTP %d", res.status)
	default:
		line.Status = doctorNA
		line.Detail = "not checked: the Switch did not answer"
	}
	return line
}

func doctorDefaultLine(settings config.Settings, res doctorRequestResult, resolved bool) doctorCheck {
	line := doctorCheck{Name: "default"}
	if !resolved {
		line.Status, line.Detail = doctorNA, "not checked: the profile is not resolved"
		return line
	}
	if !res.sent {
		line.Status, line.Detail = doctorNA, "not checked: no request was sent"
		if settings.DefaultModel != "" {
			line.Subject = settings.DefaultModel
		}
		return line
	}
	if settings.DefaultModel == "" {
		line.Status, line.Detail = doctorNA, "no saved pick, a launch asks or takes --model"
		return line
	}
	line.Subject = settings.DefaultModel
	switch {
	case res.err != nil || res.empty:
		line.Status, line.Detail = doctorNA, "not checked: the model list could not be read"
	case slices.ContainsFunc(res.names, func(n string) bool { return launcher.ModelNamesSame(n, settings.DefaultModel) }):
		line.Status, line.Detail = doctorOK, "saved, listed"
	default:
		line.Status = doctorWarn
		line.Detail = "saved, not in the model list this Switch serves"
		line.Saw, line.Expected = settings.DefaultModel, "a model the tenant lists"
	}
	return line
}

// doctorHarnessLine reports what a harness's own configuration names. A harness
// whose launch writes no file that names the endpoint says so and reads not
// applicable: an ok would claim a comparison the command cannot make.
func doctorHarnessLine(name string, runner launcher.Runner, endpoint string, resolved bool) doctorCheck {
	line := doctorCheck{Name: name}
	reader, writes := runner.(launcher.ConfigFileRunner)
	if !writes {
		line.Status, line.Subject, line.Detail = doctorNA, "no file", "a launch writes none"
		return line
	}
	cf, err := reader.ConfigFile()
	if err == nil {
		line.Subject = shortHome(cf.Subject)
	}
	if !resolved {
		line.Status, line.Detail = doctorNA, "not checked: the profile is not resolved"
		return line
	}
	if err != nil {
		line.Status = doctorWarn
		line.Detail = err.Error()
		line.Expected = "a file this command can read"
		return line
	}
	switch {
	case cf.Unreadable:
		line.Status = doctorWarn
		line.Detail = "unreadable"
		line.Saw, line.Expected = shortHome(cf.Subject), "a file that parses"
	case cf.Endpoint == "" && !cf.Present:
		line.Status, line.Detail = doctorNA, "no file"
	case cf.Endpoint == "":
		line.Status, line.Detail = doctorNA, "no prizmal entry"
	case !cf.Owned:
		line.Status, line.Detail = doctorNA, "not prizmal's entry"
	case endpoint != "" && doctorSameEndpoint(cf.Endpoint, endpoint):
		line.Status, line.Detail = doctorOK, "points at this switch"
	case doctorLoopbackEndpoint(cf.Endpoint):
		line.Status = doctorWarn
		line.Detail = "points at " + redactURL(cf.Endpoint) + ", from a launch that did not finish"
		line.Saw, line.Expected = redactURL(cf.Endpoint), redactURL(endpoint)
	default:
		line.Status = doctorWarn
		line.Detail = "points at " + redactURL(cf.Endpoint)
		line.Saw, line.Expected = redactURL(cf.Endpoint), redactURL(endpoint)
	}
	return line
}

// shortHome spells a path under the home directory as ~/..., which is how the
// design's rendering names a harness file.
func shortHome(path string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" || !strings.HasPrefix(path, home+string(filepath.Separator)) {
		return path
	}
	return "~/" + strings.TrimPrefix(path, home+string(filepath.Separator))
}

// doctorSameEndpoint compares two endpoint spellings by the parts that name a
// deployment: scheme, host and port. The path is left out because each writer
// appends its own, so a /v1 difference is not a mismatch.
func doctorSameEndpoint(a, b string) bool {
	ua, err := neturl.Parse(strings.TrimSpace(a))
	if err != nil {
		return false
	}
	ub, err := neturl.Parse(strings.TrimSpace(b))
	if err != nil {
		return false
	}
	if ua.Hostname() == "" || ub.Hostname() == "" {
		return false
	}
	return strings.EqualFold(ua.Scheme, ub.Scheme) && strings.EqualFold(ua.Host, ub.Host)
}

func doctorLoopbackEndpoint(raw string) bool {
	u, err := neturl.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Hostname()) {
	case "localhost", "127.0.0.1", "::1", "0.0.0.0":
		return true
	}
	return false
}

// redactURL removes any user:password from a URL before the command prints it.
// A base URL is checked for scheme, host, port, query and fragment, not for
// userinfo, so a Switch URL can carry a password and printing it as typed would
// put that password on the terminal and in the JSON object.
func redactURL(raw string) string {
	value := strings.TrimSpace(raw)
	if value == "" {
		return ""
	}
	u, err := neturl.Parse(value)
	if err != nil {
		if at := strings.Index(value, "@"); at >= 0 {
			return value[at+1:]
		}
		return value
	}
	u.User = nil
	return u.String()
}

// doctorSubjectWidth is the column the subject takes. It is fixed rather than
// measured so the report's shape does not change with the length of a path,
// which also keeps a terminal baseline free of a width that moves with a temp
// directory. A longer subject takes two spaces and pushes its own detail right.
const doctorSubjectWidth = 30

// renderDoctorText prints the aligned report a person reads.
func renderDoctorText(w io.Writer, report doctorReport) {
	nameW := 0
	for _, c := range report.Checks {
		nameW = max(nameW, len(c.Name))
	}
	subjectW := doctorSubjectWidth
	for _, c := range report.Checks {
		detail := doctorDetailText(c)
		var line string
		switch {
		case c.Subject == "":
			line = fmt.Sprintf("%-*s  %s", nameW, c.Name, detail)
		case detail == "":
			line = fmt.Sprintf("%-*s  %s", nameW, c.Name, c.Subject)
		default:
			line = fmt.Sprintf("%-*s  %-*s  %s", nameW, c.Name, subjectW, c.Subject, detail)
		}
		_, _ = fmt.Fprintln(w, strings.TrimRight(line, " "))
	}
	_, _ = fmt.Fprintf(w, "%s, exit status %d\n", doctorSummary(report), report.Exit)
}

// doctorDetailText is the trailing column: a warning and a failure say so, and
// a failure names what it expected, because that is the line's fix.
func doctorDetailText(c doctorCheck) string {
	switch c.Status {
	case doctorWarn:
		if c.Detail == "" {
			return "warning"
		}
		return c.Detail + ", warning"
	case doctorFail:
		out := c.Detail
		if out == "" {
			out = "failed"
		} else {
			out = "failed: " + out
		}
		if c.Expected != "" {
			out += "; expected " + c.Expected
		}
		return out
	default:
		return c.Detail
	}
}

func doctorSummary(report doctorReport) string {
	var parts []string
	if report.Failures > 0 {
		parts = append(parts, doctorCount(report.Failures, "failure"))
	}
	if report.Warnings > 0 {
		parts = append(parts, doctorCount(report.Warnings, "warning"))
	}
	if len(parts) == 0 {
		return "all checks passed"
	}
	return strings.Join(parts, ", ")
}

func doctorCount(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// renderDoctorJSON prints the same records as one object.
func renderDoctorJSON(w io.Writer, report doctorReport) {
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		_, _ = fmt.Fprintf(w, "{\"error\": %q}\n", err.Error())
		return
	}
	_, _ = w.Write(append(data, '\n'))
}
