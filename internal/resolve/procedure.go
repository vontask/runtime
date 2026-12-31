package resolve

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/vontask/runtime/internal/release"
)

const (
	// maxScript stays below what Linux accepts as one argument of a program.
	maxScript = 64 << 10

	maxPattern = 500
)

var signalPattern = regexp.MustCompile(`^SIG[A-Z][A-Z0-9]{1,9}$`)

// collectProcedureReferences adds the variables that the environments of procedures name.
func collectProcedureReferences(places map[string][]string, workload release.Workload) {
	for _, name := range release.ListProcedures() {
		procedure := workload.SelectProcedure(name)

		if procedure == nil {
			continue
		}

		for key, value := range procedure.Environment {
			for _, reference := range Scan([]byte(value)) {
				path := "workload:" + name + ".environment." + key

				places[reference.Name] = append(places[reference.Name], path)
			}
		}
	}
}

func checkProcedureRules(workload release.Workload) []string {
	var problems []string

	for _, name := range release.ListProcedures() {
		procedure := workload.Install

		if name == release.ProcedureUpgrade {
			procedure = workload.Upgrade
		}

		if procedure == nil {
			continue
		}

		// These rules also apply to the application itself and read the same.
		shared := checkProcessRules(release.Workload{
			Image: procedure.Image, Command: procedure.Command, User: procedure.User, Environment: procedure.Environment,
		})

		shared = append(shared, checkLimitRules(release.Workload{Limits: procedure.Limits})...)

		for _, problem := range shared {
			problems = append(problems, name+"."+problem)
		}

		report := func(reason string) {
			problems = append(problems, name+"."+reason)
		}

		checkProcedureFields(*procedure, workload, report)

		if name == release.ProcedureInstall && procedure.Repeatable {
			report("repeatable has no meaning, because every installation starts with an empty directory")
		}

		if name == release.ProcedureUpgrade && procedure.Limits.DiskBytes != 0 {
			report("limits.diskBytes applies only to an installation")
		}

		if name == release.ProcedureUpgrade && procedure.Mount != "" {
			report("mount cannot differ from the workload's, because the volumes keep their places")
		}
	}

	return problems
}

func checkProcedureFields(procedure release.Procedure, workload release.Workload, report func(reason string)) {
	if len(procedure.Command) == 0 && procedure.Script == "" {
		report("command or script is required")
	}

	if len(procedure.Script) > maxScript || strings.ContainsRune(procedure.Script, 0) {
		report(fmt.Sprintf("script must not contain a null character or more than %d bytes", maxScript))
	}

	if procedure.Mount != "" && !validMountPath(procedure.Mount) {
		report("mount must be an absolute, normalised path below the root")
	}

	if procedure.Mount == "" && workload.Mount == "" {
		report("mount is required, because the workload has none")
	}

	if procedure.Limits.IOWeight != 0 {
		report("limits.ioWeight applies only to the application")
	}

	if !withinTimeRange(procedure.TimeoutSeconds) {
		report(fmt.Sprintf("timeoutSeconds must be between 0 and %d", maxSeconds))
	}
}

func checkStopRules(stop release.Halt) []string {
	var problems []string

	if stop.Input != "" && stop.Signal != "" {
		problems = append(problems, "stop takes either input or signal")
	}

	if len(stop.Input) > maxInput || hasControlCharacter(stop.Input) {
		problems = append(problems, fmt.Sprintf("stop.input must be one line of at most %d characters", maxInput))
	}

	if stop.Signal != "" && !signalPattern.MatchString(stop.Signal) {
		problems = append(problems, "stop.signal must be a signal name, as in SIGINT")
	}

	return problems
}

func checkPatternRules(readiness release.Readiness) []string {
	if readiness.Kind != release.ReadyConsole {
		if readiness.Pattern != "" {
			return []string{"readiness.pattern needs the kind console"}
		}

		return nil
	}

	if _, err := regexp.Compile(readiness.Pattern); readiness.Pattern == "" || len(readiness.Pattern) > maxPattern ||
		err != nil {
		return []string{
			fmt.Sprintf("readiness.pattern must be a valid regular expression of at most %d characters", maxPattern),
		}
	}

	return nil
}
