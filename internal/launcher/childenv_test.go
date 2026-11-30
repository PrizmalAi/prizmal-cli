package launch

import (
	"slices"
	"strings"
	"testing"

	"github.com/PrizmalAi/prizmal-cli/internal/envconfig"
)

func TestChildEnvDropsNamedAndFixedVariablesThenAppendsFixed(t *testing.T) {
	t.Setenv("CHILDENV_KEEP", "kept")
	t.Setenv("CHILDENV_DROP", "dropped")
	t.Setenv("CHILDENV_FIXED", "inherited")

	env := ChildEnv([]string{"CHILDENV_DROP"}, []string{"CHILDENV_FIXED=launch", "CHILDENV_NEW=new"})

	if !slices.Contains(env, "CHILDENV_KEEP=kept") {
		t.Error("an inherited variable the launch did not touch is missing")
	}
	counts := map[string]int{}
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		counts[name]++
	}
	if counts["CHILDENV_DROP"] != 0 {
		t.Errorf("a dropped variable survives: %v", env)
	}
	if counts["CHILDENV_FIXED"] != 1 || !slices.Contains(env, "CHILDENV_FIXED=launch") {
		t.Errorf("CHILDENV_FIXED must appear once with the launch's value: %v", env)
	}
	if !slices.Contains(env, "CHILDENV_NEW=new") {
		t.Error("a fixed variable is missing")
	}
	// A variable defined twice would leave the child's value to whichever copy
	// the OS reads first.
	for name, n := range counts {
		if n > 1 {
			t.Errorf("%s appears %d times", name, n)
		}
	}
}

// TestChildEnvPinsTheSelectedProfile pins the profile a launch selected for
// the session's credential helper, which is a separate prizmal process. The
// helper resolves this variable before active_profile, so a session keeps the
// profile it started with when the operator switches the active one.
func TestChildEnvPinsTheSelectedProfile(t *testing.T) {
	t.Setenv(envconfig.ProfileEnvVar, "inherited-from-the-shell")
	envconfig.SetProfile("staging")
	t.Cleanup(func() { envconfig.SetProfile("") })

	env := ChildEnv(nil, []string{"CHILDENV_FIXED=1"})
	counts := map[string]int{}
	values := map[string]string{}
	for _, kv := range env {
		name, value, _ := strings.Cut(kv, "=")
		counts[name]++
		values[name] = value
	}
	if counts[envconfig.ProfileEnvVar] != 1 || values[envconfig.ProfileEnvVar] != "staging" {
		t.Fatalf("%s appears %d times with %q; want one staging pin",
			envconfig.ProfileEnvVar, counts[envconfig.ProfileEnvVar], values[envconfig.ProfileEnvVar])
	}
}
