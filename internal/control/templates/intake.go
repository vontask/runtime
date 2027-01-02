package templates

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/intake"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/sensitive"
	"github.com/vontask/runtime/internal/template"
)

// part is one piece of a definition that is examined by itself.
type part struct {
	subject intake.Subject

	// position is the index of the file or variable.
	position int

	verdict intake.Verdict
}

// dissect lists everything in a definition that people enter.
func dissect(definition template.Definition) ([]part, error) {
	var parts []part

	for index, file := range definition.Files {
		content, err := file.Content()

		if err != nil {
			return nil, err
		}

		parts = append(parts, part{position: index, subject: intake.Subject{
			Kind: intake.KindFile, Path: file.Path, Content: content, Template: file.Template,
		}})
	}

	for index, variable := range definition.Variables {
		if variable.Default != nil {
			parts = append(parts, part{position: index, subject: intake.Subject{
				Kind: intake.KindVariable, Path: variable.Name, Content: []byte(*variable.Default),
			}})
		}
	}

	if len(definition.Workload) > 0 {
		parts = append(parts, part{subject: intake.Subject{
			Kind: intake.KindWorkload, Path: string(intake.KindWorkload), Content: definition.Workload,
		}})
	}

	return parts, nil
}

func (handler *Handler) detect(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	scope uuid.UUID,
) (intake.Policy, *sensitive.Detector, error) {
	policy, err := intake.Resolve(ctx, handler.policies, source, workspace, intake.Location{Scope: scope})

	return policy, sensitive.NewDetector(policy.Rules), err
}

// survey lists what an examination would find, for a preview that stores nothing.
func (handler *Handler) survey(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	scope uuid.UUID,
	fresh version,
) (*generated.CredentialReport, error) {
	report := &generated.CredentialReport{
		Warnings: []generated.CredentialFinding{}, Extracted: []generated.CredentialExtraction{},
	}

	_, detector, err := handler.detect(ctx, source, workspace, scope)

	if err != nil {
		return nil, err
	}

	definition, err := template.Parse(fresh.content)

	if err != nil {
		return nil, fmt.Errorf("read definition: %w", err)
	}

	parts, err := dissect(definition)

	if err != nil {
		return nil, err
	}

	for _, part := range parts {
		report.Warnings = append(report.Warnings, intake.Present(part.subject.Examine(detector))...)
	}

	return report, nil
}

// examine applies decisions to the credentials in a definition and returns the version to store. It refuses the
// definition while one needs a decision. An extracted value becomes a secret at the scope of the template and a
// variable that whoever uses the template has to point to a secret.
func (handler *Handler) examine(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	found generated.Template,
	fresh version,
	decisions *generated.CredentialDecisions,
) (version, error) {
	policy, detector, err := handler.detect(ctx, tx, workspace, found.ScopeID)

	if err != nil {
		return version{}, err
	}

	memory, err := recall(ctx, tx, detector, found)

	if err != nil {
		return version{}, err
	}

	definition, err := template.Parse(fresh.content)

	if err != nil {
		return version{}, fmt.Errorf("read definition: %w", err)
	}

	parts, err := dissect(definition)

	if err != nil {
		return version{}, err
	}

	var undecided, allowed, extracted, warnings []intake.Place

	choice := intake.NewChoice(decisions)

	for index := range parts {
		part := &parts[index]
		part.verdict, err = choice.Settle(policy, memory, part.subject.Examine(detector))

		if err != nil {
			return version{}, err
		}

		undecided = append(undecided, part.verdict.Undecided...)
		allowed = append(allowed, part.verdict.Allowed...)
		extracted = append(extracted, part.verdict.Extracted...)
		warnings = append(warnings, part.verdict.Warnings...)
	}

	if err := intake.Refuse(intake.Present(undecided)); err != nil {
		return version{}, err
	}

	if err := recordDecisions(ctx, tx, workspace, found, allowed, extracted); err != nil {
		return version{}, err
	}

	held := []generated.CredentialExtraction{}

	if len(extracted) > 0 {
		held, err = handler.extract(ctx, tx, workspace, found, &definition, parts)

		if err != nil {
			return version{}, err
		}

		fresh, err = fresh.rewrite(definition)

		if err != nil {
			return version{}, err
		}
	}

	fresh.credentials = &generated.CredentialReport{Warnings: intake.Present(warnings), Extracted: held}
	fresh.allowed, err = accept(detector, definition, parts)

	return fresh, err
}

// accept names the allowed places in the definition that is stored.
func accept(detector *sensitive.Detector, definition template.Definition, parts []part) ([]string, error) {
	accepted := []string{}
	stored, err := dissect(definition)

	if err != nil {
		return nil, err
	}

	for _, part := range parts {
		for _, candidate := range stored {
			if candidate.subject.Kind == part.subject.Kind && candidate.subject.Path == part.subject.Path {
				accepted = append(accepted, part.verdict.Accept(detector, candidate.subject)...)
			}
		}
	}

	return accepted, nil
}

// rewrite checks a changed definition like any other and keeps what is known about its version.
func (fresh version) rewrite(definition template.Definition) (version, error) {
	content, err := json.Marshal(definition)

	if err != nil {
		return version{}, fmt.Errorf("encode template: %w", err)
	}

	changed, err := prepare(content, fresh.note)

	changed.origin, changed.report = fresh.origin, fresh.report

	return changed, err
}

// recall collects the values that the newest version of a template was allowed to hold.
func recall(
	ctx context.Context,
	source database.Source,
	detector *sensitive.Detector,
	found generated.Template,
) (intake.Memory, error) {
	const statement = `
		SELECT definition, allowed FROM template_versions
		WHERE template_id = $1 AND version = $2 AND cardinality(allowed) > 0`

	type earlier struct {
		content []byte

		allowed []string
	}

	memory := intake.Memory{}

	versions, err := collect(ctx, source, func(row pgx.CollectableRow) (version earlier, err error) {
		err = row.Scan(&version.content, &version.allowed)

		return version, err
	}, statement, found.ID, found.LatestVersion)

	if err != nil || len(versions) == 0 {
		return memory, err
	}

	definition, err := template.Parse(versions[0].content)

	if err != nil {
		return nil, fmt.Errorf("read definition: %w", err)
	}

	parts, err := dissect(definition)

	for _, part := range parts {
		memory.Recall(detector, part.subject, versions[0].allowed)
	}

	return memory, err
}

func recordDecisions(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	found generated.Template,
	allowed []intake.Place,
	extracted []intake.Place,
) error {
	request := access.Request{Workspace: workspace, Permission: access.SecretWrite, Scope: found.ScopeID}

	if len(extracted) > 0 {
		if err := access.Require(ctx, tx, request); err != nil {
			return err
		}
	}

	if len(allowed) == 0 {
		return nil
	}

	request.Permission = access.SecretDeclassify

	if err := access.Require(ctx, tx, request); err != nil {
		return err
	}

	return audit.Write(ctx, tx, audit.Record{
		Workspace: workspace,
		Action:    "credential.allowed",
		Kind:      "template",
		Resource:  found.ID,
		Scope:     found.ScopeID,
		Details: map[string]any{
			"name": found.Name, "count": len(allowed), "findings": intake.Describe(allowed),
		},
	})
}

// extract stores the chosen values and changes the definition so that it refers to them by name.
func (handler *Handler) extract(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	found generated.Template,
	definition *template.Definition,
	parts []part,
) ([]generated.CredentialExtraction, error) {
	extracted := []generated.CredentialExtraction{}
	declared := map[string]bool{}

	for _, variable := range definition.Variables {
		declared[variable.Name] = true
	}

	for _, part := range parts {
		names := map[string]string{}
		known := map[string]generated.CredentialExtraction{}

		for _, place := range part.verdict.Extracted {
			held, repeated := known[place.Secret()]
			held.ID = place.ID

			if !repeated {
				proposed := place.Reference

				if part.subject.Kind == intake.KindVariable {
					proposed = part.subject.Path
				}

				name, err := chooseName(ctx, tx, workspace, found.ScopeID, proposed, func(name string) bool {
					return part.subject.Kind != intake.KindVariable && declared[name]
				})

				if err != nil {
					return nil, err
				}

				secret, err := handler.vault.Deposit(ctx, tx, workspace, generated.SecretCreate{
					ScopeID: found.ScopeID, Name: name, Value: place.Secret(),
				})

				if err != nil {
					return nil, err
				}

				held.SecretID, held.Name = secret.ID, secret.Name

				if part.subject.Kind != intake.KindVariable {
					declared[name] = true

					definition.Variables = append(definition.Variables, template.Variable{
						Name: name, Kind: template.KindSecret, Required: true,
					})
				}
			}

			names[place.ID], known[place.Secret()] = held.Name, held
			extracted = append(extracted, held)
		}

		if len(part.verdict.Extracted) == 0 {
			continue
		}

		if err := part.replace(definition, names); err != nil {
			return nil, err
		}
	}

	return extracted, nil
}

func (part part) replace(definition *template.Definition, names map[string]string) error {
	if part.subject.Kind == intake.KindVariable {
		former := definition.Variables[part.position]

		definition.Variables[part.position] = template.Variable{
			Name: former.Name, Title: former.Title, Description: former.Description, Kind: template.KindSecret,
			Required: former.Required,
		}

		return nil
	}

	content, err := part.subject.Replace(part.verdict.Extracted, names)

	if err != nil {
		return err
	}

	if part.subject.Kind == intake.KindWorkload {
		definition.Workload = content

		return nil
	}

	file := &definition.Files[part.position]
	file.Text, file.Base64, file.Template = nil, nil, true

	if utf8.Valid(content) {
		file.Text = new(string(content))
	} else {
		file.Base64 = new(base64.StdEncoding.EncodeToString(content))
	}

	return nil
}

// chooseName returns the proposed name, or one derived from it when a secret of the scope or the definition has it.
func chooseName(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	scope uuid.UUID,
	proposed string,
	declared func(string) bool,
) (string, error) {
	const statement = `
		SELECT name FROM secrets
		WHERE workspace_id = $1 AND scope_id = $2 AND environment_id IS NULL AND starts_with(name, $3)`

	const attempts = 1000

	taken, err := collect(ctx, source, pgx.RowTo[string], statement, workspace, scope, proposed)

	if err != nil {
		return "", err
	}

	for count := range attempts {
		name := proposed

		if count > 0 {
			name += "-" + release.HashContent([]byte(proposed + "\x00" + strconv.Itoa(count)))[:8]
		}

		if !slices.Contains(taken, name) && !declared(name) {
			return name, nil
		}
	}

	return "", fault.Conflict("secret_exists", "Too many secrets already share this name in this application, group, or workspace.")
}
