// Package protections decides which live files a caller may not reach. Protected policies of every place that covers an
// instance and the template that its application pins add rules, which the agent enforces as well.
package protections

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/protection"
	"github.com/vontask/runtime/internal/protocol"
)

// CodeProtected refuses a request that reaches a protected path.
const CodeProtected = "path_protected"

// Access is what the principal may do with the files of one instance.
type Access struct {
	// Rules bind the principal.
	Rules []protection.Rule

	// Lifted rules bind other people only. Listings mark what they cover.
	Lifted []protection.Rule

	// Reveal allows access to files that may hold secrets. The agent can identify a rendered file but not which of the
	// release's credentials survived a live edit, so it takes access to all of them.
	Reveal bool
}

// Permit returns what the principal may do with one instance.
func Permit(ctx context.Context, source database.Source, workspace, instance uuid.UUID) (Access, error) {
	statement := `
		SELECT ` + access.ScopedClause(ctx, "i.application_id", "i.environment_id", 3) + ` AND NOT EXISTS (
			SELECT 1 FROM release_secrets used JOIN secrets n ON n.id = used.secret_id
			WHERE used.workspace_id = i.workspace_id AND used.release_id IN (o.release_id, i.desired_release_id)
				AND NOT ` + access.ScopedClause(ctx, "n.scope_id", "n.environment_id", 3) + `
		), $5 = ANY (a.capabilities)
		FROM instances i JOIN agents a ON a.id = i.agent_id
		LEFT JOIN instance_observations o ON o.instance_id = i.id
		WHERE i.workspace_id = $1 AND i.id = $2`

	var supported bool
	var permitted Access

	row := source.QueryRow(
		ctx, statement, workspace, instance, access.Subject(ctx), access.Allowed(ctx, access.SecretReveal),
		protocol.CapabilityProtection,
	)

	if err := row.Scan(&permitted.Reveal, &supported); err != nil {
		return Access{}, fmt.Errorf("check file protection: %w", err)
	}

	found, err := resolve(ctx, source, workspace, []uuid.UUID{instance})

	if err != nil {
		return Access{}, err
	}

	for _, entry := range found[instance] {
		if entry.lifted {
			permitted.Lifted = append(permitted.Lifted, entry.rule)
		} else {
			permitted.Rules = append(permitted.Rules, entry.rule)
		}
	}

	if len(permitted.Rules) > 0 && !supported {
		return Access{}, fault.Conflict("unsupported", "The agent cannot enforce protected paths.")
	}

	return permitted, nil
}

// Binding returns the rules that bind the principal, by instance. It is for content that the control plane already
// holds, where no agent has to enforce anything.
func Binding(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	instances []uuid.UUID,
) (map[uuid.UUID]*protection.Set, error) {
	found, err := resolve(ctx, source, workspace, instances)

	if err != nil {
		return nil, err
	}

	binding := make(map[uuid.UUID]*protection.Set, len(found))

	for instance, entries := range found {
		var rules []protection.Rule

		for _, entry := range entries {
			if !entry.lifted {
				rules = append(rules, entry.rule)
			}
		}

		if binding[instance], err = protection.New(rules); err != nil {
			return nil, fmt.Errorf("compile protected paths: %w", err)
		}
	}

	return binding, nil
}

// Refuse names the path and what protects it. It never holds content.
func Refuse(volume string, name string, rule protection.Rule) error {
	details := map[string]any{"path": name, "source": rule.Origin()}

	if volume != "" {
		details["volume"] = volume
	}

	return fault.New(
		http.StatusForbidden, CodeProtected, "The path \""+name+"\" is protected by "+rule.Origin()+".",
	).Detailed(details)
}

// Changed ends something that began under other rules.
func Changed() error {
	return fault.New(http.StatusForbidden, CodeProtected, "The protected paths changed meanwhile. Repeat the request.")
}

// entry is one rule that applies to an instance.
type entry struct {
	rule protection.Rule

	// policy is nil for a rule of a template.
	policy *uuid.UUID

	lifted bool
}

// coverage lists the protected policies that cover instances: those of the application's lineage, and those of groups
// that include the instance.
const coverage = `
	WITH RECURSIVE related (instance_id, scope_id) AS (
		SELECT m.instance_id, m.group_id FROM group_matches m WHERE m.workspace_id = $1 AND m.instance_id = ANY ($2)
		UNION
		SELECT r.instance_id, e.parent_id FROM related r
		JOIN group_edges e ON e.workspace_id = $1 AND e.child_id = r.scope_id
	)
	SELECT i.id AS instance_id, p.id, p.volume, p.path, p.scope_id, p.environment_id
	FROM instances i JOIN scopes s ON s.id = i.application_id
	JOIN policies p ON p.workspace_id = i.workspace_id AND p.kind = 'protected' AND p.deleted_at IS NULL
		AND (p.environment_id IS NULL OR p.environment_id = i.environment_id)
		AND (p.instance_id IS NULL OR p.instance_id = i.id)
		AND (p.scope_id = ANY (s.lineage)
			OR p.scope_id IN (SELECT r.scope_id FROM related r WHERE r.instance_id = i.id))
	WHERE i.workspace_id = $1 AND i.id = ANY ($2)`

// resolve returns every rule of the instances. Whoever may reveal secrets where a rule is defined is free of it, so the
// administrator of one application cannot lift what the workspace protects.
func resolve(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	instances []uuid.UUID,
) (map[uuid.UUID][]entry, error) {
	statement := `SELECT c.instance_id, c.id, c.volume, c.path, ` + access.ScopedClause(ctx, "c.scope_id", "c.environment_id", 3) + `
		FROM (` + coverage + `) c ORDER BY c.id`

	rows, err := source.Query(
		ctx, statement, workspace, instances, access.Subject(ctx), access.Allowed(ctx, access.SecretReveal),
	)

	if err != nil {
		return nil, fmt.Errorf("read protected paths: %w", err)
	}

	var instance, policy uuid.UUID
	var volume, path string
	var lifted bool

	found := map[uuid.UUID][]entry{}

	_, err = pgx.ForEachRow(rows, []any{&instance, &policy, &volume, &path, &lifted}, func() error {
		id := policy
		rule := protection.Rule{Volume: volume, Path: path, Source: "policy " + id.String()}
		found[instance] = append(found[instance], entry{rule: rule, policy: &id, lifted: lifted})

		return nil
	})

	if err != nil {
		return nil, fmt.Errorf("read protected paths: %w", err)
	}

	return found, addTemplates(ctx, source, workspace, instances, found)
}

// addTemplates adds the rules of the templates that the instances' applications pin in the published configuration.
func addTemplates(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	instances []uuid.UUID,
	found map[uuid.UUID][]entry,
) error {
	statement := `
		SELECT i.application_id, i.environment_id, array_agg(i.id),
			` + access.ScopedClause(ctx, "i.application_id", "i.environment_id", 3) + `
		FROM instances i
		WHERE i.workspace_id = $1 AND i.id = ANY ($2) AND EXISTS (SELECT 1 FROM templates t WHERE t.workspace_id = $1)
		GROUP BY i.application_id, i.environment_id`

	type place struct {
		Application uuid.UUID
		Environment uuid.UUID
		Instances   []uuid.UUID
		Lifted      bool
	}

	rows, err := source.Query(
		ctx, statement, workspace, instances, access.Subject(ctx), access.Allowed(ctx, access.SecretReveal),
	)

	if err != nil {
		return fmt.Errorf("read applications: %w", err)
	}

	places, err := pgx.CollectRows(rows, pgx.RowToStructByPos[place])

	if err != nil {
		return fmt.Errorf("read applications: %w", err)
	}

	for _, place := range places {
		rules, err := configuration.ResolveProtected(ctx, source, workspace, place.Application, place.Environment)

		var refused *fault.Error

		// Rules that cannot be resolved must not open a path. Nobody else needs them.
		if place.Lifted && errors.As(err, &refused) {
			continue
		}

		if err != nil {
			return fmt.Errorf("resolve template protection: %w", err)
		}

		for _, instance := range place.Instances {
			for _, rule := range rules {
				found[instance] = append(found[instance], entry{rule: rule, lifted: place.Lifted})
			}
		}
	}

	return nil
}
