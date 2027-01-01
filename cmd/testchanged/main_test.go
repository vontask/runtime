package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPlanMapsChangedFiles(t *testing.T) {
	root, err := filepath.Abs("../..")

	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name    string
		files   []string
		want    []string
		avoid   []string
		kinds   []string
		checks  int
		reasons []string
	}{
		{
			name:   "changed Go package and direct consumers",
			files:  []string{"internal/patch/patch.go"},
			want:   []string{"go test -short", " ./internal/patch", " ./internal/control/configuration"},
			avoid:  []string{"./...", "-tags=e2e", "vitest", "playwright"},
			kinds:  []string{"go"},
			checks: 1,
		},
		{
			name:   "feature source selects importing unit tests and visual suite",
			files:  []string{"web/src/features/loop/loop-text.ts"},
			want:   []string{"pnpm -C web exec vitest run", "tests/unit/loop.test.ts", "pnpm -C web test:visual"},
			avoid:  []string{"-tags=e2e", "go test"},
			kinds:  []string{"web", "visual"},
			checks: 2,
		},
		{
			name:   "single visual spec",
			files:  []string{"web/tests/visual/accessibility.spec.ts"},
			want:   []string{"playwright test accessibility.spec.ts"},
			avoid:  []string{"test:visual", "screens.spec.ts", "vitest"},
			kinds:  []string{"visual"},
			checks: 1,
		},
		{
			name:   "end-to-end test change",
			files:  []string{"test/e2e/dashboard_test.go"},
			want:   []string{"go test -count=1 -timeout=30m -tags=e2e ./test/e2e/..."},
			avoid:  []string{"-short", "playwright", "vitest"},
			kinds:  []string{"e2e"},
			checks: 1,
		},
		{
			name:   "shared contract widens every suite",
			files:  []string{"api/openapi.yaml"},
			want:   []string{"go run ./cmd/testintegration", "pnpm -C web test", "pnpm -C web test:visual", "-tags=e2e ./test/e2e/..."},
			kinds:  []string{"go", "web", "visual", "e2e"},
			checks: 4,
		},
		{
			name:   "shared test infrastructure widens Go integration and end-to-end",
			files:  []string{"internal/control/controltest/controltest.go"},
			want:   []string{"go run ./cmd/testintegration", "-tags=e2e ./test/e2e/..."},
			avoid:  []string{"-short", "vitest", "playwright"},
			kinds:  []string{"go", "e2e"},
			checks: 2,
		},
		{
			name:   "shared web source widens dashboard suites",
			files:  []string{"web/src/ui/button.tsx"},
			want:   []string{"pnpm -C web test", "pnpm -C web test:visual"},
			avoid:  []string{"vitest run", "-tags=e2e", "go test"},
			kinds:  []string{"web", "visual"},
			checks: 2,
		},
		{
			name:   "dashboard SDK counts as dashboard source",
			files:  []string{"sdk/dashboard/src/protocol.ts"},
			want:   []string{"pnpm -C web test", "pnpm -C web test:visual"},
			avoid:  []string{"go test", "vitest run", "-tags=e2e"},
			kinds:  []string{"web", "visual"},
			checks: 2,
		},
		{
			name:  "extension examples run their focused backend and archive checks",
			files: []string{"examples/extensions/operations/backend/main.go"},
			want: []string{
				"go -C examples/extensions/maintenance-notes/backend test -count=1 -timeout=2m ./...",
				"go -C examples/extensions/operations/backend test -count=1 -timeout=2m ./...",
				"go test -count=1 -timeout=3m ./internal/command -run TestExamplePackagesPackAndInspect",
			},
			avoid:  []string{"go test -short ./...", "pnpm -C web test", "-tags=e2e"},
			kinds:  []string{"examples", "examples", "examples"},
			checks: 3,
		},
		{
			name:  "extension scaffolding templates run the command package tests",
			files: []string{"internal/command/extensiontemplates/theme/manifest.json"},
			want: []string{
				"go test -short ./internal/command",
			},
			avoid:  []string{"go test -short ./...", "pnpm -C web test"},
			kinds:  []string{"go"},
			checks: 1,
		},
		{
			name:   "unknown path falls back to fast Go and dashboard checks",
			files:  []string{"mystery.bin"},
			want:   []string{"go test -short ./...", "pnpm -C web test"},
			avoid:  []string{"-timeout=20m", "test:visual", "-tags=e2e"},
			kinds:  []string{"go", "web"},
			checks: 2,
		},
		{
			name:   "documentation only",
			files:  []string{"+docs/development-workflow.md"},
			checks: 0,
		},
		{
			name:   "task configuration widens every suite",
			files:  []string{"Taskfile.yml"},
			want:   []string{"go run ./cmd/testintegration", "pnpm -C web test", "pnpm -C web test:visual", "-tags=e2e ./test/e2e/..."},
			kinds:  []string{"go", "web", "visual", "e2e"},
			checks: 4,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sel, err := plan(root, tc.files)

			if err != nil {
				t.Fatal(err)
			}

			checks, err := commands(sel, options{only: map[string]bool{}})

			if err != nil {
				t.Fatal(err)
			}

			if len(checks) != tc.checks {
				t.Fatalf("got %d checks, want %d: %+v", len(checks), tc.checks, checks)
			}

			lines := []string{}
			kinds := []string{}

			for _, item := range checks {
				lines = append(lines, line(item))
				kinds = append(kinds, item.kind)
			}

			joined := strings.Join(lines, "\n")

			for _, expected := range tc.want {
				if !strings.Contains(joined, expected) {
					t.Errorf("missing %q in:\n%s", expected, joined)
				}
			}

			for _, unwanted := range tc.avoid {
				if strings.Contains(joined, unwanted) {
					t.Errorf("unexpected %q in:\n%s", unwanted, joined)
				}
			}

			for index, kind := range tc.kinds {
				if index >= len(kinds) || kinds[index] != kind {
					t.Errorf("kinds = %v, want prefix %v", kinds, tc.kinds)

					break
				}
			}
		})
	}
}

func TestOnlyAndPassedArgumentsNarrowCommands(t *testing.T) {
	root, err := filepath.Abs("../..")

	if err != nil {
		t.Fatal(err)
	}

	sel, err := plan(root, []string{"internal/patch/patch.go"})

	if err != nil {
		t.Fatal(err)
	}

	opts, err := parse([]string{"--dry-run", "--only", "go", "-run", "TestMergeDocuments"})

	if err != nil {
		t.Fatal(err)
	}

	checks, err := commands(sel, opts)

	if err != nil {
		t.Fatal(err)
	}

	if len(checks) != 1 {
		t.Fatalf("got %d checks, want 1", len(checks))
	}

	text := line(checks[0])

	if !strings.Contains(text, "-run TestMergeDocuments") || !strings.Contains(text, "./internal/patch") {
		t.Fatalf("unexpected command %q", text)
	}

	opts, err = parse([]string{"--only", "web", "-run", "TestMergeDocuments"})

	if err != nil {
		t.Fatal(err)
	}

	if _, err := commands(sel, opts); err == nil {
		t.Fatal("expected error when a Go argument has no selected Go check")
	}
}

func TestParseRejectsUnknownFlags(t *testing.T) {
	if _, err := parse([]string{"--unknown"}); err == nil {
		t.Fatal("expected error for unknown flag")
	}

	if _, err := parse([]string{"--only", "bogus"}); err == nil {
		t.Fatal("expected error for unknown check")
	}
}

func TestCollectReadsInitialDetachedAndBaseChanges(t *testing.T) {
	root := t.TempDir()
	runGit := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = root

		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, output)
		}
	}

	runGit("init", "-q")
	runGit("config", "user.email", "test@example.com")
	runGit("config", "user.name", "Test")

	if err := os.WriteFile(filepath.Join(root, "staged.txt"), []byte("staged"), 0o644); err != nil {
		t.Fatal(err)
	}

	runGit("add", "staged.txt")

	if err := os.WriteFile(filepath.Join(root, "untracked.txt"), []byte("untracked"), 0o644); err != nil {
		t.Fatal(err)
	}

	initial, err := collect(root, "")

	if err != nil {
		t.Fatal(err)
	}

	if strings.Join(initial, ",") != "staged.txt,untracked.txt" {
		t.Fatalf("initial changes = %v", initial)
	}

	runGit("commit", "-q", "-m", "initial")

	if err := os.WriteFile(filepath.Join(root, "staged.txt"), []byte("changed"), 0o644); err != nil {
		t.Fatal(err)
	}

	runGit("checkout", "-q", "--detach", "HEAD")

	detached, err := collect(root, "")

	if err != nil {
		t.Fatal(err)
	}

	if strings.Join(detached, ",") != "staged.txt,untracked.txt" {
		t.Fatalf("detached changes = %v", detached)
	}

	runGit("commit", "-q", "-am", "second")

	base, err := collect(root, "HEAD~1")

	if err != nil {
		t.Fatal(err)
	}

	if strings.Join(base, ",") != "staged.txt,untracked.txt" {
		t.Fatalf("base changes = %v", base)
	}
}
