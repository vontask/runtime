package main

import (
	"os/exec"
	"strconv"
	"syscall"
)

var generateEvent = syscall.NewLazyDLL("kernel32.dll").NewProc("GenerateConsoleCtrlEvent")

// detach keeps console signals from reaching a child, so that children are stopped in order.
func detach(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

// interrupt sends Ctrl+Break, the only console event that can target one process group.
func interrupt(command *exec.Cmd) {
	sent, _, _ := generateEvent.Call(syscall.CTRL_BREAK_EVENT, uintptr(command.Process.Pid))

	if sent == 0 {
		kill(command)
	}
}

func kill(command *exec.Cmd) {
	_ = exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(command.Process.Pid)).Run()
}
