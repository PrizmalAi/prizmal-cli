package pi

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/PrizmalAi/prizmal-cli/internal/envconfig"
	"github.com/PrizmalAi/prizmal-cli/internal/launcher"
)

// piDeviceExtensionSource is the Pi extension every launch loads. It registers
// the Switch as a provider for the life of the child, with the credential the
// launch mode calls for, and sets a turn's cost to the charge the Switch sent.
//
//go:embed pi_extension/prizmal-device.ts
var piDeviceExtensionSource []byte

// piProviderEnv names the variable carrying the provider a launch registers:
// one JSON object with the endpoint, the key reference, the headers and the
// model rows. It rides the child environment, so a launch writes no
// configuration file at all: the extension reads the provider from the process
// it runs in, and nothing the launch leaves on disk is a config a later pi
// could pick up.
const piProviderEnv = "PRIZMAL_PI_PROVIDER"

// piCredentialCommandEnv names the variable carrying the credential command
// the extension runs. The launch sets it to the quoted path of the running
// prizmal binary followed by "auth token", in device mode only.
const piCredentialCommandEnv = "PRIZMAL_PI_CREDENTIAL_COMMAND"

// piDeviceExtensionName is the file name the extension is written under inside
// the launch's private directory. Pi loads an extension from an explicit path
// whatever its name, so the name only has to be recognizable in a directory
// listing.
const piDeviceExtensionName = "prizmal-device.ts"

// piProviderMaxBytes bounds the provider one launch hands its child. A Windows
// process environment block is 32 KiB and the rest of the child environment
// shares it, so the catalog rows are cut to whatever fits rather than letting
// the launch fail on a long model list. A dozen rows with long model ids come
// to about 1.3 KB, so a real catalog sits far below the bound and the cut only
// reaches a list no Switch serves.
const piProviderMaxBytes = 16 * 1024

// piAgentDirName is the directory inside the launch directory that Pi runs
// with as its agent directory.
const piAgentDirName = "agent"

// A launch needs a Pi that loads an extension by path, registers a provider
// from it, and resolves that provider's configured apiKey per request rather
// than caching it. The oldest of those contracts to land is the per-request
// resolution, which piEnvKeyReferenceVersion is the floor for, and a launch
// updates a Pi below it before it goes on to write the extension.

// piLaunch is what one launch handed Pi: the extension's path, the provider it
// registers, and the agent directory Pi runs with, all inside a directory
// removed when the launch returns.
type piLaunch struct {
	dir            string
	extensionPath  string
	providerConfig string
	agentDir       string
	sessionDir     string
	device         bool
}

// piLaunchFor lays down everything one launch hands Pi, in a private directory
// removed when the launch returns.
//
// The extension ships inside the binary rather than as a Pi package so a
// launch needs no registry fetch and no npm install, and so the credential
// command it runs is exactly the binary the operator launched. A package would
// add a distribution step, a version to keep in step with the CLI, and a
// network fetch in the path of a launch that has none today.
//
// The extension's own source is the only file a launch writes that Pi reads.
// The provider goes to the child environment, and the agent directory is a
// directory of links and two copies, so no launch leaves a configuration file
// in a place a later pi could read it.
//
// The agent directory is the other half of writing nothing: Pi persists a
// /model switch, a setting and a trust decision into its agent directory, so
// the launch points it at a directory of its own that dies with the session. A
// bare pi afterwards reads the user's files, untouched.
//
// The one thing that must outlive the launch directory is the session file, so
// the launch points Pi's session directory at the user's own (see
// piLaunchSessionDir): Pi records the path it writes, and anything that resumes
// the session hands that path to a later launch.
func piLaunchFor(model string, models []launch.LaunchModel, extra ...string) (*piLaunch, error) {
	dir, err := os.MkdirTemp("", "prizmal-pi-")
	if err != nil {
		return nil, fmt.Errorf("create the pi launch directory: %w", err)
	}

	extensionPath := filepath.Join(dir, piDeviceExtensionName)
	if err := os.WriteFile(extensionPath, piDeviceExtensionSource, 0o600); err != nil {
		_ = os.RemoveAll(dir)
		return nil, fmt.Errorf("write the pi extension: %w", err)
	}

	userAgentDir := piUserAgentDir()
	device := envconfig.DeviceMode() && !envconfig.RelayMode()
	provider, err := piDeviceConfigJSON(model, models, device, piUserProviderModels(userAgentDir))
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, fmt.Errorf("build the pi provider config: %w", err)
	}

	sessionDir := piLaunchSessionDir(userAgentDir, extra)
	agentDir, err := writePiAgentDir(filepath.Join(dir, piAgentDirName), userAgentDir, model)
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, fmt.Errorf("write the pi agent directory: %w", err)
	}

	return &piLaunch{dir: dir, extensionPath: extensionPath, providerConfig: string(provider), agentDir: agentDir, sessionDir: sessionDir, device: device}, nil
}

// clean removes the launch directory. A failure here leaves a directory of a
// few kilobytes in the system temp directory, which is not worth failing a
// finished session over.
func (l *piLaunch) clean() {
	if l == nil || l.dir == "" {
		return
	}
	_ = os.RemoveAll(l.dir)
}

// piDeviceModel is one model entry in the provider config.
type piDeviceModel struct {
	ID            string `json:"id"`
	Name          string `json:"name,omitempty"`
	ContextWindow int    `json:"contextWindow"`
	MaxTokens     int    `json:"maxTokens"`
	Reasoning     bool   `json:"reasoning,omitempty"`
	Vision        bool   `json:"vision,omitempty"`
}

// piDeviceConfig is the provider config the launch hands its child in
// piProviderEnv.
type piDeviceConfig struct {
	ProviderID   string `json:"providerID"`
	ProviderName string `json:"providerName"`
	BaseURL      string `json:"baseURL"`
	// Headers go on every request. The config lives for one launch, so it
	// holds the running version itself rather than a variable reference.
	Headers map[string]string `json:"headers"`
	// APIKey is the value the extension registers as the provider's apiKey: a
	// "$NAME" reference the child's environment resolves. A device-mode launch
	// leaves it empty, because its apiKey is the credential command.
	APIKey string          `json:"apiKey,omitempty"`
	Models []piDeviceModel `json:"models"`
}

// piUserProviderModels reads the operator's own model entries under the
// prizmal provider in their models.json. Pi replaces a provider's model list
// with the extension's when the extension registers one, so the launch carries
// these rows into the provider config to keep them in Pi's picker.
//
// A missing file has no rows, and an unreadable one has none either: the launch
// leaves that file to the bare pi that reads it, and does not refuse to start
// over entries it was only copying.
func piUserProviderModels(userAgentDir string) []map[string]any {
	// Joining a name onto "" yields a relative path, and a launch with no home
	// directory would take a models.json from the working directory as the
	// operator's.
	if userAgentDir == "" {
		return nil
	}
	config, err := launch.ReadJSONFile(filepath.Join(userAgentDir, "models.json"))
	if err != nil || config == nil {
		return nil
	}
	providers, _ := config["providers"].(map[string]any)
	provider, ok := providers[piProviderID].(map[string]any)
	if !ok {
		return nil
	}
	entries, _ := provider["models"].([]any)
	var rows []map[string]any
	for _, entry := range entries {
		row, ok := entry.(map[string]any)
		if !ok || isManagedModel(row) {
			continue
		}
		if id, _ := row["id"].(string); id != "" {
			rows = append(rows, row)
		}
	}
	return rows
}

// piUserModelRow converts one of the operator's models.json entries into the
// provider config's row shape, keeping the fields it carries and falling back
// to the launch's own window and output budget for the rest, the same defaults
// createConfig writes for the rows prizmal manages.
func piUserModelRow(entry map[string]any) (piDeviceModel, bool) {
	id, _ := entry["id"].(string)
	if id == "" {
		return piDeviceModel{}, false
	}
	row := piDeviceModel{ID: id, ContextWindow: piFallbackContextWindow, MaxTokens: piFallbackMaxOutputTokens}
	if name, ok := entry["name"].(string); ok {
		row.Name = name
	}
	if window, ok := entry["contextWindow"].(float64); ok && window > 0 {
		row.ContextWindow = int(window)
	}
	if maxTokens, ok := entry["maxTokens"].(float64); ok && maxTokens > 0 {
		row.MaxTokens = int(maxTokens)
	}
	if reasoning, ok := entry["reasoning"].(bool); ok {
		row.Reasoning = reasoning
	}
	if inputs, ok := entry["input"].([]any); ok {
		for _, input := range inputs {
			if name, _ := input.(string); name == "image" {
				row.Vision = true
			}
		}
	}
	return row, true
}

// piDeviceConfigJSON builds the provider config for a launch.
//
// The rows lead with the operator's own models under the prizmal provider, in
// their file order, and then carry every model the launch resolved. That is the
// order a --persist writes them in, so a launch's picker lists the same rows in
// the same places as a persisted config's, and the launched model leads the
// catalog rows, which is where Pi reads a bare launch's model from.
//
// Each row carries the window and the output budget, resolved the same way
// createConfig resolves them for the models.json entry, so the two sizes agree.
//
// The result rides the child environment, so it is held to piProviderMaxBytes:
// catalog rows are dropped from the end to fit, and a row list that still does
// not fit is an error rather than a launch whose provider a Windows process
// environment block would cut in half.
func piDeviceConfigJSON(model string, models []launch.LaunchModel, device bool, userModels []map[string]any) ([]byte, error) {
	rows := make([]piDeviceModel, 0, len(models)+len(userModels))
	seen := make(map[string]bool, len(models)+len(userModels))
	for _, entry := range userModels {
		row, ok := piUserModelRow(entry)
		if !ok || seen[row.ID] {
			continue
		}
		seen[row.ID] = true
		rows = append(rows, row)
	}
	for _, m := range models {
		if m.Name == "" || seen[m.Name] {
			continue
		}
		seen[m.Name] = true
		rows = append(rows, piDeviceModel{
			ID:            m.Name,
			ContextWindow: piModelContextWindow(m),
			MaxTokens:     piFallbackMaxOutputTokens,
			Reasoning:     m.HasCapability("thinking"),
			Vision:        m.HasCapability("vision"),
		})
	}
	if len(models) == 0 && model != "" && !seen[model] {
		rows = append(rows, piDeviceModel{
			ID:            model,
			ContextWindow: piFallbackContextWindow,
			MaxTokens:     piFallbackMaxOutputTokens,
		})
		seen[model] = true
	}

	config := piDeviceConfig{
		ProviderID:   piProviderID,
		ProviderName: "Prizmal",
		BaseURL:      envconfig.OpenAIBaseURL(false),
		Headers:      map[string]string{envconfig.ClientVersionHeader: envconfig.ClientVersion()},
		Models:       rows,
	}
	if !device {
		// The switch-key launch's key rides the child environment, and the
		// provider names the variable rather than holding the key, exactly as
		// the models.json entry an older build wrote used to.
		config.APIKey = piAPIKeyReference
	}
	for {
		data, err := json.Marshal(config)
		if err != nil {
			// The struct holds only strings, ints and bools, so marshalling
			// cannot fail.
			return nil, fmt.Errorf("marshal the provider config: %w", err)
		}
		if len(data) <= piProviderMaxBytes {
			return data, nil
		}
		// A cut row is a row the picker will not offer, so cut from the end and
		// never the launch's own model: Pi selects that one, and a provider
		// without it fails the launch the size limit exists to save.
		cut := -1
		for i := len(config.Models) - 1; i >= 0; i-- {
			if model == "" || config.Models[i].ID != model {
				cut = i
				break
			}
		}
		if cut < 0 {
			return nil, fmt.Errorf("the provider config is %d bytes with one model, over the %d a child environment carries", len(data), piProviderMaxBytes)
		}
		config.Models = slices.Delete(config.Models, cut, cut+1)
	}
}
