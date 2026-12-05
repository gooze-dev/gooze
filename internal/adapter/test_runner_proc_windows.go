//go:build windows

package adapter

import (
	"context"
	"os/exec"
	"strconv"
	"time"
)

func setProcessGroup(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		return killGroup(cmd)
	}
}

// killGroup ends cmd's process tree: go test runs the test binary as its
// child, which killing go alone would leave running. When taskkill fails, it
// kills go alone. It runs once the test's context is canceled,
// so taskkill gets a context of its own.
//
//nolint:contextcheck,nolintlint // contextcheck reads this at the callers.
func killGroup(cmd *exec.Cmd) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	pid := strconv.Itoa(cmd.Process.Pid)
	if exec.CommandContext(ctx, "taskkill", "/T", "/F", "/PID", pid).Run() == nil { //nolint:gosec // the pid of the go test gooze started.
		return nil
	}

	return cmd.Process.Kill()
}
