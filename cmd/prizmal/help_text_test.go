package main

import (
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/PrizmalAi/prizmal-cli/internal/config"
	"github.com/PrizmalAi/prizmal-cli/internal/device"
	"github.com/PrizmalAi/prizmal-cli/internal/envconfig"
	launcher "github.com/PrizmalAi/prizmal-cli/internal/launcher"
	"github.com/PrizmalAi/prizmal-cli/internal/launcher/registry"
	"github.com/PrizmalAi/prizmal-cli/internal/update"
)

// TestHelpOpensWithQuickStart pins the first thing `prizmal --help` says: sign
// in, then launch, then where every other harness is listed. A reader who
// stops after the quick start has a working session.
func TestHelpOpensWithQuickStart(t *testing.T) {
	quick := strings.Index(rootHelp, "Quick start:")
	login := strings.Index(rootHelp, "1. prizmal login")
	claude := strings.Index(rootHelp, "2. prizmal claude")
	if quick < 0 || login < quick || claude < login {
		t.Fatalf("help does not open with a quick start of prizmal login, then prizmal claude:\n%s", rootHelp)
	}
	// The intro names the harness, and the quick start is the first section
	// after it. A section inserted above pushes this one down and fails here.
	first := strings.Index(rootHelp, "\n\n")
	if first < 0 || !strings.HasPrefix(rootHelp[first+2:], "Quick start:") {
		t.Errorf("the quick start is not the first section of the help")
	}
	if !strings.Contains(rootHelp, "#supported-integrations") {
		t.Errorf("help does not link the README section that lists every harness")
	}
}

// TestHelpNamesEveryKeySourceRelayFirst pins the key-source list to the names
// the launch announces. Each source is named, the relay placeholder leads, and
// the device login sits above the environment variable and the config file it
// replaces.
func TestHelpNamesEveryKeySourceRelayFirst(t *testing.T) {
	order := []envconfig.KeySource{
		envconfig.KeySourceRelay,
		envconfig.KeySourceFlag,
		envconfig.KeySourceDevice,
		envconfig.KeySourcePasted,
		envconfig.KeySourceEnv,
		envconfig.KeySourceConfig,
	}
	at := -1
	for _, source := range order {
		name, _, _ := strings.Cut(string(source), " (")
		i := strings.Index(keySourcesHelp, "  "+name)
		if i < 0 {
			t.Errorf("help does not name the key source %q", name)
			continue
		}
		if i < at {
			t.Errorf("help names %q out of rank", name)
		}
		at = i
	}
	if !strings.Contains(rootHelp, keySourcesHelp) {
		t.Errorf("the key-source list is not part of the help")
	}
}

// TestHelpDisclosesUpdateCheck pins the update-check paragraph to the two
// switches that turn the check off, spelled the way the code reads them.
func TestHelpDisclosesUpdateCheck(t *testing.T) {
	field := jsonFieldName(t, reflect.TypeOf(config.Config{}), "CheckUpdates")
	for _, want := range []string{"once a day", `"` + field + `": false`, update.OffEnv + "=1"} {
		if !strings.Contains(rootHelp, want) {
			t.Errorf("help does not say %q", want)
		}
	}
}

// TestHelpNamesCredentialFiles pins the file list to the names, the mode and
// the token lifetime the device package uses.
func TestHelpNamesCredentialFiles(t *testing.T) {
	life := fmt.Sprintf("%d minutes", int(device.DefaultTokenLifetime.Minutes()))
	for _, want := range []string{config.PrizmalFileName, device.KeyFileName, device.TokenFileName, "0600", life} {
		if !strings.Contains(rootHelp, want) {
			t.Errorf("help does not say %q", want)
		}
	}
}

// helpFlag returns the usage text prizmal registers for one of its flags.
func helpFlag(t *testing.T, name string) string {
	t.Helper()
	flags := pflag.NewFlagSet("prizmal", pflag.ContinueOnError)
	registerFlags(flags)
	f := flags.Lookup(name)
	if f == nil {
		t.Fatalf("prizmal registers no --%s", name)
	}
	return f.Usage
}

// namesWord reports whether text holds name as a whole word, so "pi" is not
// found inside "pick".
func namesWord(text, name string) bool {
	return regexp.MustCompile(`\b` + regexp.QuoteMeta(name) + `\b`).MatchString(text)
}

// TestPersistAndRestoreNameTheirHarnesses pins the scope --persist and
// --restore state to the runners that implement them. --restore names every
// runner with a Restore, and --persist names only runners with an Edit.
func TestPersistAndRestoreNameTheirHarnesses(t *testing.T) {
	persist, restore := helpFlag(t, "persist"), helpFlag(t, "restore")
	for _, spec := range registry.ListAllIntegrationSpecs() {
		_, restores := spec.Runner.(launcher.Restorer)
		if namesWord(restore, spec.Name) != restores {
			t.Errorf("--restore usage %q: names %s = %v, implements Restore = %v",
				restore, spec.Name, namesWord(restore, spec.Name), restores)
		}
		if _, edits := spec.Runner.(launcher.Editor); namesWord(persist, spec.Name) && !edits {
			t.Errorf("--persist usage %q names %s, which writes no configuration", persist, spec.Name)
		}
	}
}

// TestURLFlagNamesTheDefault pins the --url usage to the production default.
func TestURLFlagNamesTheDefault(t *testing.T) {
	if got := helpFlag(t, "url"); !strings.Contains(got, envconfig.DefaultURL) {
		t.Errorf("--url usage %q does not name the default %s", got, envconfig.DefaultURL)
	}
}

// TestLoginIsTheFirstCommand pins the command list to the order a new reader
// needs: login first, as step one and as the repair.
func TestLoginIsTheFirstCommand(t *testing.T) {
	root := &cobra.Command{Use: usageLine}
	addDeviceCommands(root)
	if got := root.Commands()[0].Name(); got != "login" {
		t.Errorf("first command is %q, want login", got)
	}
}

// TestDeviceHelpNamesTheRepairs pins the login and auth help to what each
// command is for: login signs in and repairs a sign-in, --reapprove still needs
// a browser, auth points at login for the status, and auth token says it needs
// a login and what CI uses instead.
func TestDeviceHelpNamesTheRepairs(t *testing.T) {
	cmds := deviceCommands()
	login, auth := cmds[0], cmds[1]
	token, _, err := auth.Find([]string{"token"})
	if err != nil {
		t.Fatal(err)
	}
	status, _, err := auth.Find([]string{"status"})
	if err != nil {
		t.Fatal(err)
	}
	reapprove := login.Flags().Lookup("reapprove")
	if reapprove == nil {
		t.Fatal("login does not register --reapprove")
	}
	checks := []struct {
		where, text string
		want        []string
	}{
		{"login short", login.Short, []string{"Sign in", "renew", "revoked"}},
		{"login long", login.Long, []string{"renew", "revoked", "no browser"}},
		{"--reapprove", reapprove.Usage, []string{"browser"}},
		{"auth long", auth.Long, []string{"prizmal login", "deadline", "auth status"}},
		{"auth token long", token.Long, []string{"prizmal login", "$" + envconfig.KeyEnvVar, "CI"}},
		{"auth status long", status.Long, []string{"no network", "browser", "approved_until", "exits 0"}},
	}
	for _, c := range checks {
		for _, want := range c.want {
			if !strings.Contains(c.text, want) {
				t.Errorf("%s does not say %q:\n%s", c.where, want, c.text)
			}
		}
	}
}
