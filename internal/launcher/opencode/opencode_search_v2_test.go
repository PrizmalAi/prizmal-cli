package opencode

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// On an OpenCode 2.x install, the launch writes web search as a 2.x plugin:
// 2.x has no tools/ directory loader, and a plugin registers the tool through
// ctx.tool.transform. The launch still sets the variables the plugin reads,
// because the plugin is a file, not an inline config value.
func TestOpenCodeV2LaunchWritesTheSearchPlugin(t *testing.T) {
	sandboxedHome(t)
	buf := captureNotices(t)
	o := &OpenCode{resolvedMajor: openCodeMajor2}

	env := o.envVars("wire-test-model", wireKeyTestModel())

	dir, ok := envLookup(env, "OPENCODE_CONFIG_DIR")
	if !ok || dir == "" {
		t.Fatal("2.x launch set no OPENCODE_CONFIG_DIR; the search plugin would not load")
	}
	for _, name := range []string{openCodeSearchURLEnv, openCodeSearchKeyEnv, openCodeSearchModelEnv} {
		if _, present := envLookup(env, name); !present {
			t.Errorf("2.x launch did not set %s; the search plugin would read nothing", name)
		}
	}
	raw, err := os.ReadFile(filepath.Join(dir, "plugin", openCodeSearchToolID+".ts"))
	if err != nil {
		t.Fatalf("2.x search plugin missing: %v", err)
	}
	source := string(raw)
	for _, want := range []string{
		"Plugin.define(",
		"ctx.tool.transform(",
		`name: "` + openCodeSearchToolID + `"`,
		"query",
		openCodeSearchURLEnv,
		"Bun.spawn(",
		`"auth", "token"`,
		"content:",
		"options: { codemode: false }",
	} {
		if !strings.Contains(source, want) {
			t.Errorf("2.x search plugin lacks %q", want)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "tool", openCodeSearchToolID+".ts")); !os.IsNotExist(err) {
		t.Fatalf("2.x launch wrote a tools/ directory file (stat err: %v); 2.x never loads it", err)
	}
	if notice := buf.String(); strings.Contains(notice, "web search") {
		t.Errorf("2.x launch still reports web search off: %q", notice)
	}
}

// A 1.x launch still writes the tools/ directory file its loader globs.
func TestOpenCodeV1LaunchStillGetsSearch(t *testing.T) {
	sandboxedHome(t)
	o := &OpenCode{resolvedMajor: openCodeMajor1}

	env := o.envVars("wire-test-model", wireKeyTestModel())
	if _, present := envLookup(env, openCodeSearchURLEnv); !present {
		t.Error("1.x launch set no search URL env")
	}
	dir, _ := envLookup(env, "OPENCODE_CONFIG_DIR")
	if _, err := os.Stat(filepath.Join(dir, "tool", openCodeSearchToolID+".ts")); err != nil {
		t.Errorf("1.x launch did not write its search tool: %v", err)
	}
}

// Each launch rewrites the search entry in the shape its major loads, so a
// previous launch of the other major never leaves a file behind that this
// major would silently ignore while it looked like a working launch.
func TestOpenCodeSearchEntrySwapsShapeAcrossMajors(t *testing.T) {
	sandboxedHome(t)

	v1 := &OpenCode{resolvedMajor: openCodeMajor1}
	v1.envVars("wire-test-model", wireKeyTestModel())
	dir, err := openCodeSearchDir()
	if err != nil {
		t.Fatalf("openCodeSearchDir: %v", err)
	}
	stale := filepath.Join(dir, "tool", openCodeSearchToolID+".ts")
	if _, err := os.Stat(stale); err != nil {
		t.Fatalf("1.x launch did not write the search tool it was supposed to: %v", err)
	}

	v2 := &OpenCode{resolvedMajor: openCodeMajor2}
	v2.envVars("wire-test-model", wireKeyTestModel())
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale 1.x search tool survived a 2.x launch (stat err: %v)", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "plugin", openCodeSearchToolID+".ts")); err != nil {
		t.Fatalf("2.x launch did not write its search plugin: %v", err)
	}

	v1Again := &OpenCode{resolvedMajor: openCodeMajor1}
	v1Again.envVars("wire-test-model", wireKeyTestModel())
	if _, err := os.Stat(filepath.Join(dir, "plugin", openCodeSearchToolID+".ts")); !os.IsNotExist(err) {
		t.Fatalf("stale 2.x search plugin survived a 1.x launch (stat err: %v)", err)
	}
}
