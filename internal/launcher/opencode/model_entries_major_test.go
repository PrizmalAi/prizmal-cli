package opencode

import (
	"testing"

	launch "github.com/PrizmalAi/prizmal-cli/internal/launcher"
	"github.com/PrizmalAi/prizmal-cli/internal/launcher/launchtest"
	"github.com/PrizmalAi/prizmal-cli/internal/model"
)

// thinkingModel is a launch model that reports the thinking capability, the
// one case buildModelEntries treats specially on 1.x.
func thinkingModel(name string) launch.LaunchModel {
	m := launchtest.TextOnlyModel(name)
	m.Capabilities = append(m.Capabilities, model.CapabilityThinking)
	return m
}

// On 1.x a thinking model still gets reasoning + variants: this change must
// not touch the existing 1.x behavior.
func TestBuildModelEntriesOnV1KeepsReasoningFields(t *testing.T) {
	entries := buildModelEntries([]launch.LaunchModel{thinkingModel("thinks")}, openCodeMajor1)
	entry, ok := entries["thinks"].(map[string]any)
	if !ok {
		t.Fatalf("no entry for thinks: %v", entries)
	}
	if entry["reasoning"] != true {
		t.Errorf("1.x entry lost reasoning: %v", entry)
	}
	if _, ok := entry["variants"]; !ok {
		t.Errorf("1.x entry lost variants: %v", entry)
	}
	if _, ok := entry["tool_call"]; ok {
		t.Errorf("1.x entry gained tool_call, which only 2.x reads: %v", entry)
	}
}

// On 2.x a thinking model keeps reasoning and its effort variants, which 2.x's
// config migration carries into its own variants, and also declares
// tool_call, the field that migration reads for tool-calling support.
func TestBuildModelEntriesOnV2KeepsEffortVariantsAndSendsToolCall(t *testing.T) {
	entries := buildModelEntries([]launch.LaunchModel{thinkingModel("thinks")}, openCodeMajor2)
	entry, ok := entries["thinks"].(map[string]any)
	if !ok {
		t.Fatalf("no entry for thinks: %v", entries)
	}
	if entry["reasoning"] != true {
		t.Errorf("2.x entry lacks reasoning: %v", entry)
	}
	variants, _ := entry["variants"].(map[string]any)
	for _, level := range []string{"low", "medium", "high", "max"} {
		variant, _ := variants[level].(map[string]any)
		if variant["reasoningEffort"] != level {
			t.Errorf("2.x variants.%s = %v, want reasoningEffort %q", level, variant, level)
		}
	}
	if entry["tool_call"] != true {
		t.Errorf("2.x entry lacks tool_call: %v", entry)
	}
	if _, ok := entry["modalities"]; !ok {
		t.Errorf("2.x entry lost modalities, which 2.x still reads: %v", entry)
	}
}

// A 2.x model that does not reason gets no variants, as on 1.x.
func TestBuildModelEntriesOnV2LeavesAPlainModelWithoutVariants(t *testing.T) {
	entries := buildModelEntries([]launch.LaunchModel{launchtest.TextOnlyModel("plain")}, openCodeMajor2)
	entry, _ := entries["plain"].(map[string]any)
	if _, ok := entry["variants"]; ok {
		t.Errorf("2.x plain entry gained variants: %v", entry)
	}
	if entry["tool_call"] != true {
		t.Errorf("2.x plain entry lacks tool_call: %v", entry)
	}
}

// ModelEntries backs Kilo, a 1.x-architecture fork, and must keep the 1.x
// shape regardless of whatever major this launcher ever learns about.
func TestExportedModelEntriesStaysOnTheV1Shape(t *testing.T) {
	entries := ModelEntries([]launch.LaunchModel{thinkingModel("thinks")})
	entry, ok := entries["thinks"].(map[string]any)
	if !ok {
		t.Fatalf("no entry for thinks: %v", entries)
	}
	if entry["reasoning"] != true {
		t.Errorf("ModelEntries lost the 1.x reasoning field: %v", entry)
	}
}
