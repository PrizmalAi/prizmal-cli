package claude

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/PrizmalAi/prizmal-cli/internal/claudecode"
	"github.com/PrizmalAi/prizmal-cli/internal/launcher"
)

// What a launch states about the window, and why it takes two variables, is in
// claude_compact.go. These tests pin what the child gets: a session that
// resolves its window from a resumed transcript's bare model name must still
// budget the Switch's window, on every tier.

// clearWindowEnv removes an operator's window exports, so a test pins the
// launch's own value rather than whatever the shell that runs it carries. Every
// test here needs it: an exported smaller value is a supported configuration,
// and a test that assumed 1000000 without clearing it would fail on exactly the
// input TestClaudeChildEnvKeepsOnlyASmallerOperatorMaxContextWindow allows.
func clearWindowEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{claudeMaxContextWindowEnv, claudeCompactWindowEnv} {
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Unsetenv(name) })
	}
}

// stateTheContextWindow is the environment a launch adds for the window, keyed
// by variable name.
func stateTheContextWindow(t *testing.T) map[string]string {
	t.Helper()
	want := []string{claudeMaxContextWindowEnv, claudeCompactWindowEnv}
	got := map[string]string{}
	for _, kv := range claudeChildEnv("premier", nil) {
		name, value, _ := strings.Cut(kv, "=")
		if slices.Contains(want, name) {
			if _, seen := got[name]; seen {
				t.Errorf("%s appears more than once in the child environment", name)
			}
			got[name] = value
		}
	}
	return got
}

// A launch states the window in both variables, so a session budgets the
// Switch's window whichever name Claude Code resolves it from: the flag's, a
// picker row's, or the bare name a resumed transcript carries. Nil rows is the
// shape of a launch whose catalog fetch failed, which carries no picker rows
// and no overrides to map a resumed name, and is the shape a 200k window was
// seen on.
func TestClaudeChildEnvStatesTheContextWindowItself(t *testing.T) {
	resetAPIKey(t)
	clearWindowEnv(t)

	got := stateTheContextWindow(t)

	for _, want := range []string{claudeMaxContextWindowEnv, claudeCompactWindowEnv} {
		if got[want] != "1000000" {
			t.Errorf("child env has %s=%q, want 1000000", want, got[want])
		}
	}
}

// Every tier states the window, premier included, and every tier's name keeps
// the suffix that asks for it. The two channels must agree: the suffix is what
// a fresh session resolves, and the variable is what a resumed one does.
func TestClaudeEveryTierStatesItsContextWindow(t *testing.T) {
	resetAPIKey(t)
	clearWindowEnv(t)
	rows := []launch.ModelRow{}
	for _, tier := range claudecode.Tiers {
		rows = append(rows, launch.ModelRow{
			Label: string(tier),
			Model: claudecode.TierModel(tier),
			Tier:  tier,
		})
	}

	for _, model := range []string{"frontier", "core", "flash", "premier"} {
		t.Run(model, func(t *testing.T) {
			args := (&Claude{}).args(model, rows, "", nil)
			spelled := ""
			if i := slices.Index(args, "--model"); i >= 0 && i+1 < len(args) {
				spelled = args[i+1]
			}
			if spelled != model+claudecode.OneMillionSuffix {
				t.Errorf("--model = %q, want %q", spelled, model+claudecode.OneMillionSuffix)
			}

			stated := map[string]string{}
			for _, kv := range claudeChildEnv(model, rows) {
				name, value, _ := strings.Cut(kv, "=")
				stated[name] = value
				switch name {
				case claudeMaxContextWindowEnv, claudeCompactWindowEnv:
					if value != "1000000" {
						t.Errorf("%s = %q, want 1000000", name, value)
					}
				case "ANTHROPIC_DEFAULT_OPUS_MODEL":
					if value != model+claudecode.OneMillionSuffix {
						t.Errorf("ANTHROPIC_DEFAULT_OPUS_MODEL = %q, want %q", value, model+claudecode.OneMillionSuffix)
					}
				}
			}
			for _, name := range []string{claudeMaxContextWindowEnv, claudeCompactWindowEnv} {
				if stated[name] != "1000000" {
					t.Errorf("child env has %s=%q, want 1000000", name, stated[name])
				}
			}
		})
	}
}

// An operator's export moves either window only toward a smaller one, the same
// rule for both, and the child never carries a variable twice.
func TestClaudeChildEnvKeepsOnlyASmallerOperatorWindow(t *testing.T) {
	resetAPIKey(t)
	cases := []struct {
		name      string
		inherited string
		want      string
	}{
		{"empty", "", "1000000"},
		{"smaller is kept", "500000", "500000"},
		{"padded smaller is kept", " 500000 ", "500000"},
		{"just under the launch's", "999999", "999999"},
		{"equal", "1000000", "1000000"},
		{"larger is capped", "2000000", "1000000"},
		{"not a number", "lots", "1000000"},
		{"fractional", "5e5", "1000000"},
		{"zero", "0", "1000000"},
		{"negative", "-5", "1000000"},
	}
	for _, variable := range []string{claudeMaxContextWindowEnv, claudeCompactWindowEnv} {
		for _, tc := range cases {
			t.Run(variable+"/"+tc.name, func(t *testing.T) {
				clearWindowEnv(t)
				t.Setenv(variable, tc.inherited)

				got := stateTheContextWindow(t)

				if got[variable] != tc.want {
					t.Errorf("inherited %q: child env has %s=%q, want %q", tc.inherited, variable, got[variable], tc.want)
				}
			})
		}
	}
}
