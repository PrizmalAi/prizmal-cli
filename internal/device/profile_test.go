package device

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/PrizmalAi/prizmal-cli/internal/config"
)

// TestDirFollowsTheSelectedProfile pins the layout: the default profile keeps
// its key and token beside the config file, where an older CLI reads them, and
// a named profile keeps its own under profiles/<name>/. One directory per
// profile is what stops a token minted by one Switch from being handed to
// another.
func TestDirFollowsTheSelectedProfile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	SetProfile("")
	t.Cleanup(func() { SetProfile("") })

	base := filepath.Join(home, config.PrizmalDir)

	for _, name := range []string{"", config.DefaultProfileName} {
		SetProfile(name)
		dir, err := Dir()
		if err != nil {
			t.Fatal(err)
		}
		if dir != base {
			t.Fatalf("Dir(%q) = %q, want %q", name, dir, base)
		}
	}

	SetProfile("staging")
	dir, err := Dir()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(base, "profiles", "staging"); dir != want {
		t.Fatalf("Dir(staging) = %q, want %q", dir, want)
	}

	key, created, err := LoadOrCreateKey()
	if err != nil || !created {
		t.Fatalf("LoadOrCreateKey = %v, %v; want a new key", created, err)
	}
	if key == nil {
		t.Fatal("LoadOrCreateKey returned no key")
	}
	if _, err := os.Stat(filepath.Join(dir, KeyFileName)); err != nil {
		t.Fatalf("the staging key is not in its own directory: %v", err)
	}
	if _, err := os.Stat(filepath.Join(base, KeyFileName)); !os.IsNotExist(err) {
		t.Fatalf("a named profile wrote the default profile's key: %v", err)
	}

	SetProfile("")
	if _, err := LoadKey(); !errors.Is(err, ErrNoDeviceKey) {
		t.Fatalf("the default profile found the staging key: %v", err)
	}

	SetProfile("../evil")
	if _, err := Dir(); err == nil {
		t.Fatal("Dir accepted a name that leaves the config directory")
	}
}
