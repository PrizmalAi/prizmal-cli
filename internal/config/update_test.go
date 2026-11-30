package config

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// Update is the config file's only writer. These tests pin what it promises:
// a missing file is created, a failed change writes nothing, a write leaves no
// temporary file behind, an option this build does not model survives, and two
// writers that change different members keep both changes.

func TestUpdateCreatesTheFileAndRunsTheChange(t *testing.T) {
	d := useTempHome(t)
	createdReports := 0
	cfg, err := Update(func(c *Config, created bool) error {
		if created {
			createdReports++
		}
		c.BaseURL = "https://switch.example.com"
		c.DefaultModel = "smart"
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if createdReports != 1 {
		t.Fatalf("change saw created = %v, want true", createdReports != 1)
	}
	if cfg.BaseURL != "https://switch.example.com" || cfg.DefaultModel != "smart" {
		t.Fatalf("returned config = %+v, want the change's values", cfg)
	}
	if cfg.Version != PrizmalConfigVersion {
		t.Fatalf("version = %d, want %d", cfg.Version, PrizmalConfigVersion)
	}

	onDisk, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if onDisk.BaseURL != "https://switch.example.com" || onDisk.DefaultModel != "smart" {
		t.Fatalf("file = %+v, want the change's values", onDisk)
	}

	if runtime.GOOS != "windows" {
		dir := filepath.Join(d, PrizmalDir)
		if fi, err := os.Stat(dir); err != nil {
			t.Fatalf("config dir missing: %v", err)
		} else if fi.Mode().Perm() != 0o700 {
			t.Fatalf("dir mode = %o, want 700", fi.Mode().Perm())
		}
		fi, err := os.Stat(filepath.Join(dir, PrizmalFileName))
		if err != nil {
			t.Fatalf("config file missing: %v", err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Fatalf("file mode = %o, want 600", fi.Mode().Perm())
		}
	}
}

func TestUpdateReportsAnExistingFile(t *testing.T) {
	useTempHome(t)
	if _, err := Update(func(c *Config, created bool) error { return nil }); err != nil {
		t.Fatal(err)
	}
	_, err := Update(func(c *Config, created bool) error {
		if created {
			t.Error("Update reported a created file on the second call")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestUpdateWritesNothingWhenTheChangeFails(t *testing.T) {
	useTempHome(t)
	p, err := Path()
	if err != nil {
		t.Fatal(err)
	}
	before := `{"version":1,"base_url":"https://switch.example.com","default_model":"old"}`
	writeRaw(t, p, before)

	boom := fmt.Errorf("nothing to save")
	if _, err := Update(func(c *Config, _ bool) error {
		c.DefaultModel = "new"
		return boom
	}); err == nil {
		t.Fatal("Update returned nil for a change that failed")
	}
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != before {
		t.Fatalf("a failed change rewrote the file:\n%s", data)
	}
}

func TestUpdateLeavesNoTemporaryFile(t *testing.T) {
	d := useTempHome(t)
	if _, err := Update(func(c *Config, _ bool) error {
		c.DefaultModel = "smart"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(d, PrizmalDir))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		name := e.Name()
		if name != PrizmalFileName && name != lockFileName {
			t.Errorf("Update left %q in the config directory", name)
		}
	}
}

// TestUpdateKeepsEveryConcurrentChange is the lost update the lock closes.
// A writer that loads the file, changes one member and saves the whole struct
// builds its file before another writer saves, so the later save replaces the
// earlier writer's member. Eight writers, each adding its own harness, must
// leave all eight.
func TestUpdateKeepsEveryConcurrentChange(t *testing.T) {
	useTempHome(t)
	const writers = 8

	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make(chan error, writers)
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			name := fmt.Sprintf("harness-%d", i)
			_, err := Update(func(c *Config, _ bool) error {
				if c.Harnesses == nil {
					c.Harnesses = map[string]HarnessConfig{}
				}
				c.Harnesses[name] = HarnessConfig{Args: "--flag"}
				return nil
			})
			errs <- err
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("Update: %v", err)
		}
	}

	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Harnesses) != writers {
		t.Fatalf("file holds %d harnesses, want %d: %+v", len(cfg.Harnesses), writers, cfg.Harnesses)
	}
	for i := 0; i < writers; i++ {
		if _, ok := cfg.Harnesses[fmt.Sprintf("harness-%d", i)]; !ok {
			t.Fatalf("harness-%d was lost: %+v", i, cfg.Harnesses)
		}
	}
}

func TestUpdatePreservesUnknownMembers(t *testing.T) {
	useTempHome(t)
	p, err := Path()
	if err != nil {
		t.Fatal(err)
	}
	writeRaw(t, p, `{"version":1,"base_url":"https://switch.example.com","mystery_option":{"nested":true}}`)

	if _, err := Update(func(c *Config, _ bool) error {
		c.DefaultModel = "new"
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("saved file is not JSON: %v\n%s", err, data)
	}
	if _, ok := got["mystery_option"]; !ok {
		t.Fatalf("Update dropped an option this build does not model: %s", data)
	}
	var dm string
	if err := json.Unmarshal(got["default_model"], &dm); err != nil || dm != "new" {
		t.Fatalf("default_model = %s, want \"new\"", got["default_model"])
	}
}

// TestUpdateWaitsForTheLock holds the lock the way a concurrent process does
// and expects Update to block until it is released. A run that returns early
// is a write that did not take the lock.
func TestUpdateWaitsForTheLock(t *testing.T) {
	d := useTempHome(t)
	dir := filepath.Join(d, PrizmalDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	release, err := lockDir(dir)
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		_, err := Update(func(c *Config, _ bool) error {
			c.DefaultModel = "smart"
			return nil
		})
		done <- err
	}()

	select {
	case err := <-done:
		t.Fatalf("Update returned (%v) while the lock was held", err)
	case <-time.After(200 * time.Millisecond):
	}

	release()
	if err := <-done; err != nil {
		t.Fatalf("Update after the lock was released: %v", err)
	}
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DefaultModel != "smart" {
		t.Fatalf("default_model = %q, want smart", cfg.DefaultModel)
	}
}

// TestLockIsItsOwnFile pins that the lock is a file beside the config, not a
// lock of the config itself: a lock on the target inode would be lost on the
// rename that replaces it.
func TestLockIsItsOwnFile(t *testing.T) {
	if lockFileName == PrizmalFileName {
		t.Fatalf("the lock file is the config file (%q)", lockFileName)
	}
	if strings.Contains(lockFileName, string(filepath.Separator)) {
		t.Fatalf("lock file name %q names a path", lockFileName)
	}
}

// configWriterEnv marks a test binary run as one writer in the cross-process
// test below. The value is the harness name the child adds, so each child
// changes a different member and a lost update is visible. configHomeEnv names
// the home the parent prepared, because TestMain gives every test process a
// home of its own.
const (
	configWriterEnv = "PRIZMAL_TEST_CONFIG_WRITER"
	configHomeEnv   = "PRIZMAL_TEST_CONFIG_HOME"
)

// TestConfigWriterHelper is the child half of TestUpdateKeepsEveryCrossProcessChange.
// It runs only when configWriterEnv names a harness; every other run skips it.
func TestConfigWriterHelper(t *testing.T) {
	name := os.Getenv(configWriterEnv)
	if name == "" {
		t.Skip("helper process for TestUpdateKeepsEveryCrossProcessChange")
	}
	home := os.Getenv(configHomeEnv)
	if home == "" {
		t.Fatal("the writer was started without " + configHomeEnv)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // windows
	if _, err := Update(func(c *Config, _ bool) error {
		if c.Harnesses == nil {
			c.Harnesses = map[string]HarnessConfig{}
		}
		c.Harnesses[name] = HarnessConfig{Args: "--flag"}
		return nil
	}); err != nil {
		t.Fatalf("writer %s: %v", name, err)
	}
}

// TestUpdateKeepsEveryCrossProcessChange runs the locked write in ten separate
// processes at once, each adding its own harness, and expects all ten in the
// file. This is the design's NoLostWrite invariant checked against the file
// and the lock rather than against one process's goroutines: every writer
// loads, changes one member and replaces the file, and a write that did not
// hold the lock across its read would publish a file built before another
// writer's rename and drop that writer's harness.
func TestUpdateKeepsEveryCrossProcessChange(t *testing.T) {
	if runtime.GOOS == "js" {
		t.Skip("cannot start a child process")
	}
	home := useTempHome(t)
	if _, err := Update(func(c *Config, _ bool) error { return nil }); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	const writers = 10
	cmds := make([]*exec.Cmd, 0, writers)
	outs := make([]*strings.Builder, 0, writers)
	for i := 0; i < writers; i++ {
		var out strings.Builder
		cmd := exec.Command(exe, "-test.run=^TestConfigWriterHelper$")
		cmd.Env = append(os.Environ(),
			fmt.Sprintf("%s=harness-%d", configWriterEnv, i),
			configHomeEnv+"="+home)
		cmd.Stdout = &out
		cmd.Stderr = &out
		cmds = append(cmds, cmd)
		outs = append(outs, &out)
	}
	for _, cmd := range cmds {
		if err := cmd.Start(); err != nil {
			t.Fatalf("start writer: %v", err)
		}
	}
	for i, cmd := range cmds {
		if err := cmd.Wait(); err != nil {
			t.Fatalf("writer %d failed: %v\n%s", i, err, outs[i].String())
		}
	}

	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Harnesses) != writers {
		t.Fatalf("file holds %d harnesses, want %d: %+v", len(cfg.Harnesses), writers, cfg.Harnesses)
	}
	for i := 0; i < writers; i++ {
		if _, ok := cfg.Harnesses[fmt.Sprintf("harness-%d", i)]; !ok {
			t.Fatalf("harness-%d was lost: %+v", i, cfg.Harnesses)
		}
	}
}
