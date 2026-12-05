//go:build !unix && !windows

package adapter

import "os/exec"

func setProcessGroup(_ *exec.Cmd) {}

func killGroup(cmd *exec.Cmd) error {
	return cmd.Process.Kill()
}
