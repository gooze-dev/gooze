package controller

import (
	"bytes"
	"testing"

	"github.com/spf13/cobra"
)

func TestNewUI_TTYMode(t *testing.T) {
	cmd := &cobra.Command{}
	cmd.SetOut(&bytes.Buffer{})

	ui := NewUI(cmd, true, true)

	if _, ok := ui.(*TUI); !ok {
		t.Errorf("NewUI(true, true) returned %T, want *TUI", ui)
	}
}

func TestNewUI_NonTTYMode(t *testing.T) {
	tests := []struct {
		name                              string
		stdoutIsTerminal, stdinIsTerminal bool
	}{
		{"stdout only", true, false},
		{"stdin only", false, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := &cobra.Command{}
			cmd.SetOut(&bytes.Buffer{})

			ui := NewUI(cmd, tt.stdoutIsTerminal, tt.stdinIsTerminal)

			if _, ok := ui.(*SimpleUI); !ok {
				t.Errorf("NewUI(%v, %v) returned %T, want *SimpleUI", tt.stdoutIsTerminal, tt.stdinIsTerminal, ui)
			}
		})
	}
}
