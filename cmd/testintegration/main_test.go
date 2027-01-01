package main

import (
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
