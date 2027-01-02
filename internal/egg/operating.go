package egg

import (
	"encoding/json"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/vontask/runtime/internal/patch"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/resolve"
	"github.com/vontask/runtime/internal/template"
)

// measures maps the placeholders of configuration files that no variable in the environment expresses. Pelican renamed
// some of them and still reads the older names.
var measures = map[string]string{
	"server.build.cpu":                resolve.PanelProcessor,
	"server.build.cpu_limit":          resolve.PanelProcessor,
	"server.build.disk":               resolve.PanelDisk,
	"server.build.disk_space":         resolve.PanelDisk,
	"server.build.io":                 resolve.PanelWeight,
	"server.build.io_weight":          resolve.PanelWeight,
	"server.build.swap":               resolve.PanelSwap,
	"server.meta.name":                resolve.InstanceName,
	"config.docker.interface":         resolve.MachineAddress,
	"config.docker.network.interface": resolve.MachineAddress,
}

// section returns a part of the configuration, which older versions store as JSON text inside the Egg.
func (converter *converter) section(name string) *object {
	value := converter.source.find("config", name)

	text, encoded := value.(string)

	if !encoded || strings.TrimSpace(text) == "" {
		return asObject(value)
	}

	decoded, err := readJSON([]byte(text))

	if err != nil {
		converter.report(Unsupported, "config."+name, "It is not valid JSON, so it was left out.")
	}

	return asObject(decoded)
}

// watch converts the console text that marks a finished start.
func (converter *converter) watch() {
	const field = "config.startup"

	section := converter.section("startup")
	markers := asList(section.find("done"))

	if len(markers) == 0 {
		markers = []any{section.find("done")}
	}

	var parts []string

	for _, marker := range markers {
		text := asText(marker)
		expression, special := strings.CutPrefix(text, "regex:")

		if !special {
			expression = regexp.QuoteMeta(text)
		}

		if _, err := regexp.Compile(expression); err != nil {
			converter.report(Unsupported, field+".done", "The expression %q cannot be used.", clip(text, 200))

			continue
		}

		if expression != "" {
			parts = append(parts, "(?:"+expression+")")
		}
	}

	if len(asObject(section.find("userInteraction")).names)+len(asList(section.find("userInteraction"))) > 0 {
		converter.report(Unsupported, field+".userInteraction", "Neither Runtime nor current panels use it.")
	}

	if len(parts) == 0 {
		converter.report(
			Changed, field, "No console text marks a finished start, so the application is ready while it keeps running.",
		)

		return
	}

	pattern := strings.Join(parts, "|")

	if len(parts) == 1 {
		pattern = strings.TrimSuffix(strings.TrimPrefix(pattern, "(?:"), ")")
	}

	readiness := release.Readiness{Kind: release.ReadyConsole, Pattern: pattern, TimeoutSeconds: patience}

	if !accepts(release.Workload{Readiness: readiness}) {
		converter.report(Unsupported, field+".done", "The text is too long to wait for.")

		return
	}

	converter.workload.Readiness = readiness

	converter.report(
		Converted, field+".done",
		"The application is ready once its console shows this text. A start that takes longer than %d minutes has failed, "+
			"while both panels wait without a limit.", patience/60,
	)
}

// halt converts the stop command. A caret marks a signal.
func (converter *converter) halt() {
	const field = "config.stop"

	command := strings.TrimSpace(asText(converter.source.find("config", "stop")))
	signal, signalled := strings.CutPrefix(command, "^")

	if command == "" {
		converter.report(Changed, field, "There is no stop command, so the image's own stop signal is used.")

		return
	}

	stop := release.Halt{Input: command}

	if signalled {
		signal = strings.TrimPrefix(strings.ToUpper(strings.Trim(signal, "^")), "SIG")

		if signal == "C" {
			signal = "INT"
		}

		stop = release.Halt{Signal: "SIG" + signal}
	}

	if !accepts(release.Workload{Stop: stop}) {
		converter.report(Unsupported, field, "The stop command cannot be used, so the image's own stop signal is used.")

		return
	}

	converter.workload.Stop = stop

	converter.report(
		Converted, field, "An application that does not stop in time is ended, as stopSeconds in the workload says.",
	)
}

// configure converts the changes that the panels make to the application's own files before every start.
func (converter *converter) configure() {
	files := converter.section("files")

	for _, name := range files.names {
		field := "config.files." + name
		source := asObject(files.fields[name])
		found := asObject(source.find("find"))
		target := strings.TrimPrefix(path.Clean("/"+name), "/")
		format := strings.ToLower(strings.TrimSpace(asText(source.find("parser"))))

		if format == "yml" {
			format = "yaml"
		}

		if target != name {
			converter.report(
				Changed, field+".path",
				"The path %q is inside the application's directory as %q.", clip(name, 200), clip(target, 200),
			)
		}

		if err := release.CheckSettingPath(target); err != nil {
			if release.IsGlobPath(target) {
				converter.report(
					Unsupported, field,
					"The wildcard path %q is not supported: only * and ? within one path segment are allowed, with no "+
						"**, character classes, braces, escapes, or traversal. Values not converted: %d.",
					clip(target, 200), len(found.names),
				)
			} else {
				converter.report(
					Unsupported, field,
					"The path %q cannot be used inside the application's directory. Values not converted: %d.",
					clip(target, 200), len(found.names),
				)
			}

			continue
		}

		setting := release.Setting{Path: target}

		if detected, err := patch.DetectFormat(target); err != nil || string(detected) != format {
			setting.Format = format
		}

		if format != "yaml" && format != "json" && format != "toml" && format != "properties" {
			converter.report(Unsupported, field, "%s Values not converted: %d.", unchangedFormat(format), len(found.names))

			continue
		}

		var operations []patch.Operation

		for _, key := range found.names {
			operation, reason := converter.assign(format, key, found.fields[key])

			if reason != "" {
				converter.report(Unsupported, field+"."+key, "%s", reason)

				continue
			}

			operations = append(operations, operation)
		}

		if len(operations) == 0 {
			continue
		}

		content, err := json.Marshal(patch.Patch{Operations: operations})

		setting.Patch = content

		if converter.overlaps(setting) {
			converter.report(
				Unsupported, field,
				"The path overlaps another setting of this template, so this file is left alone.",
			)

			continue
		}

		part := release.Workload{Settings: append(converter.workload.Settings[:0:0], converter.workload.Settings...)}
		part.Settings = append(part.Settings, setting)

		if err != nil || !converter.fits(part) {
			converter.report(Unsupported, field, "The path or the values cannot be used, so the file is left alone.")

			continue
		}

		converter.workload.Settings = part.Settings

		if release.IsGlobPath(target) {
			converter.report(
				Converted, field,
				"Values set before every start in each existing regular file that matches the pattern: %d. Files that "+
					"are absent and symlinks are left alone.", len(operations),
			)
		} else {
			converter.report(
				Converted, field, "Values set before every start: %d. The rest of the file belongs to the application.",
				len(operations),
			)
		}
	}
}

// unchangedFormat says why a file of an unsupported type cannot become a setting.
func unchangedFormat(format string) string {
	switch format {
	case "":
		return "The Egg names no parser for this file, so Runtime does not know how to change it."
	case "file":
		return "The Egg changes this file by replacing text fragments, which Runtime cannot override semantically, and " +
			"the Egg does not contain the whole file, so it cannot become a managed file either. Add a template file " +
			"or an override when you know its complete content."
	default:
		return "Runtime changes only YAML, JSON, TOML, and properties files and cannot override files of " +
			"the type " + strconv.Quote(clip(format, 80)) + ". The Egg gives no whole file content, so the file is " +
			"left alone."
	}
}

// overlaps reports whether a setting could change a file that an earlier setting already changes.
func (converter *converter) overlaps(setting release.Setting) bool {
	for _, existing := range converter.workload.Settings {
		if release.SettingPathsOverlap(existing.Path, setting.Path) {
			return true
		}
	}

	return false
}

// fits checks settings together with the variables they name.
func (converter *converter) fits(part release.Workload) bool {
	part.Ports = converter.workload.Ports
	part.Resources = converter.workload.Resources

	content, err := json.Marshal(part)

	if err != nil {
		return false
	}

	definition := template.Definition{Workload: content}

	for _, name := range converter.order {
		definition.Variables = append(definition.Variables, converter.variables[name])
	}

	return len(resolve.CheckTemplate(definition)) == 0
}

// assign converts one value, or returns why it cannot.
func (converter *converter) assign(format string, key string, value any) (patch.Operation, string) {
	operation := patch.Operation{Action: patch.ActionSet}

	if format == "properties" {
		operation.Path = []patch.Segment{{Key: key}}
	} else {
		if strings.Contains(key, "*") {
			return operation, "Runtime cannot change every mapping entry selected by a wildcard key, so this value is not set."
		}

		if strings.ContainsAny(key, "[]") {
			return operation, "Runtime cannot address list positions, because inserting an item would retarget them, " +
				"so this value is not set."
		}

		for _, part := range strings.Split(key, ".") {
			// Both panels write a dot inside a name like this.
			part = strings.NewReplacer("~1", ".", "~0", "~").Replace(part)
			operation.Path = append(operation.Path, patch.Segment{Key: part})
		}
	}

	if _, conditional := value.(*object); conditional {
		return operation, "Runtime cannot replace a value only when the file has a certain one, so this value is not set."
	}

	if _, listed := value.([]any); listed {
		return operation, "This value is a list, which neither panel can set."
	}

	reason := ""

	text := placeholder.ReplaceAllStringFunc(strings.ReplaceAll(asText(value), "${", "$${"), func(found string) string {
		replaced, problem := converter.express(placeholder.FindStringSubmatch(found)[1])

		if problem != "" {
			reason = problem
		}

		return replaced
	})

	if reason != "" {
		return operation, reason
	}

	var content any = text

	// Wings writes text that looks like a whole number as one, so the application reads the type it expects.
	if number, err := strconv.Atoi(text); err == nil && format != "properties" {
		content = number
	}

	if flag, ok := value.(bool); ok && format != "properties" {
		content = flag
	}

	encoded, err := json.Marshal(content)

	if err != nil {
		return operation, "This value cannot be written."
	}

	operation.Value = encoded

	return operation, ""
}

// express returns the text that stands for a placeholder in a setting, or why there is none.
func (converter *converter) express(key string) (string, string) {
	if measure, found := measures[key]; found {
		return "${" + measure + "}", ""
	}

	environment := converter.workload.Environment
	name, known := translateKey(key, environment)

	if !known {
		return "", "Runtime has no value for {{" + key + "}}, so this value is not set."
	}

	variable, declared := converter.variables[name]

	if !declared {
		if value, present := environment[name]; present {
			return value, ""
		}

		return resolve.PanelEnvironment()[name], ""
	}

	if variable.Kind == template.KindSecret {
		return "", "This value is a secret, which Runtime does not write into a file that it does not manage. Add the file " +
			"to the configuration of the application instead."
	}

	return "${" + variable.Name + "}", ""
}
