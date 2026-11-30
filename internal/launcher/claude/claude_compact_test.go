package claude

import (
	"strings"
	"testing"
)

// A launch states the context window to Claude Code in the child's
// environment. Claude Code reads CLAUDE_CODE_AUTO_COMPACT_WINDOW ahead of every
// other source, and a window read there turns the resolver's source from
// "auto" into "env". The ids a launch spells are not in Claude Code's model
// catalogue, resolve with the source "auto", and its threshold check returns
// early for that source, so without the variable a session never compacts on
// its own. The end-to-end test against the pinned Claude Code proves the
// effect; these tests pin the value the child gets.

func TestClaudeChildEnvStatesTheCompactWindow(t *testing.T) {
	resetAPIKey(t)
	clearWindowEnv(t)

	got := stateTheContextWindow(t)

	if got[claudeCompactWindowEnv] != "1000000" {
		t.Errorf("child env has %s=%q, want 1000000", claudeCompactWindowEnv, got[claudeCompactWindowEnv])
	}
}

// The window rides the environment and nothing else: the inline settings stay
// free of it, so a /model switch cannot find a second, conflicting value.
func TestClaudeSettingsJSONStatesNoCompactWindow(t *testing.T) {
	settings, err := claudeSettingsJSON("smart", nil)
	if err != nil {
		t.Fatalf("claudeSettingsJSON: %v", err)
	}
	for _, key := range []string{"autoCompactWindow", "modelSettings"} {
		if strings.Contains(settings, key) {
			t.Errorf("settings = %s, want no %s: the window is stated in the environment", settings, key)
		}
	}
}
