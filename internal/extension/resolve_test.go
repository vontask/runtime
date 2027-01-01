package extension_test

import (
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/extension"
)

func release(id, version string, dependencies map[string]string) extension.PackageRelease {
	return extension.PackageRelease{ID: id, Version: version, Dependencies: dependencies}
}

func TestResolvePicksHighestMatchingVersions(t *testing.T) {
	available := []extension.PackageRelease{
		release("acme/app", "1.0.0", map[string]string{"acme/lib": "^1.0.0"}),
		release("acme/app", "1.2.0", map[string]string{"acme/lib": "^1.0.0"}),
		release("acme/app", "2.0.0", map[string]string{"acme/lib": "^2.0.0"}),
		release("acme/lib", "1.0.0", nil),
		release("acme/lib", "1.4.0", nil),
		release("acme/lib", "2.0.0", nil),
		release("acme/ui", "0.3.0", nil),
	}

	resolution, err := extension.Resolve(available, []extension.Requirement{
		{ID: "acme/app", Range: "^1.0.0"},
		{ID: "acme/ui", Range: "~0.3.0"},
	})

	if err != nil {
		t.Fatal(err)
	}

	got := resolution.Packages
	want := []extension.ResolvedPackage{
		{ID: "acme/app", Version: "1.2.0"},
		{ID: "acme/lib", Version: "1.4.0"},
		{ID: "acme/ui", Version: "0.3.0"},
	}

	if len(got) != len(want) {
		t.Fatalf("resolution = %+v", got)
	}

	for index := range want {
		if got[index] != want[index] {
			t.Errorf("package %d = %+v, want %+v", index, got[index], want[index])
		}
	}
}

func TestResolveBacktracksOnDependencyConflict(t *testing.T) {
	available := []extension.PackageRelease{
		release("acme/app", "2.0.0", map[string]string{"acme/lib": ">=2.0.0"}),
		release("acme/app", "1.0.0", map[string]string{"acme/lib": "^1.0.0"}),
		release("acme/lib", "1.5.0", nil),
		release("acme/lib", "2.1.0", nil),
	}

	resolution, err := extension.Resolve(available, []extension.Requirement{
		{ID: "acme/app", Range: "*"},
		{ID: "acme/lib", Range: "^1.0.0"},
	})

	if err != nil {
		t.Fatal(err)
	}

	if len(resolution.Packages) != 2 ||
		resolution.Packages[0] != (extension.ResolvedPackage{ID: "acme/app", Version: "1.0.0"}) ||
		resolution.Packages[1] != (extension.ResolvedPackage{ID: "acme/lib", Version: "1.5.0"}) {
		t.Errorf("resolution = %+v", resolution.Packages)
	}
}

func TestResolveExplainsMissingConflictAndCycle(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		_, err := extension.Resolve([]extension.PackageRelease{
			release("acme/app", "1.0.0", map[string]string{"acme/missing": "^1.0.0"}),
		}, []extension.Requirement{{ID: "acme/app", Range: "^1.0.0"}})

		var failure *extension.ResolutionError

		if !errors.As(err, &failure) || failure.Code != "missing" ||
			!strings.Contains(failure.Message, "acme/missing") ||
			!strings.Contains(failure.Message, "acme/app@1.0.0") {
			t.Errorf("missing error: %+v", err)
		}
	})

	t.Run("conflict", func(t *testing.T) {
		_, err := extension.Resolve([]extension.PackageRelease{
			release("acme/a", "1.0.0", map[string]string{"acme/lib": "^1.0.0"}),
			release("acme/b", "1.0.0", map[string]string{"acme/lib": "^2.0.0"}),
			release("acme/lib", "1.2.0", nil),
			release("acme/lib", "2.2.0", nil),
		}, []extension.Requirement{{ID: "acme/a", Range: "^1.0.0"}, {ID: "acme/b", Range: "^1.0.0"}})

		var failure *extension.ResolutionError

		if !errors.As(err, &failure) || failure.Code != "conflict" ||
			!strings.Contains(failure.Message, "acme/lib") ||
			!strings.Contains(failure.Message, "^1.0.0") ||
			!strings.Contains(failure.Message, "^2.0.0") ||
			!strings.Contains(failure.Message, "acme/a@1.0.0") ||
			!strings.Contains(failure.Message, "acme/b@1.0.0") {
			t.Errorf("conflict error: %+v", err)
		}
	})

	t.Run("root conflict", func(t *testing.T) {
		_, err := extension.Resolve([]extension.PackageRelease{
			release("acme/lib", "1.0.0", nil),
			release("acme/lib", "2.0.0", nil),
		}, []extension.Requirement{{ID: "acme/lib", Range: "^1.0.0"}, {ID: "acme/lib", Range: "^2.0.0"}})

		var failure *extension.ResolutionError

		if !errors.As(err, &failure) || failure.Code != "conflict" ||
			!strings.Contains(failure.Message, "the installation requires ^1.0.0") ||
			!strings.Contains(failure.Message, "the installation requires ^2.0.0") {
			t.Errorf("root conflict error: %+v", err)
		}
	})

	t.Run("cycle", func(t *testing.T) {
		_, err := extension.Resolve([]extension.PackageRelease{
			release("acme/a", "1.0.0", map[string]string{"acme/b": "^1.0.0"}),
			release("acme/b", "1.0.0", map[string]string{"acme/a": "^1.0.0"}),
		}, []extension.Requirement{{ID: "acme/a", Range: "^1.0.0"}})

		var failure *extension.ResolutionError

		if !errors.As(err, &failure) || failure.Code != "conflict" ||
			!strings.Contains(failure.Message, "cycle") ||
			!strings.Contains(failure.Message, "acme/a") ||
			!strings.Contains(failure.Message, "acme/b") {
			t.Errorf("cycle error: %+v", err)
		}
	})
}

func TestResolveRefusesInvalidAndPathologicalInput(t *testing.T) {
	if _, err := extension.Resolve([]extension.PackageRelease{
		release("acme/a", "1.0.0", nil),
		release("acme/a", "1.0.0", nil),
	}, nil); err == nil {
		t.Error("duplicate release accepted")
	}

	if _, err := extension.Resolve([]extension.PackageRelease{
		release("not-valid", "1.0.0", nil),
	}, nil); err == nil {
		t.Error("invalid package id accepted")
	}

	if _, err := extension.Resolve([]extension.PackageRelease{
		release("acme/a", "1.0.0", map[string]string{"acme/b": "bad range"}),
	}, nil); err == nil {
		t.Error("invalid dependency range accepted")
	}

	many := make([]extension.PackageRelease, 5_001)

	for index := range many {
		many[index] = release("acme/p"+strings.Repeat("x", index%5), "1.0.0", nil)
	}

	if _, err := extension.Resolve(many, nil); err == nil {
		t.Error("oversized input accepted")
	}

	// A wide choice of versions for a package required with an impossible leaf keeps backtracking bounded.
	available := []extension.PackageRelease{}

	for index := 0; index < 120; index++ {
		available = append(available, release("acme/a", "1.0."+strconv.Itoa(index), map[string]string{"acme/leaf": "^2.0.0"}))
	}

	available = append(available, release("acme/leaf", "1.0.0", nil))

	_, err := extension.Resolve(available, []extension.Requirement{{ID: "acme/a", Range: "*"}, {ID: "acme/leaf", Range: "^2.0.0"}})

	if err == nil {
		t.Error("unsatisfiable leaf accepted")
	}
}
