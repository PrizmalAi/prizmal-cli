package opencode

import (
	"slices"
	"testing"
)

// OpenCode 2.x's run has no --variant flag and refuses a second --model, so a
// 2.x launch moves the variant onto the model reference it passes, as
// provider/model#variant. 1.x keeps its own --variant flag.
func TestOpencodeModelArgsCarryTheVariant(t *testing.T) {
	cases := []struct {
		name  string
		major openCodeMajor
		args  []string
		want  []string
	}{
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
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := opencodeModelArgs(tc.major, "oc", "prizmal/m", tc.args); !slices.Equal(got, tc.want) {
				t.Errorf("opencodeModelArgs = %q, want %q", got, tc.want)
			}
		})
	}
}
