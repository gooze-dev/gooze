package adapter

import (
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

	for _, name := range candidatePIDs(procDir) {
		pid, err := strconv.Atoi(name)
		if err != nil {
			continue
		}

		sid, _, errno := syscall.RawSyscall(syscall.SYS_GETSID, uintptr(pid), unused, unused)
		if errno == 0 && sid != session {
			_, _ = syscall.Wait4(pid, nil, syscall.WNOHANG, nil)
		}
	}
}

// candidatePIDs returns direct child PIDs from procDir/self/task/*/children,
// falling back to all entries in procDir when CONFIG_PROC_CHILDREN is unavailable.
func candidatePIDs(procDir string) []string {
	if pids, ok := childPIDs(procDir); ok {
		return pids
	}

	names, _ := dirNames(procDir)

	return names
}

func childPIDs(procDir string) ([]string, bool) {
	taskDir := filepath.Join(procDir, "self", "task")

	tids, err := dirNames(taskDir)
	if err != nil || len(tids) == 0 {
		return nil, false
	}

	var pids []string

	for _, tid := range tids {
		data, readErr := os.ReadFile(filepath.Join(taskDir, tid, "children")) //nolint:gosec // procDir/self/task/<tid>/children.
		if readErr != nil {
			return nil, false
		}

		pids = append(pids, strings.Fields(string(data))...)
	}

	return pids, true
}
