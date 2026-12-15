package adapter

import (
	"bytes"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

const procDir = "/proc"

const pgrpField, sessionField, rssField = 2, 3, 21

// MemoryLimitEnforced reports whether run.mutation_memory stops a mutant's
// tests on this system.
const MemoryLimitEnforced = true

// totalMemory returns the machine's memory in bytes, or 0 when it can't tell.
func totalMemory() int64 {
	var info syscall.Sysinfo_t
	// Equivalent: sysinfo only fails on a bad address, and &info is valid.
	if err := syscall.Sysinfo(&info); err != nil {
		return 0 //gooze:ignore numbers
	}

	// Equivalent where it runs: a 64-bit kernel reports Unit 1, so / is *.
	//gooze:ignore arithmetic
	total := uint64(info.Totalram) * uint64(info.Unit) //nolint:unconvert // Totalram is a uint32 on 32-bit systems.

	return memoryOf(int64(min(total, math.MaxInt64)), cgroupMemoryLimit(cgroupDir))
}

// cgroupDir is where the cgroup of the process is mounted, in a container.
const cgroupDir = "/sys/fs/cgroup"

// memoryOf returns the memory a process can use: the machine's total, or the
// limit of its cgroup when that is lower, as in a container.
func memoryOf(total, cgroupLimit int64) int64 {
	// Equivalent: a cgroup limit is never negative.
	if cgroupLimit > 0 { //gooze:ignore comparison
		return min(total, cgroupLimit)
	}

	return total
}

// cgroupMemoryLimit returns the memory limit of the cgroup mounted at dir
// (cgroup v2, then v1), or 0 when there is none.
func cgroupMemoryLimit(dir string) int64 {
	for _, name := range []string{"memory.max", filepath.Join("memory", "memory.limit_in_bytes")} {
		data, err := os.ReadFile(filepath.Join(dir, name)) //nolint:gosec // a fixed file under the cgroup mount.
		if err != nil {
			continue
		}

		limit, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
		if err != nil {
			return 0
		}

		return limit
	}

	return 0
}

func watchMemory(cmd *exec.Cmd, limit int64) func() bool {
	return watchGroupMemory(procDir, cmd.Process.Pid, limit)
}

func watchGroupMemory(procDir string, pgid int, limit int64) func() bool {
	if limit <= 0 {
		return func() bool { return false }
	}

	kill := func() { _ = syscall.Kill(-pgid, syscall.SIGKILL) }

	return watchLimit(kill, func() bool { return groupRSS(procDir, pgid) > limit })
}

func groupRSS(procDir string, pgid int) int64 {
	var pages int64

	eachProcess(procDir, func(_ int, fields [][]byte) {
		pages += statRSS(fields, pgid)
	})

	return pages * int64(os.Getpagesize())
}

func eachProcess(procDir string, visit func(pid int, fields [][]byte)) {
	names, err := dirNames(procDir)
	if err != nil {
		return
	}

	for _, name := range names {
		visitProcess(procDir, name, visit)
	}
}

func dirNames(path string) ([]string, error) {
	dir, err := os.Open(path) //nolint:gosec // /proc, or a test's copy of it.
	if err != nil {
		return nil, err
	}

	defer dir.Close() //nolint:errcheck // read only.

	return dir.Readdirnames(0)
}

func visitProcess(procDir, name string, visit func(pid int, fields [][]byte)) {
	pid, err := strconv.Atoi(name)
	if err != nil {
		return
	}

	stat, err := os.ReadFile(filepath.Join(procDir, name, "stat")) //nolint:gosec // as procDir.
	if err != nil {
		return
	}

	fields := bytes.Fields(stat[bytes.LastIndexByte(stat, ')')+1:])
	if len(fields) > rssField {
		visit(pid, fields)
	}
}

func statRSS(fields [][]byte, pgid int) int64 {
	if pgrp, err := strconv.Atoi(string(fields[pgrpField])); err != nil || pgrp != pgid {
		return 0
	}

	rss, err := strconv.Atoi(string(fields[rssField]))
	if err != nil {
		return 0
	}

	return int64(rss)
}
