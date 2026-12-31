//go:build unix

package agent

import (
	"os/exec"
	"syscall"
)

// confine runs the program in its own process group and ends the whole group with it, so that nothing it started
// outlives the hook.
func confine(program *exec.Cmd) error {
	program.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	program.Cancel = func() error { return syscall.Kill(-program.Process.Pid, syscall.SIGKILL) }

	if err := program.Start(); err != nil {
		return err
	}

	err := program.Wait()

	// The group is usually empty by now, which is the only error.
	_ = syscall.Kill(-program.Process.Pid, syscall.SIGKILL)

	return err
}
