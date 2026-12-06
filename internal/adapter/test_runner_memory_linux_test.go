package adapter

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGroupRSS(t *testing.T) {
	proc := t.TempDir()
	stat := func(pid int, comm string, pgrp, rssPages int) {
		t.Helper()

		dir := filepath.Join(proc, strconv.Itoa(pid))
		require.NoError(t, os.Mkdir(dir, 0o700))

		line := strconv.Itoa(pid) + " (" + comm + ") S 1 " + strconv.Itoa(pgrp) +
			" 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20 21 22 23 " + strconv.Itoa(rssPages) + " 25 26\n"
		require.NoError(t, os.WriteFile(filepath.Join(dir, "stat"), []byte(line), 0o600))
	}

	stat(100, "go", 100, 10)
	stat(101, "a b) (c", 100, 5)
	stat(102, "x.test", 100, 0)
	stat(900, "nine", 100, 2)
	stat(200, "other", 201, 1000)
	stat(201, "100", 201, 100)

	require.NoError(t, os.Mkdir(filepath.Join(proc, "self"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(proc, "self", "stat"), []byte("100 (go) S 1 100 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20 21 22 23 999 25\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(proc, "uptime"), []byte("1 (x) S 1 100 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20 21 22 23 999 25\n"), 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(proc, "300"), 0o700))
	require.NoError(t, os.Mkdir(filepath.Join(proc, "301"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(proc, "301", "stat"), []byte("301 (short) S 1 100 6\n"), 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(proc, "302"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(proc, "302", "stat"), []byte("no command name\n"), 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(proc, "303"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(proc, "303", "stat"), []byte("303 (bad) S 1 100 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20 21 22 23 many 25\n"), 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(proc, "304"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(proc, "304", "stat"), []byte("304 (bad) S 1 group 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20 21 22 23 7 25\n"), 0o600))

	page := int64(os.Getpagesize())

	require.NoError(t, os.Mkdir(filepath.Join(proc, "305"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(proc, "305", "stat"), []byte("305 (cut) S 1 100 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20 21 22 23\n"), 0o600))

	require.Equal(t, 17*page, groupRSS(proc, 100))
	require.Equal(t, 1100*page, groupRSS(proc, 201))
	require.Zero(t, groupRSS(proc, 999), "no process of the group")
	require.Zero(t, groupRSS(filepath.Join(proc, "missing"), 100), "no proc directory")
}

func sleepingGroup(t *testing.T) (*exec.Cmd, int, string) {
	t.Helper()

	cmd := exec.Command("sh", "-c", "sleep 30 & echo $!; wait")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Wait()
		reapOrphans(cmd)
	})

	line, err := bufio.NewReader(stdout).ReadString('\n')
	require.NoError(t, err)

	child, err := strconv.Atoi(strings.TrimSpace(line))
	require.NoError(t, err)

	proc := t.TempDir()
	pid := strconv.Itoa(cmd.Process.Pid)
	require.NoError(t, os.Mkdir(filepath.Join(proc, pid), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(proc, pid, "stat"),
		[]byte(pid+" (sh) S 1 "+pid+" 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20 21 22 23 10 25\n"), 0o600))

	return cmd, child, proc
}

func alive(pid int) bool {
	stat, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return false
	}

	state := strings.Fields(string(stat[strings.LastIndexByte(string(stat), ')')+1:]))

	return len(state) > 0 && state[0] != "Z"
}

func TestWatchGroupMemory_KillsTheGroupOverTheLimit(t *testing.T) {
	page := int64(os.Getpagesize())

	for name, limit := range map[string]int64{"one byte under what it holds": 10*page - 1, "one byte": 1} {
		t.Run(name, func(t *testing.T) {
			cmd, child, proc := sleepingGroup(t)

			stop := watchGroupMemory(proc, cmd.Process.Pid, limit)

			require.Error(t, cmd.Wait(), "the shell was killed")
			require.True(t, stop())
			require.Eventually(t, func() bool { return !alive(child) }, 5*time.Second, 10*time.Millisecond, "its child too")
		})
	}
}

func TestWatchGroupMemory_LeavesTheGroupAtOrUnderTheLimit(t *testing.T) {
	page := int64(os.Getpagesize())

	for name, limit := range map[string]int64{"what it holds": 10 * page, "no limit": 0, "negative": -1} {
		t.Run(name, func(t *testing.T) {
			cmd, child, proc := sleepingGroup(t)

			stop := watchGroupMemory(proc, cmd.Process.Pid, limit)

			time.Sleep(4 * limitCheckInterval)

			require.False(t, stop())
			require.True(t, alive(cmd.Process.Pid))
			require.True(t, alive(child))
		})
	}
}

func TestSetMemoryLimit_NoLimitStillStopsARunawayMutant(t *testing.T) {
	total := totalMemory()
	require.Positive(t, total)

	a := NewLocalTestRunnerAdapter()
	a.SetMemoryLimit(0)
	assert.Equal(t, total/2, a.memoryLimit, "half of the machine's memory")

	a.SetMemoryLimit(512 << 20)
	assert.Equal(t, int64(512<<20), a.memoryLimit)
}

func TestTotalMemory_IsMemTotal(t *testing.T) {
	data, err := os.ReadFile("/proc/meminfo")
	require.NoError(t, err)

	var kib int64

	for line := range strings.Lines(string(data)) {
		if rest, ok := strings.CutPrefix(line, "MemTotal:"); ok {
			kib, err = strconv.ParseInt(strings.TrimSuffix(strings.TrimSpace(rest), " kB"), 10, 64)
			require.NoError(t, err)
		}
	}

	require.Positive(t, kib)
	assert.Equal(t, kib<<10, totalMemory())
}

func TestCgroupMemoryLimit(t *testing.T) {
	write := func(t *testing.T, dir, name, content string) {
		t.Helper()
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600))
	}

	for name, tc := range map[string]struct {
		files map[string]string
		want  int64
	}{
		"none":         {nil, 0},
		"v2 limit":     {map[string]string{"memory.max": "7516192768\n"}, 7516192768},
		"v2 unlimited": {map[string]string{"memory.max": "max\n"}, 0},
		"decimal":      {map[string]string{"memory.max": "0100\n"}, 100},
		"v1 limit":     {map[string]string{"memory/memory.limit_in_bytes": "2147483648\n"}, 2147483648},
		"v1 unlimited": {map[string]string{"memory/memory.limit_in_bytes": "9223372036854771712\n"}, 9223372036854771712},
		"v2 before v1": {map[string]string{"memory.max": "1024\n", "memory/memory.limit_in_bytes": "2048\n"}, 1024},
		"not a number": {map[string]string{"memory.max": "lots\n"}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			for file, content := range tc.files {
				write(t, dir, file, content)
			}

			assert.Equal(t, tc.want, cgroupMemoryLimit(dir))
		})
	}
}

func TestMemoryOf(t *testing.T) {
	assert.Equal(t, int64(100), memoryOf(100, 0), "no cgroup limit")
	assert.Equal(t, int64(40), memoryOf(100, 40), "a container's limit")
	assert.Equal(t, int64(1), memoryOf(100, 1))
	assert.Equal(t, int64(100), memoryOf(100, 9223372036854771712), "a cgroup v1 without a limit")
}

func TestMemoryLimitEnforced(t *testing.T) {
	assert.True(t, MemoryLimitEnforced, "Linux enforces run.mutation_memory")
}
