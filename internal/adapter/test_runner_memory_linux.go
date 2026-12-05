package adapter

import (
	"bytes"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
)

const procDir = "/proc"

const pgrpField, sessionField, rssField = 2, 3, 21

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

	return int64(min(total, math.MaxInt64))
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
	dir, err := os.Open(procDir) //nolint:gosec // /proc, or a test's copy of it.
	if err != nil {
		return
	}

	defer dir.Close() //nolint:errcheck // read only.

	names, _ := dir.Readdirnames(0)

	for _, name := range names {
		pid, err := strconv.Atoi(name)
		if err != nil {
			continue
		}

		stat, err := os.ReadFile(filepath.Join(procDir, name, "stat")) //nolint:gosec // as procDir.
		if err != nil {
			continue
		}

		fields := bytes.Fields(stat[bytes.LastIndexByte(stat, ')')+1:])
		if len(fields) > rssField {
			visit(pid, fields)
		}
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
