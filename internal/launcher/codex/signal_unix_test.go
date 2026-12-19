//go:build !windows

package codex

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	launch "github.com/PrizmalAi/prizmal-cli/internal/launcher"
	"github.com/PrizmalAi/prizmal-cli/internal/launcher/launchtest"
)

// A launch writes the model catalog to a temporary directory and removes it
// when Codex exits. A SIGTERM or SIGHUP to prizmal used to end the process
// before the removal ran, which left a directory behind on every killed
// session. The launch now passes the signal to Codex, waits for it to exit,
// and then cleans up.
func TestCodexLaunchRemovesItsCatalogDirOnTerminationSignals(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(sig.String(), func(t *testing.T) {
			skipWithoutShell(t)
			tmp := t.TempDir()
			t.Setenv("TMPDIR", tmp)
			started := filepath.Join(t.TempDir(), "started")
			// The fake waits, as a running session does, until it is told
			// to stop.
			fakeRunningCodex(t, `trap 'exit 0' TERM HUP
: > '`+started+`'
while :; do /bin/sleep 0.05; done`)

			done := make(chan error, 1)
			go func() { done <- (&Codex{}).Run("smart", []launch.LaunchModel{{Name: "smart"}}, nil) }()

			launchtest.ExpectCleanupAfterSignal(t, sig, started, filepath.Join(tmp, "prizmal-codex-*"), done)
		})
	}
}

// Ctrl-C reaches Codex through the terminal, and Codex handles it itself: it
// interrupts a turn, or exits when the operator asks. Prizmal ignores SIGINT
// while it waits, so it neither dies first nor stops Codex, and removes the
// catalog directory once Codex has gone.
func TestCodexLaunchIgnoresSIGINTAndCleansUpAfterCodexExits(t *testing.T) {
	skipWithoutShell(t)
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	started := filepath.Join(t.TempDir(), "started")
	stop := filepath.Join(t.TempDir(), "stop")
	// The fake Codex keeps running until the test creates the stop file, which
	// stands in for the operator quitting Codex after the interrupt.
	fakeRunningCodex(t, `: > '`+started+`'
while [ ! -e '`+stop+`' ]; do /bin/sleep 0.05; done`)

	done := make(chan error, 1)
	go func() { done <- (&Codex{}).Run("smart", []launch.LaunchModel{{Name: "smart"}}, nil) }()

	launchtest.WaitForStart(t, started, done)

	if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		t.Fatalf("the launch returned on SIGINT while codex was still running: %v", err)
	case <-time.After(500 * time.Millisecond):
	}
	dirs, globErr := filepath.Glob(filepath.Join(tmp, "prizmal-codex-*"))
	if globErr != nil {
		t.Fatal(globErr)
	}
	if len(dirs) != 1 {
		t.Fatalf("catalog directories while codex runs = %v, want 1", dirs)
	}

	if err := os.WriteFile(stop, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		// The launch returned because the stand-in Codex exited, so its
		// status is what stopped it. Recorded rather than asserted: what
		// this test checks is the cleanup below.
		t.Logf("the launch returned after codex exited: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("the launch did not return after codex exited")
	}
	dirs, globErr = filepath.Glob(filepath.Join(tmp, "prizmal-codex-*"))
	if globErr != nil {
		t.Fatal(globErr)
	}
	if len(dirs) != 0 {
		t.Fatalf("the launch left %v behind after codex exited", dirs)
	}
}

// fakeRunningCodex puts a fake codex on PATH. It answers the version and
// bundle probes at once, and otherwise runs session, the shell lines that stand
// in for a running Codex session.
func fakeRunningCodex(t *testing.T, session string) {
	t.Helper()
	bundle := filepath.Join(t.TempDir(), "bundle.json")
	if err := os.WriteFile(bundle, []byte(fakeCodexCatalog), 0o644); err != nil {
		t.Fatal(err)
	}
	fakeBin(t, map[string]string{"codex": `case "$1" in
--version) echo "codex-cli ` + codexMinVersion + `"; exit 0;;
debug) /bin/cat '` + bundle + `'; exit 0;;
esac
` + session})
}
