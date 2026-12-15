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
	if os.Getenv(strayHelperEnv) == "" {
		t.Skip("run by TestReapStrays_ReapsAnAdoptedProcessOfAnotherSession")
	}

	cmd := exec.Command("sleep", "0.3")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	require.NoError(t, cmd.Start())

	fmt.Println("stray", cmd.Process.Pid)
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

func TestReapStrays_LeavesTheChildrenOfThisSession(t *testing.T) {
	cmd := exec.Command("true")
	require.NoError(t, cmd.Start())
	require.Eventually(t, func() bool { return processState(cmd.Process.Pid) == "Z" }, 5*time.Second, 10*time.Millisecond)

	reapStrays(procDir)

	require.NoError(t, cmd.Wait(), "its exit status is still there to read")
}

func TestChildPIDs(t *testing.T) {
	// Missing self/task falls back.
	_, ok := childPIDs(t.TempDir())
	assert.False(t, ok)

	// Missing children file under a task falls back (kernel without CONFIG_PROC_CHILDREN).
	noChildren := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(noChildren, "self", "task", "1"), 0o750))
	_, ok = childPIDs(noChildren)
	assert.False(t, ok)

	// Aggregates children across tasks.
	proc := t.TempDir()
	for tid, body := range map[string]string{"1": "10 20\n", "2": "30"} {
		dir := filepath.Join(proc, "self", "task", tid)
		require.NoError(t, os.MkdirAll(dir, 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "children"), []byte(body), 0o600))
	}
	pids, ok := childPIDs(proc)
	require.True(t, ok)
	assert.ElementsMatch(t, []string{"10", "20", "30"}, pids)
}

func TestReapStrays_UsesChildrenFastPathAndFallsBackToProcScan(t *testing.T) {
	stray := spawnAdoptedStray(t)

	stat, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(stray), "stat"))
	require.NoError(t, err)

	fakeProc := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(fakeProc, strconv.Itoa(stray)), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(fakeProc, strconv.Itoa(stray), "stat"), stat, 0o600))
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
