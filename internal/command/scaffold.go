package command

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/extension"
)

//go:embed extensiontemplates
var extensionTemplateFiles embed.FS

type extensionNewReport struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Directory string `json:"directory"`
	Files     int    `json:"files"`
}

var extensionScaffoldKinds = map[string]string{
	"theme":     "theme",
	"backend":   "backend",
	"dashboard": "dashboard",
	"plugin":    "plugin",
}

var extensionIDPattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*/[a-z0-9]+(?:-[a-z0-9]+)*$`)

func (cli *console) extensionNew() *cobra.Command {
	var kind string
	var directory string

	cmd := leaf("new <publisher/name>",
		"Create a theme, backend, dashboard, or full plugin package from an embedded template.", 1,
		func(_ context.Context, arguments []string) error {
			id := arguments[0]
			if !validExtensionScaffoldID(id) {
				return usage(
					"Extension ID must be publisher/name in lowercase ASCII letters, digits and single hyphens, " +
						"at most 64 characters each.",
				)
			}

			template, known := extensionScaffoldKinds[kind]
			if !known {
				return usage("Kind must be theme, backend, dashboard or plugin.")
			}

			_, packageName, _ := strings.Cut(id, "/")
			target := directory
			if target == "" {
				target = packageName
			}

			if err := checkScaffoldTarget(target); err != nil {
				return usage(err.Error())
			}

			written, err := writeExtensionScaffold(target, id, packageName, template)
			if err != nil {
				return err
			}

			report := extensionNewReport{ID: id, Kind: template, Directory: target, Files: written}
			return presentExtension(cli, report,
				[]string{"ID", "KIND", "DIRECTORY", "FILES"},
				[][]string{{report.ID, report.Kind, report.Directory, number(report.Files)}},
				target)
		})

	cmd.Flags().StringVar(&kind, "kind", "plugin", "package template: theme, backend, dashboard or plugin")
	cmd.Flags().StringVarP(&directory, "dir", "d", "", "directory to create (default the name part of the package ID)")

	return cmd
}

func validExtensionScaffoldID(id string) bool {
	if !extensionIDPattern.MatchString(id) {
		return false
	}

	publisher, name, _ := strings.Cut(id, "/")

	return len(publisher) <= 64 && len(name) <= 64
}

func checkScaffoldTarget(directory string) error {
	info, err := os.Stat(directory)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("could not inspect %s: %w", directory, err)
	}

	if !info.IsDir() {
		return fmt.Errorf("%s exists and is not a directory", directory)
	}

	entries, err := os.ReadDir(directory)
	if err != nil {
		return fmt.Errorf("could not read %s: %w", directory, err)
	}

	if len(entries) > 0 {
		return fmt.Errorf("%s is not empty; choose an empty or new directory", directory)
	}

	return nil
}

func writeExtensionScaffold(target, id, packageName, template string) (int, error) {
	absoluteTarget, err := filepath.Abs(target)
	if err != nil {
		return 0, usage("Could not resolve the target directory.")
	}

	root, _ := os.Getwd()
	runtimeRoot := findRuntimeModuleRoot(absoluteTarget)
	if runtimeRoot == "" {
		runtimeRoot = findRuntimeModuleRoot(root)
	}

	replace := ""
	if runtimeRoot != "" {
		backend := filepath.Join(absoluteTarget, "backend")
		if relative, relErr := filepath.Rel(backend, runtimeRoot); relErr == nil {
			replace = "replace github.com/vontask/runtime => " + filepath.ToSlash(relative)
		}
	}

	title := scaffoldTitle(packageName)
	description := scaffoldDescription(template, title)
	replacements := strings.NewReplacer(
		"__ID__", id,
		"__PACKAGE_NAME__", packageName,
		"__TITLE__", title,
		"__DESCRIPTION__", description,
		"__RUNTIME_REPLACE__", replace,
	)

	source := "extensiontemplates/" + template
	type scaffoldFile struct {
		path    string
		content []byte
	}

	files := []scaffoldFile{}
	err = fs.WalkDir(extensionTemplateFiles, source, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}

		if entry.IsDir() {
			return nil
		}

		raw, readErr := extensionTemplateFiles.ReadFile(path)
		if readErr != nil {
			return readErr
		}

		relative, relErr := filepath.Rel(source, path)
		if relErr != nil {
			return relErr
		}

		relative = strings.TrimSuffix(relative, ".tmpl")
		content := replacements.Replace(string(raw))
		if filepath.Base(relative) == "manifest.json" {
			if _, decodeErr := extension.DecodeManifest([]byte(content)); decodeErr != nil {
				return fmt.Errorf("template manifest is invalid: %w", decodeErr)
			}
		}

		files = append(files, scaffoldFile{path: relative, content: []byte(content)})

		return nil
	})
	if err != nil {
		return 0, err
	}

	parent := filepath.Dir(absoluteTarget)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return 0, usage("Could not create " + parent + ": " + err.Error())
	}

	staging, err := os.MkdirTemp(parent, "."+filepath.Base(absoluteTarget)+"-")
	if err != nil {
		return 0, usage("Could not create a temporary directory: " + err.Error())
	}

	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(staging)
		}
	}()

	for _, file := range files {
		destination := filepath.Join(staging, file.path)
		if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
			return 0, usage("Could not create " + file.path + ": " + err.Error())
		}

		if err := os.WriteFile(destination, file.content, 0o644); err != nil {
			return 0, usage("Could not write " + file.path + ": " + err.Error())
		}
	}

	if err := os.Remove(absoluteTarget); err != nil && !errors.Is(err, os.ErrNotExist) {
		return 0, usage("Could not replace the empty directory " + target + ": " + err.Error())
	}

	if err := os.Rename(staging, absoluteTarget); err != nil {
		return 0, usage("Could not move the package into " + target + ": " + err.Error())
	}

	cleanup = false

	return len(files), nil
}

func findRuntimeModuleRoot(start string) string {
	directory := start
	for {
		content, err := os.ReadFile(filepath.Join(directory, "go.mod"))
		if err == nil && strings.HasPrefix(strings.TrimSpace(string(content)), "module github.com/vontask/runtime") {
			return directory
		}

		parent := filepath.Dir(directory)
		if parent == directory {
			return ""
		}

		directory = parent
	}
}

func scaffoldTitle(name string) string {
	words := strings.Split(name, "-")
	for index, word := range words {
		runes := []rune(word)
		if len(runes) > 0 {
			runes[0] = unicode.ToUpper(runes[0])
		}

		words[index] = string(runes)
	}

	return strings.Join(words, " ")
}

func scaffoldDescription(template, title string) string {
	switch template {
	case "theme":
		return title + " is a Runtime theme package created from the built-in scaffold."
	case "backend":
		return title + " is a Runtime plugin backend created from the built-in scaffold."
	case "dashboard":
		return title + " is a Runtime dashboard plugin created from the built-in scaffold."
	default:
		return title + " is a Runtime plugin with a backend and dashboard part created from the built-in scaffold."
	}
}
