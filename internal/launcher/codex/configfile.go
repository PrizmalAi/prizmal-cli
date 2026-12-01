package codex

import (
	"os"
	"strings"

	launch "github.com/PrizmalAi/prizmal-cli/internal/launcher"
)

// ConfigFile reports what the profile file an older prizmal wrote says, without
// writing it. The launch passes its provider settings as -c overrides, so this
// file is read only by `codex --profile prizmal`, which is what the older build
// ran and what the manual setup in the docs describes.
func (c *Codex) ConfigFile() (launch.ConfigFile, error) {
	path, err := codexProfileConfigPath()
	if err != nil {
		return launch.ConfigFile{}, err
	}
	cf := launch.ConfigFile{Subject: path, Present: true}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return launch.ConfigFile{Subject: path}, nil
		}
		return cf, err
	}
	config, err := codexParseConfig(string(data))
	if err != nil {
		cf.Unreadable = true
		return cf, nil
	}
	if base, ok := config.String("model_providers", codexProviderName, "base_url"); ok {
		cf.Endpoint = strings.TrimSpace(base)
		cf.Owned = cf.Endpoint != ""
	}
	return cf, nil
}
