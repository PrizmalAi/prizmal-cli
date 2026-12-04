package opencode

import (
	"os"
	"path/filepath"
)

// openCodeModelsPathEnv names the models.dev catalog file opencode reads
// instead of fetching one.
const openCodeModelsPathEnv = "OPENCODE_MODELS_PATH"

// openCodeModelsCatalogFile is the pinned catalog's file name, beside the
// search tool and the auth plugin in prizmal's own config directory.
const openCodeModelsCatalogFile = "models-dev.json"

// emptyOpenCodeCatalog is the pinned catalog: no providers. The launch's
// provider and models come from OPENCODE_CONFIG_CONTENT, so opencode loses
// nothing by reading this instead of models.dev.
const emptyOpenCodeCatalog = "{}\n"

// writeOpenCodeModelsCatalog writes the empty catalog under dir and returns
// its path. A launch pins it so OpenCode's TUI cannot fall back to a model
// outside the Switch for the first prompt: the TUI submits a startup --prompt
// as soon as its model list holds anything, and the launch's own provider
// registers a moment after the location boots.
func writeOpenCodeModelsCatalog(dir string) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return filepath.Join(dir, openCodeModelsCatalogFile), err
	}
	path := filepath.Join(dir, openCodeModelsCatalogFile)
	return path, os.WriteFile(path, []byte(emptyOpenCodeCatalog), 0o644)
}
