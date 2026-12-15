//go:build !unix

package providers

import (
	"os/exec"
	"time"
)

func setProcessGroup(_ *exec.Cmd) {}

func terminateProcessGroup(cmd *exec.Cmd, _ <-chan struct{}, _ time.Duration) {
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

func terminateProcessOnly(cmd *exec.Cmd, _ <-chan struct{}, _ time.Duration) {
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}
