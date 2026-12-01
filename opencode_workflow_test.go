package prizmalcli

import (
	"os"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// opencodeWorkflow is the part of .github/workflows/opencode.yml this test
// reads.
type opencodeWorkflow struct {
	Jobs map[string]struct {
		Steps []struct {
			Name            string            `yaml:"name"`
			Uses            string            `yaml:"uses"`
			If              string            `yaml:"if"`
			Run             string            `yaml:"run"`
			Shell           string            `yaml:"shell"`
			TimeoutMinutes  int               `yaml:"timeout-minutes"`
			ContinueOnError bool              `yaml:"continue-on-error"`
			With            map[string]string `yaml:"with"`
		} `yaml:"steps"`
	} `yaml:"jobs"`
}

// gateExpression is a step's `if:` without GitHub's expression wrapper, so a
// caller can ask what the gate starts with rather than what it contains.
func gateExpression(ifLine string) string {
	gate := strings.TrimSpace(ifLine)
	gate = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(gate, "${{"), "}}"))
	return gate
}

// TestOpencodeLaunchFailureDiagnostic pins the three properties that keep the
// hang diagnostic safe: it runs only when the job has already failed, it is
// bounded, and it uploads what it captured. A diagnostic that changes a passing
// job's outcome, or that can hang a failing one, costs more than the morning it
// saves.
func TestOpencodeLaunchFailureDiagnostic(t *testing.T) {
	raw, err := os.ReadFile(".github/workflows/opencode.yml")
	if err != nil {
		t.Fatalf("read opencode workflow: %v", err)
	}
	var wf opencodeWorkflow
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatalf("parse opencode workflow: %v", err)
	}

	launch, ok := wf.Jobs["launch"]
	if !ok {
		t.Fatal("the workflow has no launch job")
	}

	var captures []int
	upload := -1
	for i, s := range launch.Steps {
		switch {
		case strings.HasPrefix(s.Name, "Diagnose a hung launch"):
			captures = append(captures, i)
		case strings.HasPrefix(s.Uses, "actions/upload-artifact@"):
			if upload >= 0 {
				t.Fatalf("two upload-artifact steps: %q and %q", launch.Steps[upload].Name, s.Name)
			}
			upload = i
		}
	}
	if len(captures) == 0 {
		t.Fatal("the launch job has no failure diagnostic step")
	}
	if upload < 0 {
		t.Fatal("the launch job uploads no diagnostic artifact")
	}

	for _, i := range captures {
		s := launch.Steps[i]
		// A gate has to *start* with failure(): `${{ !failure() }}` contains the
		// string and does the opposite, skipping the capture on the failed
		// launch the artifact exists for.
		if !strings.HasPrefix(gateExpression(s.If), "failure()") {
			t.Errorf("step %q runs with `if: %q`, want it gated on failure()", s.Name, s.If)
		}
		if !s.ContinueOnError {
			t.Errorf("step %q can fail the job; want continue-on-error: true", s.Name)
		}
		if s.TimeoutMinutes <= 0 || s.TimeoutMinutes > 2 {
			t.Errorf("step %q has timeout-minutes %d, want 1 or 2", s.Name, s.TimeoutMinutes)
		}
		// macOS has no timeout(1), so the bound is the script's own wrapper:
		// it uses timeout, then gtimeout from coreutils, and says so.
		if s.Shell != "pwsh" && !strings.Contains(s.Run, "tmo()") {
			t.Errorf("step %q has no bounded-command wrapper", s.Name)
		}
		if s.Shell == "pwsh" {
			continue
		}
		// The harness tests start prizmal with HOME under the runner's temp
		// directory, so the log sits seven levels below that root:
		// prizmal-launch-N/home/.local/share/opencode/log/opencode.log. A
		// shallower bound finds nothing and the artifact loses the one section
		// that explains the stall.
		// macOS puts a temporary directory under $TMPDIR, which is neither
		// $RUNNER_TEMP nor /tmp there, so the search needs all three roots.
		if strings.Contains(s.Run, "find ") && !strings.Contains(s.Run, `"${TMPDIR:-/tmp}"`) {
			t.Errorf("step %q searches without $TMPDIR; a macOS run would find no log", s.Name)
		}
		if !strings.Contains(s.Run, "-maxdepth 8") {
			t.Errorf("step %q searches for opencode's log too shallowly; the sandbox puts it deeper than that", s.Name)
		}
		// macOS has no ss and its ps rejects --forest, so the capture asks
		// its own tools there rather than writing two empty sections.
		if strings.Contains(s.Run, "ps -ef --forest") {
			if !strings.Contains(s.Run, `uname -s)" = "Darwin"`) || !strings.Contains(s.Run, "lsof -nP -iTCP") {
				t.Errorf("step %q uses GNU-only tools without a macOS branch", s.Name)
			}
		}
		// The runner executes this under `bash -e -o pipefail`. An unguarded
		// find that fails, or a head that closes its pipe, would end the step
		// before the disk section is written. The assignment spans two lines,
		// so the guard sits at the end of the pipeline, not on the first line.
		// The check keys on the assignment, not on the command that bounds it,
		// so moving the find onto another wrapper cannot switch it off.
		if !strings.Contains(s.Run, "log=$(") {
			t.Errorf("step %q never looks for opencode's log", s.Name)
		} else if !strings.Contains(s.Run, "head -n 1) || true") {
			t.Errorf("step %q assigns the log without `|| true`; set -e would end the capture", s.Name)
		}
	}
	// Two captures are not enough: the promise is a bash one and a Windows
	// one, so the second has to be pwsh. Two bash copies would leave the
	// Windows leg with no capture at all, and the upload's
	// if-no-files-found: ignore would hide it.
	if got := len(captures); got < 2 {
		t.Errorf("got %d diagnostic steps, want a bash and a Windows one", got)
	}
	if !slices.ContainsFunc(captures, func(i int) bool { return launch.Steps[i].Shell == "pwsh" }) {
		t.Error("no diagnostic step runs under pwsh; the Windows leg would capture nothing")
	}
	if !slices.ContainsFunc(captures, func(i int) bool { return launch.Steps[i].Shell == "" || launch.Steps[i].Shell == "bash" }) {
		t.Error("no diagnostic step runs under bash; the Linux and macOS legs would capture nothing")
	}

	u := launch.Steps[upload]
	if !strings.HasPrefix(gateExpression(u.If), "failure()") {
		t.Errorf("upload step %q runs with `if: %q`, want it gated on failure()", u.Name, u.If)
	}
	if !u.ContinueOnError {
		t.Errorf("upload step %q can fail the job; want continue-on-error: true", u.Name)
	}
	if name := u.With["name"]; !strings.Contains(name, "matrix.os") {
		t.Errorf("upload artifact name = %q, want one artifact per matrix job", name)
	}
	if u.With["path"] == "" {
		t.Error("upload step names no path")
	}
	if u.With["retention-days"] == "" {
		t.Error("upload step sets no retention-days, so the artifact would live for the default 90")
	}
	if got := u.With["if-no-files-found"]; got != "ignore" {
		t.Errorf("upload step if-no-files-found = %q, want ignore so a missing capture is not a second failure", got)
	}
}
