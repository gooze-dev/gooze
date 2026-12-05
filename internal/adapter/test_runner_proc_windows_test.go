//go:build windows

package adapter

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const treeHelperEnv = "GOOZE_PROCESS_TREE_HELPER"

func TestKillGroup_KillsTheLeaderAndItsChildren(t *testing.T) {
	cmd, child := sleepingTree(t)

	require.NoError(t, killGroup(cmd))
	require.Error(t, cmd.Wait())
	require.Eventually(t, func() bool { return !running(child) }, 5*time.Second, 10*time.Millisecond)
}

func TestSetProcessGroup_CancelKillsTheChildren(t *testing.T) {
	cmd, child := sleepingTree(t)

	require.NotNil(t, cmd.Cancel, "setProcessGroup sets how a canceled ctx kills it")
	require.NoError(t, cmd.Cancel())
	require.Error(t, cmd.Wait())
	require.Eventually(t, func() bool { return !running(child) }, 5*time.Second, 10*time.Millisecond)
}

// TestProcessTreeHelper is the leader and the child of sleepingTree, and skips
// when the tests run it directly.
func TestProcessTreeHelper(t *testing.T) {
	switch os.Getenv(treeHelperEnv) {
	case "leader":
		child := helperCommand("child")
		require.NoError(t, child.Start())

		fmt.Println(child.Process.Pid)
		time.Sleep(time.Minute)
	case "child":
		time.Sleep(time.Minute)
	default:
		t.Skip("runs as a helper process only")
	}
}

// sleepingTree starts a leader process with setProcessGroup and returns it with
// the pid of the child it started, as go test starts the test binary.
func sleepingTree(t *testing.T) (*exec.Cmd, int) {
	t.Helper()

	cmd := helperCommand("leader")
	setProcessGroup(cmd)

	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())

	line, err := bufio.NewReader(stdout).ReadString('\n')
	require.NoError(t, err)

	child, err := strconv.Atoi(strings.TrimSpace(line))
	require.NoError(t, err)

	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()

		if proc, err := os.FindProcess(child); err == nil {
			_ = proc.Kill()
		}
	})

	return cmd, child
}

// helperCommand is made with a context, as setProcessGroup's Cancel requires.
func helperCommand(role string) *exec.Cmd {
	cmd := exec.CommandContext(context.Background(), os.Args[0], "-test.run=^TestProcessTreeHelper$")
	cmd.Env = append(os.Environ(), treeHelperEnv+"="+role)

	return cmd
}

func running(pid int) bool {
	// Each row is "image","pid","session",...
	out, err := exec.Command("tasklist", "/NH", "/FO", "CSV").Output()

	return err == nil && strings.Contains(string(out), `","`+strconv.Itoa(pid)+`","`)
}
