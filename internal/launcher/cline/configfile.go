package cline

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/PrizmalAi/prizmal-cli/internal/fileutil"
	launch "github.com/PrizmalAi/prizmal-cli/internal/launcher"
)

// ConfigFile reports what Cline's provider settings name, without writing them.
//
// Cline's `openai-compatible` provider is shared with every other
// OpenAI-compatible endpoint an operator configures, so an endpoint there is
// prizmal's to compare only when it is on a Switch host, on a loopback address a
// relay leaves behind, or when prizmal kept its own pre-launch copy of the file.
// An entry on somebody else's endpoint is the operator's own setting.
func (c *Cline) ConfigFile() (launch.ConfigFile, error) {
	dataDir, _, err := c.dataDir()
	if err != nil {
		return launch.ConfigFile{}, err
	}
	cf := launch.ConfigFile{Subject: dataDir}
	providersPath := clineProvidersPath(dataDir)
	if _, statErr := os.Stat(providersPath); statErr == nil {
		cf.Present = true
	}
	providers, err := readClineConfig(providersPath)
	if err != nil {
		if cf.Present {
			cf.Unreadable = true
		}
		return cf, nil
	}
	if provider, ok := activeClineProvider(providers); ok {
		if base, _ := clineProviderSettings(provider)["baseUrl"].(string); strings.TrimSpace(base) != "" {
			cf.Present = true
			cf.Endpoint = strings.TrimSpace(base)
			cf.Owned = ownedClineEntry(provider, cf.Endpoint, providersPath)
			return cf, nil
		}
	}
	// A tree an older build wrote keeps the endpoint in globalState.json alone.
	state, err := readClineConfig(clineLegacyGlobalStatePath(dataDir))
	if err != nil {
		cf.Unreadable = true
		return cf, nil
	}
	statePath := clineLegacyGlobalStatePath(dataDir)
	for _, key := range clineHostKeys() {
		if base, _ := state[key].(string); strings.TrimSpace(base) != "" {
			cf.Present = true
			cf.Endpoint = strings.TrimSpace(base)
			// The backup to look for is the copy of the file this endpoint
			// came from: a legacy tree has no providers.json at all.
			cf.Owned = ownedClineEndpoint(cf.Endpoint, statePath)
			return cf, nil
		}
	}
	return cf, nil
}

// clineHostKeys are the fields globalState.json keeps the endpoint under: one
// for the shared setting and one per mode.
func clineHostKeys() []string {
	keys := []string{"openAiCompatibleBaseUrl"}
	for _, mode := range clineModes {
		keys = append(keys, mode+"OpenAiCompatibleBaseUrl")
	}
	return keys
}

// ownedClineEntry is ownedClineEndpoint for the provider entry, which also
// carries the shape prizmal writes. A file prizmal created itself has no
// pre-launch copy to find, so the shape is what shows the entry is ours even
// after the Switch it named has moved.
func ownedClineEntry(provider map[string]any, endpoint, providersPath string) bool {
	if ownedClineEndpoint(endpoint, providersPath) {
		return true
	}
	if source, _ := provider["tokenSource"].(string); source != "manual" {
		return false
	}
	settings := clineProviderSettings(provider)
	for _, key := range []string{"provider", "model", "baseUrl"} {
		if _, ok := settings[key]; !ok {
			return false
		}
	}
	window, _ := settings["contextWindow"].(float64)
	return int(window) == clineContextWindow
}

// ownedClineEndpoint decides whether the endpoint is one prizmal wrote: on a
// Switch host, on a loopback relay address, or in a file prizmal backed up
// before it wrote its own copy.
func ownedClineEndpoint(endpoint, providersPath string) bool {
	if fileutil.IsSwitchEndpoint(endpoint) || isLoopbackEndpoint(endpoint) {
		return true
	}
	return fileutil.HasBackup("cline", filepath.Base(providersPath))
}

// isLoopbackEndpoint reports whether raw names this machine, which is what a
// relay that did not clean up leaves in the provider entry.
func isLoopbackEndpoint(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Hostname()) {
	case "localhost", "127.0.0.1", "::1", "0.0.0.0":
		return true
	}
	return false
}
