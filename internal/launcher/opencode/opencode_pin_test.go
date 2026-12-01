package opencode

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/mod/semver"
)

// The baselines pin is the version the floor and every live launch test run
// against. A 1.x pin would return the launcher to the line upstream stopped
// releasing, so the pin must stay on 2.x or newer.
func TestOpenCodePinnedBaselineReleaseIsTwoX(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "cmd", "prizmal", "testdata", "terminal", "opencode", "opencode-version"))
	if err != nil {
		t.Fatal(err)
	}
	pinned := strings.TrimSpace(string(data))
	if !semver.IsValid("v" + pinned) {
		t.Fatalf("pin %q is not a semver version", pinned)
	}
	if semver.Compare("v"+pinned, "v2.0.0") < 0 {
		t.Fatalf("the baselines pin OpenCode %s; the launcher requires 2.x, so the pin must be 2.x or newer", pinned)
	}
}

// The installer must serve the 2.x line: OpenCode's 1.x installer refuses 2.x
// releases, and 2.x's npm package is @opencode/cli.
func TestOpenCodeInstallerInstallsTheTwoXLine(t *testing.T) {
	name, args, err := OpenCodeInstallerCommand("linux")
	if err != nil {
		t.Fatalf("OpenCodeInstallerCommand(linux): %v", err)
	}
	if name != "bash" || !strings.Contains(strings.Join(args, " "), "https://opencode.ai/v2/install") {
		t.Errorf("linux installer = %s %v, want bash and the v2 install script", name, args)
	}
	name, args, err = OpenCodeInstallerCommand("windows")
	if err != nil {
		t.Fatalf("OpenCodeInstallerCommand(windows): %v", err)
	}
	if name != "npm" || !strings.Contains(strings.Join(args, " "), "@opencode/cli@latest") {
		t.Errorf("windows installer = %s %v, want npm install -g @opencode/cli@latest", name, args)
	}
}

// A pre-2.x install has to cross majors with the one command that does it;
// an install already on the 2.x line moves to the floor by version, because
// 1.x's plain upgrade would reinstall the same line.
func TestOpenCodeUpgradeCrossesMajorsOnlyOnce(t *testing.T) {
	if got := strings.Join(openCodeUpgradeArgs("1.19.6"), " "); got != "upgrade --major" {
		t.Errorf("upgrade args for a 1.x install = %q, want %q", got, "upgrade --major")
	}
	if got := strings.Join(openCodeUpgradeArgs("2.4.2"), " "); got != "upgrade "+openCodeMinVersion {
		t.Errorf("upgrade args for an old 2.x install = %q, want %q", got, "upgrade "+openCodeMinVersion)
	}
}
