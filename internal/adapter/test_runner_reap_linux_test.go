package adapter

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const strayHelperEnv = "GOOZE_TEST_STRAY_HELPER"

func processState(pid int) string {
	stat, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return ""
	}

	fields := strings.Fields(string(stat[strings.LastIndexByte(string(stat), ')')+1:]))
	if len(fields) == 0 {
		return ""
	}

	return fields[0]
}

func TestAdoptOrphans(t *testing.T) {
	adoptOrphans()

	var adopts int

	_, _, errno := syscall.Syscall(syscall.SYS_PRCTL, 37, uintptr(unsafe.Pointer(&adopts)), 0)
	require.Zero(t, errno)
	require.Equal(t, 1, adopts)
}

func TestReapOrphans_KillsTheGroupAndLeavesNoZombie(t *testing.T) {
	adoptOrphans()

	cmd, child, _ := sleepingGroup(t)

	require.NoError(t, cmd.Process.Kill())
	require.Error(t, cmd.Wait())
	require.True(t, alive(child), "the orphan outlives the shell")

	done := make(chan struct{})

	go func() {
		reapOrphans(cmd)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		require.Fail(t, "reapOrphans waits for a process it didn't kill")
	}

	require.Empty(t, processState(child), "neither alive nor a zombie")
}

func TestHelperStrayProcess(t *testing.T) {
	switch os.Getenv(strayHelperEnv) {
	case "1":
		cmd := exec.Command("sleep", "0.3")
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		require.NoError(t, cmd.Start())

		fmt.Println("stray", cmd.Process.Pid)
	case "lower":
		cmd := exec.Command("true")
		require.NoError(t, cmd.Start())
		require.Eventually(t, func() bool { return processState(cmd.Process.Pid) == "Z" }, 5*time.Second, 10*time.Millisecond)

		_, err := syscall.Setsid()
		require.NoError(t, err)

		reapStrays(procDir)

		require.Empty(t, processState(cmd.Process.Pid))
	default:
		t.Skip("run by stray reaping tests")
	}
}

func spawnAdoptedStray(t *testing.T) int {
	t.Helper()
	adoptOrphans()

	helper := exec.Command(os.Args[0], "-test.run=^TestHelperStrayProcess$")
	helper.Env = append(os.Environ(), strayHelperEnv+"=1")

	out, err := helper.Output()
	require.NoError(t, err)

	var stray int

	for line := range strings.SplitSeq(string(out), "\n") {
		if pid, ok := strings.CutPrefix(line, "stray "); ok {
			stray, err = strconv.Atoi(pid)
			require.NoError(t, err)
		}
	}

	require.NotZero(t, stray, string(out))
	require.Eventually(t, func() bool { return processState(stray) == "Z" }, 5*time.Second, 10*time.Millisecond, "adopted, and nobody waits for it")

	return stray
}

func TestReapStrays_ReapsAnAdoptedProcessOfAnotherSession(t *testing.T) {
	stray := spawnAdoptedStray(t)

	reapStrays(procDir)

	require.Empty(t, processState(stray))
}

func TestReapStrays_ReapsAChildOfALowerSession(t *testing.T) {
	helper := exec.Command(os.Args[0], "-test.run=^TestHelperStrayProcess$")
	helper.Env = append(os.Environ(), strayHelperEnv+"=lower")

	out, err := helper.CombinedOutput()
	require.NoError(t, err, string(out))
}

func TestReapStrays_LeavesTheChildrenOfThisSession(t *testing.T) {
	cmd := exec.Command("true")
	require.NoError(t, cmd.Start())
	require.Eventually(t, func() bool { return processState(cmd.Process.Pid) == "Z" }, 5*time.Second, 10*time.Millisecond)

	reapStrays(procDir)

	require.NoError(t, cmd.Wait(), "its exit status is still there to read")
}

func TestCandidatePIDs(t *testing.T) {
	proc := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(proc, "42"), 0o750))
	assert.ElementsMatch(t, []string{"42"}, candidatePIDs(proc), "missing self/task falls back")

	taskDir := filepath.Join(proc, "self", "task")
	require.NoError(t, os.MkdirAll(taskDir, 0o750))
	assert.ElementsMatch(t, []string{"42", "self"}, candidatePIDs(proc), "empty self/task falls back")

	require.NoError(t, os.Mkdir(filepath.Join(taskDir, "1"), 0o750))
	assert.ElementsMatch(t, []string{"42", "self"}, candidatePIDs(proc), "missing children file falls back")

	require.NoError(t, os.Mkdir(filepath.Join(taskDir, "2"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(taskDir, "1", "children"), []byte("10 20\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(taskDir, "2", "children"), []byte("30"), 0o600))
	assert.ElementsMatch(t, []string{"10", "20", "30"}, candidatePIDs(proc), "aggregates children across tasks")
}

func TestReapStrays_UsesChildrenFastPathAndFallsBackToProcScan(t *testing.T) {
	stray := spawnAdoptedStray(t)

	fakeProc := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(fakeProc, strconv.Itoa(stray)), 0o750))
	childrenFile := filepath.Join(fakeProc, "self", "task", "1", "children")
	require.NoError(t, os.MkdirAll(filepath.Dir(childrenFile), 0o750))
	require.NoError(t, os.WriteFile(childrenFile, nil, 0o600))

	// With empty self/task/*/children, reapStrays does not scan fakeProc/<stray>.
	reapStrays(fakeProc)
	require.Equal(t, "Z", processState(stray))

	// Without children file, reapStrays falls back to scanning fakeProc and reaps stray.
	require.NoError(t, os.Remove(childrenFile))
	reapStrays(fakeProc)
	require.Empty(t, processState(stray))
}
