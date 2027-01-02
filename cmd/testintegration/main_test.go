package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestPlanIsolatesBenchmarkOnlyForDefaultSuite(t *testing.T) {
	plan := plan(nil)

	if len(plan) != 2 {
		t.Fatalf("plan has %d steps, want 2", len(plan))
	}

	first, second := plan[0], plan[1]
	if !slices.Contains(first, "-skip") || !slices.Contains(first, benchmark) || first[len(first)-1] != "./..." {
		t.Errorf("first step = %v", first)
	}

	if !slices.Contains(second, "-run") || !slices.Contains(second, benchmark) ||
		second[len(second)-1] != "./internal/control/server" {
		t.Errorf("second step = %v", second)
	}

	if slices.Contains(second, "./...") {
		t.Errorf("second step = %v, want only the server package", second)
	}
}

func TestPlanKeepsExplicitArguments(t *testing.T) {
	plan := plan([]string{"./internal/asset", "-run", "TestRemoteStore"})

	if len(plan) != 1 {
		t.Fatalf("plan has %d steps, want 1", len(plan))
	}

	want := []string{"test", "-count=1", "-timeout=20m", "./internal/asset", "-run", "TestRemoteStore"}
	if !slices.Equal(plan[0], want) {
		t.Errorf("step = %v, want %v", plan[0], want)
	}
}

func TestPartsRunEveryPackageExactlyOnce(t *testing.T) {
	// The last one stands for a package that nobody has measured yet.
	packages := []string{module + "internal/added/later"}

	for name := range weights {
		packages = append(packages, module+name)
	}

	slices.Sort(packages)

	for total := 1; total <= 5; total++ {
		seen := make([]string, 0, len(packages))

		for _, part := range divide(packages, total) {
			if len(part) == 0 {
				t.Errorf("one of %d parts is empty", total)
			}

			seen = append(seen, part...)
		}

		slices.Sort(seen)

		if !slices.Equal(seen, packages) {
			t.Errorf("%d parts run %v, want %v", total, seen, packages)
		}
	}
}

func TestPartsDoNotDependOnTheOrderOfPackages(t *testing.T) {
	packages := []string{"a", "b", "c", module + "internal/agent", module + "internal/updater"}
	want := divide(packages, 2)

	slices.Reverse(packages)

	got := divide(packages, 2)

	if !slices.EqualFunc(got, want, slices.Equal) {
		t.Errorf("parts = %v, want %v", got, want)
	}
}

func TestPartitionIsolatesBenchmarkInOnePart(t *testing.T) {
	isolated := 0

	for _, text := range []string{"1/2", "2/2"} {
		steps, err := partition([]string{text})

		if err != nil {
			t.Fatal(err)
		}

		if !slices.Contains(steps[0], "-skip") || !slices.Contains(steps[0], benchmark) {
			t.Errorf("first step of %s = %v, want it to skip the timing test", text, steps[0])
		}

		if len(steps) == 2 {
			isolated++

			if !slices.Equal(steps[1], plan(nil)[1]) {
				t.Errorf("second step of %s = %v, want only the timing test", text, steps[1])
			}
		}
	}

	if isolated != 1 {
		t.Errorf("%d parts run the timing test, want 1", isolated)
	}
}

func TestPartitionRejectsOtherValues(t *testing.T) {
	for _, arguments := range [][]string{
		nil, {""}, {"1"}, {"0/2"}, {"3/2"}, {"-1/2"}, {"1/0"}, {"a/b"}, {"1/2/3"}, {"1/2", "./..."},
	} {
		if steps, err := partition(arguments); err == nil {
			t.Errorf("partition(%q) = %v, want an error", arguments, steps)
		}
	}
}

func TestWeightsNameExistingPackages(t *testing.T) {
	for name := range weights {
		if _, err := os.Stat(filepath.Join("..", "..", filepath.FromSlash(name))); err != nil {
			t.Errorf("weight for %s: %v", name, err)
		}
	}
}
