package pi

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	launch "github.com/PrizmalAi/prizmal-cli/internal/launcher"
)

// ConfigFile reports what the user's models.json names for the prizmal
// provider, without writing it. A launch after the change that stopped a launch
// writing the user's configuration removes that provider from the copy Pi
// reads, so an entry here is what an older launch or `--persist` left, and a
// bare pi reads it.
func (p *Pi) ConfigFile() (launch.ConfigFile, error) {
	dir := piUserAgentDir()
	if dir == "" {
		return launch.ConfigFile{}, nil
	}
	path := filepath.Join(dir, piModelsName)
	cf := launch.ConfigFile{Subject: path, Present: true}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return launch.ConfigFile{Subject: path}, nil
		}
		return cf, err
	}
	var doc struct {
		Providers map[string]struct {
			BaseURL string `json:"baseUrl"`
		} `json:"providers"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		cf.Unreadable = true
		return cf, nil
	}
	if provider, ok := doc.Providers[piProviderID]; ok {
		cf.Endpoint = strings.TrimSpace(provider.BaseURL)
		cf.Owned = cf.Endpoint != ""
	}
	return cf, nil
}
