package adapter

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

const prSetChildSubreaper = 36

func adoptOrphans() {
	var unused uintptr

	syscall.Syscall(syscall.SYS_PRCTL, prSetChildSubreaper, 1, unused) //nolint:errcheck // without it, orphans go to init as before.
}

func reapOrphans(cmd *exec.Cmd) {
	_ = killGroup(cmd)

	var err error
	for err == nil {
		// Equivalent: with WNOHANG the loop spins until the same processes are reaped.
		_, err = syscall.Wait4(-cmd.Process.Pid, nil, 0, nil) //gooze:ignore numbers
	}

	reapStrays(procDir)
}

func reapStrays(procDir string) {
	var unused uintptr

	session, _, _ := syscall.RawSyscall(syscall.SYS_GETSID, 0, unused, unused)
	own := []byte(strconv.Itoa(int(session)))

	reap := func(pid int, fields [][]byte) {
		if !bytes.Equal(fields[sessionField], own) {
			_, _ = syscall.Wait4(pid, nil, syscall.WNOHANG, nil)
		}
	}

	if children, ok := childPIDs(procDir); ok {
		for _, pid := range children {
			visitProcess(procDir, pid, reap)
		}

		return
	}

	eachProcess(procDir, reap)
}

// childPIDs returns the direct child PIDs listed under procDir/self/task/*/children.
// It returns false if the kernel lacks CONFIG_PROC_CHILDREN or procDir has no
// self/task tree, so callers fall back to scanning all of procDir.
func childPIDs(procDir string) ([]string, bool) {
	taskDir := filepath.Join(procDir, "self", "task")

	entries, err := os.ReadDir(taskDir)
	if err != nil {
		return nil, false
	}

	var pids []string

	for _, entry := range entries {
		data, readErr := os.ReadFile(filepath.Join(taskDir, entry.Name(), "children")) //nolint:gosec // procDir/self/task/<tid>/children.
		if readErr != nil {
			return nil, false
		}

		pids = append(pids, strings.Fields(string(data))...)
	}

	return pids, true
}
