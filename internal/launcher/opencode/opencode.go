package opencode

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/PrizmalAi/prizmal-cli/internal/envconfig"
	"github.com/PrizmalAi/prizmal-cli/internal/launcher"
	"github.com/PrizmalAi/prizmal-cli/internal/launcher/claude"
	"github.com/PrizmalAi/prizmal-cli/internal/launcher/selfpath"
)

const openCodeInstallScript = "curl -fsSL https://opencode.ai/v2/install | bash"

var openCodeGOOS = runtime.GOOS

// noticeOut is where launch notices go.
var noticeOut io.Writer = os.Stderr

// openCodeExecutablePath resolves the prizmal path the auth plugin runs. It is
// selfpath.Path, held in a variable so a test can drive what the launch
// records. selfpath records the path the operator typed, or the PATH symlink,
// rather than os.Executable's resolved target, so a package upgrade that
// replaces the target directory does not break a live session.
var openCodeExecutablePath = selfpath.Path

// OpenCode implements launch.Runner and Editor for OpenCode integration.
// Config is passed via OPENCODE_CONFIG_CONTENT env var at launch time
// instead of writing to opencode's config files.
type OpenCode struct {
	api           string // empty means chat completions
	configContent string // JSON config built by Edit, passed to Run via env var

	// resolvedMajor is the major this launch resolved, cached so Run,
	// envVars and the search/auth setup all act on the same value instead of
	// re-running `opencode --version`. The zero value is openCodeMajorUnknown,
	// which capabilitiesFor reads as the 1.x row, so a struct built directly
	// by a test (never through Run or Edit) keeps today's 1.x behavior.
	resolvedMajor openCodeMajor
}

// ensureMajorResolved resolves and caches the installed OpenCode's major the
// first time anything needs it. resolveOpenCodeMajor never returns
// openCodeMajorUnknown, so this runs at most once per OpenCode value.
func (o *OpenCode) ensureMajorResolved() openCodeMajor {
	if o.resolvedMajor == openCodeMajorUnknown {
		o.resolvedMajor = resolveOpenCodeMajor()
	}
	return o.resolvedMajor
}

func (o *OpenCode) String() string { return "OpenCode" }

// ShowsModelList reports that a launch hands OpenCode the whole catalog.
// OpenCode's /models lists only the models its provider entry declares, so a
// launch that declared its own model alone would leave nothing to switch to.
// The launch names its model in the config, and with --model on a run.
func (o *OpenCode) ShowsModelList() bool { return true }

// openCodePackages maps an API to the AI SDK package that speaks it. The
// Anthropic package is left out: it authenticates with x-api-key, and a device
// login here sets only the Authorization header.
var openCodePackages = map[string]string{
	launch.APIChat:      "@ai-sdk/openai-compatible",
	launch.APIResponses: "@ai-sdk/openai",
}

// SupportedAPIs lists the wire APIs OpenCode speaks to the Switch, chat first.
func (o *OpenCode) SupportedAPIs() []string { return []string{launch.APIChat, launch.APIResponses} }

// SetAPI chooses the wire API for the launch. An empty name keeps chat.
func (o *OpenCode) SetAPI(name string) error {
	if name != "" {
		if _, ok := openCodePackages[name]; !ok {
			return fmt.Errorf("OpenCode does not support API %q: it supports chat, responses", name)
		}
	}
	o.api = name
	return nil
}

// SupportsDeviceMode reports that OpenCode can run from an enrolled device: a
// device-mode launch loads a plugin whose chat.headers hook runs `prizmal auth
// token` before each request, so a device token that expires mid-session is
// replaced rather than sent again.
func (o *OpenCode) SupportsDeviceMode() bool { return true }

// RunsHeadless reports that OpenCode's `run` subcommand runs one message and
// exits. The subcommand is the first positional argument: a value of an option
// before it is not one.
func (o *OpenCode) RunsHeadless(args []string) bool {
	return launch.FirstPositional(args, opencodeValueFlags) == "run"
}

// opencodeValueFlags are OpenCode's options that take a value, so the
// subcommand scan does not read a value as the subcommand.
var opencodeValueFlags = map[string]bool{
	"-m": true, "--model": true,
	"-s": true, "--session": true,
	"-f": true, "--file": true,
	"--prompt": true, "--agent": true,
	"--format": true, "--title": true,
	"--server": true, "--log-level": true,
	"--variant": true,
}

// OpenCodeInstaller is OpenCode's install story. Its curl installer writes the
// binary to ~/.opencode/bin, which is not on PATH on a machine that ran it and
// never added it, so that directory is read before the CLI will believe
// OpenCode is missing. Windows installs through npm instead of the script,
// and so needs Node.js rather than curl and bash.
var OpenCodeInstaller = launch.Installer{
	Name:         "opencode",
	DisplayName:  "OpenCode",
	GOOS:         func() string { return openCodeGOOS },
	Locate:       findOpenCode,
	Dependencies: OpenCodeInstallerDependencies,
	Command:      OpenCodeInstallerCommand,
}

// findOpenCode returns the opencode binary path, checking PATH first then the
// curl installer location (~/.opencode/bin) which may not be on PATH yet. The
// goos parameter is the installer's OS seam, because the name on disk differs
// on Windows and the package var is what a test overrides.
//
// An absent binary is launch.ErrHarnessAbsent and nothing else: it means "install it",
// so the install pipeline goes on to the dependency probe instead of reporting
// the lookup that already found nothing. A home directory that cannot be read
// is absent rather than a failure, for the same reason as in Claude's locate:
// PATH came up empty first, so the installer is the answer, and the operator
// never set the variable the error would name.
func findOpenCode(goos string) (string, error) {
	if p, err := exec.LookPath("opencode"); err == nil {
		return p, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", launch.ErrHarnessAbsent
	}
	name := "opencode"
	if goos == "windows" {
		name = "opencode.exe"
	}
	fallback := filepath.Join(home, ".opencode", "bin", name)
	if _, err := os.Stat(fallback); err == nil {
		return fallback, nil
	}
	return "", launch.ErrHarnessAbsent
}

func (o *OpenCode) Installed() bool {
	return OpenCodeInstaller.Installed()
}

func (o *OpenCode) Run(model string, models []launch.LaunchModel, args []string) error {
	opencodePath, err := OpenCodeInstaller.EnsureInstalled()
	if err != nil {
		return err
	}

	major := o.ensureMajorResolved()
	if err := prepareAuthPlugin(major); err != nil {
		return err
	}
	if err := o.ensureValidConfigContent(model, models); err != nil {
		return fmt.Errorf("build OpenCode config: %w", err)
	}

	cmd := exec.Command(opencodePath, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Env = o.childEnv(model, models)
	// Select the Prizmal model on launch so opencode doesn't fall back to its
	// own default (e.g. Claude Sonnet). 2.x's TUI reads the config's model and
	// rejects --model outside the run subcommand, so opencodeModelArgs passes
	// the flag to a run only, in the position that major declares.
	if model != "" {
		cmd.Args = opencodeModelArgs(major, opencodePath, "prizmal/"+model, args)
	}
	return cmd.Run()
}

// opencodeModelArgs places the model flag where the running major accepts it.
// A launch that hands OpenCode its TUI arguments, or any subcommand other than
// run, takes no --model on any major: 2.x's TUI rejects the flag and exits
// with CliError/ShowHelp, and a launch that falls open to 1.x runs a binary
// the version check accepted but this launcher could not key, never a 1.x
// install, which the floor refuses. The inline config names the model the
// TUI runs.
//
// A run keeps the flag on both majors, where each declares it: 1.x before the
// subcommand, 2.x after it. The 1.x row is the fallback path alone, because
// the version check stops a 1.x install that reports its version.
func opencodeModelArgs(major openCodeMajor, path, model string, args []string) []string {
	i := opencodeSubcommandIndex(args)
	if i < 0 || args[i] != "run" {
		return append([]string{path}, args...)
	}
	if major != openCodeMajor2 {
		return append([]string{path, "--model", model}, args...)
	}
	out := append([]string{path}, args[:i+1]...)
	rest, variant := takeVariant(args[i+1:])
	if variant != "" {
		model += "#" + variant
	}
	out = append(out, "--model", model)
	return append(out, rest...)
}

// takeVariant removes --variant from a 2.x run's arguments and returns its
// value. 2.x's run has no --variant flag and refuses a second --model, and it
// reads the variant from the model reference instead, as provider/model#variant.
// Arguments after "--" are the prompt's, so the scan stops there.
func takeVariant(args []string) (rest []string, variant string) {
	rest = make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			return append(rest, args[i:]...), variant
		case arg == "--variant" && i+1 < len(args):
			variant = args[i+1]
			i++
		case strings.HasPrefix(arg, "--variant="):
			variant = strings.TrimPrefix(arg, "--variant=")
		default:
			rest = append(rest, arg)
		}
	}
	return rest, variant
}

// opencodeSubcommandIndex returns the index of the first positional argument,
// reading flag values the way the CLI does, or -1 when there is none.
func opencodeSubcommandIndex(args []string) int {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			return -1
		case strings.HasPrefix(arg, "-") && arg != "-":
			name := arg
			if eq := strings.IndexByte(arg, '='); eq >= 0 {
				name = arg[:eq]
			}
			if opencodeValueFlags[name] && !strings.Contains(arg, "=") {
				i++
			}
		default:
			return i
		}
	}
	return -1
}

// childEnv is the environment opencode runs in: the inherited environment
// without any OPENCODE_CONFIG_DIR, then the variables the launch adds.
// opencode reads one config directory from that variable, so a value the user
// set for their own tools is replaced for this launch.
//
// A launch that pins its catalog drops an inherited OPENCODE_MODELS_PATH too,
// so the catalog the launch wrote is the one opencode reads. A launch with no
// model resolves nothing to pin, and keeps the operator's own catalog.
func (o *OpenCode) childEnv(model string, models []launch.LaunchModel) []string {
	drop := []string{"OPENCODE_CONFIG_DIR"}
	if o.pinsCatalog(model, models) {
		drop = append(drop, openCodeModelsPathEnv)
	}
	return launch.ChildEnv(drop, o.envVars(model, models))
}

// pinsCatalog reports whether the launch exports a provider config, and so
// must pin an empty model catalog. A launch with no model resolves nothing,
// exports no config, and leaves opencode's own catalog in place: it is a plain
// OpenCode launch, and an empty catalog would leave it with no models at all.
func (o *OpenCode) pinsCatalog(model string, models []launch.LaunchModel) bool {
	return len(resolveOpenCodeRunModels(model, models)) > 0
}

// envVars returns the variables prizmal adds to the opencode child process, on
// top of the inherited environment. It deliberately sets none of opencode's
// OPENCODE_ENABLE_* search flags: those switch on a websearch tool that calls
// opencode's hosted search backends directly. Search goes through the Switch
// instead, via the generated tool wired up here.
//
// It leaves opencode's XDG directories alone: the model picker state, prompt
// history, sign-ins and sessions are opencode's own.
func (o *OpenCode) envVars(model string, models []launch.LaunchModel) []string {
	// Invariant environment comes first: what every launch carries, whatever
	// happens to the search directory. Anything added here is never skipped by
	// the degraded paths below, which return what they have so far.
	var env []string
	if content := o.resolveContent(model, models); content != "" {
		env = append(env, "OPENCODE_CONFIG_CONTENT="+content)
	}
	return append(env, o.searchDirEnv(model, models)...)
}

// searchDirEnv is the part of the environment that depends on the search
// directory: the config directory holding the search tool and the variables the
// tool reads. The auth plugin in the same directory is Run's, through
// prepareAuthPlugin. A search tool that cannot be set up is dropped with one
// notice naming the feature and the reason.
func (o *OpenCode) searchDirEnv(model string, models []launch.LaunchModel) []string {
	dir, err := openCodeSearchDir()
	if err != nil {
		noticeDegraded("web search", "cannot resolve the home directory: "+err.Error())
		return nil
	}
	// Each major loads a different shape: 1.x globs tools/ directory files,
	// and 2.x loads plugins from plugin/. The writer removes the other major's
	// file, so a launch never leaves an entry behind that its own loader
	// ignores while the launch looks configured.
	var entry string
	var writeErr error
	if o.resolvedMajor == openCodeMajor2 {
		entry = filepath.Join(dir, "plugin", openCodeSearchToolID+".ts")
		writeErr = writeOpenCodeSearchPlugin(dir)
		_ = os.Remove(filepath.Join(dir, "tool", openCodeSearchToolID+".ts"))
	} else {
		entry = filepath.Join(dir, "tool", openCodeSearchToolID+".ts")
		writeErr = writeOpenCodeSearchTool(dir)
		_ = os.Remove(filepath.Join(dir, "plugin", openCodeSearchToolID+".ts"))
	}
	if writeErr != nil {
		// Search is an extra, not a precondition for the session. The config
		// directory stays on the child environment even so: the auth plugin
		// prepareAuthPlugin wrote lives in the same directory, and in device
		// mode that plugin is the only credential the launch has.
		noticeDegraded("web search", "cannot write "+entry)
	}
	// OpenCode loads every file in plugin/, so a module an older prizmal
	// generated and this build no longer writes has to go or it shows as a
	// failed plugin. The sweep runs whether or not the search write succeeded.
	for _, err := range sweepStaleOpenCodePlugins(dir, openCodeLivePluginFiles(o.resolvedMajor)) {
		_, _ = fmt.Fprintf(noticeOut, "prizmal: cannot remove a stale OpenCode plugin: %v\n", err)
	}
	env := []string{
		// childEnv drops any inherited copy of this variable, so the
		// directory the launch writes the search tool to is the one opencode
		// reads.
		"OPENCODE_CONFIG_DIR=" + dir,
		openCodeSearchURLEnv + "=" + envconfig.OpenAIBaseURL(false),
		openCodeSearchModelEnv + "=" + model,
	}
	// Pin the model catalog the same way. 2.x's TUI picks a new session's
	// model from the inline config only while that model is in its model list,
	// and the prizmal provider registers a moment after the location boots. A
	// startup --prompt is submitted as soon as any model list exists, so with
	// opencode's own catalog in place the first prompt could run on one of
	// those models instead: a free model on a signed-out machine, or the
	// operator's own provider when its key is in the environment. An empty
	// catalog leaves the launch's own models as the only ones to pick, so the
	// prompt waits for the prizmal model. The launch's provider and models come
	// from the inline config, so the Switch's models are unaffected.
	if o.pinsCatalog(model, models) {
		if path, err := writeOpenCodeModelsCatalog(dir); err != nil {
			// Without the pinned catalog the launch still works; the first
			// prompt may run on another provider's model, which is why this is
			// degraded rather than fatal.
			_, _ = fmt.Fprintf(noticeOut, "prizmal: the first prompt may run on another provider's model: cannot write %s\n", path)
		} else {
			env = append(env, openCodeModelsPathEnv+"="+path)
		}
	}
	if !envconfig.DeviceMode() || envconfig.RelayMode() {
		return append(env, openCodeSearchKeyEnv+"="+envconfig.APIKey())
	}
	// The plugin runs `prizmal auth token`, a separate prizmal process that
	// resolves the Switch host from scratch, so the launch pins its own.
	exe, err := openCodeExecutablePath()
	if err != nil {
		return env
	}
	return claude.EnsureHelperBaseURL(append(env, openCodeAuthBinEnv+"="+exe), envconfig.BaseURL())
}

// noticeDegraded tells the operator a feature is off for this launch, in one
// line on stderr.
func noticeDegraded(feature, reason string) {
	_, _ = fmt.Fprintf(noticeOut, "prizmal: %s is off on this launch: %s\n", feature, reason)
}

// OpenCodeInstallerDependencies lists what OpenCode's installer needs to run.
// Windows installs the npm package and so needs Node.js; the other platforms
// pipe the install script through bash and need curl to fetch it.
func OpenCodeInstallerDependencies(goos string) []launch.Dependency {
	if goos == "windows" {
		return []launch.Dependency{launch.NpmDependency}
	}
	return []launch.Dependency{launch.CurlDependency, launch.BashDependency}
}

func OpenCodeInstallerCommand(goos string) (string, []string, error) {
	switch goos {
	case "windows":
		return "npm", []string{"install", "-g", "@opencode/cli@latest"}, nil
	case "darwin", "linux":
		return "bash", []string{"-c", "set -o pipefail; " + openCodeInstallScript}, nil
	default:
		return "", nil, fmt.Errorf("unsupported platform for opencode install: %s", goos)
	}
}

// resolveContent returns the inline config to send via OPENCODE_CONFIG_CONTENT.
// Returns content built by Edit if available, otherwise builds it from the
// requested model and the catalog. A build failure here is swallowed by
// design: this helper backs envVars, which has no error return and is used by
// tests that only inspect the resulting environment. Run is the launch path
// that must fail loudly on a bad config, and it calls
// ensureValidConfigContent first, which populates o.configContent so this
// method's own fallback path is never reached from a real launch.
func (o *OpenCode) resolveContent(model string, models []launch.LaunchModel) string {
	if o.configContent != "" {
		return o.configContent
	}
	resolvedModels := resolveOpenCodeRunModels(model, models)
	if len(resolvedModels) == 0 {
		return ""
	}
	content, err := buildInlineConfigFor(o.api, resolvedModels[0], resolvedModels, o.resolvedMajor)
	if err != nil {
		return ""
	}
	return content
}

// ensureValidConfigContent populates o.configContent and validates it as
// JSON before the launch exports it. OpenCode 2.x drops a malformed
// OPENCODE_CONFIG_CONTENT document with only a logged warning and runs with
// no Switch provider at all, so this check belongs to the launcher: it is the
// only place that can fail loudly instead of handing 2.x a document it will
// silently discard.
//
// A launch with no model to resolve (model == "" and the catalog resolves
// nothing) sets no content and is not a validation failure: it is today's
// existing no-model path, unchanged.
func (o *OpenCode) ensureValidConfigContent(model string, models []launch.LaunchModel) error {
	if o.configContent != "" {
		if !json.Valid([]byte(o.configContent)) {
			return fmt.Errorf("precomputed OpenCode config is not valid JSON")
		}
		return nil
	}
	resolvedModels := resolveOpenCodeRunModels(model, models)
	if len(resolvedModels) == 0 {
		return nil
	}
	content, err := launch.FitInlineConfig(resolvedModels, func(models []launch.LaunchModel) (string, error) {
		return buildInlineConfigFor(o.api, models[0], models, o.resolvedMajor)
	})
	if err != nil {
		return err
	}
	if !json.Valid([]byte(content)) {
		return fmt.Errorf("built OpenCode config is not valid JSON")
	}
	o.configContent = content
	return nil
}

func resolveOpenCodeRunModels(primary string, models []launch.LaunchModel) []launch.LaunchModel {
	if primary == "" {
		return nil
	}

	resolved := make([]launch.LaunchModel, 0, 1+len(models))
	appendModel := func(name string) {
		if name == "" || hasLaunchModel(resolved, name) {
			return
		}
		if model, ok := launch.FindCatalogModel(models, name); ok {
			resolved = append(resolved, model)
			return
		}
		resolved = append(resolved, launch.FallbackLaunchModel(name))
	}

	appendModel(primary)
	for _, model := range models {
		appendModel(model.Name)
	}
	return resolved
}

func hasLaunchModel(models []launch.LaunchModel, name string) bool {
	for _, model := range models {
		if launch.ModelNamesSame(model.Name, name) {
			return true
		}
	}
	return false
}

// Paths lists the files prizmal edited. It edits none: the launch passes its
// configuration in the environment.
func (o *OpenCode) Paths() []string { return nil }

func (o *OpenCode) Edit(models []launch.LaunchModel) error {
	modelList := launch.LaunchModelNames(models)
	if len(modelList) == 0 {
		return nil
	}

	major := o.ensureMajorResolved()
	content, err := launch.FitInlineConfig(models, func(models []launch.LaunchModel) (string, error) {
		return buildInlineConfigFor(o.api, models[0], models, major)
	})
	if err != nil {
		return err
	}
	o.configContent = content
	return nil
}

func (o *OpenCode) Models() []string {
	return nil
}

// buildInlineConfig produces the JSON string for OPENCODE_CONFIG_CONTENT,
// built for the 1.x shape. primary is the model to launch with, models is
// the full list of available models. Most existing callers (and tests) want
// the 1.x shape explicitly; buildInlineConfigFor takes the major for a
// caller that needs the 2.x shape instead.
func buildInlineConfig(primary launch.LaunchModel, models []launch.LaunchModel) (string, error) {
	return buildInlineConfigFor("", primary, models, openCodeMajor1)
}

// buildInlineConfigFor builds the config for one API ("" is chat
// completions) and one OpenCode major.
func buildInlineConfigFor(api string, primary launch.LaunchModel, models []launch.LaunchModel, major openCodeMajor) (string, error) {
	if api == "" {
		api = launch.APIChat
	}
	if primary.Name == "" || len(models) == 0 {
		return "", fmt.Errorf("buildInlineConfig: primary and models are required")
	}

	options := map[string]any{
		"baseURL": envconfig.OpenAIBaseURL(false),
		"headers": map[string]any{envconfig.ClientVersionHeader: envconfig.ClientVersion()},
	}
	// A device-mode launch carries no key: the auth plugin sets the header from
	// a fresh token for each request, and a static one would expire.
	if !envconfig.DeviceMode() || envconfig.RelayMode() {
		options["apiKey"] = envconfig.APIKey()
	}

	config := map[string]any{
		"$schema": "https://opencode.ai/config.json",
		"provider": map[string]any{
			"prizmal": map[string]any{
				"npm":     openCodePackages[api],
				"name":    "Prizmal",
				"options": options,
				"models":  buildModelEntries(models, major),
			},
		},
		"model": "prizmal/" + primary.Name,
		// Remove opencode's built-in websearch tool from the model's toolset.
		// It posts to opencode's hosted search backends, outside the Switch.
		// Both blocks are set because opencode folds `tools` into `permission`
		// and then lets an explicit `permission` entry win, so stating only one
		// leaves the outcome dependent on which of the two the user's own
		// config happens to carry.
		"tools":      map[string]any{"websearch": false},
		"permission": map[string]any{"websearch": "deny"},
	}
	data, err := json.Marshal(config)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// openCodeContextWindow is the window opencode budgets a session against. The
// Switch rules every model at one million tokens, as it does for the
// other harnesses. opencode reads the window from a model's limit.context and
// treats a model without one as having no window, so it never compacts ahead
// of the provider's refusal.
const openCodeContextWindow = 1_000_000

// openCodeMaxOutputTokens is limit.output, the output budget opencode keeps
// free in the window and caps a request's output at. It is opencode's own cap
// for an output budget.
const openCodeMaxOutputTokens = 32_000

// buildModelEntries builds one major's models map. A thinking model gets
// "reasoning" and one variant per reasoning effort on every major: 2.x's
// config migration turns each variant's reasoningEffort into a setting of its
// own variant, and a run picks one with --variant, which opencodeModelArgs
// moves onto the model reference for 2.x. A major whose capability row sets
// declaresToolCall (2.x today) also gets "tool_call", the field 2.x's
// migration reads for a model's tool-calling support. The Switch's catalogue
// carries no per-model signal for tool-calling today, so every model declares
// it; this is a known gap against a true per-model signal, not a default this
// launcher chose over one.
func buildModelEntries(modelList []launch.LaunchModel, major openCodeMajor) map[string]any {
	toolCall := capabilitiesFor(major).declaresToolCall
	models := make(map[string]any)
	for _, model := range modelList {
		// The declared input modalities come from the capability vocabulary in
		// capability.go, which owns what the Switch's modalities mean, what
		// opencode spells them as, and that an unknown model keeps the
		// permissive list so an attachment is not newly refused.
		entry := map[string]any{
			"name": model.Name,
			"limit": map[string]any{
				"context": openCodeContextWindow,
				"output":  openCodeMaxOutputTokens,
			},
			"modalities": map[string]any{
				"input":  launch.DeclaredInputs(model, Inputs),
				"output": []string{"text"},
			},
		}
		if toolCall {
			entry["tool_call"] = true
		}
		if model.HasCapability("thinking") {
			entry["reasoning"] = true
			// Every effort is offered and none is the default: the Switch
			// reports which models reason and decides what a route does with
			// an effort, so a launch without --variant keeps the route's own.
			entry["variants"] = map[string]any{
				"low":    map[string]any{"reasoningEffort": "low"},
				"medium": map[string]any{"reasoningEffort": "medium"},
				"high":   map[string]any{"reasoningEffort": "high"},
				"max":    map[string]any{"reasoningEffort": "max"},
			}
		}
		models[model.Name] = entry
	}
	return models
}

// ModelEntries is the models map of an OpenCode provider block. Kilo is a
// fork of OpenCode's 1.x architecture that reads the same provider schema,
// so its launch builds the entries here rather than keeping a second copy,
// always on the 1.x shape regardless of any OpenCode major installed
// alongside it.
func ModelEntries(modelList []launch.LaunchModel) map[string]any {
	return buildModelEntries(modelList, openCodeMajor1)
}
