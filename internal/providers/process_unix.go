//go:build unix

package providers

import (
	"os/exec"
	"syscall"
	"time"
)

func setProcessGroup(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

func terminateProcessGroup(cmd *exec.Cmd, done <-chan struct{}, grace time.Duration) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	if pid <= 0 {
		return
	}
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	if grace <= 0 {
		grace = 2 * time.Second
	}
	if done != nil {
		select {
		case <-done:
			return
		case <-time.After(grace):
		}
	} else {
		deadline := time.Now().Add(grace)
		for time.Now().Before(deadline) {
			if err := syscall.Kill(-pid, 0); err != nil {
				return
			}
			time.Sleep(40 * time.Millisecond)
		}
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
}

func terminateProcessOnly(cmd *exec.Cmd, done <-chan struct{}, grace time.Duration) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Signal(syscall.SIGTERM)
	if grace <= 0 {
		grace = 2 * time.Second
	}
	if done != nil {
		select {
		case <-done:
			return
		case <-time.After(grace):
		}
	} else {
		deadline := time.Now().Add(grace)
		for time.Now().Before(deadline) {
			if err := cmd.Process.Signal(syscall.Signal(0)); err != nil {
				return
			}
			time.Sleep(40 * time.Millisecond)
		}
	}
	_ = cmd.Process.Kill()
}
