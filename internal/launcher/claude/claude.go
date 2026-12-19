package claude

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/PrizmalAi/prizmal-cli/internal/claudecode"
	"github.com/PrizmalAi/prizmal-cli/internal/envconfig"
	"github.com/PrizmalAi/prizmal-cli/internal/launcher"
	"github.com/PrizmalAi/prizmal-cli/internal/launcher/selfpath"
	"github.com/PrizmalAi/prizmal-cli/internal/tiers"
)

// Claude implements launch.Runner for Claude Code integration.
type Claude struct{}

// SupportedAPIs reports that Claude Code speaks the Anthropic Messages API.
func (c *Claude) SupportedAPIs() []string { return []string{launch.APIAnthropic} }

func (c *Claude) String() string { return "Claude Code" }

// ShowsModelList reports that a launch hands Claude Code the whole catalog
// rather than the one model it runs, because Claude Code displays the tenant's
// models as its own /model rows.
//
// Runners without this method are given only the model they launch. pi and
// cline read models[0] as the model to select and write into their config, so
// widening their list would silently change what a bare launch selects.
func (c *Claude) ShowsModelList() bool { return true }

// TierVocabulary labels the tier rows with Claude Code's words.
func (c *Claude) TierVocabulary() tiers.Vocabulary { return tiers.ClaudeCode }

// OwnsModelFlag reports that prizmal owns Claude Code's model decision. A
// --model the operator types after the integration name is consumed by the CLI
// as prizmal's own flag: the launch states the model itself, and forwarding the
// operator's value let Claude Code's flag outrank the settings prizmal wrote,
// which is how a launch lost its 1M window and warned that the model was
// unknown.
func (c *Claude) OwnsModelFlag() bool { return true }

// ResolvesTierWords reports that Claude Code resolves a tier word to its own
// id for the tier, inside the client, so the Switch receives the id rather
// than the word. The launch maps that id onto the tenant's alias for the tier.
func (c *Claude) ResolvesTierWords() bool { return true }

// TakesSubagentModel reports that Claude Code gives subagents the model
// --subagent-model names.
func (c *Claude) TakesSubagentModel() bool { return true }

// RunsHeadless reports that Claude Code's print mode runs one prompt and
// exits. It is the mode a script uses, so there is no session for a model menu
// to start.
func (c *Claude) RunsHeadless(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		if arg == "-p" || arg == "--print" {
			return true
		}
	}
	return false
}

// SupportsDeviceMode reports that Claude Code can run from an enrolled device:
// its apiKeyHelper re-runs a command to refresh the credential, so the
// launcher can hand it a helper instead of a fixed key. Every other harness
// takes the key once and cannot refresh a short-lived token.
func (c *Claude) SupportsDeviceMode() bool { return true }

// args builds the command line for a Claude Code launch.
//
// The launch states the model in two places that must agree. The inline
// settings JSON is the child's configuration; the --model flag outranks it and
// replaces the whole string. Both spell the model as its own picker row does,
// with [1m] when its tier has a 1M window, so whichever one Claude Code
// resolves the model from, the session runs as that row.
//
// The flag is appended here rather than taken from the caller's arguments.
// prizmal owns the model decision, so the harness receives it as a value
// prizmal produced, never as one the operator typed. A caller-supplied --model
// is consumed by the CLI before this point.
//
// A --settings the caller typed never reaches this function: launchArgs merges
// it into the launch's settings first, because Claude Code keeps only one.
func (c *Claude) args(model string, rows []launch.ModelRow, settingsValue string, extra []string) []string {
	var args []string
	if settingsValue != "" {
		args = append(args, "--settings", settingsValue)
	}
	if named := claudeLaunchModelName(model, rows); named != "" {
		args = append(args, "--model", named)
	}
	return append(args, extra...)
}

// ClaudeInstaller is Claude Code's install story. Its installer drops the
// binary in ~/.local/bin or ~/.claude/local rather than on PATH, so both
// directories are read before the CLI will believe Claude Code is missing, and
// its own script is fetched over curl and run with bash — or with PowerShell
// on Windows, where no curl or bash is assumed to exist.
var ClaudeInstaller = launch.Installer{
	Name:         "claude",
	DisplayName:  "Claude Code",
	Locate:       (&Claude{}).findPath,
	Dependencies: ClaudeInstallerDependencies,
	Command:      ClaudeInstallerCommand,
}

// findPath returns the claude binary, checking PATH first and then the two
// directories Claude Code's own installer writes to, which are not on PATH on
// a machine that ran the installer but never added them. The goos parameter is
// the installer's OS seam: the name differs on Windows, and reading runtime
// from here would put that branch out of reach of a test running anywhere
// else.
//
// An absent binary is launch.ErrHarnessAbsent and nothing else: it means "install
// it", not "this failed", so the install pipeline moves on to the dependency
// probe rather than reporting the lookup error. That includes a home
// directory that cannot be read: PATH has already come up empty, so there is
// no binary here either way and the install prompt is the useful answer.
// Surfacing "$HOME is not defined" instead would refuse a launch the operator
// can complete by installing, and name a variable they never set.
func (c *Claude) findPath(goos string) (string, error) {
	if p, err := exec.LookPath("claude"); err == nil {
		return p, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", launch.ErrHarnessAbsent
	}
	name := "claude"
	if goos == "windows" {
		name = "claude.exe"
	}
	for _, fallback := range []string{
		filepath.Join(home, ".local", "bin", name),
		filepath.Join(home, ".claude", "local", name),
	} {
		if _, err := os.Stat(fallback); err == nil {
			return fallback, nil
		}
	}
	return "", launch.ErrHarnessAbsent
}

// Installed reports whether the claude binary is on PATH or in one of the
// fallback directories findPath checks. The registry used to ask this question
// by building a second Claude for findPath, so the answer came from an adapter
// that had nothing else to do; a launch now asks the adapter it holds.
func (c *Claude) Installed() bool {
	return ClaudeInstaller.Installed()
}

func (c *Claude) Run(model string, models []launch.LaunchModel, args []string) error {
	claudePath, err := ClaudeInstaller.EnsureInstalled()
	if err != nil {
		return err
	}

	rows := launch.ModelRowsFor(models, tiers.ClaudeCode)
	settings, err := claudeSettingsJSON(model, rows)
	if err != nil {
		return err
	}
	// In device mode the credential is not a fixed switch key but a device
	// token Claude Code must refresh, so the launch adds the apiKeyHelper to
	// the settings JSON. The helper command is the same binary, and its TTL is
	// set in claudeChildEnv.
	if envconfig.DeviceMode() && !envconfig.RelayMode() {
		settings, err = deviceSettingsJSON(settings)
		if err != nil {
			return err
		}
	}

	launchArgs, cleanup, err := c.launchArgs(model, rows, settings, args)
	if err != nil {
		return err
	}
	// The cleanup runs after Claude Code exits, whatever its status: a zero
	// exit, a non-zero one, or a process that never started. A SIGHUP or
	// SIGTERM to prizmal goes on to Claude Code, and the cleanup runs once it
	// has exited. The one thing it cannot run after is a prizmal killed
	// outright, such as by SIGKILL, so such a launch leaves its merged
	// settings file in the cache folder.
	defer cleanup()

	cmd := exec.Command(claudePath, launchArgs...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	env := claudeChildEnv(model, rows)
	if envconfig.DeviceMode() && !envconfig.RelayMode() {
		env = EnsureHelperBaseURL(env, envconfig.BaseURL())
	}
	cmd.Env = env
	return launch.RunPassingOnTermination(cmd)
}

// EnsureHelperBaseURL makes sure the Switch URL this launch resolved is in the
// child environment, so the apiKeyHelper Claude Code spawns refreshes against
// the same host.
//
// The helper is a separate prizmal process and resolves the URL from scratch:
// --url, then $PRIZMAL_SWITCH_URL, then the config file, then the production
// default. A launch aimed at a non-default host by --url or by the environment
// would otherwise let the helper fall back to production and mint a token the
// launch's own Switch cannot use. Pinning the launch's resolved URL removes
// that fallback. A config-file URL needs no pin, because the helper reads the
// same file.
func EnsureHelperBaseURL(env []string, baseURL string) []string {
	if baseURL == "" {
		return env
	}
	for _, kv := range env {
		if name, _, _ := strings.Cut(kv, "="); name == envconfig.EnvVar {
			return env // the operator's own environment already names the host
		}
	}
	return append(env, envconfig.EnvVar+"="+baseURL)
}

// claudeExecutablePath resolves the prizmal path a launch records. It is
// selfpath.Path, held in a variable so a test can drive what the helper
// carries. selfpath records the path the operator typed, or the PATH symlink,
// rather than os.Executable's resolved target, so a package upgrade that
// replaces the target directory does not break a live session.
var claudeExecutablePath = selfpath.Path

// apiKeyHelperCommand is the settings value that tells Claude Code to fetch its
// credential from this binary: the quoted executable path followed by the
// helper subcommand. The path is quoted because Claude Code runs the string
// through a shell, and an install path with a space would otherwise split into
// two words.
func apiKeyHelperCommand() (string, error) {
	exe, err := claudeExecutablePath()
	if err != nil {
		return "", fmt.Errorf("find the prizmal executable: %w", err)
	}
	return strconv.Quote(exe) + " auth token", nil
}

// deviceSettingsJSON adds the apiKeyHelper to a launch's settings JSON. It is
// merged into the object claudeSettingsJSON built, so the model, the overrides
// and the picker rows stay exactly as they are and only the credential channel
// is added. The values decode as raw JSON rather than any, because re-encoding
// an any map sorts every object's keys, and the modelOverrides order is part
// of the contract with Claude Code (see orderedModelOverrides).
func deviceSettingsJSON(settings string) (string, error) {
	helper, err := apiKeyHelperCommand()
	if err != nil {
		return "", err
	}
	merged := map[string]json.RawMessage{}
	if settings != "" {
		if err := json.Unmarshal([]byte(settings), &merged); err != nil {
			return "", fmt.Errorf("add apiKeyHelper to Claude Code settings: %w", err)
		}
	}
	helperJSON, err := json.Marshal(helper)
	if err != nil {
		return "", fmt.Errorf("add apiKeyHelper to Claude Code settings: %w", err)
	}
	merged["apiKeyHelper"] = helperJSON
	data, err := json.Marshal(merged)
	if err != nil {
		return "", fmt.Errorf("add apiKeyHelper to Claude Code settings: %w", err)
	}
	return string(data), nil
}

// envVars is the environment Claude Code is launched with, before the
// inherited variables are merged in. It carries the endpoint, the credential
// and behavior switches only. The model arrives in the inline --settings JSON,
// so nothing here names a model.
//
// In device mode ANTHROPIC_AUTH_TOKEN is not set here at all, and is filtered
// out of the inherited environment by claudeChildEnv. Claude Code treats that
// variable as a fixed credential it never refreshes, and builds the Bearer
// header from it before consulting the helper, so leaving it set would pin the
// session to the launch-time token and stop the mid-session refresh the
// apiKeyHelper exists for.
func (c *Claude) envVars() []string {
	env := []string{
		// Claude Code appends /v1 to ANTHROPIC_BASE_URL itself, so the
		// endpoint goes in without it; envconfig owns that spelling for every
		// caller, and envconfig.UnversionedBaseURL explains what breaks if a
		// base configured with the suffix keeps it.
		"ANTHROPIC_BASE_URL=" + envconfig.UnversionedBaseURL(),
		// Claude Code adds each line of this variable to every model request.
		"ANTHROPIC_CUSTOM_HEADERS=" + customHeaders(os.Getenv("ANTHROPIC_CUSTOM_HEADERS")),
	}
	if !envconfig.DeviceMode() || envconfig.RelayMode() {
		// The switch key travels as ANTHROPIC_AUTH_TOKEN, Claude Code's
		// gateway credential (Authorization: Bearer), and nothing else.
		env = append(env, "ANTHROPIC_AUTH_TOKEN="+envconfig.APIKey())
	}
	env = append(env,
		// ANTHROPIC_API_KEY is Claude Code's Anthropic-console key: set
		// alongside the gateway token it draws a "Both ... set · auth may not
		// work as expected" warning, and on its own it asks for approval before
		// the first interactive turn. It is emptied, not left alone, so a key
		// exported in the operator's shell for Anthropic itself never reaches
		// the Switch as an x-api-key header. In device mode it stays empty: the
		// fresh device token goes out through the helper, not through this
		// variable.
		"ANTHROPIC_API_KEY=",
		// Claude Code treats any non-claude.ai auth source as taking
		// precedence over a stored claude.ai login, which is what a launch
		// uses: the Switch token. Connectors can never load under a launch,
		// but the stored login is still there, and Claude Code prints a
		// startup warning that tells the operator to unset the credential this
		// CLI set. The variable is read before that precedence check, so a
		// launch that sets it never reaches the branch recording the warning.
		//
		// It gates the auto-fetch only. A server named through --mcp-config,
		// the settings mcpServers block, .mcp.json or the SDK keeps the normal
		// MCP trust flow, so this is not an MCP switch.
		"ENABLE_CLAUDEAI_MCP_SERVERS=false",
		"CLAUDE_CODE_ATTRIBUTION_HEADER=0",
		"DISABLE_ERROR_REPORTING=1",
		"DISABLE_FEEDBACK_COMMAND=1",
		"CLAUDE_CODE_DISABLE_FEEDBACK_SURVEY=1",
		// Tool search withholds tool definitions from the system prompt and
		// fetches them on demand through tool_reference blocks, which the
		// Switch parses and forwards. Since v2.1.304 Claude Code turns it on
		// by default behind a custom ANTHROPIC_BASE_URL, and the setting still
		// matters for three reasons. Since v2.1.305, a 400 or 422 from the
		// gateway makes Claude Code retry without tool search, and the
		// conversation then runs without it until it is compacted or cleared;
		// "true" overrides that fallback, so one refused request does not
		// cost every later turn the full tool list. Before v2.1.304, tool
		// search is off behind a gateway unless this is set. And it pins the
		// behavior if Claude Code's default changes again.
		"ENABLE_TOOL_SEARCH=true",
	)
	if envconfig.DeviceMode() && !envconfig.RelayMode() {
		// The helper re-runs at 40% of the token's lifetime, with 60% still on
		// the token in hand: enough for the background refresh a laptop sleep
		// interrupts.
		env = append(env, "CLAUDE_CODE_API_KEY_HELPER_TTL_MS="+strconv.Itoa(launch.DeviceTokenRefreshMs(envconfig.DeviceTokenLifetime())))
	}
	return env
}

// claudeInheritedModelVars are the model-selecting variables the CLI never
// passes on to the child.
//
// A launch states its model in the inline settings JSON, which outranks every
// one of these. They are removed from the inherited environment anyway, so the
// child's model comes from exactly one place: a value exported in the
// operator's shell for Anthropic itself must not ride along and re-route a
// launch the operator did not aim at Anthropic.
//
// CLAUDE_CODE_MAX_CONTEXT_TOKENS and CLAUDE_CODE_AUTO_COMPACT_WINDOW are in the
// list too, and the CLI also sets both for real, from claudeWindowValue: the
// child sees the launch's window, or a lower one the operator exported, never
// an inherited value as it came. An inherited
// CLAUDE_CODE_MAX_CONTEXT_TOKENS would otherwise restate, or shrink, the window
// of a launch the operator did not aim it at.
//
// ANTHROPIC_DEFAULT_OPUS_MODEL and CLAUDE_CODE_SUBAGENT_MODEL are in this list
// and are also the two variables the CLI sets for real, from claudeChildEnv
// below. A stale shell export must not give the child a model the operator
// never picked. The child sees only the value the launch asked for.
//
// ANTHROPIC_AUTH_TOKEN is here too. In device mode it must not reach the child
// from any source: a value the operator exported in their shell would pin the
// session to a fixed credential and stop the apiKeyHelper from refreshing it.
var claudeInheritedModelVars = []string{
	"ANTHROPIC_DEFAULT_OPUS_MODEL",
	"ANTHROPIC_DEFAULT_SONNET_MODEL",
	"ANTHROPIC_DEFAULT_HAIKU_MODEL",
	"ANTHROPIC_DEFAULT_FABLE_MODEL",
	"ANTHROPIC_MODEL",
	"ANTHROPIC_SMALL_FAST_MODEL",
	"CLAUDE_CODE_SUBAGENT_MODEL",
	claudeMaxContextWindowEnv,
	claudeCompactWindowEnv,
	"ANTHROPIC_AUTH_TOKEN",
}

// claudeInheritedCredentialVars are the Claude Code OAuth credentials the CLI
// never passes on to the child.
//
// Claude Code picks its bearer token from the first source that is set:
// ANTHROPIC_AUTH_TOKEN, then CLAUDE_CODE_OAUTH_TOKEN, then a token read through
// CLAUDE_CODE_OAUTH_TOKEN_FILE_DESCRIPTOR or CCR_OAUTH_TOKEN_FILE, then the
// apiKeyHelper, then the claude.ai login. Each of
// the three below outranks the helper a device launch adds, and Claude Code
// warns at startup when one of them is set beside it. None of them can
// authenticate to the Switch, which every launch targets, so they are dropped
// from every launch, in device mode and with a switch key alike. A bare
// claude run outside prizmal keeps them.
var claudeInheritedCredentialVars = []string{
	"CLAUDE_CODE_OAUTH_TOKEN",
	"CLAUDE_CODE_OAUTH_TOKEN_FILE_DESCRIPTOR",
	"CCR_OAUTH_TOKEN_FILE",
}

// claudeChildEnv builds Claude Code's environment explicitly: the inherited
// environment with every model-selecting variable and inherited
// OAuth credential dropped, then the fixed
// launch variables, then the model capability overrides for model and rows.
//
// The filter is what makes the inline settings JSON authoritative. The result
// is keyed by name, so the CLI's own value always wins over an inherited one
// and a variable can never appear twice.
func claudeChildEnv(model string, rows []launch.ModelRow) []string {
	// The launch's own variables are collected first so ChildEnv can skip
	// every inherited name they define.
	fixed := (&Claude{}).envVars()
	// The window itself, and the threshold the session compacts at. The
	// first answers the 200k Claude Code assumes for a model name its
	// catalogue lacks, which a resumed session resolves from the bare name in
	// its transcript; the second turns its compaction check on
	// (claude_compact.go says why both are needed).
	fixed = append(fixed, claudeMaxContextWindowEnv+"="+claudeWindowValue(os.Getenv(claudeMaxContextWindowEnv)))
	fixed = append(fixed, claudeCompactWindowEnv+"="+claudeWindowValue(os.Getenv(claudeCompactWindowEnv)))
	// Claude Code builds the /model picker's Default row from the Opus tier,
	// and ANTHROPIC_DEFAULT_OPUS_MODEL is the first place it reads that tier
	// from. The settings JSON has no field for the row's text. Unset, the row
	// shows the Opus model from Claude Code's own catalog, whatever the launch
	// routes to. Setting it to the pinned model makes the row show that model.
	// It also makes the "opus" alias resolve to the pinned model, the one
	// target this launch routes to.
	if model != "" {
		fixed = append(fixed, "ANTHROPIC_DEFAULT_OPUS_MODEL="+claudeEnvModelName(model, rows))
		fixed = append(fixed, claudeUnheldTierDefaults(model, rows)...)
	}

	// The subagent model variable, set only when a dedicated
	// subagent model was picked. Subagents run the model it names; omitting it
	// leaves them on the session model, which is Claude Code's "inherit"
	// default. There is no settings-JSON equivalent, so this variable is the
	// only channel that gives subagents a different model than the parent.
	if sub := launch.SelectedSubagentModel(); sub != "" {
		fixed = append(fixed, "CLAUDE_CODE_SUBAGENT_MODEL="+claudeModelName(sub))
	}

	return launch.ChildEnv(slices.Concat(claudeInheritedModelVars, claudeInheritedCredentialVars), fixed)
}

// claudeUnheldTierDefaults points the tier words of a tier the tenant does not
// hold at the launch model.
//
// Claude Code resolves a tier word (the /model alias, a subagent's model, the
// small model behind its background calls) to its own id for the tier, and
// sends that id. A tenant with no config on the tier has no alias for it, and
// the Switch refuses the name. The launch model is a name the tenant routes,
// so the word resolves to it. A held tier needs nothing here: its ids are
// mapped by modelOverrides to the alias, or reach the Switch as a vendor id it
// maps to the alias.
//
// Opus is not listed: ANTHROPIC_DEFAULT_OPUS_MODEL is set for every launch, for
// the /model picker's Default row.
func claudeUnheldTierDefaults(model string, rows []launch.ModelRow) []string {
	held := claudeHeldTiers(rows)
	name := claudeEnvModelName(model, rows)
	var vars []string
	for _, tier := range claudecode.Tiers {
		if tier == claudecode.Opus || held[tier] != "" {
			continue
		}
		vars = append(vars, "ANTHROPIC_DEFAULT_"+strings.ToUpper(string(tier))+"_MODEL="+name)
	}
	return vars
}

// claudeEnvModelName is the name a tier variable carries for a launch: the
// name the launch model resolves to, as far as the tier chain is concerned.
//
// A tier word is the one name that differs. Claude Code resolves a tier word
// to its own id for the tier, so a tier variable pointing at the word itself
// would make the word resolve to itself and reach the Switch unchanged. A held
// tier's word points at that tier's alias instead, which is the name the
// launch maps the tier's ids onto and the Switch routes. Any other launch
// model names itself.
func claudeEnvModelName(model string, rows []launch.ModelRow) string {
	if tier, ok := claudecode.TierWord(model); ok {
		if alias := claudeHeldTiers(rows)[tier]; alias != "" {
			for _, row := range rows {
				if row.Model == alias {
					return claudeRowModelName(row)
				}
			}
		}
	}
	return claudeLaunchModelName(model, rows)
}

// claudeHeldTiers maps each tier that has an alias row, so a config on the
// tier, to the alias that routes it. A row for the alias is how the catalog
// says the tier is held.
//
// The generic alias (frontier for the opus family, and so on) wins over the
// legacy claude-tier-<family> alias when a tenant holds both, so a session
// routes by the name the Switch keeps after the transition.
func claudeHeldTiers(rows []launch.ModelRow) map[claudecode.Tier]string {
	held := make(map[claudecode.Tier]string, len(rows))
	for _, row := range rows {
		if row.Generic == "" {
			continue
		}
		if family, ok := claudecode.FamilyOf(row.Generic); ok && held[family] == "" {
			held[family] = row.Model
		}
	}
	for _, row := range rows {
		for _, tier := range claudecode.Tiers {
			if row.Model == claudecode.TierModel(tier) && held[tier] == "" {
				held[tier] = row.Model
			}
		}
	}
	return held
}

// claudeModelName returns the model name to hand Claude Code: the switch's own
// name with exactly one [1m] suffix, or none for a tier without a 1M window,
// whatever the switch sent. Every trailing suffix is stripped first, so the result does not
// depend on whether the id arrived bare, suffixed, or doubly suffixed.
//
// The suffix is a client-side budgeting instruction. Claude Code strips it
// before building the request, so the wire carries the bare name and the
// switch routes it as usual. Without it Claude Code assumes a 200k window and
// compacts a long session early.
//
// A name whose tier has no 1M window gets no suffix. Claude Code drops a
// /model row that asks for 1M on such a model, and budgets the tier's own
// window without the suffix. The Switch serves every tier with a 1M window
// today, so every tier name gets the suffix.
func claudeModelName(model string) string {
	if model == "" {
		return ""
	}
	// Strip every trailing suffix, not just one: the switch's own ids are
	// already bare, but a value that reached here through a config file or a
	// shell export may carry one, and suffixes must not accumulate.
	bare := claudecode.RoutableNameAll(model)
	if tier, ok := claudecode.InferTier(bare); ok && !claudecode.Profiles[tier].OneMillion {
		return bare
	}
	return bare + claudecode.OneMillionSuffix
}

// claudeRowModelName is claudeModelName for a picker row, whose tier may come
// from the Switch rather than from its name. A row's tier decides its window.
func claudeRowModelName(row launch.ModelRow) string {
	if row.Tier == "" {
		return claudeModelName(row.Model)
	}
	bare := launch.ModelNameWithoutSuffix(claudeModelName(row.Model))
	if claudecode.Profiles[row.Tier].OneMillion {
		return bare + claudecode.OneMillionSuffix
	}
	return bare
}

// claudeLaunchModelName spells the launched model the way its own picker row
// does, so the session model is one of the rows and runs with that row's
// window. A model with no row is spelled from its name.
//
// A tier word resolves the way claudeEnvModelName resolves it: Claude Code
// maps opus and its siblings onto ANTHROPIC_DEFAULT_OPUS_MODEL, so a launch
// model that is the word runs as that variable's value whatever the word
// itself is spelled. Spelling the launch as the tier's own row keeps the
// settings, the --model flag and the variable on one name, so the picker
// checks the tier's row and grows no second row for the word.
func claudeLaunchModelName(model string, rows []launch.ModelRow) string {
	bare := launch.ModelNameWithoutSuffix(claudeModelName(model))
	for _, row := range rows {
		if row.Model == bare {
			return claudeRowModelName(row)
		}
	}
	if tier, ok := claudecode.TierWord(launch.ModelNameWithoutSuffix(model)); ok {
		if alias := claudeHeldTiers(rows)[tier]; alias != "" {
			for _, row := range rows {
				if row.Model == alias {
					return claudeRowModelName(row)
				}
			}
		}
	}
	return claudeModelName(model)
}

// claudeSettingsJSON builds the inline --settings JSON for a launch: the model
// to run, the tier remaps, and the picker rows.
//
// It is one argument on the command line, so it is scoped to the launched
// process and persists nowhere. Nothing is written to ~/.claude. A caller's
// settings are merged into it by launchArgs, which moves the merged object to a
// private file in the user cache directory for the session, because the
// caller's file may hold a credential.
func claudeSettingsJSON(model string, rows []launch.ModelRow) (string, error) {
	if model == "" {
		return "", nil
	}

	settings := map[string]any{"model": claudeLaunchModelName(model, rows)}
	if overrides := claudeOrderedModelOverrides(claudeHeldTiers(rows)); len(overrides) > 0 {
		settings["modelOverrides"] = overrides
	}
	if len(rows) > 0 {
		settings["modelPicker"] = claudeModelPicker(rows)
	}

	data, err := json.Marshal(settings)
	if err != nil {
		return "", fmt.Errorf("build Claude Code settings: %w", err)
	}
	return string(data), nil
}

// claudeModelOverrides maps Claude Code's own model ids to the tenant's names
// for them.
//
// Claude Code resolves a tier word (sonnet, opus, haiku, fable) to a baked-in
// catalog id first, and a session or request can also name any catalog id
// directly, then applies this mapping to whatever id it resolved. So the keys
// are Claude Code's own ids and not the tier words. A tenant that has not
// provisioned a tier alias simply has no entry: the mapping never invents a
// name, and a launch that never names a tier is unaffected by it.
//
// The keys cover the whole first-party lineage the catalog knows, not just the
// current generation. A request that names an older model (a subagent pinned to
// an agent's claude-sonnet-4-6, a settings model field, a picker row) resolves
// to that older id and must still route to the tier the tenant chose. Without
// the entry it would reach the Switch as the older id, and the Switch would
// route it by whatever alias or fallback that id matches.
//
// Three ids are deliberately absent. The Bedrock variant strings
// claude-haiku-4-5-20251001-v1 and claude-fable-5-mythos-5 are not first-party
// ids in the catalog, and the mythos family (claude-mythos-5, claude-mythos-5-1)
// has no tier alias. An override key that is not a first-party id the running
// build knows is silently dropped, verified on the wire: a keyed entry for any
// of these passes through as the id itself. Adding them would be the silent
// no-op this mapping exists to avoid.
//
// Each key is the dated snapshot id where the catalog carries one
// (claude-haiku-4-5-20251001, claude-sonnet-4-5-20250929, claude-opus-4-20250514,
// claude-opus-4-1-20250805, claude-opus-4-5-20251101). The undated
// claude-haiku-4-5 is a catalog name, not a first-party id, and an override
// keyed on it is silently ignored. The valid keys are release-fragile by
// construction: any model that rolls a named snapshot acquires a dated
// first-party id, and yesterday's undated key stops matching while the tier
// word still works. The pinned-key test below documents the working set.
//
// Each value is the alias the tenant holds for the tier: the generic alias
// (frontier, core, flash, premier) from a Switch that reports generic tiers,
// and the legacy claude-tier-<family> alias otherwise. It is spelled by
// claudeModelName, like the pinned model and the
// picker rows. A request that resolves through a tier short name takes this
// value as its model, so a value without the [1m] suffix would budget a 200k
// window and compact a long session early.
//
// A tier whose rows behave as a model outside its own lineage has no entries.
// Claude Code reads the overrides before a row's behavesAs: it resolves a
// model whose name equals an override value to that value's key, with or
// without the [1m] suffix. A haiku-tier session or /model row would then run
// as Haiku 4.5. Claude Code refuses auto mode to Haiku 4.5, which came out
// before Claude Opus 4.6, and drops a Haiku 4.5 row that asks for 1M. Without the entries, a
// request that resolves to a haiku id reaches the Switch as that id, and the
// Switch routes any claude-haiku- id to the tenant's haiku-tier config.
//
// The newest ids (claude-opus-5-5, claude-sonnet-5-5) are ones only recent
// Claude Code releases know. An older release drops those keys, and it never
// resolves a tier to them either.
func claudeModelOverrides(held map[claudecode.Tier]string) map[string]string {
	overrides := make(map[string]string)
	for tier, ids := range claudecode.FamilyIDs {
		if held[tier] == "" || !profileInLineage(tier) {
			continue
		}
		for _, id := range ids {
			overrides[id] = claudeModelName(held[tier])
		}
	}
	return overrides
}

// profileInLineage reports whether a tier's rows behave as a model of the
// tier's own lineage.
func profileInLineage(tier claudecode.Tier) bool {
	return slices.Contains(claudecode.FamilyIDs[tier], claudecode.Profiles[tier].BehavesAs)
}

// modelOverride is one modelOverrides entry.
type modelOverride struct{ key, value string }

// orderedModelOverrides is the modelOverrides object with its key order kept.
//
// The order is part of the contract. Claude Code identifies a model whose
// name equals an override value as the first key, in the object's order, that
// maps to that value and that the running build knows. Every key of one tier
// maps to the same alias, so the first key decides which model's profile a
// session on the alias runs. encoding/json sorts map keys, which puts the
// oldest id first: the haiku alias would run as the retired Claude 3.5 Haiku.
type orderedModelOverrides []modelOverride

func (o orderedModelOverrides) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, entry := range o {
		if i > 0 {
			b.WriteByte(',')
		}
		key, err := json.Marshal(entry.key)
		if err != nil {
			return nil, err
		}
		value, err := json.Marshal(entry.value)
		if err != nil {
			return nil, err
		}
		b.Write(key)
		b.WriteByte(':')
		b.Write(value)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// claudeOrderedModelOverrides is claudeModelOverrides in the order Claude
// Code reads it: tier by tier, and within a tier the id its rows behave as
// first, then the rest of the lineage. A build that does not know the first
// id skips it and takes the next.
func claudeOrderedModelOverrides(held map[claudecode.Tier]string) orderedModelOverrides {
	overrides := claudeModelOverrides(held)
	ordered := make(orderedModelOverrides, 0, len(overrides))
	for _, tier := range claudecode.Tiers {
		if held[tier] == "" || !profileInLineage(tier) {
			continue
		}
		profile := claudecode.Profiles[tier].BehavesAs
		ids := append([]string{profile}, slices.DeleteFunc(slices.Clone(claudecode.FamilyIDs[tier]), func(id string) bool {
			return id == profile
		})...)
		for _, id := range ids {
			ordered = append(ordered, modelOverride{key: id, value: overrides[id]})
		}
	}
	return ordered
}

// claudeModelPicker is the settings block that defines Claude Code's /model
// rows.
//
// replaceBuiltInOptions hides the built-in model list and the gateway-discovered
// rows, so the rows defined here are the only rows and a discovered duplicate
// cannot appear beside them.
//
// Each row's model is the id that routes. Its behavesAs picks the client-side
// profile Claude Code runs the model with, and its description is the row's
// text. Routing is decided by the model id the row sends to the switch, never
// by either field.
func claudeModelPicker(rows []launch.ModelRow) map[string]any {
	options := make([]any, 0, len(rows))
	for _, row := range rows {
		option := map[string]any{
			"label": row.Label,
			"model": claudeRowModelName(row),
		}
		if row.BehavesAs != "" {
			option["behavesAs"] = row.BehavesAs
		}
		if row.Description != "" {
			option["description"] = row.Description
		}
		options = append(options, option)
	}
	return map[string]any{
		"replaceBuiltInOptions": true,
		"options":               options,
	}
}

// ClaudeInstallerDependencies lists what Claude Code's installer needs to
// run. Windows gets PowerShell alone: the install.ps1 script is fetched and
// run by PowerShell, and requiring curl or bash there would refuse an install
// on a machine whose installer would have worked.
func ClaudeInstallerDependencies(goos string) []launch.Dependency {
	if goos == "windows" {
		return []launch.Dependency{{Probe: "powershell", Label: "PowerShell", URL: "https://learn.microsoft.com/powershell/"}}
	}
	return []launch.Dependency{launch.CurlDependency, launch.BashDependency}
}

func ClaudeInstallerCommand(goos string) (string, []string, error) {
	switch goos {
	case "windows":
		return "powershell", []string{
			"-NoProfile",
			"-ExecutionPolicy",
			"Bypass",
			"-Command",
			"irm https://claude.ai/install.ps1 | iex",
		}, nil
	case "darwin", "linux":
		return "bash", []string{
			"-c",
			"curl -fsSL https://claude.ai/install.sh | bash",
		}, nil
	default:
		return "", nil, fmt.Errorf("unsupported platform for claude install: %s", goos)
	}
}

// modelEnvVars is gone. The inline settings JSON's modelOverrides maps the
// tier ids to the tenant's names, and its top-level model pins the launch.
// claudeChildEnv sets two model variables: ANTHROPIC_DEFAULT_OPUS_MODEL, so
// the /model picker's Default row shows the pinned model, and
// CLAUDE_CODE_SUBAGENT_MODEL, when a subagent model was picked.

// customHeaders is the value of ANTHROPIC_CUSTOM_HEADERS for a launch: the
// operator's own lines, then the client-version line. Header names are
// case-insensitive, so an inherited client-version line is dropped and the CLI's
// is the only one sent.
func customHeaders(inherited string) string {
	var lines []string
	for _, line := range strings.Split(inherited, "\n") {
		name, _, _ := strings.Cut(line, ":")
		if strings.TrimSpace(line) == "" || strings.EqualFold(strings.TrimSpace(name), envconfig.ClientVersionHeader) {
			continue
		}
		lines = append(lines, strings.TrimRight(line, "\r"))
	}
	return strings.Join(append(lines, envconfig.ClientVersionHeader+": "+envconfig.ClientVersion()), "\n")
}
