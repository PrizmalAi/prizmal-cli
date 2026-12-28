//go:build !windows

package main

import (
	"path/filepath"
	"regexp"
	"testing"
)

// kiloBaselineDir holds the screens of the real Kilo Code, recorded with the
// version in the file beside them.
const kiloBaselineDir = "testdata/terminal/kilo"

// kiloBaselineHarness is the real Kilo, run by the cases that name it.
var kiloBaselineHarness = baselineHarness{
	name:      "kilo",
	pinnedDir: pinnedKiloDir,
	stable:    withStableKiloValues,
}

// kiloBaselineCases are the screens of the real Kilo, each launched through
// prizmal with -m, so no prizmal picker shows first. The picker lists every
// model of the tenant, with the launch's own selected.
func kiloBaselineCases() []baselineCase {
	return []baselineCase{
		{
			name: "kilo-model-picker-m-smart-100x30", cols: 100, rows: 30,
			args: []string{"-m", "smart", "kilo"}, harness: "kilo",
			env: []string{"KILO_DISABLE_AUTOUPDATE=1"},
			steps: []baselineStep{
				{waitFor: "smart Prizmal"},
				{literal: "/models"},
				{key: "Enter", waitFor: "Select model"},
			},
		},
	}
}

// TestTerminalBaselinesKilo renders the screens of the real Kilo Code, launched
// through prizmal against the stub switch. Add a screen with a case in
// kiloBaselineCases and run with -update-baselines.
func TestTerminalBaselinesKilo(t *testing.T) {
	runBaselineCases(t, kiloBaselineCases(), kiloBaselineDir, kiloBaselineHarness)
}

// pinnedKiloDir returns the directory of the kilo binary on PATH when its
// version is the one the baselines were recorded with.
func pinnedKiloDir(t *testing.T) (string, string) {
	t.Helper()
	return pinnedHarnessDir(t, "kilo", "Kilo Code", filepath.Join(kiloBaselineDir, "kilo-version"), -1)
}

// Kilo's home screen shows an example prompt and a tip it picks at random. A
// long tip wraps, and a short one leaves the row below it empty, so the tip's
// pattern takes both rows.
var (
	kiloExamplePattern = regexp.MustCompile(`(Ask anything\.\.\. )"[^"\n]*"?`)
	kiloTipPattern     = regexp.MustCompile(`(?m)^ *● Tip .*\n.*$`)
)

// withStableKiloValues replaces the per-run values on Kilo's screens with a
// placeholder.
func withStableKiloValues(screen string) string {
	screen = kiloExamplePattern.ReplaceAllString(screen, `${1}"<example>"`)
	return kiloTipPattern.ReplaceAllString(screen, "<tip>\n")
}
