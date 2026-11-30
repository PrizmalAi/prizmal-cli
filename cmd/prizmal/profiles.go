package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/PrizmalAi/prizmal-cli/internal/config"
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
	profileCmd.AddCommand(list, use)
	return []*cobra.Command{profileCmd}
}

// loginProfileRefusal refuses a login under a named profile. This build keeps
// one device key and one token cache at ~/.prizmal, so a login there would
// approve the default profile's key on another Switch and cache a token the
// default profile's helper then hands to production. The per-profile device
// directory and a login of its own arrive with the next change.
func loginProfileRefusal(profileName string) error {
	if profileName == config.DefaultProfileName {
		return nil
	}
	return fmt.Errorf("prizmal login signs in the default profile, whose device key and token live at ~/.prizmal; a named profile's device login arrives with its own directory. Run prizmal profile use default to sign this machine in")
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
