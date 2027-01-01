package resolve

import (
	"errors"
	"fmt"

	"github.com/vontask/runtime/internal/patch"
	"github.com/vontask/runtime/internal/release"
)

func checkSettingRules(settings []release.Setting) []string {
	var problems []string

	paths := map[string]bool{}

	if len(settings) > release.SettingLimit {
		problems = append(problems, fmt.Sprintf("settings must have at most %d items", release.SettingLimit))
	}

	for index, setting := range settings {
		report := func(reason string) {
			problems = append(problems, fmt.Sprintf("settings.%d %s", index, reason))
		}

		folded := foldPathCase(setting.Path)

		if release.CheckPath(setting.Path) != nil {
			report("needs a path that can be written on every supported filesystem")
		} else if paths[folded] {
			report("repeats the path of another item")
		}

		paths[folded] = true

		if _, err := selectFormat(setting); err != nil {
			report("needs the format yaml, json, toml, or properties")
		}

		changes, err := patch.ParsePatch(setting.Patch)

		if err != nil || len(changes.Operations) == 0 {
			report("needs a valid patch with at least one operation")

			continue
		}

		// An empty file shows whether the format can hold the values. That a match finds nothing there proves nothing.
		if format, err := selectFormat(setting); err == nil {
			var failure *patch.Error

			base := []byte{}

			if format == patch.FormatJSON {
				base = []byte("{}")
			}

			if _, err := patch.ApplyPatch(format, base, changes); errors.As(err, &failure) && failure.Code == patch.CodeValue {
				report("has a value that the format cannot hold")
			}
		}

		for _, operation := range changes.Operations {
			if operation.Expect != nil || operation.Absent {
				report("must not expect a value, because the application owns the file")

				break
			}
		}
	}

	return problems
}

func selectFormat(setting release.Setting) (patch.Format, error) {
	if setting.Format == "" {
		return patch.DetectFormat(setting.Path)
	}

	return patch.DetectFormat("." + setting.Format)
}

// adjust checks settings against everything else in the release, and adds the variables that they name.
func (resolver *resolver) adjust(paths []string, workload release.Workload, references map[string][]string) {
	managed := make(map[string]bool, len(paths))

	for _, path := range paths {
		managed[foldPathCase(path)] = true
	}

	for index, setting := range workload.Settings {
		place := fmt.Sprintf("workload:settings.%d", index)

		if managed[foldPathCase(setting.Path)] {
			resolver.report(Violation{
				Code: CodeCollision, Path: setting.Path, Paths: []string{setting.Path},
				Message: "This file belongs to the release, so change it with a patch entry instead of a setting.",
			})
		}

		// Expanding never fails here, because the rules have already accepted the patch or named the problem.
		_, _ = setting.Expand(func(text string) (string, error) {
			for _, reference := range Scan([]byte(text)) {
				references[reference.Name] = append(references[reference.Name], place)

				if used := resolver.variables[reference.Name]; used.Secret == nil || used.Exposed {
					continue
				}

				resolver.report(Violation{
					Code: CodeSecret, Path: reference.Name, Paths: []string{place},
					Message: "A setting would leave this secret in a file that Runtime does not manage.",
				})
			}

			return text, nil
		})
	}

	hidden := release.Manifest{Workload: workload}

	for _, setting := range workload.Settings {
		hidden.Files = append(hidden.Files, release.File{Path: setting.Path})
	}

	if path, volume := hidden.FindHidden(); path != "" {
		message := "The volume " + volume + " is mounted over the file of this setting."

		resolver.report(Violation{Code: CodeCollision, Path: path, Paths: []string{path}, Message: message})
	}
}
