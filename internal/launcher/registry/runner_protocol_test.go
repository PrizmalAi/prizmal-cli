package registry

import (
	"reflect"
	"testing"

	launch "github.com/PrizmalAi/prizmal-cli/internal/launcher"
)

// runnerPosture is what each harness declares about itself: whether
// `prizmal --restore <harness>` can take its configuration back, whether it
// writes a config file of its own, and whether it carries a key on the child
// environment instead of on disk.
//
// The table exists so a capability cannot be invented on one adapter and read
// by nobody. Codex carried SkipRestoreInstallCheck for a year on exactly that
// footing; here a runner that claims restore has to satisfy launch.Restorer, and a
// runner whose posture changes has to change this table with it.
type runnerPosture struct {
	restorable bool
	editor     bool
	// ephemeralLaunch records that a launch writes no configuration, so Edit
	// belongs to --persist alone. It is the state the design principle asks
	// every harness to reach, written down per harness so the ones that have
	// not got there are visible.
	ephemeralLaunch bool
	// keyOnEnvironment records where the Switch key travels. It is the reason
	// restore is unevenly supported, so it is written down next to the
	// restorable flag it explains rather than left to each adapter's prose.
	keyOnEnvironment bool
}

var runnerPostures = map[string]runnerPosture{
	// claude: fully ephemeral — ANTHROPIC_BASE_URL and ANTHROPIC_AUTH_TOKEN
	// ride the child environment and nothing is written, so there is nothing
	// to undo. It is also the one runner that shows its own model list and
	// owns its --model, because Claude Code treats a flag model as its own
	// picker choice.
	"claude": {restorable: false, editor: false, keyOnEnvironment: true},
	// codex: the key travels as OPENAI_API_KEY on the child environment and
	// the generated profile names it via env_key, so restore only has to take
	// out the profile and the model catalog it wrote. It is not an launch.Editor:
	// config.toml is written by ensureCodexConfig inside Run, which is why
	// `--persist codex` reports no standalone configuration.
	"codex": {restorable: true, editor: false, keyOnEnvironment: true},
	// cline: providers.json carries the provider entry and, on a legacy
	// install, the live key. cline's openai-compatible provider reads
	// OPENAI_API_KEY when the settings hold no apiKey, so the key can stay on
	// the environment — but the entry itself is on disk and needs the undo.
	"cline": {restorable: true, editor: true, keyOnEnvironment: true},
	// kilo: KILO_CONFIG_CONTENT carries the config at launch and holds only the
	// relay's placeholder. The launch writes no Kilo file, so there is nothing
	// to restore and no standalone Edit.
	"kilo": {restorable: false, editor: false, keyOnEnvironment: true},
	// opencode: OPENCODE_CONFIG_CONTENT carries the config at launch. Edit
	// writes nothing, and the launch only generates the search tool under
	// ~/.cache/prizmal/, which --restore does not reach, so this harness has no
	// launch.Restorer.
	// That gap is tracked separately; it is a product question, not a gap
	// this table papers over.
	"opencode": {restorable: false, editor: true, keyOnEnvironment: true},
	// pi: a launch writes nothing. The extension the launch loads registers the
	// provider from the environment, the key rides the child environment, and the
	// agent directory Pi runs with is the launch's own, so a /model switch dies
	// with it. Edit stays for --persist, which writes models.json and the
	// default, and restore removes what an older build wrote: the provider
	// entry (which carried the live key on a legacy install) and the prizmal
	// rows in enabledModels.
	"pi": {restorable: true, editor: true, ephemeralLaunch: true, keyOnEnvironment: true},
}

// TestRunnerProtocolCompleteness walks the registry and fails on any runner
// that disagrees with its declared posture. Adding a harness to the registry
// without saying anything about restore is the failure this catches: the entry
// has no row, and a row nobody reviewed is a capability nothing checks.
func TestRunnerProtocolCompleteness(t *testing.T) {
	specs := ListAllIntegrationSpecs()
	if len(specs) == 0 {
		t.Fatal("registry returned no integrations")
	}
	for _, spec := range specs {
		want, ok := runnerPostures[spec.Name]
		if !ok {
			t.Errorf("integration %q has no entry in runnerPostures: say whether it is restorable", spec.Name)
			continue
		}

		if _, ok := spec.Runner.(launch.Restorer); ok != want.restorable {
			t.Errorf("integration %q implements launch.Restorer = %v, want %v", spec.Name, ok, want.restorable)
		}
		if _, ok := spec.Runner.(launch.Editor); ok != want.editor {
			t.Errorf("integration %q implements launch.Editor = %v, want %v", spec.Name, ok, want.editor)
		}
		editor, ok := spec.Runner.(launch.EphemeralEditor)
		if ok != want.ephemeralLaunch {
			t.Errorf("integration %q implements launch.EphemeralEditor = %v, want %v", spec.Name, ok, want.ephemeralLaunch)
		}
		// A runner that implements the interface answers for itself, so the
		// table's row and the method must agree: an EphemeralLaunch that
		// returned false would leave the launch writing configuration a row
		// here calls ephemeral.
		if ok {
			if got := editor.EphemeralLaunch(); !got {
				t.Errorf("integration %q reports EphemeralLaunch() = %v, want true", spec.Name, got)
			}
		}
		// Every runner answers for its own installation; without this the
		// registry cannot tell a missing binary from a present one and skips
		// the install prompt for everyone.
		if _, ok := spec.Runner.(launch.Installed); !ok {
			t.Errorf("integration %q does not implement launch.Installed", spec.Name)
		}
		// A runner that restores must also be able to report what it did:
		// RestoreOutcome alone cannot distinguish "nothing was configured"
		// from "your previous settings are back".
		if _, ok := spec.Runner.(launch.RestoreMesager); ok != want.restorable {
			t.Errorf("integration %q implements launch.RestoreMesager = %v, want %v", spec.Name, ok, want.restorable)
		}
	}
	for name := range runnerPostures {
		if _, err := LookupIntegrationSpec(name); err != nil {
			t.Errorf("runnerPostures entry %q has no matching registry integration", name)
		}
	}
}

// TestNoHypotheticalSeams fails when a runner exports a method that no part of
// the protocol declares. An exported method on a launch.Runner is an offer, and an
// offer with one provider and no reader is the shape Codex.SkipRestoreInstallCheck
// had for a year: it looked like an extension point and nothing could observe
// it. A new capability must arrive with its interface and a reader in the same
// commit, which is what this test asks for.
func TestNoHypotheticalSeams(t *testing.T) {
	protocol := make(map[string]bool)
	for _, iface := range []reflect.Type{
		reflect.TypeOf((*launch.Runner)(nil)).Elem(),
		reflect.TypeOf((*launch.SupportChecker)(nil)).Elem(),
		reflect.TypeOf((*launch.ModelListShower)(nil)).Elem(),
		reflect.TypeOf((*launch.OwningModelFlag)(nil)).Elem(),
		reflect.TypeOf((*launch.Editor)(nil)).Elem(),
		// EphemeralEditor is part of the protocol: the launch reads it to know
		// whether Edit belongs to --persist alone, so a harness that writes no
		// config on launch keeps the explicit persistent form.
		reflect.TypeOf((*launch.EphemeralEditor)(nil)).Elem(),
		reflect.TypeOf((*launch.Restorer)(nil)).Elem(),
		reflect.TypeOf((*launch.RestoreMesager)(nil)).Elem(),
		reflect.TypeOf((*launch.Installed)(nil)).Elem(),
		// launch.DeviceModeRunner is part of the protocol: cmd/prizmal's device login
		// asks a runner whether it can refresh its own credential, so its
		// method has two readers and a declared interface.
		reflect.TypeOf((*launch.DeviceModeRunner)(nil)).Elem(),
		// SubagentModelRunner is part of the protocol too: the CLI refuses
		// --subagent-model for a runner that does not take it.
		reflect.TypeOf((*launch.SubagentModelRunner)(nil)).Elem(),
		// TierWordRunner is part of the protocol: the launch check reads it to
		// know whether a tier word is a name the harness sends as it is or one
		// the harness resolves first.
		reflect.TypeOf((*launch.TierWordRunner)(nil)).Elem(),
		// HeadlessRunner is part of the protocol: the launch reads it to know
		// whether the harness runs one prompt and exits, so a model menu would
		// block a command meant to finish on its own.
		reflect.TypeOf((*launch.HeadlessRunner)(nil)).Elem(),
		// TierVocabularyRunner is part of the protocol: the launch reads it to
		// label the tier rows in the harness's own words and to map a typed
		// word back to the tier's alias.
		reflect.TypeOf((*launch.TierVocabularyRunner)(nil)).Elem(),
		// APIRunner and APIModeRunner are part of the protocol: the CLI reads
		// them to refuse a --api the harness does not speak, and to hand the
		// choice to a harness that speaks several.
		reflect.TypeOf((*launch.APIModeRunner)(nil)).Elem(),
		reflect.TypeOf((*launch.APIRunner)(nil)).Elem(),
		// ConfigFileRunner is part of the protocol: doctor reads it to report
		// which harness configuration names the endpoint, and a runner that
		// does not implement it has no such file to drift.
		reflect.TypeOf((*launch.ConfigFileRunner)(nil)).Elem(),
	} {
		for i := range iface.NumMethod() {
			protocol[iface.Method(i).Name] = true
		}
	}

	for _, spec := range ListAllIntegrationSpecs() {
		runner := reflect.ValueOf(spec.Runner)
		typ := runner.Type()
		for i := range typ.NumMethod() {
			name := typ.Method(i).Name
			if protocol[name] {
				continue
			}
			t.Errorf("%s.%s is an exported method outside the runner protocol: "+
				"declare it on an interface with a reader, or make it unexported",
				typ, name)
		}
	}
}
