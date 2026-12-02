package launch

import (
	"slices"
	"testing"

	"github.com/PrizmalAi/prizmal-cli/internal/tiers"
)

// The Switch reports every generic tier a config holds in `tiers`, and keeps
// one in `tier` for CLIs that read only that. A legacy Claude word in `tier`
// stays the Claude tier it always was.
func TestParseSwitchCatalogReadsGenericTiers(t *testing.T) {
	models, err := ParseSwitchCatalog([]byte(`{"data":[
		{"id":"glm","tier":"frontier","tiers":["frontier","core","flash","premier"]},
		{"id":"smart","tier":"frontier"},
		{"id":"legacy","tier":"opus"},
		{"id":"both","tier":"opus","tiers":["frontier","bogus"]},
		{"id":"named-smart","tier":"smart"}
	]}`))
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range [][]tiers.Tier{tiers.All, {tiers.Frontier}, nil, {tiers.Frontier}, nil} {
		if !slices.Equal(models[i].Tiers, want) {
			t.Errorf("%s tiers = %v, want %v", models[i].Name, models[i].Tiers, want)
		}
	}
	if models[2].Tier != "opus" || models[0].Tier != "" {
		t.Errorf("legacy tier = %q, generic tier = %q, want opus and none", models[2].Tier, models[0].Tier)
	}
}

// One model may serve every tier. Each tier it holds gets a row named
// by the tier's alias, and the config folds into the first.
func TestOneConfigHoldingEveryTierOffersFourRows(t *testing.T) {
	catalog := withClaudeTiers([]LaunchModel{
		{Name: "glm", Tiers: tiers.All, Description: "One model"},
		{Name: "extra"},
	})
	var names []string
	for _, m := range catalog {
		names = append(names, m.Name)
	}
	if want := []string{"frontier", "core", "flash", "premier", "glm", "extra"}; !slices.Equal(names, want) {
		t.Fatalf("catalog = %v, want %v", names, want)
	}
	if catalog[4].FoldedInto != "frontier" {
		t.Errorf("glm folded into %q, want frontier", catalog[4].FoldedInto)
	}
	for _, row := range catalog[:4] {
		if row.Description != "glm · One model" {
			t.Errorf("%s description = %q, want the holder named", row.Name, row.Description)
		}
	}
}

func genericTenant() []LaunchModel {
	return withClaudeTiers([]LaunchModel{
		{Name: "smart", Tiers: []tiers.Tier{tiers.Frontier}, Description: "Everyday"},
		{Name: "flash", Tiers: []tiers.Tier{tiers.Flash}},
		{Name: "sample-model-a"},
	})
}

func rowFields(rows []ModelRow) (labels, models []string) {
	for _, row := range rows {
		labels = append(labels, row.Label)
		models = append(models, row.Model)
	}
	return labels, models
}

// Each harness labels a tier row with its own word, and the row's model is the
// alias the Switch routes. A config that names itself after its tier is the
// tier's row.
func TestModelRowsLabelTierRowsWithTheHarnessWord(t *testing.T) {
	for _, tc := range []struct {
		vocab      tiers.Vocabulary
		wantLabels []string
		wantModels []string
	}{
		{tiers.ClaudeCode, []string{"Opus", "Haiku", "sample-model-a"}, []string{"frontier", "flash", "sample-model-a"}},
		// Codex names a tier row after its config, so no row reads as an
		// OpenAI model.
		{tiers.Codex, []string{"smart", "flash", "sample-model-a"}, []string{"frontier", "flash", "sample-model-a"}},
		{tiers.Generic, []string{"frontier", "flash", "sample-model-a"}, []string{"frontier", "flash", "sample-model-a"}},
		// pi, OpenCode and Cline show the real models.
		{tiers.ConfigNames, []string{"flash", "smart", "sample-model-a"}, []string{"flash", "smart", "sample-model-a"}},
	} {
		labels, models := rowFields(ModelRowsFor(genericTenant(), tc.vocab))
		if !slices.Equal(labels, tc.wantLabels) || !slices.Equal(models, tc.wantModels) {
			t.Errorf("%s rows = %v %v, want %v %v", tc.vocab, labels, models, tc.wantLabels, tc.wantModels)
		}
	}
}

// A Claude Code tier row renders as its Claude family.
func TestGenericTierRowBehavesAsItsClaudeFamily(t *testing.T) {
	rows := ModelRowsFor(genericTenant(), tiers.ClaudeCode)
	if rows[0].Tier != "opus" || rows[0].BehavesAs != "claude-opus-5" || rows[0].Description != "smart · Everyday" {
		t.Fatalf("frontier row = %+v, want the opus profile and the holder's text", rows[0])
	}
}

// A tenant whose Switch reports no tier shows its models by name.
func TestNoTierShowsConfigNames(t *testing.T) {
	_, models := rowFields(ModelRowsFor(withClaudeTiers([]LaunchModel{{Name: "a"}, {Name: "b"}}), tiers.Codex))
	if !slices.Equal(models, []string{"a", "b"}) {
		t.Fatalf("rows = %v, want the configs", models)
	}
}

// A Codex word is a label. The launch maps it to the alias before it sends
// anything, because the Switch routes no Codex word.
func TestRouteNameMapsAHarnessWordToItsAlias(t *testing.T) {
	catalog := genericTenant()
	for in, want := range map[string]string{"sol": "frontier", "Luna": "flash", "terra": "terra", "smart": "smart"} {
		if got := RouteNameFor(catalog, in, tiers.Codex); got != want {
			t.Errorf("RouteNameFor(%q, codex) = %q, want %q", in, got, want)
		}
	}
	if got := RouteNameFor(catalog, "sol", tiers.ConfigNames); got != "sol" {
		t.Errorf("RouteNameFor(sol, config names) = %q, want it unchanged", got)
	}
}

// Claude Code resolves opus to its own id, and the launch maps that id onto the
// frontier alias, so a tenant holding frontier routes both.
func TestCheckRoutableAcceptsClaudeNamesForAHeldGenericTier(t *testing.T) {
	catalog := genericTenant()
	for _, name := range []string{"frontier", "opus", "claude-opus-5", "haiku", "claude-haiku-4-5-20251001"} {
		if err := CheckRoutable(name, catalog, true); err != nil {
			t.Errorf("CheckRoutable(%q) = %v, want nil", name, err)
		}
	}
	if err := CheckRoutable("sonnet", catalog, true); err == nil {
		t.Error("CheckRoutable(sonnet) = nil, want the unheld sonnet tier refused")
	}
}

// A Claude Code tier word names a row in Claude Code's picker, not a model the
// Switch routes. The launch resolves it to the alias of the tier the tenant
// holds before it builds the model list, so the launch runs, and its picker
// checks, the tier's own row instead of one row per spelling.
func TestTierWordResolvesToTheHeldAlias(t *testing.T) {
	catalog := genericTenant()
	for in, want := range map[string]string{
		"opus":     "frontier",
		"Opus":     "frontier",
		"opus[1m]": "frontier",
		// best runs the fable tier, which this tenant holds no premier for.
		"best": "best",
		// The tenant holds no sonnet (core) tier, so the word is left for
		// the launch's unheld-tier variables to resolve.
		"sonnet": "sonnet",
		// A catalog that names a config opus keeps serving it.
		"sample-model-a": "sample-model-a",
	} {
		if got := AliasFor(catalog, in, tiers.ClaudeCode); got != want {
			t.Errorf("AliasFor(%q, claude) = %q, want %q", in, got, want)
		}
	}
	// A held fable tier makes best the fable alias's name.
	fable := withClaudeTiers([]LaunchModel{{Name: "smart", Tiers: []tiers.Tier{tiers.Premier}}})
	if got := AliasFor(fable, "best", tiers.ClaudeCode); got != "premier" {
		t.Errorf("AliasFor(best) with the fable tier held = %q, want premier", got)
	}
	// A vocabulary whose words the Switch does not route is left to its own
	// route rule.
	if got := AliasFor(catalog, "sol", tiers.Codex); got != "sol" {
		t.Errorf("AliasFor(sol, codex) = %q, want it unchanged", got)
	}
	// A tenant whose generic alias is held and whose catalog also lists a
	// config literally named opus keeps the config.
	named := withClaudeTiers([]LaunchModel{
		{Name: "smart", Tiers: []tiers.Tier{tiers.Frontier}},
		{Name: "opus"},
	})
	if got := AliasFor(named, "opus", tiers.ClaudeCode); got != "opus" {
		t.Errorf("AliasFor(opus) with a config of that name = %q, want the config", got)
	}
}
