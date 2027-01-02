// Command testintegration runs the untagged Go tests, isolating the timing-sensitive group graph test from other
// packages so background work cannot distort its thresholds. With `-part 1/2` it runs one of two parts, which together
// run every package exactly once. Any other arguments go to `go test` unchanged.
package main

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
)

const (
	benchmark = "^TestLargeGroupGraphsResolveQuickly$"

	module  = "github.com/vontask/runtime/"
	graphs  = "./internal/control/server"
	untimed = 2
)

// weights holds how many seconds the slow packages took in continuous integration. They only balance the parts and
// start the slowest packages first. A package that is missing here counts as quick, and it still runs.
var weights = map[string]int{
	"internal/agent":                 381,
	"internal/updater":               337,
	"internal/control/server":        267,
	"internal/control/transfers":     255,
	"internal/control/governance":    170,
	"internal/control/loop":          163,
	"internal/control/sessions":      162,
	"internal/control/storage":       135,
	"internal/control/relocation":    106,
	"internal/control/backups":       74,
	"internal/control/assets":        71,
	"internal/control/fleet":         69,
	"internal/control/configuration": 59,
	"internal/mcp":                   45,
	"internal/control/imports":       27,
	"internal/control/webhooks":      23,
	"internal/agent/files":           23,
	"internal/control/audit":         22,
	"internal/control/updates":       20,
	"cmd/runtime-server":             19,
	"internal/control/discovery":     18,
	"internal/control/mirrors":       16,
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "testintegration:", err)

		os.Exit(1)
	}
}

func run(arguments []string) error {
	steps := plan(arguments)

	if len(arguments) > 0 && arguments[0] == "-part" {
		selected, err := partition(arguments[1:])

		if err != nil {
			return err
		}

		steps = selected
	}

	failed := false

	for _, step := range steps {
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
		{"test", "-count=1", "-timeout=20m", "-run", benchmark, graphs},
	}
}

// partition plans the part that arguments such as `1/2` name. The timing test follows the other packages of its part.
func partition(arguments []string) ([][]string, error) {
	if len(arguments) != 1 {
		return nil, errors.New("-part takes one value such as 1/2 and no other arguments")
	}

	part, total, err := position(arguments[0])

	if err != nil {
		return nil, err
	}

	command := exec.Command("go", "list", module+"...")
	command.Stderr = os.Stderr

	output, err := command.Output()

	if err != nil {
		return nil, fmt.Errorf("list packages: %w", err)
	}

	packages := strings.Fields(string(output))

	if len(packages) < total {
		return nil, fmt.Errorf("%d packages cannot fill %d parts", len(packages), total)
	}

	members := divide(packages, total)[part-1]
	steps := [][]string{append([]string{"test", "-count=1", "-timeout=20m", "-skip", benchmark}, members...)}

	if slices.Contains(members, module+strings.TrimPrefix(graphs, "./")) {
		steps = append(steps, plan(nil)[1])
	}

	return steps, nil
}

func position(text string) (int, int, error) {
	before, after, _ := strings.Cut(text, "/")
	part, partError := strconv.Atoi(before)
	total, totalError := strconv.Atoi(after)

	if err := errors.Join(partError, totalError); err != nil {
		return 0, 0, fmt.Errorf("read part %q: %w", text, err)
	}

	if part < 1 || part > total {
		return 0, 0, fmt.Errorf("part %q is not between 1/%d and %d/%d", text, total, total, total)
	}

	return part, total, nil
}

// divide gives every package to exactly one part, the slowest first and each to the part with the least work so far.
// The result depends only on the packages and the number of parts, so separate machines agree on it.
func divide(packages []string, total int) [][]string {
	ordered := slices.Clone(packages)

	slices.SortFunc(ordered, func(left, right string) int {
		return cmp.Or(cmp.Compare(weigh(right), weigh(left)), strings.Compare(left, right))
	})

	parts := make([][]string, total)
	loads := make([]int, total)

	for _, name := range ordered {
		lightest := slices.Index(loads, slices.Min(loads))

		parts[lightest] = append(parts[lightest], name)
		loads[lightest] += weigh(name)
	}

	return parts
}

func weigh(name string) int {
	if seconds, known := weights[strings.TrimPrefix(name, module)]; known {
		return seconds
	}

	return untimed
}
