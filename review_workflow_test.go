package prizmalcli

import (
	"os"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// reviewWorkflow is the part of .github/workflows/review.yml this test reads.
type reviewWorkflow struct {
	Concurrency struct {
		Group            string `yaml:"group"`
		CancelInProgress any    `yaml:"cancel-in-progress"`
	} `yaml:"concurrency"`
	Jobs map[string]struct {
		Steps []struct {
			Name string            `yaml:"name"`
			ID   string            `yaml:"id"`
			Uses string            `yaml:"uses"`
			If   string            `yaml:"if"`
			Run  string            `yaml:"run"`
			With map[string]string `yaml:"with"`
			Env  map[string]string `yaml:"env"`
		} `yaml:"steps"`
	} `yaml:"jobs"`
}

// TestReviewWorkflowSkipsWithoutModelKey fails when the review workflow runs
// the Cite action without a model key. A Dependabot or fork pull request never
// receives repository secrets, so that run reaches the provider with an empty
// key, fails every file with a 401, and turns both the `review` job and the
// `cite` check it posts red — for a pull request whose author cannot fix it.
// The workflow guards the action on a step that records whether the key
// arrived, and that step says in the run and in the summary why the review was
// skipped.
func TestReviewWorkflowSkipsWithoutModelKey(t *testing.T) {
	raw, err := os.ReadFile(".github/workflows/review.yml")
	if err != nil {
		t.Fatalf("read review workflow: %v", err)
	}
	var wf reviewWorkflow
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatalf("parse review workflow: %v", err)
	}

	var steps []struct {
		Name string            `yaml:"name"`
		ID   string            `yaml:"id"`
		Uses string            `yaml:"uses"`
		If   string            `yaml:"if"`
		Run  string            `yaml:"run"`
		With map[string]string `yaml:"with"`
		Env  map[string]string `yaml:"env"`
	}
	for _, job := range wf.Jobs {
		steps = append(steps, job.Steps...)
	}

	var guard, cite = -1, -1
	for i, s := range steps {
		switch {
		case s.Uses != "" && strings.HasPrefix(s.Uses, "elecnix/cite@"):
			if cite >= 0 {
				t.Fatalf("two Cite steps found: %q and %q", steps[cite].Name, s.Name)
			}
			cite = i
		case strings.Contains(s.Run, `"$GITHUB_OUTPUT"`) && strings.Contains(s.Run, "present="):
			if guard >= 0 {
				t.Fatalf("two key-presence steps found: %q and %q", steps[guard].Name, s.Name)
			}
			guard = i
		}
	}
	if cite < 0 {
		t.Fatal("no step runs the Cite action")
	}
	if guard < 0 {
		t.Fatal("no step records whether REVIEW_MODEL_API_KEY is present")
	}
	if guard > cite {
		t.Fatalf("step %q records the key after the Cite step %q reads it", steps[guard].Name, steps[cite].Name)
	}

	g, c := steps[guard], steps[cite]
	if got := g.Env["REVIEW_MODEL_API_KEY"]; got != "${{ secrets.REVIEW_MODEL_API_KEY }}" {
		t.Errorf("step %q env REVIEW_MODEL_API_KEY = %q, want the repository secret", g.Name, got)
	}
	if want := "steps." + g.ID + ".outputs.present == 'true'"; c.If != want {
		t.Errorf("Cite step %q runs with `if: %q`, want `if: %q`", c.Name, c.If, want)
	}
	if got := c.With["model_api_key"]; got != "${{ secrets.REVIEW_MODEL_API_KEY }}" {
		t.Errorf("Cite step %q passes model_api_key = %q, want the repository secret so a run with the key still reviews", c.Name, got)
	}
	if !strings.Contains(g.Run, `echo "present=false" >> "$GITHUB_OUTPUT"`) {
		t.Errorf("step %q does not record a missing key: %q", g.Name, g.Run)
	}
	if !strings.Contains(g.Run, "::notice::") {
		t.Errorf("step %q posts no ::notice:: annotation, so the skip reason is not visible on the run", g.Name)
	}
	if !strings.Contains(g.Run, "GITHUB_STEP_SUMMARY") {
		t.Errorf("step %q writes no step summary, so the skip reason is not visible on the pull request", g.Name)
	}
	if got, _ := wf.Concurrency.CancelInProgress.(bool); !got {
		t.Errorf("concurrency.cancel-in-progress = %v, want true", wf.Concurrency.CancelInProgress)
	}
}
