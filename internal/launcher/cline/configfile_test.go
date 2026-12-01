package cline

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/PrizmalAi/prizmal-cli/internal/fileutil"
)

// TestConfigFileJudgesALegacyEndpointByItsOwnFile pins the ownership rule for a
// tree an older build wrote: the endpoint lives in globalState.json alone, so
// the evidence that prizmal wrote it is a backup of globalState.json, not of a
// providers.json that tree never had.
func TestConfigFileJudgesALegacyEndpointByItsOwnFile(t *testing.T) {
	home := t.TempDir()
	// os.UserHomeDir reads HOME on Unix and USERPROFILE on Windows, and
	// fileutil.BackupDir is built from it, so the test keeps both inside its
	// own directory on every platform.
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dataDir := filepath.Join(home, ".cline", "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	state := `{"openAiCompatibleBaseUrl":"https://api.other.example"}`
	if err := os.WriteFile(filepath.Join(dataDir, "globalState.json"), []byte(state), 0o644); err != nil {
		t.Fatal(err)
	}

	// No backup of anything prizmal wrote: the endpoint is somebody else's.
	cf, err := (&Cline{}).ConfigFile()
	if err != nil {
		t.Fatalf("ConfigFile: %v", err)
	}
	if cf.Owned {
		t.Fatalf("a foreign legacy endpoint is prizmal's own: %+v", cf)
	}

	// A copy of globalState.json prizmal kept before writing is the evidence.
	backupDir := filepath.Join(fileutil.BackupDir(), "cline")
	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(backupDir, "globalState.json.1700000000"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cf, err = (&Cline{}).ConfigFile()
	if err != nil {
		t.Fatalf("ConfigFile: %v", err)
	}
	if !cf.Owned {
		t.Fatalf("a legacy endpoint with prizmal's backup is not owned: %+v", cf)
	}
}
