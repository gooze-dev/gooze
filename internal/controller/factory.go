package controller

import (
	"github.com/spf13/cobra"
)

// NewUI returns the interactive TUI when the user can see it and press q
// to quit it, and plain text otherwise.
func NewUI(cmd *cobra.Command, stdoutIsTerminal, stdinIsTerminal bool) UI {
	if stdoutIsTerminal && stdinIsTerminal {
		return NewTUI(cmd.OutOrStdout())
	}

	return NewSimpleUI(cmd)
}
