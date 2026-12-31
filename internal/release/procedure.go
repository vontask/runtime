package release

import (
	"maps"
	"slices"
)

// FormatOperating adds procedures, console stop requests, console readiness, and settings, which an agent that does not
// know them must refuse instead of leaving out. Such a manifest may also have everything that earlier formats add.
const FormatOperating = 5

const (
	// ProcedureInstall names the procedure that produces the application's own files.
	ProcedureInstall = "install"

	// ProcedureUpgrade names the procedure that changes live data before a release starts.
	ProcedureUpgrade = "upgrade"
)

// ReadyConsole is the readiness kind that waits for a line of the application's output.
const ReadyConsole = "console"

// Procedure is a program that runs to its end in a container of its own.
type Procedure struct {
	// Image is the workload's own when it is empty.
	Image string `json:"image,omitempty"`

	// Command replaces the entry point of the image. With a script, it is the shell and its options, which default to
	// /bin/sh when omitted.
	Command []string `json:"command,omitempty"`

	// Script is passed to the shell as one argument. References to variables in it are not replaced, because a value
	// could then change the program. The environment supplies values instead.
	Script string `json:"script,omitempty"`

	// User is a numeric user, or user and group joined by a colon. An empty user follows the workload's user when the
	// procedure uses the workload's image; otherwise the image's own user applies.
	User string `json:"user,omitempty"`

	Environment map[string]string `json:"environment,omitempty"`

	// Mount is where the files appear. It is the workload's own when it is empty.
	Mount string `json:"mount,omitempty"`

	// Limits apply to this container alone. They are those of the application when none is set. CPUMillis is in
	// millicores, consistent with the workload's limits.
	Limits Limits `json:"limits,omitzero"`

	// TimeoutSeconds is ProcedureTimeout when it is zero.
	TimeoutSeconds int `json:"timeoutSeconds,omitempty"`

	// Repeatable says that running an upgrade again after an unknown outcome does no harm. An installation always
	// starts with an empty directory, so it needs no such promise.
	Repeatable bool `json:"repeatable,omitempty"`
}

// ProcedureTimeout is the time limit in seconds of a procedure that sets none.
const ProcedureTimeout = 1800

// Halt says how the application is asked to stop. An empty one sends the image's own stop signal.
type Halt struct {
	// Input is one line for the application's console.
	Input string `json:"input,omitempty"`

	// Signal replaces the image's stop signal, as in SIGINT.
	Signal string `json:"signal,omitempty"`
}

// ListProcedures returns every procedure name in the order a deployment passes them.
func ListProcedures() []string {
	return []string{ProcedureInstall, ProcedureUpgrade}
}

// UsesOperating reports whether the workload needs FormatOperating.
func (workload Workload) UsesOperating() bool {
	return workload.Install != nil || workload.Upgrade != nil || workload.Stop != (Halt{}) ||
		workload.Readiness.Kind == ReadyConsole || len(workload.Settings) > 0
}

// SelectProcedure returns a complete copy of one procedure, or nil. Fields that it leaves to the workload are filled in.
func (workload Workload) SelectProcedure(name string) *Procedure {
	source := workload.Install

	if name == ProcedureUpgrade {
		source = workload.Upgrade
	}

	if source == nil {
		return nil
	}

	procedure := *source
	procedure.Command = slices.Clone(procedure.Command)
	procedure.Environment = maps.Clone(procedure.Environment)

	if procedure.Image == "" {
		procedure.Image = workload.Image

		if procedure.User == "" {
			procedure.User = workload.User
		}
	}

	if procedure.Limits == (Limits{}) {
		procedure.Limits = Limits{
			MemoryBytes: workload.MemoryLimit(),
			SwapBytes:   workload.Limits.SwapBytes,
			CPUMillis:   workload.ProcessorLimit(),
			Processes:   workload.Limits.Processes,
		}
	}

	if name == ProcedureInstall && procedure.Limits.DiskBytes == 0 {
		procedure.Limits.DiskBytes = workload.Limits.DiskBytes
	}

	if procedure.Mount == "" {
		procedure.Mount = workload.Mount
	}

	if procedure.TimeoutSeconds == 0 {
		procedure.TimeoutSeconds = ProcedureTimeout
	}

	if procedure.Script != "" {
		if len(procedure.Command) == 0 {
			procedure.Command = []string{"/bin/sh"}
		}

		procedure.Command = append(procedure.Command, "-c", procedure.Script)
	}

	return &procedure
}
