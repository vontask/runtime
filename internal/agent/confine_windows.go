package agent

import (
	"fmt"
	"os/exec"
	"unsafe"

	"golang.org/x/sys/windows"
)

// confine runs the program in a job that ends with it, so that nothing it started outlives the hook. A process that the
// program creates in the instant before it joins the job is not covered.
func confine(program *exec.Cmd) error {
	job, err := windows.CreateJobObject(nil, nil)

	if err != nil {
		return fmt.Errorf("create job: %w", err)
	}

	defer func() { _ = windows.CloseHandle(job) }()

	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION

	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE

	_, err = windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)),
		uint32(unsafe.Sizeof(limits)),
	)

	if err != nil {
		return fmt.Errorf("limit job: %w", err)
	}

	program.Cancel = func() error {
		_ = windows.TerminateJobObject(job, 1)

		// The program itself may not have joined the job yet.
		return program.Process.Kill()
	}

	if err := program.Start(); err != nil {
		return err
	}

	const access = windows.PROCESS_SET_QUOTA | windows.PROCESS_TERMINATE

	process, err := windows.OpenProcess(access, false, uint32(program.Process.Pid))

	// A program that has already ended cannot join, and needs no job.
	if err == nil {
		_ = windows.AssignProcessToJobObject(job, process)
		_ = windows.CloseHandle(process)
	}

	return program.Wait()
}
