// Command testchanged maps working tree changes to the smallest useful verification plan and runs it
// sequentially. Run it from the repository root, normally through Task.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

var importPattern = regexp.MustCompile(`(?m)(?:from\s+|import\s*\(\s*|^import\s+)["']([^"']+)["']`)

type options struct {
	dry    bool
	base   string
	only   map[string]bool
	passed []string
}

type selection struct {
	files   []string
	entries map[string][]string
	notes   []string
}

type check struct {
	kind    string
	name    string
	args    []string
	reasons []string
}

type listed struct {
	Path   string   `json:"ImportPath"`
	Dir    string   `json:"Dir"`
	Deps   []string `json:"Imports"`
	Tests  []string `json:"TestImports"`
	XTests []string `json:"XTestImports"`
}

type gopkg struct {
	path    string
	pattern string
	dir     string
	imports []string
	tests   []string
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "testchanged:", err)
		os.Exit(1)
	}
}

func run(arguments []string) error {
	opts, err := parse(arguments)

	if err != nil {
		return err
	}

	root, err := os.Getwd()

	if err != nil {
		return err
	}

	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		return errors.New("run from the repository root, where go.mod is")
	}

	files, err := collect(root, opts.base)

	if err != nil {
		return err
	}

	sel, err := plan(root, files)

	if err != nil {
		return err
	}

	checks, err := commands(sel, opts)

	if err != nil {
		return err
	}

	display(sel, checks)

	if opts.dry {
		return nil
	}

	if len(checks) == 0 {
		return nil
	}

	return execute(root, checks)
}

func parse(arguments []string) (options, error) {
	opts := options{only: map[string]bool{}}

	for index := 0; index < len(arguments); index++ {
		arg := arguments[index]

		switch {
		case arg == "--":
			opts.passed = append(opts.passed, arguments[index+1:]...)

			continue
		case arg == "--dry-run":
			opts.dry = true

			continue
		case arg == "--base" || strings.HasPrefix(arg, "--base="):
			value := strings.TrimPrefix(arg, "--base=")

			if arg == "--base" {
				index++

				if index >= len(arguments) {
					return opts, errors.New("--base requires a revision")
				}

				value = arguments[index]
			}

			if value == "" {
				return opts, errors.New("--base requires a revision")
			}

			opts.base = value

			continue
		case arg == "--only" || strings.HasPrefix(arg, "--only="):
			value := strings.TrimPrefix(arg, "--only=")

			if arg == "--only" {
				index++

				if index >= len(arguments) {
					return opts, errors.New("--only requires a comma-separated list of checks")
				}

				value = arguments[index]
			}

			for _, item := range strings.Split(value, ",") {
				kind := strings.TrimSpace(item)

				if kind == "" {
					continue
				}

				if !valid(kind) {
					return opts, fmt.Errorf("unknown check %q in --only", kind)
				}

				opts.only[kind] = true
			}

			continue
		case strings.HasPrefix(arg, "--"):
			return opts, fmt.Errorf("unknown flag %q", arg)
		default:
			opts.passed = append(opts.passed, arg)
		}
	}

	return opts, nil
}

func valid(kind string) bool {
	switch kind {
	case "go", "web", "visual", "e2e", "panel", "examples":
		return true
	}

	return false
}

func collect(root, base string) ([]string, error) {
	status, err := git(root, "status", "--porcelain=v1", "-z", "--untracked-files=all")

	if err != nil {
		return nil, err
	}

	seen := map[string]bool{}
	files := []string{}
	records := strings.Split(status, "\x00")

	for index := 0; index < len(records); index++ {
		entry := records[index]

		if len(entry) < 4 {
			continue
		}

		code := entry[:2]
		name := strings.TrimPrefix(entry[3:], " ")

		if name != "" {
			seen[normalise(name)] = true
		}

		if strings.ContainsAny(code, "RC") && index+1 < len(records) {
			index++

			old := strings.TrimPrefix(records[index], " ")

			if old != "" {
				seen[normalise(old)] = true
			}
		}
	}

	if base != "" {
		merge, err := git(root, "merge-base", base, "HEAD")

		if err != nil {
			return nil, fmt.Errorf("resolve --base %q: %w", base, err)
		}

		merge = strings.TrimSpace(merge)
		diff, err := git(root, "diff", "--name-only", "-z", merge, "HEAD")

		if err != nil {
			return nil, err
		}

		for _, item := range strings.Split(diff, "\x00") {
			if item != "" {
				seen[normalise(item)] = true
			}
		}
	}

	for file := range seen {
		files = append(files, file)
	}

	sort.Strings(files)

	return files, nil
}

func normalise(value string) string {
	return strings.TrimPrefix(filepath.ToSlash(value), "./")
}

func git(root string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = root

	var out bytes.Buffer
	var errs bytes.Buffer

	cmd.Stdout = &out
	cmd.Stderr = &errs

	if err := cmd.Run(); err != nil {
		message := strings.TrimSpace(errs.String())

		if message == "" {
			message = strings.TrimSpace(out.String())
		}

		if message == "" {
			return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
		}

		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, message)
	}

	return out.String(), nil
}

func plan(root string, files []string) (selection, error) {
	sel := selection{files: files, entries: map[string][]string{}}

	if len(files) == 0 {
		sel.notes = append(sel.notes, "No changed files in the working tree.")

		return sel, nil
	}

	var gopkgs []gopkg
	var edges map[string][]string
	var built bool

	goLoad := func() ([]gopkg, error) {
		if gopkgs != nil {
			return gopkgs, nil
		}

		loaded, err := packages(root)

		if err != nil {
			return nil, err
		}

		gopkgs = loaded

		return gopkgs, nil
	}

	webLoad := func() (map[string][]string, error) {
		if built {
			return edges, nil
		}

		loaded, err := webgraph(root)

		if err != nil {
			return nil, err
		}

		edges = loaded
		built = true

		return edges, nil
	}

	documented := 0

	for _, file := range files {
		if documentation(file) {
			documented++

			continue
		}

		if foundational(&sel, file) {
			continue
		}

		switch {
		case strings.HasPrefix(file, "test/e2e/"):
			record(sel.entries, "e2e", file+" changes the end-to-end suite")
		case strings.HasPrefix(file, "web/tests/live/"), file == "web/playwright.live.config.ts":
			record(sel.entries, "e2e", file+" changes live browser tests run by the end-to-end suite")
		case strings.HasPrefix(file, "test/panel/"), file == "internal/agent/realpanel_test.go":
			record(sel.entries, "panel", file+" changes the tagged panel suite")
		case strings.HasPrefix(file, "web/tests/visual/") && strings.HasSuffix(file, ".spec.ts"):
			spec := strings.TrimPrefix(file, "web/tests/visual/")
			record(sel.entries, "visual:"+spec, file+" changes this visual spec")
		case strings.HasPrefix(file, "web/tests/visual/"):
			record(sel.entries, "visual", file+" changes shared visual fixtures or helpers")
		case strings.HasPrefix(file, "web/tests/unit/"):
			unit(&sel, file)
		case strings.HasPrefix(file, "web/src/"):
			source(&sel, file, webLoad)
		case strings.HasPrefix(file, "web/"):
			record(sel.entries, "web", file+" changes shared dashboard configuration or assets")
			record(sel.entries, "visual", file+" changes shared dashboard configuration or assets")
		case strings.HasPrefix(file, "sdk/dashboard/"):
			record(sel.entries, "web", file+" changes the experimental dashboard SDK")
			record(sel.entries, "visual", file+" changes the experimental dashboard SDK")
		case strings.HasPrefix(file, "examples/extensions/"):
			record(sel.entries, "examples", file+" changes extension example packages")
		case strings.HasPrefix(file, "internal/command/extensiontemplates/"):
			record(sel.entries, "go:./internal/command", file+" changes the extension scaffolding templates")
		case file == "go.mod" || file == "go.sum" || file == "tools/go.mod" || file == "tools/go.sum":
			record(sel.entries, "integration", file+" changes the module graph")
			record(sel.entries, "e2e", file+" changes the module graph")
		case strings.HasPrefix(file, "internal/") || strings.HasPrefix(file, "cmd/") || strings.HasPrefix(file, "sdk/") || strings.HasSuffix(file, ".go"):
			if err := locate(&sel, file, goLoad); err != nil {
				return sel, err
			}
		default:
			record(sel.entries, "go", file+" has no specific mapping; running all fast Go tests")
			record(sel.entries, "web", file+" has no specific mapping; running all dashboard unit tests")
			sel.notes = append(sel.notes, "Unrecognised path "+file+" widened to all fast Go and dashboard unit checks.")
		}
	}

	if documented == len(files) {
		sel.notes = append(sel.notes, "Documentation-only changes need no code checks.")
	}

	return sel, nil
}

func documentation(file string) bool {
	return strings.HasSuffix(file, ".md") || strings.HasSuffix(file, ".mdx") ||
		strings.HasPrefix(file, "docs/") || strings.HasPrefix(file, "+docs/") ||
		strings.HasPrefix(file, "+docs.shared/")
}

func foundational(sel *selection, file string) bool {
	switch {
	case file == "Taskfile.yml" || strings.HasPrefix(file, ".github/workflows/"):
		reason := file + " changes shared verification configuration"
		record(sel.entries, "integration", reason)
		record(sel.entries, "web", reason)
		record(sel.entries, "visual", reason)
		record(sel.entries, "e2e", reason)

		return true
	case file == "api/openapi.yaml" || file == "api/api.go" || file == "api/baseline.json" ||
		file == "api/breaking.yaml" || strings.HasPrefix(file, "api/") ||
		strings.HasPrefix(file, "internal/control/httpapi/generated/") ||
		strings.HasPrefix(file, "web/src/api/generated/"):
		reason := file + " changes the shared API contract or its generated code"
		record(sel.entries, "integration", reason)
		record(sel.entries, "web", reason)
		record(sel.entries, "visual", reason)
		record(sel.entries, "e2e", reason)

		return true
	case strings.HasPrefix(file, "internal/control/database/migrations/"):
		reason := file + " changes database migrations"
		record(sel.entries, "integration", reason)
		record(sel.entries, "e2e", reason)

		return true
	case strings.HasPrefix(file, "internal/control/controltest/") ||
		strings.HasPrefix(file, "internal/control/databasetest/") ||
		strings.HasPrefix(file, "internal/asset/assettest/"):
		reason := file + " changes shared test infrastructure"
		record(sel.entries, "integration", reason)
		record(sel.entries, "e2e", reason)

		return true
	case file == "web/playwright.config.ts":
		record(sel.entries, "visual", file+" changes the visual browser configuration")

		return true
	case file == "web/package.json" || file == "web/pnpm-lock.yaml" || file == "web/vite.config.ts" ||
		file == "web/tsconfig.json" || file == "web/index.html":
		reason := file + " changes shared dashboard configuration"
		record(sel.entries, "web", reason)
		record(sel.entries, "visual", reason)
		record(sel.entries, "e2e", reason)

		return true
	}

	return false
}

func unit(sel *selection, file string) {
	base := path.Base(file)

	if strings.HasSuffix(base, ".test.ts") || strings.HasSuffix(base, ".test.tsx") {
		record(sel.entries, "web:"+strings.TrimPrefix(file, "web/"), file+" is a changed unit test")

		return
	}

	record(sel.entries, "web", file+" changes shared unit test setup")
}

func source(sel *selection, file string, fetch func() (map[string][]string, error)) {
	shared := strings.HasPrefix(file, "web/src/ui/") || strings.HasPrefix(file, "web/src/app/") ||
		strings.HasPrefix(file, "web/src/styles/") || strings.HasPrefix(file, "web/src/api/") ||
		file == "web/src/main.tsx"

	if shared {
		record(sel.entries, "web", file+" changes shared dashboard source")
		record(sel.entries, "visual", file+" changes shared dashboard source")

		return
	}

	record(sel.entries, "visual", file+" changes rendered dashboard source; running the full visual suite")
	edges, err := fetch()

	if err != nil {
		record(sel.entries, "web", file+" import graph unavailable; running all dashboard unit tests")

		return
	}

	deps := depend(edges, file)

	if len(deps) == 0 {
		sel.notes = append(sel.notes, file+" is not imported by a unit test.")

		return
	}

	for _, dep := range deps {
		record(sel.entries, "web:"+strings.TrimPrefix(dep, "web/"), dep+" imports "+file)
	}
}

func locate(sel *selection, file string, fetch func() ([]gopkg, error)) error {
	pkgs, err := fetch()

	if err != nil {
		return err
	}

	reverse := map[string][]string{}

	for _, pkg := range pkgs {
		seen := map[string]bool{}

		for _, list := range [][]string{pkg.imports, pkg.tests} {
			for _, dep := range list {
				if seen[dep] {
					continue
				}

				seen[dep] = true
				reverse[dep] = append(reverse[dep], pkg.pattern)
			}
		}
	}

	owner, found := lookup(pkgs, file)

	if !found {
		record(sel.entries, "go", file+" does not belong to a current Go package; running all fast Go tests")

		return nil
	}

	record(sel.entries, "go:"+owner.pattern, file+" changes package "+owner.dir)

	for _, consumer := range reverse[owner.path] {
		record(sel.entries, "go:"+consumer, consumer+" imports changed package "+owner.path)
	}

	return nil
}

func lookup(pkgs []gopkg, file string) (gopkg, bool) {
	var best gopkg
	longest := -1

	for _, pkg := range pkgs {
		if !inside(file, pkg.dir) {
			continue
		}

		if len(pkg.dir) > longest {
			best = pkg
			longest = len(pkg.dir)
		}
	}

	if longest < 0 {
		return gopkg{}, false
	}

	return best, true
}

func inside(file, dir string) bool {
	if dir == "." || dir == "" {
		return !strings.Contains(file, "/")
	}

	return file == dir || strings.HasPrefix(file, dir+"/")
}

func packages(root string) ([]gopkg, error) {
	cmd := exec.Command("go", "list", "-json", "./...")
	cmd.Dir = root

	var out bytes.Buffer
	var errs bytes.Buffer

	cmd.Stdout = &out
	cmd.Stderr = &errs

	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("go list ./...: %w: %s", err, strings.TrimSpace(errs.String()))
	}

	decoder := json.NewDecoder(&out)
	pkgs := []gopkg{}

	for {
		var item listed

		err := decoder.Decode(&item)

		if errors.Is(err, io.EOF) {
			break
		}

		if err != nil {
			return nil, fmt.Errorf("decode go list: %w", err)
		}

		dir, err := filepath.Rel(root, item.Dir)

		if err != nil {
			return nil, fmt.Errorf("relative package directory: %w", err)
		}

		relative := normalise(dir)
		pattern := "./" + relative

		if relative == "." {
			pattern = "."
		}

		tests := append([]string{}, item.Tests...)
		tests = append(tests, item.XTests...)
		pkgs = append(pkgs, gopkg{
			path:    item.Path,
			pattern: pattern,
			dir:     relative,
			imports: item.Deps,
			tests:   tests,
		})
	}

	sort.Slice(pkgs, func(left, right int) bool {
		return pkgs[left].path < pkgs[right].path
	})

	return pkgs, nil
}

func webgraph(root string) (map[string][]string, error) {
	edges := map[string][]string{}
	dirs := []string{filepath.Join(root, "web", "src"), filepath.Join(root, "web", "tests", "unit")}

	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(current string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}

			if entry.IsDir() {
				return nil
			}

			if !strings.HasSuffix(entry.Name(), ".ts") && !strings.HasSuffix(entry.Name(), ".tsx") {
				return nil
			}

			relative, err := filepath.Rel(root, current)

			if err != nil {
				return err
			}

			from := normalise(relative)
			content, err := os.ReadFile(current)

			if err != nil {
				return err
			}

			for _, match := range importPattern.FindAllStringSubmatch(string(content), -1) {
				target := resolve(root, from, match[1])

				if target != "" {
					edges[target] = append(edges[target], from)
				}
			}

			return nil
		})

		if err != nil {
			return nil, err
		}
	}

	return edges, nil
}

func resolve(root, from, spec string) string {
	var target string

	switch {
	case strings.HasPrefix(spec, "@/"):
		target = path.Join("web/src", strings.TrimPrefix(spec, "@/"))
	case strings.HasPrefix(spec, "."):
		target = path.Join(path.Dir(from), spec)
	default:
		return ""
	}

	candidates := []string{target, target + ".ts", target + ".tsx", target + "/index.ts", target + "/index.tsx"}

	for _, candidate := range candidates {
		info, err := os.Stat(filepath.Join(root, filepath.FromSlash(candidate)))

		if err == nil && !info.IsDir() {
			return candidate
		}
	}

	return ""
}

func depend(edges map[string][]string, start string) []string {
	queue := []string{start}
	seen := map[string]bool{start: true}
	tests := []string{}

	for len(queue) > 0 {
		item := queue[0]
		queue = queue[1:]

		for _, parent := range edges[item] {
			if seen[parent] {
				continue
			}

			seen[parent] = true

			if strings.HasSuffix(parent, ".test.ts") || strings.HasSuffix(parent, ".test.tsx") {
				tests = append(tests, parent)
			}

			queue = append(queue, parent)
		}
	}

	sort.Strings(tests)

	return tests
}

func record(entries map[string][]string, key, reason string) {
	for _, existing := range entries[key] {
		if existing == reason {
			return
		}
	}

	entries[key] = append(entries[key], reason)
}

func commands(sel selection, opts options) ([]check, error) {
	checks := []check{}

	add := func(kind, name string, args []string, reasons []string) {
		if len(opts.only) > 0 && !opts.only[kind] {
			return
		}

		sorted := append([]string{}, reasons...)
		sort.Strings(sorted)
		checks = append(checks, check{kind: kind, name: name, args: args, reasons: sorted})
	}

	if reasons := sel.entries["integration"]; len(reasons) > 0 {
		if len(opts.passed) > 0 {
			args := []string{"test", "-count=1", "-timeout=20m", "./..."}
			args = append(args, opts.passed...)
			add("go", "go", args, reasons)
		} else {
			add("go", "go", []string{"run", "./cmd/testintegration"}, reasons)
		}
	} else if reasons := sel.entries["go"]; len(reasons) > 0 {
		args := []string{"test", "-short", "./..."}
		args = append(args, opts.passed...)
		add("go", "go", args, reasons)
	} else {
		keys := []string{}

		for key := range sel.entries {
			if strings.HasPrefix(key, "go:") {
				keys = append(keys, key)
			}
		}

		sort.Strings(keys)

		if len(keys) > 0 {
			args := []string{"test", "-short"}
			reasons := []string{}

			for _, key := range keys {
				args = append(args, strings.TrimPrefix(key, "go:"))
				reasons = append(reasons, sel.entries[key]...)
			}

			args = append(args, opts.passed...)
			add("go", "go", args, reasons)
		}
	}

	if reasons := sel.entries["web"]; len(reasons) > 0 {
		add("web", "pnpm", []string{"-C", "web", "test"}, reasons)
	} else {
		keys := []string{}

		for key := range sel.entries {
			if strings.HasPrefix(key, "web:") {
				keys = append(keys, key)
			}
		}

		sort.Strings(keys)

		if len(keys) > 0 {
			args := []string{"-C", "web", "exec", "vitest", "run"}
			reasons := []string{}

			for _, key := range keys {
				args = append(args, strings.TrimPrefix(key, "web:"))
				reasons = append(reasons, sel.entries[key]...)
			}

			add("web", "pnpm", args, reasons)
		}
	}

	if reasons := sel.entries["visual"]; len(reasons) > 0 {
		add("visual", "pnpm", []string{"-C", "web", "test:visual"}, reasons)
	} else {
		keys := []string{}

		for key := range sel.entries {
			if strings.HasPrefix(key, "visual:") {
				keys = append(keys, key)
			}
		}

		sort.Strings(keys)

		if len(keys) > 0 {
			args := []string{"-C", "web", "exec", "playwright", "test"}
			reasons := []string{}

			for _, key := range keys {
				args = append(args, strings.TrimPrefix(key, "visual:"))
				reasons = append(reasons, sel.entries[key]...)
			}

			add("visual", "pnpm", args, reasons)
		}
	}

	if reasons := sel.entries["e2e"]; len(reasons) > 0 {
		args := []string{"test", "-count=1", "-timeout=30m", "-tags=e2e", "./test/e2e/..."}
		args = append(args, opts.passed...)
		add("e2e", "go", args, reasons)
	}

	if reasons := sel.entries["panel"]; len(reasons) > 0 {
		args := []string{"test", "-count=1", "-timeout=40m", "-tags=panel", "./test/panel"}
		args = append(args, opts.passed...)
		add("panel", "go", args, reasons)
	}

	if reasons := sel.entries["examples"]; len(reasons) > 0 {
		add("examples", "go", []string{
			"-C", "examples/extensions/maintenance-notes/backend", "test", "-count=1", "-timeout=2m", "./...",
		}, reasons)
		add("examples", "go", []string{
			"-C", "examples/extensions/operations/backend", "test", "-count=1", "-timeout=2m", "./...",
		}, reasons)
		add("examples", "go", []string{
			"test", "-count=1", "-timeout=3m", "./internal/command", "-run",
			"TestExamplePackagesPackAndInspect|TestCommittedDashboardSDKCopiesMatchBuild",
		}, reasons)
	}

	if len(opts.passed) > 0 {
		found := false

		for _, item := range checks {
			if item.name == "go" {
				found = true
			}
		}

		if !found {
			return nil, errors.New("cannot pass Go test arguments, because no Go check is selected")
		}
	}

	return checks, nil
}

func display(sel selection, checks []check) {
	fmt.Printf("Changed files (%d):\n", len(sel.files))

	for _, file := range sel.files {
		fmt.Printf("  %s\n", file)
	}

	for _, note := range sel.notes {
		fmt.Printf("Note: %s\n", note)
	}

	fmt.Printf("Checks (%d):\n", len(checks))

	for index, item := range checks {
		fmt.Printf("  %d. %s\n", index+1, line(item))

		for _, reason := range item.reasons {
			fmt.Printf("     because %s\n", reason)
		}
	}
}

func line(item check) string {
	return strings.Join(append([]string{item.name}, item.args...), " ")
}

func execute(root string, checks []check) error {
	started := time.Now()

	for index, item := range checks {
		fmt.Printf("[%d/%d] %s\n", index+1, len(checks), line(item))

		before := time.Now()
		cmd := exec.Command(item.name, item.args...)
		cmd.Dir = root
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		cmd.Stdin = os.Stdin

		if err := cmd.Run(); err != nil {
			fmt.Printf("failed after %s: %s\n", time.Since(before).Round(time.Millisecond), line(item))

			return fmt.Errorf("%s: %w", line(item), err)
		}

		fmt.Printf("passed in %s\n", time.Since(before).Round(time.Millisecond))
	}

	fmt.Printf("All %d checks passed in %s.\n", len(checks), time.Since(started).Round(time.Millisecond))

	return nil
}
