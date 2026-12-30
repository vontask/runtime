//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

// detach keeps terminal signals from reaching a child, so that children are stopped in order.
func detach(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func interrupt(command *exec.Cmd) {
	_ = syscall.Kill(-command.Process.Pid, syscall.SIGINT)
}

func kill(command *exec.Cmd) {
	_ = syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
}
