package launch

import (
	"os"
	"os/exec"
	"os/signal"
	"syscall"
)

// RunPassingOnTermination runs cmd and waits for it. SIGHUP and SIGTERM go on
// to it, and SIGINT is ignored. Without the handler any of the three ends
// prizmal at once, before a launch's deferred cleanup, such as the removal of
// Codex's catalog directory or of Claude Code's merged settings file, and what
// the launch wrote stays behind. With it, prizmal waits for the harness to
// exit and the launch cleans up.
//
// The harness handles Ctrl-C itself: the terminal sends SIGINT to the whole
// foreground process group, so the harness has it already, and passing it on
// would deliver it twice.
func RunPassingOnTermination(cmd *exec.Cmd) error {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGHUP, syscall.SIGTERM, syscall.SIGINT)
	defer signal.Stop(signals)

	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	for {
		select {
		case sig := <-signals:
			if sig == syscall.SIGINT {
				continue
			}
			_ = cmd.Process.Signal(sig) // fails on Windows, where the child ends with the console
		case err := <-done:
			return err
		}
	}
}
