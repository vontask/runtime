// Command testintegration runs the untagged Go tests, isolating the timing-sensitive group graph test from other
// packages so background work cannot distort its thresholds.
package main

import (
	"fmt"
	"os"
	"os/exec"
)

const benchmark = "^TestLargeGroupGraphsResolveQuickly$"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "testintegration:", err)

		os.Exit(1)
	}
}

func run(arguments []string) error {
	failed := false

	for _, step := range plan(arguments) {
		cmd := exec.Command("go", step...)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		cmd.Stdin = os.Stdin

		if err := cmd.Run(); err != nil {
			fmt.Fprintf(os.Stderr, "go %v: %v\n", step, err)

			failed = true
		}
	}

	if failed {
		return fmt.Errorf("integration tests failed")
	}

	return nil
}

func plan(arguments []string) [][]string {
	if len(arguments) > 0 {
		return [][]string{append([]string{"test", "-count=1", "-timeout=20m"}, arguments...)}
	}

	return [][]string{
		{"test", "-count=1", "-timeout=20m", "-skip", benchmark, "./..."},
		{"test", "-count=1", "-timeout=20m", "-run", benchmark, "./internal/control/server"},
	}
}
