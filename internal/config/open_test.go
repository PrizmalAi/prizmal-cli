package config

import "testing"

// TestUpdateReplacesAFileAReaderHoldsOpen pins the Windows rule the hard way: a
// reader holds config.json open while Update renames over it. Load opens the
// file through openConfig, which on Windows must request FILE_SHARE_DELETE, or
// the writer fails with ERROR_SHARING_VIOLATION while a read is in flight. On
// Unix the rename is allowed either way, so this test is the Windows job's.
func TestUpdateReplacesAFileAReaderHoldsOpen(t *testing.T) {
	useTempHome(t)
	if _, err := Update(func(c *Config, _ bool) error {
		c.DefaultModel = "old"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	p, err := Path()
	if err != nil {
		t.Fatal(err)
	}
	held, err := openConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Close() }()
	// A read makes the handle live: an unread handle can be released before the
	// rename asks for it.
	if _, err := held.Read(make([]byte, 1)); err != nil {
		t.Fatal(err)
	}

	if _, err := Update(func(c *Config, _ bool) error {
		c.DefaultModel = "new"
		return nil
	}); err != nil {
		t.Fatalf("an update could not replace a file a reader holds open: %v", err)
	}
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DefaultModel != "new" {
		t.Fatalf("default_model = %q, want new", cfg.DefaultModel)
	}
}
