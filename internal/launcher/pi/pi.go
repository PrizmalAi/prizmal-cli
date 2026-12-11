package pi

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/PrizmalAi/prizmal-cli/internal/envconfig"
	"github.com/PrizmalAi/prizmal-cli/internal/fileutil"
	"github.com/PrizmalAi/prizmal-cli/internal/launcher"
	"github.com/PrizmalAi/prizmal-cli/internal/launcher/claude"
	"github.com/PrizmalAi/prizmal-cli/internal/launcher/selfpath"
	"golang.org/x/mod/semver"
)

// Pi implements launch.Runner and Editor for Pi (Pi Coding Agent) integration
type Pi struct{}

const (
	piNpmPackage       = "@earendil-works/pi-coding-agent"
	piLegacyNpmPackage = "@mariozechner/pi-coding-agent"
)

// piProviderID is the provider id a --persist writes into models.json, the id
// Restore removes from it, and the id every launch registers through the
// extension it loads and selects with --provider. pi only honors
// settings.json's defaultProvider when the provider entry passes its schema
// validation — an entry it rejects (an empty apiKey, for instance) is dropped
// and the launch falls back to pi's built-in provider — so the command must
// carry the selection explicitly rather than rely on the settings file.
const piProviderID = "prizmal"

// piAPIKeyReference is the apiKey Edit writes into the provider entry, and the
// one the launch's provider config names so the extension registers the same
// value. pi
// reads a "$NAME" value from its own environment, and Run puts the key there,
// so neither file names the key itself.
const piAPIKeyReference = "$" + envconfig.KeyEnvVar

// piClientVersionReference is the header value builds before this one wrote
// into models.json. Nothing writes it any more: a file on disk outlives the
// launch that set the variable, and a bare pi then fails to resolve it. The
// launch still recognizes the value to tell an operator which command removes
// the entry, and Restore deletes the provider that carries it.
const piClientVersionReference = "$" + envconfig.ClientVersionEnvVar

// piRestoredProviderID aliases piProviderID for Restore; keeping one name
// makes a rename of either a compile error rather than a silent split.
const piRestoredProviderID = piProviderID

// piFallbackContextWindow is the window a launch declares for every model,
// because GET /v1/models carries no context length (the Switch sends id,
// input_modalities, tier and description), so nothing can learn the real one.
// Every model the Switch serves has a 1M window today. Pi budgets the session
// and compacts from this number, so pi's own default of 128000 would compact a
// session at a fraction of what the Switch accepts. $HARNESS_CONTEXT_LENGTH
// overrides it for an operator who knows better. The same reasoning and number
// as codexFallbackContextWindow.
const piFallbackContextWindow = 1_000_000

// piFallbackMaxOutputTokens is the output budget a launch declares for every
// model: the whole window, the largest output any route can take. Pi sends it
// as the request's max output tokens, capped by the room left in the window,
// so pi's own default of 16384 would cut a long answer short. The Switch caps a
// request to the limit of the route that serves it, so a high value here asks
// for the most the route allows and never exceeds it.
const piFallbackMaxOutputTokens = piFallbackContextWindow

// piModelContextWindow is the window a launch declares for one model: a length
// the model itself carries, else the window every model the Switch serves has,
// with $HARNESS_CONTEXT_LENGTH winning over both. Both pi launch paths resolve
// it through here, so a device launch and a switch-key launch agree.
func piModelContextWindow(model launch.LaunchModel) int {
	if ctxLen := envconfig.ContextLength(); ctxLen > 0 {
		return ctxLen
	}
	return piFallbackContextWindow
}

// There is no pi default model. A launch resolves its model before it reaches
// Pi — from --model, from the saved default, or from the picker — so Pi never
// substitutes a name of its own.

// SupportedAPIs reports that the launch configures Pi for chat completions.
func (p *Pi) SupportedAPIs() []string { return []string{launch.APIChat} }

func (p *Pi) String() string { return "Pi" }

// ShowsModelList reports that a launch hands Pi the whole catalog. Pi's picker
// reads the models in its provider entry, so the extension the launch loads
// lists every model the Switch serves, exactly as a --persist writes them.
// Handing the launch only its own model would leave a session that runs a model
// its picker cannot show, and a user who switches away could not switch back.
func (p *Pi) ShowsModelList() bool { return true }

// RunsHeadless reports that Pi's print mode runs one prompt and exits.
func (p *Pi) RunsHeadless(args []string) bool {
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

// SupportsDeviceMode reports that Pi can run from an enrolled device: the
// launch loads an extension whose provider resolves its credential by running
// this binary's device-token helper, so a device token that expires mid-session
// is replaced rather than sent again. A launch updates a Pi too old to load
// that extension before it gets to this point, so what this reports is what a
// launch of the installed Pi does.
func (p *Pi) SupportsDeviceMode() bool { return true }

// Installed reports whether the pi binary can be found, so the registry can ask
// the runner rather than keeping a closure that re-asks it.
func (p *Pi) Installed() bool {
	_, err := exec.LookPath("pi")
	return err == nil
}

// EphemeralLaunch reports that a launch writes no configuration: the provider
// rides the child environment and Pi's write-backs land in an agent directory
// of the launch's own, so Edit is reached through --persist alone.
func (p *Pi) EphemeralLaunch() bool { return true }

// Run launches Pi against the Switch without writing the user's config. The
// launch hands Pi an extension that registers the provider for the session, the
// provider itself on the child environment, and an agent directory of the
// launch's own, all inside a temporary directory that goes when the child
// exits.
func (p *Pi) Run(model string, models []launch.LaunchModel, args []string) error {
	fmt.Fprintf(os.Stderr, "\n%sPreparing Pi...%s\n", launch.AnsiGray, launch.AnsiReset)
	if err := ensureNpmInstalled(); err != nil {
		return err
	}

	fmt.Fprintf(os.Stderr, "%sChecking Pi installation...%s\n", launch.AnsiGray, launch.AnsiReset)
	bin, err := PiInstaller.EnsureInstalled()
	if err != nil {
		return err
	}

	// The launch directory holds the extension, its config and the agent
	// directory Pi runs with, for the life of the child process. It goes when
	// it exits, and nothing it holds outlives the session.
	l, err := piLaunchFor(model, models, args...)
	if err != nil {
		return err
	}
	defer l.clean()

	warnPiStaleLaunchEntry(os.Stderr)

	fmt.Fprintf(os.Stderr, "\n%sLaunching Pi...%s\n\n", launch.AnsiGray, launch.AnsiReset)

	// A launch always arrives with a model: main resolves one from --model,
	// the saved default, or the picker before it dispatches. Pi injects no
	// name of its own, so an empty model here would select the provider's
	// own default rather than a model the operator chose.
	cmd := exec.Command(bin, piLaunchArgs(model, l, args)...)
	cmd.Env = p.childEnv(l)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// warnPiStaleLaunchEntry tells an operator whose models.json still holds an
// entry an older build wrote that a bare pi fails on it, and which command
// removes it. A launch does not clean it up: an edit prizmal made is permanent
// until --restore takes it back, and a launch that silently rewrote the file
// would be the same surprise in the other direction.
//
// A file prizmal cannot read has no entry to report; the launch leaves it as it
// is, and --restore reports the parse error that stops it too.
func warnPiStaleLaunchEntry(w io.Writer) {
	warnPiStaleLaunchEntryAt(w, piUserAgentDir())
}

// warnPiStaleLaunchEntryAt reports the stale entry a models.json under agentDir
// holds. A process with no agent directory has no file to read: joining a name
// onto "" yields a relative path, and a launch that read it would report an
// entry from the working directory as the operator's.
func warnPiStaleLaunchEntryAt(w io.Writer, agentDir string) {
	if agentDir == "" {
		return
	}
	modelsPath := filepath.Join(agentDir, "models.json")
	config, err := launch.ReadJSONFile(modelsPath)
	if err != nil || config == nil {
		return
	}
	providers, _ := config["providers"].(map[string]any)
	provider, ok := configProvider(providers, piProviderID)
	if !ok {
		return
	}
	headers, _ := provider["headers"].(map[string]any)
	stale := false
	for name, value := range headers {
		if strings.EqualFold(name, envconfig.ClientVersionHeader) && value == piClientVersionReference {
			stale = true
		}
	}
	if !stale {
		return
	}
	_, _ = fmt.Fprintf(w, "%sAn earlier prizmal launch left a prizmal provider in %s, and a bare pi fails on it: it needs %s, which only a launch sets.\n%sRun `prizmal --restore pi` to remove it.%s\n",
		launch.AnsiYellow, modelsPath, envconfig.ClientVersionEnvVar, launch.AnsiYellow, launch.AnsiReset)
}

// childEnv is the environment pi runs in: the inherited environment with the
// launch's own variables in place of any inherited copy.
//
// The credential command is dropped before the launch's own variables go in.
// A launch started from inside another launch would otherwise inherit that
// launch's device-token command, and the extension prefers a command over the
// provider config's switch-key reference, so a nested switch-key or relay
// launch would send the outer session's device token.
func (p *Pi) childEnv(l *piLaunch) []string {
	return launch.ChildEnv([]string{piCredentialCommandEnv}, p.envVars(l))
}

// envVars is the environment Pi is launched with, before the inherited
// variables are merged in.
//
// Every mode carries the provider config, one JSON object naming the endpoint,
// the model rows, and either the key's variable or the credential command.
// A switch-key launch carries the key under the name that config points at. A
// device-mode launch carries no key: the extension it loads runs `prizmal auth
// token` whenever Pi needs the credential, so the variables name the command
// that prints a fresh device token. Nothing here holds key material, and
// nothing the Switch would take as a fixed credential reaches the child.
//
// The command is a separate prizmal process, and it resolves the Switch host
// from scratch: --url, then $PRIZMAL_SWITCH_URL, then the config file, then
// production. A launch aimed at a non-default host by --url would otherwise
// let that process fall back to production and mint a token the launch's own
// Switch cannot use, so the launch's resolved URL is pinned for the child.
//
// Every mode points Pi at the launch's agent directory, so Pi's own write-backs
// land there and go with the launch. The client-version variable is exported
// too: nothing the launch writes refers to it any more, and an entry an older
// build left in the user's models.json may still, where a missing value would
// fail every request.
func (p *Pi) envVars(l *piLaunch) []string {
	version := envconfig.ClientVersionEnvVar + "=" + envconfig.ClientVersion()
	if l == nil || !l.device {
		env := []string{envconfig.KeyEnvVar + "=" + envconfig.APIKey(), version}
		if l != nil {
			env = append(env, piProviderEnv+"="+l.providerConfig, piAgentDirEnv+"="+l.agentDir)
			if l.sessionDir != "" {
				env = append(env, piSessionsDirEnv+"="+l.sessionDir)
			}
		}
		return env
	}
	env := []string{
		piCredentialCommandEnv + "=" + piCredentialCommand(),
		piProviderEnv + "=" + l.providerConfig,
		piAgentDirEnv + "=" + l.agentDir,
		version,
	}
	if l.sessionDir != "" {
		env = append(env, piSessionsDirEnv+"="+l.sessionDir)
	}
	return claude.EnsureHelperBaseURL(env, envconfig.BaseURL())
}

func ensureNpmInstalled() error {
	if _, err := exec.LookPath("npm"); err != nil {
		return fmt.Errorf("npm (Node.js) is required to launch pi\n\nInstall it first:\n  https://nodejs.org/\n\nThen re-run:\n  prizmal pi")
	}
	return nil
}

// piLaunchArgs assembles the pi command line: the extension the launch wrote,
// the prizmal provider selection, then the user's passthrough args.
//
// Every launch loads the extension by path, and the extension registers the
// provider from the environment variable written for it, so the provider exists
// for the
// life of the child and nothing depends on the user's models.json.
//
// When the user's args already select a provider — --provider (pi spells it
// long-form only; -p is --print), --provider=…, or a provider-qualified --model
// like openai/gpt-5-mini — nothing is injected, because pi resolves a
// provider-qualified model against the --provider flag rather than its own
// prefix, and a duplicate flag would override the user's choice. Only
// pi's own option section is scanned: after pi's `--` separator every
// token is a file or message text, not a flag.
//
// A --session or --fork path Pi recorded under an earlier launch's temporary
// directory is re-rooted at this launch's session directory, so a resume finds
// the transcript instead of starting an empty session.
func piLaunchArgs(model string, l *piLaunch, extra []string) []string {
	var args []string
	if l != nil {
		args = append(args, "--extension", l.extensionPath)
		extra = piLaunchArgsWithSessionPaths(extra, l.sessionDir)
	}
	if userSelectsProvider(extra) {
		return append(args, extra...)
	}
	args = append(args, "--provider", piProviderID, "--model", model)
	return append(args, extra...)
}

// piExecutablePath resolves the prizmal path a launch records. It is
// selfpath.Path, held in a variable so a test can drive what the command
// carries. selfpath records the path the operator typed, or the PATH symlink,
// rather than os.Executable's resolved target, so a package upgrade that
// replaces the target directory does not break a live session.
var piExecutablePath = selfpath.Path

// piCredentialCommand is the command the device extension runs for each
// credential: the quoted path of the running prizmal binary followed by its
// device-token helper. The path is quoted because pi runs the string through a
// shell, and an install path with a space would otherwise split into two words.
func piCredentialCommand() string {
	exe, err := piExecutablePath()
	if err != nil {
		return ""
	}
	return strconv.Quote(exe) + " auth token"
}

// userSelectsProvider reports whether the user's passthrough args already
// select a provider. Scanning stops at pi's `--` separator; pi accepts no
// short form for --provider.
func userSelectsProvider(args []string) bool {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return false
		}
		if arg == "--provider" || strings.HasPrefix(arg, "--provider=") {
			return true
		}
		if arg == "--model" && i+1 < len(args) && isProviderQualifiedModel(args[i+1]) {
			return true
		}
		if strings.HasPrefix(arg, "--model=") && isProviderQualifiedModel(strings.TrimPrefix(arg, "--model=")) {
			return true
		}
	}
	return false
}

// isProviderQualifiedModel reports whether a --model value names its
// provider explicitly (pi supports both "provider/id" and bare ids).
func isProviderQualifiedModel(value string) bool {
	_, id, ok := strings.Cut(value, "/")
	return ok && id != ""
}

// PiInstaller is pi's install story, and the one that is not just an install.
//
// pi is an npm package, so it is reached through Node.js and installed with
// npm — and three things happen around that install which no other harness
// has. Each is kept in pi's own adapter rather than averaged into the shared
// pipeline:
//
//   - Locate upgrades a pi that is installed but too old, migrating the legacy
//     @mariozechner package and reinstalling a release older than
//     piEnvKeyReferenceVersion. Both are launch-time upgrades of a harness
//     that is already present, so they run before any confirm.
//   - Locate also reinstalls a package npm reports as installed when its
//     binary is not on PATH, into the prefix npm reports, and without asking:
//     the operator asked for pi and prizmal found it installed but broken.
//   - Run captures npm's output and folds it into the returned error instead
//     of streaming it, which is what pi's install errors have always said.
//
// Dependencies is nil because Locate refuses to reach for npm before it has
// checked for it, and a probe behind that guard would answer after the confirm
// rather than before it. piNpmPackage and piEnvKeyReferenceVersion stay put:
// the version comparison decides a real credential bug, not an install.
var PiInstaller = launch.Installer{
	Name:        "pi",
	DisplayName: "Pi",
	Prompt:      "Install Pi with npm?",
	Locate:      locatePi,
	Relocate:    relocatePi,
	Command:     PiInstallerCommand,
	Run:         func(bin string, args []string) error { return runQuietCommand(bin, args...) },
}

// locatePi returns the pi binary, upgrading what it finds rather than assuming
// it can run. An install of the official package older than
// piEnvKeyReferenceVersion sends the literal "$NAME" credential reference as
// the key instead of reading it from the environment, and the legacy package is
// not the package this CLI writes its configuration for, so both are replaced
// on the spot rather than waiting for an operator to run npm.
//
// It also runs the one npm install a launch performs without asking: a package
// npm reports as installed whose binary is not on PATH is reinstalled into npm's
// own prefix, because the operator asked for pi and prizmal found it installed
// but unreachable.
//
// The goos parameter is unused: npm resolves the same package on every
// platform, and pi has no per-OS installer branch.
func locatePi(string) (string, error) {
	if _, err := exec.LookPath("pi"); err == nil {
		install, pkgErr := installedPiPackageInfo()
		if pkgErr != nil {
			fmt.Fprintf(os.Stderr, "%sCould not verify which Pi package is installed: %v%s\n", launch.AnsiYellow, pkgErr, launch.AnsiReset)
			fmt.Fprintf(os.Stderr, "Pi will still launch. To switch to the official package manually:\n  npm uninstall -g %s\n  npm install -g %s\n\n", piLegacyNpmPackage, piNpmPackage)
			return "pi", nil
		}

		if install.packageName == piLegacyNpmPackage {
			fmt.Fprintf(os.Stderr, "%sUpdating Pi...%s\n", launch.AnsiGray, launch.AnsiReset)
			if err := migrateLegacyPiPackage(install.npmPrefix); err != nil {
				return "", err
			}
			if err := requirePiOnPath(); err != nil {
				return "", err
			}
		} else if install.packageName == piNpmPackage && piPredatesEnvKeyReference(install.version) {
			fmt.Fprintf(os.Stderr, "%sUpdating Pi...%s\n", launch.AnsiGray, launch.AnsiReset)
			if err := installPiPackageWithPrefix(install.npmPrefix); err != nil {
				return "", err
			}
		}
		return "pi", nil
	}

	// Everything below runs npm, so npm is checked here rather than left to
	// the shared dependency probe, which would answer after the confirm and
	// leave the operator to read an exec failure instead of this.
	if missing := launch.MissingOnPath([]launch.Dependency{launch.NpmDependency}); len(missing) > 0 {
		return "", launch.MissingDependencyError("pi", missing)
	}

	install, pkgErr := installedPiPackageInfo()
	if pkgErr == nil && install.packageName == piLegacyNpmPackage {
		fmt.Fprintf(os.Stderr, "%sUpdating Pi...%s\n", launch.AnsiGray, launch.AnsiReset)
		if err := migrateLegacyPiPackage(install.npmPrefix); err != nil {
			return "", err
		}
		if err := requirePiOnPath(); err != nil {
			return "", err
		}
		return "pi", nil
	}
	if pkgErr == nil && install.packageName == piNpmPackage {
		fmt.Fprintf(os.Stderr, "%sInstalling Pi...%s\n", launch.AnsiGray, launch.AnsiReset)
		if err := installPiPackageWithPrefix(install.npmPrefix); err != nil {
			return "", err
		}
		if err := requirePiOnPath(); err != nil {
			return "", err
		}
		return "pi", nil
	}

	return "", launch.ErrHarnessAbsent
}

// relocatePi is pi's second locate, after an npm install has run. It looks and
// nothing more: locatePi reinstalls a package npm reports as installed when its
// binary is missing, so running it again here would repeat the install that
// just failed, in front of an operator already reading a failure.
func relocatePi(string) (string, error) {
	if _, err := exec.LookPath("pi"); err != nil {
		return "", launch.ErrHarnessAbsent
	}
	return "pi", nil
}

// PiInstallerCommand is the npm install of the official package. There is no
// prefix here: this is the install an operator agreed to, and npm's own global
// prefix is where it belongs.
func PiInstallerCommand(string) (string, []string, error) {
	return "npm", []string{"install", "-g", piNpmPackage + "@latest"}, nil
}

func requirePiOnPath() error {
	if _, err := exec.LookPath("pi"); err != nil {
		return fmt.Errorf("pi was installed but the binary was not found on PATH\n\nYou may need to restart your shell")
	}
	return nil
}

func installPiPackageWithPrefix(prefix string) error {
	if err := runQuietCommand("npm", npmArgs(prefix, "install", "-g", piNpmPackage+"@latest")...); err != nil {
		return fmt.Errorf("failed to install pi: %w", err)
	}
	return nil
}

func migrateLegacyPiPackage(prefix string) error {
	if err := installPiPackageForced(prefix); err != nil {
		return err
	}

	installed, err := npmPackageInstalledWithPrefix(piNpmPackage, prefix)
	if err != nil {
		return fmt.Errorf("failed to verify official pi package: %w", err)
	}
	if !installed {
		return fmt.Errorf("failed to verify official pi package")
	}

	if err := uninstallLegacyPiPackageWithPrefix(prefix); err != nil {
		return err
	}
	return installPiPackageWithPrefix(prefix)
}

func installPiPackageForced(prefix string) error {
	if err := runQuietCommand("npm", npmArgs(prefix, "install", "-g", piNpmPackage+"@latest", "--force")...); err != nil {
		return fmt.Errorf("failed to install pi: %w", err)
	}
	return nil
}

func uninstallLegacyPiPackageWithPrefix(prefix string) error {
	if err := runQuietCommand("npm", npmArgs(prefix, "uninstall", "-g", piLegacyNpmPackage)...); err != nil {
		return fmt.Errorf("failed to remove legacy pi package: %w", err)
	}
	return nil
}

func runQuietCommand(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	msg := strings.TrimSpace(string(out))
	if msg == "" {
		return err
	}
	return fmt.Errorf("%w: %s", err, msg)
}

type piPackageInstall struct {
	packageName string
	npmPrefix   string
	version     string
}

// piEnvKeyReferenceVersion is the first pi release that reads a "$NAME"
// apiKey from its environment. Earlier releases send piAPIKeyReference
// itself as the key.
const piEnvKeyReferenceVersion = "v0.77.0"

// piPredatesEnvKeyReference reports whether an installed pi is too old to
// resolve piAPIKeyReference. A version it cannot parse counts as new enough,
// so an odd install is launched as it is rather than reinstalled every time.
func piPredatesEnvKeyReference(version string) bool {
	v := "v" + strings.TrimPrefix(version, "v")
	return semver.IsValid(v) && semver.Compare(v, piEnvKeyReferenceVersion) < 0
}

func installedPiPackageInfo() (piPackageInstall, error) {
	if _, err := exec.LookPath("npm"); err != nil {
		return piPackageInstall{}, err
	}

	if bin, err := exec.LookPath("pi"); err == nil {
		install, err := piPackageInstallFromBinary(bin)
		if err == nil && install.packageName != "" {
			return install, nil
		}
	}

	installed, err := npmPackageInstalled(piLegacyNpmPackage)
	if err != nil {
		return piPackageInstall{}, err
	}
	if installed {
		return piPackageInstall{packageName: piLegacyNpmPackage}, nil
	}

	installed, err = npmPackageInstalled(piNpmPackage)
	if err != nil {
		return piPackageInstall{}, err
	}
	if installed {
		return piPackageInstall{packageName: piNpmPackage}, nil
	}

	return piPackageInstall{}, nil
}

func piPackageInstallFromBinary(bin string) (piPackageInstall, error) {
	realPath, err := filepath.EvalSymlinks(bin)
	if err != nil {
		realPath = bin
	}

	dir := filepath.Dir(realPath)
	for {
		packageJSON := filepath.Join(dir, "package.json")
		data, err := os.ReadFile(packageJSON)
		if err == nil {
			var payload struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			}
			if json.Unmarshal(data, &payload) == nil && (payload.Name == piLegacyNpmPackage || payload.Name == piNpmPackage) {
				return piPackageInstall{packageName: payload.Name, npmPrefix: npmPrefixForPackageRoot(dir), version: payload.Version}, nil
			}
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}

	return piPackageInstall{}, nil
}

func npmPrefixForPackageRoot(packageRoot string) string {
	return npmPrefixForPackageRootForGOOS(filepath.Clean(packageRoot), runtime.GOOS, string(filepath.Separator))
}

func npmPrefixForPackageRootForGOOS(packageRoot, goos, separator string) string {
	packageRoot = strings.TrimRight(packageRoot, separator)
	nodeModules := separator + "node_modules" + separator
	idx := strings.LastIndex(packageRoot, nodeModules)
	if idx == -1 {
		return ""
	}

	rootDir := packageRoot[:idx]
	if pathBaseForSeparator(rootDir, separator) == "lib" {
		// Unix npm global root is <prefix>/lib/node_modules.
		return pathDirForSeparator(rootDir, separator)
	}
	if goos == "windows" {
		// Windows npm global root is usually <prefix>\node_modules.
		return rootDir
	}
	return ""
}

func pathBaseForSeparator(path, separator string) string {
	path = strings.TrimRight(path, separator)
	idx := strings.LastIndex(path, separator)
	if idx == -1 {
		return path
	}
	return path[idx+len(separator):]
}

func pathDirForSeparator(path, separator string) string {
	path = strings.TrimRight(path, separator)
	idx := strings.LastIndex(path, separator)
	if idx == -1 {
		return ""
	}
	if idx == 0 {
		return separator
	}
	return path[:idx]
}

func npmPackageInstalled(pkg string) (bool, error) {
	return npmPackageInstalledWithPrefix(pkg, "")
}

func npmPackageInstalledWithPrefix(pkg, prefix string) (bool, error) {
	cmd := exec.Command("npm", npmArgs(prefix, "ls", "-g", pkg, "--depth=0", "--json")...)
	out, err := cmd.Output()

	var payload struct {
		Dependencies map[string]json.RawMessage `json:"dependencies"`
	}

	if parseErr := json.Unmarshal(out, &payload); parseErr == nil {
		_, ok := payload.Dependencies[pkg]
		if ok {
			return true, nil
		}
		return false, nil
	}

	if err == nil {
		return false, nil
	}

	if exitErr, ok := err.(*exec.ExitError); ok {
		msg := strings.TrimSpace(string(exitErr.Stderr))
		if msg == "" {
			msg = strings.TrimSpace(string(out))
		}
		if msg == "" {
			return false, err
		}
		return false, fmt.Errorf("%w: %s", err, msg)
	}

	return false, err
}

func npmArgs(prefix string, args ...string) []string {
	if prefix == "" {
		return args
	}
	return append([]string{"--prefix", prefix}, args...)
}

func (p *Pi) Paths() []string {
	agentDir := piUserAgentDir()
	if agentDir == "" {
		return nil
	}

	var paths []string
	modelsPath := filepath.Join(agentDir, piModelsName)
	if _, err := os.Stat(modelsPath); err == nil {
		paths = append(paths, modelsPath)
	}
	settingsPath := filepath.Join(agentDir, piSettingsName)
	if _, err := os.Stat(settingsPath); err == nil {
		paths = append(paths, settingsPath)
	}
	return paths
}

func (p *Pi) Edit(models []launch.LaunchModel) error {
	if len(models) == 0 {
		return nil
	}

	agentDir := piUserAgentDir()
	if agentDir == "" {
		return fmt.Errorf("find the Pi agent directory: HOME is not set and %s names none", piAgentDirEnv)
	}

	configPath := filepath.Join(agentDir, piModelsName)
	if err := os.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
		return err
	}

	config := make(map[string]any)
	if data, err := os.ReadFile(configPath); err == nil {
		if err := json.Unmarshal(data, &config); err != nil {
			return fmt.Errorf("read %s: %w; leaving it as it is", configPath, err)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("read %s: %w", configPath, err)
	}

	providers := make(map[string]any)
	if existing, ok := config["providers"]; ok {
		var isObject bool
		if providers, isObject = existing.(map[string]any); !isObject {
			return fmt.Errorf("read %s: providers is not an object; leaving it as it is", configPath)
		}
	}

	// settings.json is read before either file is written, so an unparsable
	// settings file refuses the whole Edit instead of leaving models.json half
	// rewritten.
	settingsPath := filepath.Join(agentDir, piSettingsName)
	settings := make(map[string]any)
	if data, err := os.ReadFile(settingsPath); err == nil {
		if err := json.Unmarshal(data, &settings); err != nil {
			return fmt.Errorf("read %s: %w; leaving it as it is", settingsPath, err)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("read %s: %w", settingsPath, err)
	}

	piProvider, ok := configProvider(providers, piProviderID)
	if _, present := providers[piProviderID]; present && !ok {
		return fmt.Errorf("read %s: provider %s is not an object; leaving it as it is", configPath, piProviderID)
	}
	if !ok {
		piProvider = map[string]any{
			"baseUrl": envconfig.OpenAIBaseURL(false),
			"api":     "openai-completions",
			"apiKey":  piAPIKeyReference,
		}
	} else {
		// Re-assert the current endpoint and key reference, so a provider an
		// older build wrote with the key itself loses it.
		piProvider["baseUrl"] = envconfig.OpenAIBaseURL(false)
		piProvider["api"] = "openai-completions"
		piProvider["apiKey"] = piAPIKeyReference
		if headers := withoutClientVersionHeader(piProvider["headers"]); headers != nil {
			piProvider["headers"] = headers
		} else {
			// A null headers value fails pi's schema, so the key goes rather
			// than staying as a null.
			delete(piProvider, "headers")
		}
	}

	existingModels := make([]any, 0)
	if existing, ok := piProvider["models"]; ok {
		var isList bool
		if existingModels, isList = existing.([]any); !isList {
			return fmt.Errorf("read %s: provider %s models is not a list; leaving it as it is", configPath, piProviderID)
		}
	}

	// Build set of selected models to track which need to be added
	selectedSet := make(map[string]bool, len(models))
	for _, m := range models {
		selectedSet[m.Name] = true
	}

	// Build new models list:
	// 1. Keep every entry prizmal does not own, in place and as it stands,
	//    including one shaped like nothing pi knows
	// 2. Keep launch-managed models (_launch marker) that are still selected
	// 3. Add new launch-managed models
	var newModels []any
	for _, m := range existingModels {
		modelObj, ok := m.(map[string]any)
		if !ok || !isManagedModel(modelObj) {
			newModels = append(newModels, m)
			continue
		}
		if id, ok := modelObj["id"].(string); ok && selectedSet[id] {
			newModels = append(newModels, m)
			selectedSet[id] = false
		}
	}

	// Add newly selected models that weren't already in the list
	for _, model := range models {
		if selectedSet[model.Name] {
			newModels = append(newModels, createConfig(model))
		}
	}

	piProvider["models"] = newModels
	providers[piProviderID] = piProvider
	config["providers"] = providers

	configData, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return err
	}
	if err := fileutil.WriteWithBackup(configPath, configData, "pi"); err != nil {
		return err
	}

	// Update settings.json with default provider and model
	settings["defaultProvider"] = piProviderID
	settings["defaultModel"] = models[0].Name

	settingsData, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	return fileutil.WriteWithBackup(settingsPath, settingsData, "pi")
}

// piRestoreSuccess is printed after a successful `prizmal --restore pi`.
const piRestoreSuccess = "Pi launch configuration removed."

// piScopePrefix is how Pi marks the provider's models in enabledModels, the
// list that decides what a session starts with when it is non-empty. Pi adds a
// prizmal row to it when a /model switch happens inside a scope, so a restore
// drops those rows along with the provider they name.
const piScopePrefix = piProviderID + "/"

// Restore removes everything Pi.Edit added: the prizmal provider entry in
// models.json (where builds before the key moved to the environment wrote
// the key itself) and the default provider and
// model it repointed in settings.json, which go back to what the user had
// before the first launch. Providers and settings prizmal does not manage
// are left exactly as they were.
//
// The writes here deliberately bypass fileutil.WriteWithBackup. That helper
// copies the file it is about to overwrite into ~/.prizmal/backup, which would
// deposit the key being removed one directory over.
func (p *Pi) Restore() (launch.RestoreOutcome, error) {
	agentDir := piUserAgentDir()
	if agentDir == "" {
		return launch.RestoreOutcome{}, fmt.Errorf("find the Pi agent directory: HOME is not set and %s names none", piAgentDirEnv)
	}

	models, err := piRestoreModels(filepath.Join(agentDir, piModelsName))
	if err != nil {
		return launch.RestoreOutcome{}, err
	}
	settings, err := piRestoreSettings(filepath.Join(agentDir, piSettingsName))
	if err != nil {
		return launch.RestoreOutcome{}, err
	}
	return models.Join(settings), nil
}

func (p *Pi) RestoreSuccessMessage() string { return piRestoreSuccess }

func piRestoreModels(configPath string) (launch.RestoreOutcome, error) {
	config, err := piReadJSONFile(configPath)
	if err != nil || config == nil {
		return launch.RestoreOutcome{}, err
	}

	providers, ok := config["providers"].(map[string]any)
	if !ok {
		return launch.RestoreOutcome{}, nil
	}
	if _, ok := providers[piRestoredProviderID]; !ok {
		return launch.RestoreOutcome{}, nil
	}
	delete(providers, piRestoredProviderID)
	config["providers"] = providers

	if err := piWriteJSONFile(configPath, config); err != nil {
		return launch.RestoreOutcome{}, err
	}
	return launch.RestoreOutcome{Removed: true}, nil
}

// piRestoreSettings puts defaultProvider and defaultModel back to what the
// user had before the first launch, read from the backup Edit's write took.
// With no such copy left, the two keys go, so nothing points at the provider
// entry piRestoreModels just deleted.
//
// It also drops every prizmal/* row from enabledModels. A non-empty
// enabledModels decides what a session starts with, ahead of defaultModel, so
// a row left there keeps a machine pointed at a provider the restore removed —
// including the row Pi adds itself when a /model switch happens inside a scope.
// An enabledModels left empty goes: an empty list has no meaning of its own,
// and Pi treats a missing one as no scope to honor.
func piRestoreSettings(settingsPath string) (launch.RestoreOutcome, error) {
	settings, err := piReadJSONFile(settingsPath)
	if err != nil || settings == nil {
		return launch.RestoreOutcome{}, err
	}

	outcome := launch.RestoreOutcome{}
	if piSettingsPointAtPrizmal(settings) {
		delete(settings, "defaultProvider")
		delete(settings, "defaultModel")
		previous := launch.PreLaunchCopy("pi", "settings.json", piSettingsPointAtPrizmal)
		outcome.Reinstated = launch.Reinstate(settings, previous, "defaultProvider", "defaultModel")
		outcome.Removed = true
	}
	if dropped := dropPrizmalScope(settings); dropped {
		outcome.Removed = true
	}
	if !outcome.Removed {
		return launch.RestoreOutcome{}, nil
	}

	if err := piWriteJSONFile(settingsPath, settings); err != nil {
		return launch.RestoreOutcome{}, err
	}
	return outcome, nil
}

func piSettingsPointAtPrizmal(settings map[string]any) bool {
	provider, _ := settings["defaultProvider"].(string)
	return provider == piRestoredProviderID
}

// dropPrizmalScope removes the provider's models from enabledModels and reports
// whether it changed anything.
func dropPrizmalScope(settings map[string]any) bool {
	var entries []any
	switch current := settings["enabledModels"].(type) {
	case []any:
		entries = current
	case []string:
		for _, entry := range current {
			entries = append(entries, entry)
		}
	default:
		return false
	}

	kept := make([]any, 0, len(entries))
	dropped := false
	for _, entry := range entries {
		if name, ok := entry.(string); ok && strings.HasPrefix(name, piScopePrefix) {
			dropped = true
			continue
		}
		kept = append(kept, entry)
	}
	if !dropped {
		return false
	}
	if len(kept) == 0 {
		delete(settings, "enabledModels")
		return true
	}
	settings["enabledModels"] = kept
	return true
}

// piReadJSONFile returns nil, nil when the file is absent — there is nothing
// to restore — and an error only when it exists but cannot be used.
func piReadJSONFile(path string) (map[string]any, error) {
	return launch.ReadJSONFile(path)
}

func piWriteJSONFile(path string, config map[string]any) error {
	return launch.WriteJSONFile0600(path, config)
}

func (p *Pi) Models() []string {
	agentDir := piUserAgentDir()
	if agentDir == "" {
		return nil
	}

	configPath := filepath.Join(agentDir, piModelsName)
	config, err := fileutil.ReadJSON(configPath)
	if err != nil {
		return nil
	}

	providers, _ := config["providers"].(map[string]any)
	piProvider, _ := configProvider(providers, piProviderID)
	models, _ := piProvider["models"].([]any)

	var result []string
	for _, m := range models {
		if modelObj, ok := m.(map[string]any); ok {
			if id, ok := modelObj["id"].(string); ok {
				result = append(result, id)
			}
		}
	}
	slices.Sort(result)
	return result
}

// isManagedModel reports whether a model config entry is managed by prizmal
func isManagedModel(cfg map[string]any) bool {
	if v, ok := cfg["_launch"].(bool); ok && v {
		return true
	}
	return false
}

// configProvider returns the provider map for the given id.
func configProvider(providers map[string]any, id string) (map[string]any, bool) {
	m, ok := providers[id].(map[string]any)
	return m, ok
}

// createConfig builds Pi model config with capability detection.
func createConfig(model launch.LaunchModel) map[string]any {
	cfg := map[string]any{
		"id":      model.Name,
		"_launch": true,
	}

	// The declared inputs come from the capability vocabulary in
	// capability.go, which owns what a modality means, what each harness
	// spells it as, and what an unknown model gets.
	cfg["input"] = launch.DeclaredInputs(model, Inputs)

	// Set reasoning based on thinking capability
	if model.HasCapability("thinking") {
		cfg["reasoning"] = true
	}

	// A launch states the window rather than leaving it to pi's default. Every
	// model the Switch serves has a 1M window, and GET /v1/models carries no
	// context length, so nothing here can learn the real one. Pi budgets and
	// compacts from the declared window, so pi's own 128000 default would
	// compact a session at a fraction of what the Switch accepts. A window the
	// model itself carries wins, and $HARNESS_CONTEXT_LENGTH, the operator's
	// own statement, wins over both.
	cfg["contextWindow"] = piModelContextWindow(model)
	cfg["maxTokens"] = piFallbackMaxOutputTokens

	return cfg
}

// withoutClientVersionHeader keeps the operator's other provider headers and
// drops any client-version entry.
//
// A persisted provider is read by a bare pi, which has no PRIZMAL_CLIENT_VERSION
// and no launch to set one, so a "$PRIZMAL_CLIENT_VERSION" value there fails
// every request: Pi 1.6.0 refuses to send a request whose referenced variable
// is unset. An entry an older build wrote therefore loses the header here, and
// the launch sends the version itself, from the provider config it hands the
// child per session.
func withoutClientVersionHeader(existing any) map[string]any {
	headers := map[string]any{}
	if current, ok := existing.(map[string]any); ok {
		for name, value := range current {
			if !strings.EqualFold(name, envconfig.ClientVersionHeader) {
				headers[name] = value
			}
		}
	}
	if len(headers) == 0 {
		return nil
	}
	return headers
}
