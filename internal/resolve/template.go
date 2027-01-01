package resolve

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"

	"github.com/vontask/runtime/internal/protection"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/template"
)

// templateField is the property of a workload entry that pins a template version. It never reaches a manifest.
const templateField = "template"

var errReference = errors.New("template must be null, or an object with an id and a version")

// ReadTemplate returns the template version that a workload entry pins, or nil when it leaves the inherited one. An
// entry always names both the template and its version, so that every version a target may need can be found in advance.
func ReadTemplate(workload []byte) (*template.Reference, error) {
	var fields struct {
		Template jsontext.Value `json:"template"`
	}

	if err := json.Unmarshal(workload, &fields); err != nil {
		return nil, errWorkload
	}

	if len(fields.Template) == 0 || fields.Template.Kind() == 'n' {
		return nil, nil
	}

	var reference template.Reference

	err := json.Unmarshal(fields.Template, &reference, json.RejectUnknownMembers(true))

	if err != nil || reference.ID == "" || reference.Version < 1 {
		return nil, errReference
	}

	return &reference, nil
}

// CheckTemplate returns every reason why a definition could never be part of a release. Variables without a default do
// not count, because each application supplies them.
func CheckTemplate(definition template.Definition) []Violation {
	const scope = "template"

	reference := template.Reference{ID: scope, Version: 1}
	pin, _ := json.Marshal(map[string]any{templateField: reference})

	_, violations := Resolve(Input{
		Chain: []string{scope},
		Layers: []Layer{{
			ScopeID: scope, Entries: []Entry{{Kind: KindWorkload, Path: WorkloadPath, Content: pin}},
		}},
		Templates: map[template.Reference]template.Definition{reference: definition},
	})

	for index := range violations {
		violations[index].Origin = nil
	}

	return slices.DeleteFunc(violations, func(violation Violation) bool { return violation.Code == CodeRequired })
}

// found places the pinned template beneath every layer. The pin is known only after the workload entries were merged, so
// they are merged once in advance. The entry that pins the template is the origin of everything it contributes.
func (resolver *resolver) found(input Input) {
	probe := newResolver(input.Chain)

	for _, layer := range input.Layers {
		layer.Entries = slices.DeleteFunc(slices.Clone(layer.Entries), func(entry Entry) bool {
			return entry.Kind != KindWorkload
		})

		if len(layer.Entries) > 0 {
			probe.apply(layer)
		}
	}

	reference, err := ReadTemplate(probe.workload)

	if err != nil {
		resolver.report(Violation{Code: CodeWorkload, Path: WorkloadPath, Message: "Invalid workload: " + err.Error() + "."})
	}

	if reference == nil || err != nil {
		return
	}

	origin := probe.origins[len(probe.origins)-1]

	for _, layer := range input.Layers {
		for _, entry := range layer.Entries {
			position := slices.IndexFunc(probe.origins, func(origin Origin) bool { return origin.EntryID == entry.ID })

			if entry.Kind != KindWorkload || position < 0 {
				continue
			}

			if pinned, err := ReadTemplate(entry.Content); err == nil && pinned != nil {
				origin = probe.origins[position]
			}
		}
	}

	definition, known := input.Templates[*reference]

	if !known {
		resolver.report(Violation{
			Code: CodeTemplate, Path: WorkloadPath, Origin: &origin, Message: "The pinned template version does not exist.",
		})

		return
	}

	resolver.lay(definition, origin, *reference)
}

func (resolver *resolver) lay(definition template.Definition, origin Origin, reference template.Reference) {
	source := fmt.Sprintf("template %s version %d", reference.ID, reference.Version)

	for _, pattern := range definition.Protected {
		resolver.protected = append(resolver.protected, protection.Rule{
			Volume: pattern.Volume, Path: pattern.Path, Source: source,
		})
	}

	// Settings paths and declared volumes are the data the template operates on. Protect them as well, so that a
	// template author who names either does not have to repeat it under protected.
	var operating struct {
		Settings []release.Setting `json:"settings"`
		Volumes  []release.Volume  `json:"volumes"`
	}

	if len(definition.Workload) > 0 && json.Unmarshal(definition.Workload, &operating) == nil {
		for _, setting := range operating.Settings {
			resolver.protected = append(resolver.protected, protection.Rule{
				Path: setting.Path, Source: source,
			})
		}

		for _, volume := range operating.Volumes {
			resolver.protected = append(resolver.protected, protection.Rule{
				Volume: volume.Name, Path: "", Source: source,
			})
		}
	}

	report := func(path string, code string, message string) {
		resolver.report(Violation{Code: code, Path: path, Origin: &origin, Message: message})
	}

	if len(definition.Workload) > 0 {
		if inner, err := ReadTemplate(definition.Workload); err != nil || inner != nil {
			report(WorkloadPath, CodeTemplate, "The workload of a template cannot pin a template.")
		}

		if code, message := resolver.place(Entry{Kind: KindWorkload, Content: definition.Workload}, origin); code != "" {
			report(WorkloadPath, code, message)
		}
	}

	resolver.declared = definition.Variables

	for _, variable := range definition.Variables {
		value := ""

		if variable.Default != nil {
			value = *variable.Default
		}

		entry := Entry{Kind: KindVariable, Path: variable.Name, Literal: &value}

		if code, message := checkEntryShape(entry); code != "" {
			report(entry.Path, code, message)
		} else {
			resolver.place(entry, origin)
		}
	}

	claimed := map[string]bool{}

	for _, file := range definition.Files {
		content, err := file.Content()
		entry := Entry{
			Kind: KindFile, Path: file.Path, Content: content, Executable: file.Executable, Template: file.Template,
		}

		code, message := checkEntryShape(entry)

		if err != nil {
			code, message = CodeEntry, "The content of the file is invalid."
		}

		if claimed[file.Path] {
			code, message = CodeDuplicate, "Another file of the template already defines this path."
		}

		claimed[file.Path] = true

		if code != "" {
			report(entry.Path, code, message)

			continue
		}

		resolver.place(entry, origin)
	}
}

// verify checks the effective values of the variables that the template declares.
func (resolver *resolver) verify() {
	for _, variable := range resolver.declared {
		definition, defined := resolver.variables[variable.Name]

		// Only its own domain can check a secret, whose value is not known here.
		if !defined || definition.Secret != nil {
			continue
		}

		value := *definition.Literal
		code := CodeValue

		if value == "" && variable.Required {
			code = CodeRequired
		}

		if err := variable.Validate(value); err != nil {
			resolver.report(Violation{
				Code: code, Path: variable.Name, Origin: &definition.Origin,
				Message: fmt.Sprintf("The template does not accept this value: %s.", err),
			})
		}
	}
}

// strip removes the pin, which the manifest does not contain.
func (resolver *resolver) strip() {
	if !slices.Contains(listFields(resolver.workload), templateField) {
		return
	}

	if reduced, ok := removeWorkloadField(resolver.workload, []string{templateField}); ok {
		resolver.workload = reduced
	}
}

func listFields(workload jsontext.Value) []string {
	var fields map[string]jsontext.Value

	if json.Unmarshal(workload, &fields) != nil {
		return nil
	}

	names := make([]string, 0, len(fields))

	for name := range fields {
		names = append(names, name)
	}

	return names
}
