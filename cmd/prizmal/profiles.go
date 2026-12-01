package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/PrizmalAi/prizmal-cli/internal/config"
	"github.com/PrizmalAi/prizmal-cli/internal/envconfig"
	launcher "github.com/PrizmalAi/prizmal-cli/internal/launcher"
	"github.com/spf13/cobra"
)

// profileCommands returns `prizmal profile`, which answers which profiles the
// file holds and chooses the one a bare command runs. It reads and writes the
// file and dials nothing.
func profileCommands() []*cobra.Command {
	profileCmd := &cobra.Command{
		Use:   "profile",
		Short: "List the launcher profiles, or choose the active one",
		Long: `A profile names one Switch and one credential, and lives in

  ~/.prizmal/config.json under "profiles". The top level of that file is the
profile named default, so a machine that never adds one behaves as it always
has.

A launch picks its profile from --profile, then $PRIZMAL_PROFILE, then
active_profile, then default. This command changes active_profile; the flag
and the variable move the selection for one command.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
	}
	list := &cobra.Command{
		Use:   "list",
		Short: "Print the profiles the config file holds",
		Long: `Print one line per profile: the star on the active one, its name, its
base_url and the credential kind its entry names.

The listing describes the file. It never prints key material, and a device key
enrolled on this machine is not a member of the file, so the default line says
what the file stores rather than what the machine can sign in with.`,
		Args: cobra.NoArgs,
		RunE: cmdProfileList,
	}
	use := &cobra.Command{
		Use:   "use NAME",
		Short: "Make NAME the profile a bare command runs",
		Long: `Record NAME as active_profile. A launch then runs that profile unless
--profile or $PRIZMAL_PROFILE names another. "use default" removes the member,
because the default profile is what an absent one means, and it leaves a file
an older CLI reads as it wrote it.`,
		Args: cobra.ExactArgs(1),
		RunE: cmdProfileUse,
	}
	remove := &cobra.Command{
		Use:   "remove NAME",
		Short: "Delete a named profile from the config file",
		Long: `Delete NAME's entry from ~/.prizmal/config.json. The device key and token
cache the profile enrolled stay where they are, under
~/.prizmal/profiles/NAME/, and their path is printed: deleting an enrolled
credential is the operator's call. The default profile and the active profile
cannot be removed.`,
		Args: cobra.ExactArgs(1),
		RunE: cmdProfileRemove,
	}
	profileCmd.AddCommand(list, use, remove)
	return []*cobra.Command{profileCmd}
}

// ensureLoginProfile resolves the profile a login runs for, and creates a named
// profile that --profile names and the file does not hold. A login enrolls a
// device key, so a profile it creates is a device login and needs the Switch it
// belongs to: --url or $PRIZMAL_SWITCH_URL names it, and the default host is
// never assumed for a name the operator typed. $PRIZMAL_PROFILE and
// active_profile must name a profile that exists; only the flag creates one.
func ensureLoginProfile(flagProfile, flagURL string, flagURLSet bool) (string, error) {
	name := strings.TrimSpace(flagProfile)
	if name == "" {
		cfg, err := readConfig()
		if err != nil {
			return "", err
		}
		return config.SelectProfile(cfg, "", os.Getenv(envconfig.ProfileEnvVar))
	}
	if err := config.CheckProfileName(name); err != nil {
		return "", err
	}
	if name == config.DefaultProfileName {
		return name, nil
	}
	cfg, err := readConfig()
	if err != nil {
		return "", err
	}
	if cfg != nil {
		if _, ok := cfg.Profiles[name]; ok {
			return name, nil
		}
	}

	source := envconfig.URLSourceEnv
	base := strings.TrimSpace(os.Getenv(envconfig.EnvVar))
	if flagURLSet {
		source = envconfig.URLSourceFlag
		base = strings.TrimSpace(flagURL)
	}
	if base == "" {
		return "", fmt.Errorf("profile %q does not exist; a new profile needs the Switch it belongs to, so pass --url or set $%s",
			name, envconfig.EnvVar)
	}
	if err := envconfig.CheckBaseURL(source, base); err != nil {
		return "", err
	}
	if _, err := config.Update(func(c *config.Config, _ bool) error {
		if _, ok := c.Profiles[name]; ok {
			return nil // another login created it in the meantime
		}
		return c.CreateDeviceProfile(name, base)
	}); err != nil {
		return "", err
	}
	_, _ = fmt.Fprintf(os.Stderr, "%sCreated profile %q for %s.%s\n", launcher.AnsiGreen, name, base, launcher.AnsiReset)
	return name, nil
}

// loginKindRefusal refuses to add a device login to a profile that already
// holds a switch key: a profile holds one credential kind, and replacing that
// kind is an edit to the file, not a side effect of a login.
func loginKindRefusal(profileName string) error {
	if profileName == config.DefaultProfileName {
		return nil
	}
	cfg, err := readConfig()
	if err != nil {
		return err
	}
	if cfg.Settings(profileName).APIKey != nil {
		return fmt.Errorf("profile %q holds a switch key, and a profile holds one credential kind; remove api_key from its entry to sign it in with a device, or run prizmal profile use default to sign this machine in",
			profileName)
	}
	return nil
}

// cmdProfileRemove deletes a named profile's entry and leaves its device files
// where they are, naming the directory so the operator can decide what to do
// with an enrolled credential.
func cmdProfileRemove(_ *cobra.Command, args []string) error {
	name := strings.TrimSpace(args[0])
	if err := config.CheckProfileName(name); err != nil {
		return err
	}
	if name == config.DefaultProfileName {
		return fmt.Errorf("the default profile is the file's top level and cannot be removed")
	}
	cfg, err := readConfig()
	if err != nil {
		return err
	}
	if cfg == nil {
		return fmt.Errorf("no configuration at ~/%s/%s; there is no profile %q", config.PrizmalDir, config.PrizmalFileName, name)
	}
	if cfg.ActiveProfile == name {
		return fmt.Errorf("profile %q is active; switch to another profile with prizmal profile use default before removing it", name)
	}
	if _, err := config.Update(func(c *config.Config, _ bool) error {
		return c.RemoveProfile(name)
	}); err != nil {
		return err
	}

	dir, err := profileDeviceDir(name)
	if err == nil {
		if _, statErr := os.Stat(dir); statErr == nil {
			_, _ = fmt.Fprintf(os.Stderr, "Removed profile %q. Its device files remain in %s.\n", name, dir)
			return nil
		}
	}
	_, _ = fmt.Fprintf(os.Stderr, "Removed profile %q.\n", name)
	return nil
}

// profileDeviceDir is the directory a named profile's device credential lives
// in, resolved from the config file's location.
func profileDeviceDir(name string) (string, error) {
	rel, err := config.ProfileDeviceDir(name)
	if err != nil {
		return "", err
	}
	p, err := config.Path()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(p), rel), nil
}

// installProfileAPIKey resolves the selected profile's stored key into
// envconfig and names it as that profile's, so the launch announcement says
// which Switch the key belongs to. For the default profile the flag and
// $PRIZMAL_SWITCH_KEY outrank the file, so the key is skipped when either
// names one; a named profile reads only its own, and the seal has already
// refused those sources.
func installProfileAPIKey(profileName string, settings config.Settings, flagKey string) error {
	// An empty name is the default profile. Normalise it here so the
	// announcement below names the config file rather than profile "".
	if profileName == "" {
		profileName = config.DefaultProfileName
	}
	if profileName == config.DefaultProfileName {
		if flagKey != "" || envconfig.EnvAPIKey() != "" {
			return nil
		}
	}
	if settings.APIKey == nil {
		return nil
	}
	resolved, err := settings.APIKey.Resolve()
	if err != nil {
		return err
	}
	envconfig.SetConfigAPIKeyFrom(resolved, configKeySource(profileName))
	return nil
}

// sealProfile keeps a named profile's credential and endpoint its own. A named
// profile holds one credential and belongs to one Switch, so a flag that would
// replace either is refused; the refusal names --profile default, which is the
// profile the overrides belong to. The default profile keeps every override it
// always had.
//
// $PRIZMAL_SWITCH_KEY is not a flag and is not refused: it is simply not read
// while a named profile runs, and announceProfileSeal says so when the operator
// has one exported. The variable is refused when it names another Switch,
// because the endpoint decides which Switch would receive the profile's
// credential.
func sealProfile(profileName string, settings config.Settings, keySet, urlSet bool, flagURL string) error {
	// An empty name is the default profile, which keeps every override it
	// always had.
	if profileName == "" {
		profileName = config.DefaultProfileName
	}
	if profileName == config.DefaultProfileName {
		return nil
	}
	if err := sealCredential(profileName, keySet); err != nil {
		return err
	}
	return sealEndpoint(profileName, settings, urlSet, flagURL)
}

// sealKind is the part of a profile a seal refusal is about, so a caller that
// reports the refusal on its own line can tell the credential from the endpoint.
type sealKind int

const (
	sealKindCredential sealKind = iota
	sealKindEndpoint
)

// sealRefusal is a refusal of the seal, with the part it is about. Its message
// is the sentence the operator reads, unchanged.
type sealRefusal struct {
	kind sealKind
	msg  string
}

func (r *sealRefusal) Error() string { return r.msg }

// refusalKind reports which part of the profile a seal error is about.
func refusalKind(err error) (sealKind, bool) {
	var refusal *sealRefusal
	if errors.As(err, &refusal) {
		return refusal.kind, true
	}
	return sealKindEndpoint, false
}

// sealCredential keeps a named profile's credential its own: a flag that would
// replace it is refused.
func sealCredential(profileName string, keySet bool) error {
	if profileName == "" {
		profileName = config.DefaultProfileName
	}
	if profileName == config.DefaultProfileName || !keySet {
		return nil
	}
	return &sealRefusal{kind: sealKindCredential, msg: fmt.Sprintf("profile %q reads only its own credential, so it refuses --api-key. Drop the flag, or pass --profile %s to launch with a key",
		profileName, config.DefaultProfileName)}
}

// sealEndpoint keeps a named profile's endpoint its own: a URL that names
// another Switch is refused, and the refusal quotes both so the operator can see
// which of the two is wrong.
func sealEndpoint(profileName string, settings config.Settings, urlSet bool, flagURL string) error {
	if profileName == "" {
		profileName = config.DefaultProfileName
	}
	if profileName == config.DefaultProfileName {
		return nil
	}
	if settings.BaseURL == "" {
		return &sealRefusal{kind: sealKindEndpoint, msg: fmt.Sprintf("profile %q names no Switch, so the URL cannot be checked against it: set base_url in its entry", profileName)}
	}
	if urlSet && !envconfig.SameBaseURL(flagURL, settings.BaseURL) {
		return &sealRefusal{kind: sealKindEndpoint, msg: fmt.Sprintf("profile %q belongs to %s, and --url names %s. Drop --url, or pass --profile %s to launch against another Switch",
			profileName, settings.BaseURL, flagURL, config.DefaultProfileName)}
	}
	if envURL := strings.TrimSpace(os.Getenv(envconfig.EnvVar)); envURL != "" && !envconfig.SameBaseURL(envURL, settings.BaseURL) {
		return &sealRefusal{kind: sealKindEndpoint, msg: fmt.Sprintf("profile %q belongs to %s, and $%s names %s. Unset the variable, or pass --profile %s to launch against another Switch",
			profileName, settings.BaseURL, envconfig.EnvVar, envURL, config.DefaultProfileName)}
	}
	return nil
}

// announceProfileSeal says, once, that a named profile does not read the
// ambient switch key. Silence would leave the operator wondering why the key
// they exported had no effect. It names the variable, never a value.
func announceProfileSeal(profileName string) {
	if profileName == "" || profileName == config.DefaultProfileName || envconfig.EnvAPIKey() == "" {
		return
	}
	_, _ = fmt.Fprintf(os.Stderr, "profile %q does not read $%s; it sends the credential its entry holds.\n",
		profileName, envconfig.KeyEnvVar)
}

// cmdProfileList prints the profiles the file holds. A machine with no file
// lists the default profile alone: it exists as a selection even when nothing
// has been written.
func cmdProfileList(_ *cobra.Command, _ []string) error {
	cfg, err := readConfig()
	if err != nil {
		return err
	}
	profiles := cfg.ListProfiles()
	nameWidth, urlWidth := 0, 0
	for _, p := range profiles {
		nameWidth = max(nameWidth, len(p.Name))
		urlWidth = max(urlWidth, len(profileURL(p)))
	}
	for _, p := range profiles {
		star := " "
		if p.Active {
			star = "*"
		}
		_, _ = fmt.Fprintf(os.Stdout, "%s %-*s  %-*s  %s\n",
			star, nameWidth, p.Name, urlWidth, profileURL(p), profileCredential(p))
	}
	return nil
}

// profileURL is the Switch a profile's entry names, or a dash when it names
// none. The default profile may name none and still run: the CLI falls back to
// the default host, and the listing shows the file rather than that fallback.
func profileURL(p config.ProfileSummary) string {
	if p.BaseURL == "" {
		return "-"
	}
	return p.BaseURL
}

// profileCredential names the credential kind the entry holds, never its
// value.
func profileCredential(p config.ProfileSummary) string {
	switch {
	case p.DeviceLogin && p.APIKey != nil:
		return "device login and " + p.APIKey.Describe()
	case p.DeviceLogin:
		return "device login"
	case p.APIKey != nil:
		return p.APIKey.Describe()
	default:
		return "no stored credential"
	}
}

// cmdProfileUse records NAME as active_profile. It refuses a name the file does
// not hold, so a typo cannot leave the next launch on the wrong Switch, and it
// answers on stderr where the CLI's other confirmations go.
func cmdProfileUse(_ *cobra.Command, args []string) error {
	name := strings.TrimSpace(args[0])
	cfg, err := readConfig()
	if err != nil {
		return err
	}
	if cfg == nil {
		// A machine that signed in with a device key has no file. "use default"
		// names the state that already holds there, so it writes nothing.
		if name == config.DefaultProfileName {
			_, _ = fmt.Fprintf(os.Stderr, "Active profile: %s\n", config.DefaultProfileName)
			return nil
		}
		return fmt.Errorf("no configuration at ~/%s/%s; there is no profile %q", config.PrizmalDir, config.PrizmalFileName, name)
	}
	if _, err := config.Update(func(c *config.Config, _ bool) error {
		return c.SetActiveProfile(name)
	}); err != nil {
		return err
	}
	shown := name
	if shown == "" || name == config.DefaultProfileName {
		shown = config.DefaultProfileName
	}
	fmt.Fprintf(os.Stderr, "Active profile: %s\n", shown)
	return nil
}
