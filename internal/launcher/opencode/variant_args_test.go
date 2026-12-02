package opencode

import (
	"slices"
	"testing"
)

// modelArgsCase is one expectation on the argv opencodeModelArgs builds.
type modelArgsCase struct {
	name  string
	major openCodeMajor
	args  []string
	want  []string
}

// checkModelArgsCases runs each case against opencodeModelArgs with a fixed
// binary path and model, so a table states only what its test is about.
func checkModelArgsCases(t *testing.T, cases []modelArgsCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := opencodeModelArgs(tc.major, "oc", "prizmal/m", tc.args); !slices.Equal(got, tc.want) {
				t.Errorf("opencodeModelArgs = %q, want %q", got, tc.want)
			}
		})
	}
}

// OpenCode 2.x's run has no --variant flag and refuses a second --model, so a
// 2.x launch moves the variant onto the model reference it passes, as
// provider/model#variant. 1.x keeps its own --variant flag.
func TestOpencodeModelArgsCarryTheVariant(t *testing.T) {
	cases := []modelArgsCase{
		{
			name:  "2.x run with --variant value",
			major: openCodeMajor2,
			args:  []string{"run", "--variant", "high", "hi"},
			want:  []string{"oc", "run", "--model", "prizmal/m#high", "hi"},
		},
		{
			name:  "2.x run with --variant=value",
			major: openCodeMajor2,
			args:  []string{"run", "hi", "--variant=low"},
			want:  []string{"oc", "run", "--model", "prizmal/m#low", "hi"},
		},
		{
			name:  "2.x run without a variant",
			major: openCodeMajor2,
			args:  []string{"run", "hi"},
			want:  []string{"oc", "run", "--model", "prizmal/m", "hi"},
		},
		{
			name:  "2.x run keeps arguments after --",
			major: openCodeMajor2,
			args:  []string{"run", "--", "--variant", "high"},
			want:  []string{"oc", "run", "--model", "prizmal/m", "--", "--variant", "high"},
		},
		{
			name:  "1.x keeps --variant as its own flag",
			major: openCodeMajor1,
			args:  []string{"run", "--variant", "high", "hi"},
			want:  []string{"oc", "--model", "prizmal/m", "run", "--variant", "high", "hi"},
		},
	}
	checkModelArgsCases(t, cases)
}

// A launch that hands OpenCode its TUI arguments carries no --model, whatever
// the major: 2.x's TUI rejects the flag and exits with CliError/ShowHelp, and
// a launch that falls open to 1.x runs a binary the version check accepted
// but this launcher could not key. A genuine 1.x install never reaches a
// launch: the version check stops it with the upgrade offer, so the 1.x row
// here is the fallback path alone. A run keeps the flag on both majors,
// before the subcommand on 1.x, where that is the one form the installed
// major accepts.
func TestOpenCodeTUILaunchTakesNoModelFlag(t *testing.T) {
	tuiArgs := []string{"--standalone", "--session", "ses_x", "--prompt", "hi"}
	cases := []modelArgsCase{
		{
			name:  "2.x TUI",
			major: openCodeMajor2,
			args:  tuiArgs,
			want:  append([]string{"oc"}, tuiArgs...),
		},
		{
			name:  "1.x TUI",
			major: openCodeMajor1,
			args:  tuiArgs,
			want:  append([]string{"oc"}, tuiArgs...),
		},
		{
			name:  "unknown major TUI falls open without the flag",
			major: openCodeMajorUnknown,
			args:  tuiArgs,
			want:  append([]string{"oc"}, tuiArgs...),
		},
		{
			name:  "2.x other subcommand",
			major: openCodeMajor2,
			args:  []string{"serve"},
			want:  []string{"oc", "serve"},
		},
		{
			name:  "1.x other subcommand",
			major: openCodeMajor1,
			args:  []string{"serve"},
			want:  []string{"oc", "serve"},
		},
		{
			name:  "1.x run keeps the flag before the subcommand",
			major: openCodeMajor1,
			args:  []string{"run", "hi"},
			want:  []string{"oc", "--model", "prizmal/m", "run", "hi"},
		},
		{
			name:  "unknown major run keeps the flag before the subcommand",
			major: openCodeMajorUnknown,
			args:  []string{"run", "hi"},
			want:  []string{"oc", "--model", "prizmal/m", "run", "hi"},
		},
	}
	checkModelArgsCases(t, cases)
}
