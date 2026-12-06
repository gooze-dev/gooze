package adapter

import (
	"context"
	"os"
	"os/exec"
	"strings"
)

// GoFlags returns the GOFLAGS every go command of the run gets: the
// environment's, else the one go env -w saved. It falls back to the
// environment when go env fails.
func GoFlags(ctx context.Context) string {
	out, err := exec.CommandContext(ctx, "go", "env", "GOFLAGS").Output()
	if err != nil {
		return os.Getenv("GOFLAGS")
	}

	return strings.TrimSpace(string(out))
}
