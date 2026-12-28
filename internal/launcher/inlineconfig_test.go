package launch

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func buildNames(models []LaunchModel) (string, error) {
	data, err := json.Marshal(LaunchModelNames(models))
	return string(data), err
}

// TestFitInlineConfigKeepsAShortListWhole pins that a real tenant's list is
// never cut.
func TestFitInlineConfigKeepsAShortListWhole(t *testing.T) {
	models := []LaunchModel{{Name: "chosen"}, {Name: "a"}, {Name: "b"}}
	got, err := FitInlineConfig(models, buildNames)
	if err != nil || got != `["chosen","a","b"]` {
		t.Fatalf("FitInlineConfig = %s, %v", got, err)
	}
}

// TestFitInlineConfigCutsALongListFromTheEnd pins the bound: the config fits
// one Windows environment variable, holds as many models as fit, and keeps the
// launch's own model.
func TestFitInlineConfigCutsALongListFromTheEnd(t *testing.T) {
	models := []LaunchModel{{Name: "chosen"}}
	for i := range 3000 {
		models = append(models, LaunchModel{Name: fmt.Sprintf("%s-%04d", strings.Repeat("m", 40), i)})
	}
	got, err := FitInlineConfig(models, buildNames)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	if err := json.Unmarshal([]byte(got), &names); err != nil {
		t.Fatal(err)
	}
	if names[0] != "chosen" {
		t.Fatalf("first model = %q, want the launch's own", names[0])
	}
	if len(got) > InlineConfigMaxBytes {
		t.Fatalf("config is %d bytes, over the %d bound", len(got), InlineConfigMaxBytes)
	}
	if next, _ := buildNames(models[:len(names)+1]); len(next) <= InlineConfigMaxBytes {
		t.Fatalf("kept %d models, and one more fits", len(names))
	}
}

// TestFitInlineConfigKeepsTheLaunchModel pins that the launch's model stays
// even when nothing else fits.
func TestFitInlineConfigKeepsTheLaunchModel(t *testing.T) {
	models := []LaunchModel{{Name: "chosen"}, {Name: strings.Repeat("m", InlineConfigMaxBytes)}}
	if got, err := FitInlineConfig(models, buildNames); err != nil || got != `["chosen"]` {
		t.Fatalf("FitInlineConfig = %.40s, %v", got, err)
	}
}
