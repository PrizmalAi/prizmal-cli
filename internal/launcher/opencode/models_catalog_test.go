package opencode

import (
	"os"
	"strings"
	"testing"
)

// TestOpenCodePinsAnEmptyModelCatalog pins the launch's guard against OpenCode
// choosing a model outside the Switch.
//
// OpenCode 2.x's TUI resolves a new session's model in fallbackModel: a model
// named on the command line, then the config's model when it is in the
// location's model list, then the operator's recent picks, then the first
// available model. The TUI submits a startup --prompt as soon as that list
// holds anything, and the prizmal provider reaches the list a moment after the
// location boots. OpenCode's own catalog is in the list from the start, so the
// first prompt could run on a catalog model instead: a free one on a
// signed-out machine, or a provider whose API key the operator exported. The
// launch pins an empty catalog, so the only models it can offer are the ones
// the inline config declares, and the prompt waits for the prizmal model.
func TestOpenCodePinsAnEmptyModelCatalog(t *testing.T) {
	sandboxedHome(t)
	env := (&OpenCode{}).envVars("smart", wireKeyTestModel())
	path, ok := envLookup(env, "OPENCODE_MODELS_PATH")
	if !ok {
		t.Fatal("the launch sets no OPENCODE_MODELS_PATH")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the pinned catalog: %v", err)
	}
	if got := strings.TrimSpace(string(data)); got != "{}" {
		t.Errorf("the pinned catalog is %q, want an empty JSON object so only the launch's models are offered", got)
	}
}

// TestOpenCodeChildEnvReplacesTheModelCatalog keeps an operator's own
// OPENCODE_MODELS_PATH out of the launch: the child reads the pinned catalog,
// not the one the environment names. The variable must occur once, whatever
// the order, because opencode could read either duplicate.
func TestOpenCodeChildEnvReplacesTheModelCatalog(t *testing.T) {
	sandboxedHome(t)
	t.Setenv("OPENCODE_MODELS_PATH", "/operator/catalog.json")
	env := (&OpenCode{}).childEnv("smart", wireKeyTestModel())
	var values []string
	for _, entry := range env {
		if value, ok := strings.CutPrefix(entry, "OPENCODE_MODELS_PATH="); ok {
			values = append(values, value)
		}
	}
	if len(values) != 1 {
		t.Fatalf("OPENCODE_MODELS_PATH occurs %d times in the child environment (%q), want once", len(values), values)
	}
	if values[0] == "/operator/catalog.json" {
		t.Errorf("OPENCODE_MODELS_PATH = %q, want the launch's pinned catalog", values[0])
	}
	if data, err := os.ReadFile(values[0]); err != nil || strings.TrimSpace(string(data)) != "{}" {
		t.Errorf("the variable names %q, which does not hold an empty catalog (read error: %v)", values[0], err)
	}
}

// TestOpenCodeKeepsTheCatalogWithoutAModel covers a launch that resolves no
// model, such as one started without -m on a pipe: it exports no provider
// config, so an empty catalog would leave opencode with no models at all. Such
// a launch keeps whatever catalog the operator set.
func TestOpenCodeKeepsTheCatalogWithoutAModel(t *testing.T) {
	sandboxedHome(t)
	t.Setenv("OPENCODE_MODELS_PATH", "/operator/catalog.json")
	env := (&OpenCode{}).childEnv("", nil)
	got, ok := envLookup(env, "OPENCODE_MODELS_PATH")
	if !ok || got != "/operator/catalog.json" {
		t.Errorf("OPENCODE_MODELS_PATH = %q (set %v), want the operator's /operator/catalog.json", got, ok)
	}
	if _, ok := envLookup((&OpenCode{}).envVars("", nil), openCodeModelsPathEnv); ok {
		t.Error("a launch with no model wrote and set a catalog it cannot fill")
	}
}
