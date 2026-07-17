//go:build windows

package codex

import (
	"os/exec"
)

func configureProcess(cmd *exec.Cmd) {
	// Windows uses job objects for process group management.
	// The default exec.Cmd cancellation on Windows sends TerminateProcess
	// to the child, which is sufficient for our needs.
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return cmd.Process.Kill()
	}
}
