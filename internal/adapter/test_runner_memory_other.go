//go:build !linux

package adapter

import "os/exec"

// MemoryLimitEnforced reports whether run.mutation_memory stops a mutant's
// tests on this system.
const MemoryLimitEnforced = false

func watchMemory(_ *exec.Cmd, _ int64) func() bool {
	return func() bool { return false }
}

// totalMemory is 0: the memory limit is only enforced on Linux.
func totalMemory() int64 {
	return 0
}
