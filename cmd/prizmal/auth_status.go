package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/PrizmalAi/prizmal-cli/internal/config"
	"github.com/PrizmalAi/prizmal-cli/internal/device"
	"github.com/PrizmalAi/prizmal-cli/internal/envconfig"
	"github.com/spf13/cobra"
)

// authStatusOptions is what the command line decided before the command read
// anything.
type authStatusOptions struct {
	profile string
	json    bool
	now     time.Time
}

// authStatusReport is the one object --json prints. ApprovedUntil and
// SecondsRemaining are null for a sign-in with no deadline, and for a machine
// that is not signed in; a reader keys off State.
type authStatusReport struct {
	Profile          string  `json:"profile"`
	State            string  `json:"state"`
	ApprovedUntil    *string `json:"approved_until"`
	SecondsRemaining *int64  `json:"seconds_remaining"`
}

// The three states a status reports. A revocation is invisible here: the
// Switch is what knows a key was revoked, and this command never asks it.
const (
	statusApproved    = "approved"
	statusExpired     = "expired"
	statusNotSignedIn = "not_signed_in"
)

// runAuthStatus reads the selected profile's device key and token cache and
// prints the sign-in deadline. It is a pure read: it sends no request, mints
// no key, writes nothing and opens no browser, so a script may run it at any
// time without triggering a re-approval.
//
// It exits 0 when the device is approved, 2 when the sign-in expired or the
// machine is not signed in, and 3 when it cannot read the state: a profile the
// config file does not hold, a config file it cannot read, or a token cache it
// cannot parse.
func runAuthStatus(out, errOut io.Writer, opts authStatusOptions) int {
	cfg, err := readConfig()
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "error: could not read the config file: %v\n", err)
		return 3
	}
	profileName, err := config.SelectProfile(cfg, opts.profile, os.Getenv(envconfig.ProfileEnvVar))
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "error: %v\n", err)
		return 3
	}
	device.SetProfile(profileName)

	dir, err := device.Dir()
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "error: %v\n", err)
		return 3
	}
	_, keyErr := os.Stat(filepath.Join(dir, device.KeyFileName))
	keyExists := keyErr == nil
	ct, err := device.LoadCachedTokenFrom(dir)
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "error: %v\n", err)
		return 3
	}

	report := authStatusReport{Profile: profileName, State: statusNotSignedIn}
	var deadline *time.Time
	if keyExists && ct != nil {
		deadline = ct.ReauthBy
		if deadline == nil || opts.now.Before(*deadline) {
			report.State = statusApproved
		} else {
			report.State = statusExpired
		}
		if deadline != nil {
			formatted := deadline.UTC().Format(time.RFC3339)
			remaining := int64(deadline.Sub(opts.now) / time.Second)
			report.ApprovedUntil = &formatted
			report.SecondsRemaining = &remaining
		}
	}

	if opts.json {
		renderAuthStatusJSON(out, report)
	} else {
		renderAuthStatusText(out, report)
	}
	switch report.State {
	case statusApproved:
		return 0
	default:
		return 2
	}
}

// renderAuthStatusText prints the status without colour, so a script can read
// it as easily as a person, and names the command that repairs what it finds.
func renderAuthStatusText(w io.Writer, report authStatusReport) {
	switch report.State {
	case statusExpired:
		_, _ = fmt.Fprintf(w, "This device's sign-in expired at %s.\n", *report.ApprovedUntil)
		_, _ = fmt.Fprintf(w, "Run prizmal login --reapprove to re-approve it.\n")
	case statusApproved:
		if report.ApprovedUntil == nil {
			_, _ = fmt.Fprintf(w, "This device is approved, with no sign-in deadline.\n")
			return
		}
		_, _ = fmt.Fprintf(w, "This device is approved until %s.\n", *report.ApprovedUntil)
		_, _ = fmt.Fprintf(w, "Run prizmal login --reapprove to extend it now.\n")
	default:
		_, _ = fmt.Fprintf(w, "This machine has no approved device sign-in.\n")
		_, _ = fmt.Fprintf(w, "Run prizmal login to sign in.\n")
	}
}

// renderAuthStatusJSON prints the report as one object, the shape the help
// text documents.
func renderAuthStatusJSON(w io.Writer, report authStatusReport) {
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		_, _ = fmt.Fprintf(w, "{\"error\": %q}\n", err.Error())
		return
	}
	_, _ = w.Write(append(data, '\n'))
}

// authStatusCommand returns `prizmal auth status`.
func authStatusCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Print the device's sign-in deadline without contacting the Switch",
		Long: `Print the sign-in deadline this machine's device key holds, and nothing else.

It reads the selected profile's device key and token cache and makes no network
call, mints no key, writes no file and opens no browser, so it is safe to run
unattended and in a script. The deadline is the one the last token refresh
reported, so a re-approval on another machine shows after the next refresh.

--json prints one object with the fields profile, state, approved_until and
seconds_remaining. approved_until is the deadline in RFC 3339, UTC, and is null
for a sign-in the directory manages and for a machine that is not signed in; a
negative seconds_remaining means the deadline has passed. state is one of
approved, expired or not_signed_in.

It exits 0 when the device is approved, 2 when the sign-in expired or the
machine is not signed in, and 3 when it cannot read the state.`,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			asJSON, _ := cmd.Flags().GetBool("json")
			profile, _ := cmd.Flags().GetString("profile")
			code := runAuthStatus(cmd.OutOrStdout(), cmd.ErrOrStderr(), authStatusOptions{
				profile: profile,
				json:    asJSON,
				now:     time.Now(),
			})
			if code != 0 {
				os.Exit(code)
			}
			return nil
		},
	}
	cmd.Flags().Bool("json", false, "print one JSON object instead of the text")
	cmd.Flags().String("profile", "", "profile to report on (or $"+envconfig.ProfileEnvVar+")")
	return cmd
}
