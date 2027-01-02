package backups

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/groups"
)

// InstanceRef identifies one instance that a scope or batch resolves to.
type InstanceRef struct {
	ID uuid.UUID `json:"id"`

	Application uuid.UUID `json:"applicationId"`

	Environment uuid.UUID `json:"environmentId"`

	Name string `json:"name"`
}

// Resolver expands a scope into the instances it covers. The default uses the group resolver, which includes homes,
// included members, and rules.
type Resolver interface {
	Instances(ctx context.Context, source database.Source, workspace uuid.UUID, scope uuid.UUID) ([]InstanceRef, error)
}

// GroupResolver resolves a scope through the group membership rules.
type GroupResolver struct{}

func (GroupResolver) Instances(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	scope uuid.UUID,
) ([]InstanceRef, error) {
	found, err := groups.ResolveInstances(ctx, source, workspace, scope)

	if err != nil {
		return nil, err
	}

	out := make([]InstanceRef, len(found))

	for index, item := range found {
		out[index] = InstanceRef{
			ID: item.ID, Application: item.Application, Environment: item.Environment, Name: item.Name,
		}
	}

	return out, nil
}

type policyRow struct {
	ID uuid.UUID

	Workspace uuid.UUID

	Scope *uuid.UUID

	Instance *uuid.UUID

	Name string

	Enabled bool

	RetentionDays int

	RetentionCount int

	Exclude []string

	Protect bool

	AuthorKind string

	AuthorID uuid.UUID

	AuthorName string

	CreatedAt time.Time

	UpdatedAt time.Time

	// Schedule is the policy's optional schedule, loaded separately from its own table.
	Schedule *scheduleRow
}

const policyColumns = `
	p.id, p.workspace_id, p.scope_id, p.instance_id, p.name, p.enabled, p.retention_days, p.retention_count,
	p.exclude, p.protect, p.author_kind, p.author_id, p.author_name, p.created_at, p.updated_at`

func scanPolicy(row pgx.CollectableRow) (*policyRow, error) {
	found := &policyRow{}
	err := row.Scan(
		&found.ID, &found.Workspace, &found.Scope, &found.Instance, &found.Name, &found.Enabled,
		&found.RetentionDays, &found.RetentionCount, &found.Exclude, &found.Protect, &found.AuthorKind,
		&found.AuthorID, &found.AuthorName, &found.CreatedAt, &found.UpdatedAt,
	)

	return found, err
}

func (handler *Handler) rootScope(ctx context.Context, source database.Source, workspace uuid.UUID) (uuid.UUID, error) {
	var id uuid.UUID

	err := source.QueryRow(ctx, "SELECT id FROM scopes WHERE workspace_id = $1 AND kind = 'root'", workspace).Scan(&id)

	if err != nil {
		return uuid.Nil, fault.Missing("workspace")
	}

	return id, nil
}

// requirePolicyTarget authorises an action at the policy's target.
func requirePolicyTarget(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	scope *uuid.UUID,
	instance *uuid.UUID,
	permission access.Permission,
) error {
	if instance != nil {
		info, err := loadInstance(ctx, source, workspace, *instance)

		if err != nil {
			return err
		}

		return access.Require(ctx, source, access.Request{
			Workspace: workspace, Permission: permission, Scope: info.Application, Environment: &info.Environment,
		})
	}

	var target uuid.UUID

	if scope != nil {
		target = *scope
	}

	return access.Require(ctx, source, access.Request{Workspace: workspace, Permission: permission, Scope: target})
}

// applicable returns the enabled policies that reach an instance, excluding active exemptions.
func applicable(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	instance instanceInfo,
	at time.Time,
) ([]*policyRow, error) {
	const statement = `
		WITH RECURSIVE matched (id) AS (
			SELECT m.group_id FROM group_matches m
			WHERE m.workspace_id = $1 AND m.instance_id = $2
			UNION
			SELECT e.parent_id FROM matched x JOIN group_edges e ON e.workspace_id = $1 AND e.child_id = x.id
		)
		SELECT ` + policyColumns + `
		FROM backup_policies p
		WHERE p.workspace_id = $1 AND p.enabled
			AND (p.instance_id = $2 OR (p.scope_id IS NOT NULL AND p.scope_id IN (SELECT id FROM matched)))
			AND NOT EXISTS (
				SELECT 1 FROM backup_policy_exemptions e
				WHERE e.policy_id = p.id AND e.instance_id = $2 AND (e.ends_at IS NULL OR e.ends_at > $3))
		ORDER BY p.created_at, p.id`

	return collect(ctx, source, scanPolicy, statement, workspace, instance.ID, at)
}

// effectiveSettings combines every policy that reaches an instance. Policies that add work all apply; retention
// takes the longest and largest values so one policy cannot delete what another keeps.
type effectiveSettings struct {
	RetentionDays int

	RetentionCount int

	Exclude []string

	Protect bool

	PolicyID *uuid.UUID
}

func settingsFor(policies []*policyRow) effectiveSettings {
	settings := effectiveSettings{RetentionDays: defaultRetentionDays, RetentionCount: defaultRetentionCount}

	if len(policies) > 0 {
		settings.RetentionDays, settings.RetentionCount = 0, 0
	}

	for _, policy := range policies {
		if policy.RetentionDays > settings.RetentionDays {
			settings.RetentionDays = policy.RetentionDays
		}

		if policy.RetentionCount > settings.RetentionCount {
			settings.RetentionCount = policy.RetentionCount
		}

		settings.Exclude = append(settings.Exclude, policy.Exclude...)
		settings.Protect = settings.Protect || policy.Protect

		if settings.PolicyID == nil {
			id := policy.ID
			settings.PolicyID = &id
		}
	}

	settings.Exclude = uniqueStrings(settings.Exclude)

	return settings
}

func uniqueStrings(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))

	for _, item := range values {
		if item == "" || seen[item] {
			continue
		}

		seen[item] = true
		out = append(out, item)
	}

	sort.Strings(out)

	return out
}

// PolicyInput is what a request supplies to create or change a policy.
type PolicyInput struct {
	Name string `json:"name"`

	Enabled bool `json:"enabled"`

	RetentionDays int `json:"retentionDays"`

	RetentionCount int `json:"retentionCount"`

	Exclude []string `json:"exclude"`

	Protect bool `json:"protect"`

	ScopeID *uuid.UUID `json:"scopeId,omitempty"`

	InstanceID *uuid.UUID `json:"instanceId,omitempty"`
}

func validatePolicy(input PolicyInput) error {
	if len(input.Name) < 1 || len(input.Name) > 120 {
		return fault.Invalid("A policy needs a name of at most 120 characters.").Detailed(map[string]any{"field": "name"})
	}

	if input.RetentionDays < 1 || input.RetentionDays > 3650 {
		return fault.Invalid("Retention days must be between 1 and 3650.").Detailed(map[string]any{"field": "retentionDays"})
	}

	if input.RetentionCount < 1 || input.RetentionCount > 1000 {
		return fault.Invalid("Retention count must be between 1 and 1000.").Detailed(map[string]any{"field": "retentionCount"})
	}

	if (input.ScopeID == nil) == (input.InstanceID == nil) {
		return fault.Invalid("Name either an application, group, or workspace, or an instance, not both.").Detailed(map[string]any{"field": "scopeId"})
	}

	for _, pattern := range input.Exclude {
		if len(pattern) > 512 {
			return fault.Invalid("An exclusion pattern is too long.").Detailed(map[string]any{"field": "exclude"})
		}
	}

	return nil
}

func normaliseScope(ctx context.Context, source database.Source, workspace uuid.UUID, scope *uuid.UUID) (uuid.UUID, error) {
	if scope == nil {
		return rootScopeFor(ctx, source, workspace)
	}

	var found uuid.UUID
	err := source.QueryRow(
		ctx, "SELECT id FROM scopes WHERE workspace_id = $1 AND id = $2",
		workspace, *scope,
	).Scan(&found)

	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, fault.Missing("scope")
	}

	if err != nil {
		return uuid.Nil, err
	}

	return found, nil
}

func rootScopeFor(ctx context.Context, source database.Source, workspace uuid.UUID) (uuid.UUID, error) {
	return (&Handler{}).rootScope(ctx, source, workspace)
}

// ListPolicies lists policies the caller may read.
func (handler *Handler) listPolicies(
	ctx context.Context,
	workspace uuid.UUID,
	instanceID *uuid.UUID,
) ([]*policyRow, error) {
	if err := access.Anywhere(ctx, handler.pool, workspace, access.BackupRead); err != nil {
		return nil, err
	}

	statement := "SELECT " + policyColumns + " FROM backup_policies p WHERE p.workspace_id = $1"

	arguments := []any{workspace}

	if instanceID != nil {
		statement += " AND p.instance_id = $2"
		arguments = append(arguments, *instanceID)
	}

	statement += " ORDER BY p.created_at, p.id"

	found, err := collect(ctx, handler.pool, scanPolicy, statement, arguments...)

	if err != nil {
		return nil, err
	}

	visible := make([]*policyRow, 0, len(found))

	for _, policy := range found {
		if err := requirePolicyTarget(ctx, handler.pool, workspace, policy.Scope, policy.Instance, access.BackupRead); err == nil {
			visible = append(visible, policy)
		}
	}

	if err := attachSchedules(ctx, handler.pool, workspace, visible); err != nil {
		return nil, err
	}

	return visible, nil
}

func (handler *Handler) getPolicy(ctx context.Context, workspace, id uuid.UUID) (*policyRow, error) {
	found, err := collect(
		ctx, handler.pool, scanPolicy,
		"SELECT "+policyColumns+" FROM backup_policies p WHERE p.workspace_id = $1 AND p.id = $2", workspace, id,
	)

	if err != nil {
		return nil, err
	}

	if len(found) == 0 {
		return nil, fault.Missing("backup policy")
	}

	if err := requirePolicyTarget(ctx, handler.pool, workspace, found[0].Scope, found[0].Instance, access.BackupRead); err != nil {
		return nil, err
	}

	if err := attachSchedules(ctx, handler.pool, workspace, found); err != nil {
		return nil, err
	}

	return found[0], nil
}

func (handler *Handler) createPolicy(ctx context.Context, workspace uuid.UUID, input PolicyInput) (*policyRow, error) {
	if err := validatePolicy(input); err != nil {
		return nil, err
	}

	var scope, instance *uuid.UUID

	if input.ScopeID != nil {
		id, err := normaliseScope(ctx, handler.pool, workspace, input.ScopeID)

		if err != nil {
			return nil, err
		}

		scope = &id
	}

	if input.InstanceID != nil {
		instance = input.InstanceID
	}

	if err := requirePolicyTarget(ctx, handler.pool, workspace, scope, instance, access.ScheduleManage); err != nil {
		return nil, err
	}

	author := access.Author(ctx)
	var created *policyRow

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		id, err := uuid.NewV7()

		if err != nil {
			return err
		}

		_, err = tx.Exec(ctx, `
			INSERT INTO backup_policies (id, workspace_id, scope_id, instance_id, name, enabled, retention_days,
				retention_count, exclude, protect, author_kind, author_id, author_name)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`,
			id, workspace, scope, instance, input.Name, input.Enabled, input.RetentionDays, input.RetentionCount,
			normaliseExcludes(input.Exclude), input.Protect, author.Kind, author.ID, author.Name,
		)

		if err != nil {
			return err
		}

		created, err = findPolicy(ctx, tx, workspace, id)

		if err != nil {
			return err
		}

		return audit.Write(ctx, tx, policyAudit(ctx, workspace, "backup.policy_created", created))
	})

	if err == nil && created != nil {
		if err = attachSchedules(ctx, handler.pool, workspace, []*policyRow{created}); err != nil {
			return nil, err
		}
	}

	return created, err
}

func (handler *Handler) updatePolicy(ctx context.Context, workspace, id uuid.UUID, input PolicyInput) (*policyRow, error) {
	if err := validatePolicy(input); err != nil {
		return nil, err
	}

	existing, err := handler.findPolicyForWrite(ctx, workspace, id)

	if err != nil {
		return nil, err
	}

	var scope, instance *uuid.UUID

	if input.ScopeID != nil {
		normalised, err := normaliseScope(ctx, handler.pool, workspace, input.ScopeID)

		if err != nil {
			return nil, err
		}

		scope = &normalised
	}

	if input.InstanceID != nil {
		instance = input.InstanceID
	}

	if err := requirePolicyTarget(ctx, handler.pool, workspace, scope, instance, access.ScheduleManage); err != nil {
		return nil, err
	}

	author := access.Author(ctx)

	var updated *policyRow

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			UPDATE backup_policies SET scope_id = $3, instance_id = $4, name = $5, enabled = $6,
				retention_days = $7, retention_count = $8, exclude = $9, protect = $10, author_kind = $11, author_id = $12,
				author_name = $13, updated_at = now()
			WHERE workspace_id = $1 AND id = $2`,
			workspace, id, scope, instance, input.Name, input.Enabled, input.RetentionDays, input.RetentionCount,
			normaliseExcludes(input.Exclude), input.Protect, author.Kind, author.ID, author.Name,
		)

		if err != nil {
			return err
		}

		// Scheduled backups run in the name of whoever decided last what they cover, never in another person's.
		_, err = tx.Exec(ctx, `
			UPDATE backup_schedules SET author_kind = $3, author_id = $4, author_name = $5, updated_at = now()
			WHERE workspace_id = $1 AND policy_id = $2`, workspace, id, author.Kind, author.ID, author.Name)

		if err != nil {
			return err
		}

		updated, err = findPolicy(ctx, tx, workspace, id)

		if err != nil {
			return err
		}

		record := policyAudit(ctx, workspace, "backup.policy_updated", updated)
		record.Details["previousName"] = existing.Name

		return audit.Write(ctx, tx, record)
	})

	if err == nil && updated != nil {
		if err = attachSchedules(ctx, handler.pool, workspace, []*policyRow{updated}); err != nil {
			return nil, err
		}
	}

	return updated, err
}

func (handler *Handler) findPolicyForWrite(ctx context.Context, workspace, id uuid.UUID) (*policyRow, error) {
	found, err := collect(
		ctx, handler.pool, scanPolicy,
		"SELECT "+policyColumns+" FROM backup_policies p WHERE p.workspace_id = $1 AND p.id = $2", workspace, id,
	)

	if err != nil {
		return nil, err
	}

	if len(found) == 0 {
		return nil, fault.Missing("backup policy")
	}

	if err := requirePolicyTarget(ctx, handler.pool, workspace, found[0].Scope, found[0].Instance, access.ScheduleManage); err != nil {
		return nil, err
	}

	return found[0], nil
}

func (handler *Handler) deletePolicy(ctx context.Context, workspace, id uuid.UUID) error {
	existing, err := handler.findPolicyForWrite(ctx, workspace, id)

	if err != nil {
		return err
	}

	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "DELETE FROM backup_policies WHERE workspace_id = $1 AND id = $2", workspace, id); err != nil {
			return err
		}

		return audit.Write(ctx, tx, policyAudit(ctx, workspace, "backup.policy_deleted", existing))
	})
}

func findPolicy(ctx context.Context, source database.Source, workspace, id uuid.UUID) (*policyRow, error) {
	found, err := collect(
		ctx, source, scanPolicy,
		"SELECT "+policyColumns+" FROM backup_policies p WHERE p.workspace_id = $1 AND p.id = $2", workspace, id,
	)

	if err != nil {
		return nil, err
	}

	if len(found) == 0 {
		return nil, fault.Missing("backup policy")
	}

	return found[0], nil
}

func policyAudit(ctx context.Context, workspace uuid.UUID, action string, policy *policyRow) audit.Record {
	record := audit.Record{
		Workspace: workspace, Action: action, Kind: "backup_policy", Resource: policy.ID,
		Details: map[string]any{
			"name": policy.Name, "enabled": policy.Enabled, "retentionDays": policy.RetentionDays,
			"retentionCount": policy.RetentionCount, "protect": policy.Protect, "exclude": policy.Exclude,
		},
	}

	if policy.Scope != nil {
		record.Scope = *policy.Scope
		record.Details["scopeId"] = *policy.Scope
	}

	if policy.Instance != nil {
		record.Details["instanceId"] = *policy.Instance
	}

	return record
}

// PolicyPreview reports the instances that would gain or lose a policy if it were saved as proposed. When id is nil
// the policy is new.
type PolicyPreview struct {
	Gained []InstanceRef `json:"gained"`

	Lost []InstanceRef `json:"lost"`

	Unchanged int `json:"unchanged"`
}

func (handler *Handler) previewPolicy(
	ctx context.Context,
	workspace uuid.UUID,
	id *uuid.UUID,
	input PolicyInput,
) (*PolicyPreview, error) {
	if err := validatePolicy(input); err != nil {
		return nil, err
	}

	var scope, instance *uuid.UUID

	if input.ScopeID != nil {
		normalised, err := normaliseScope(ctx, handler.pool, workspace, input.ScopeID)

		if err != nil {
			return nil, err
		}

		scope = &normalised
	}

	if input.InstanceID != nil {
		instance = input.InstanceID
	}

	if err := requirePolicyTarget(ctx, handler.pool, workspace, scope, instance, access.ScheduleManage); err != nil {
		return nil, err
	}

	existingGained := map[uuid.UUID]InstanceRef{}
	existingLost := map[uuid.UUID]InstanceRef{}

	if id != nil {
		existing, err := findPolicy(ctx, handler.pool, workspace, *id)

		if err != nil {
			return nil, err
		}

		if err := requirePolicyTarget(
			ctx, handler.pool, workspace, existing.Scope, existing.Instance, access.ScheduleManage,
		); err != nil {
			return nil, err
		}

		old, err := handler.policyTargets(ctx, workspace, existing)

		if err != nil {
			return nil, err
		}

		// Compare against the proposed enabled state and target.
		proposed := &policyRow{
			ID: existing.ID, Workspace: workspace, Scope: scope, Instance: instance, Enabled: input.Enabled,
		}
		next, err := handler.policyTargets(ctx, workspace, proposed)

		if err != nil {
			return nil, err
		}

		oldSet := map[uuid.UUID]InstanceRef{}
		for _, item := range old {
			oldSet[item.ID] = item
		}

		newSet := map[uuid.UUID]InstanceRef{}
		for _, item := range next {
			newSet[item.ID] = item
		}

		for key, item := range newSet {
			if _, had := oldSet[key]; !had {
				existingGained[key] = item
			}
		}

		for key, item := range oldSet {
			if _, has := newSet[key]; !has {
				existingLost[key] = item
			}
		}

		preview := &PolicyPreview{Gained: sortedRefs(existingGained), Lost: sortedRefs(existingLost)}

		return preview, handler.auditPreview(ctx, workspace, preview)
	}

	proposed := &policyRow{Workspace: workspace, Scope: scope, Instance: instance, Enabled: input.Enabled, ID: uuid.New()}
	targets, err := handler.policyTargets(ctx, workspace, proposed)

	if err != nil {
		return nil, err
	}

	preview := &PolicyPreview{Gained: targets, Lost: []InstanceRef{}}

	return preview, handler.auditPreview(ctx, workspace, preview)
}

func (handler *Handler) auditPreview(ctx context.Context, workspace uuid.UUID, preview *PolicyPreview) error {
	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		return audit.Write(ctx, tx, audit.Record{
			Workspace: workspace, Action: "backup.policy_previewed", Kind: "backup_policy",
			Details: map[string]any{"gained": len(preview.Gained), "lost": len(preview.Lost)},
		})
	})
}

func (handler *Handler) policyTargets(
	ctx context.Context,
	workspace uuid.UUID,
	policy *policyRow,
) ([]InstanceRef, error) {
	if policy.Instance != nil {
		info, err := loadInstance(ctx, handler.pool, workspace, *policy.Instance)

		if err != nil {
			if isCode(err, "not_found") {
				return []InstanceRef{}, nil
			}

			return nil, err
		}

		return []InstanceRef{{ID: info.ID, Application: info.Application, Environment: info.Environment, Name: info.Name}}, nil
	}

	if !policy.Enabled {
		return []InstanceRef{}, nil
	}

	scope := uuid.Nil

	if policy.Scope != nil {
		scope = *policy.Scope
	}

	if scope == uuid.Nil {
		root, err := handler.rootScope(ctx, handler.pool, workspace)

		if err != nil {
			return nil, err
		}

		scope = root
	}

	return handler.resolver.Instances(ctx, handler.pool, workspace, scope)
}

func sortedRefs(set map[uuid.UUID]InstanceRef) []InstanceRef {
	out := make([]InstanceRef, 0, len(set))

	for _, item := range set {
		out = append(out, item)
	}

	sort.Slice(out, func(first, second int) bool {
		if out[first].Name != out[second].Name {
			return out[first].Name < out[second].Name
		}

		return out[first].ID.String() < out[second].ID.String()
	})

	return out
}

// Exemption is one instance excused from one policy.
type Exemption struct {
	ID uuid.UUID `json:"id"`

	PolicyID uuid.UUID `json:"policyId"`

	InstanceID uuid.UUID `json:"instanceId"`

	InstanceName string `json:"instanceName"`

	Reason string `json:"reason"`

	EndsAt *time.Time `json:"endsAt,omitempty"`

	AuthorKind string `json:"authorKind"`

	AuthorID uuid.UUID `json:"authorId"`

	AuthorName string `json:"authorName"`

	CreatedAt time.Time `json:"createdAt"`
}

func (handler *Handler) listExemptions(ctx context.Context, workspace, policyID uuid.UUID) ([]Exemption, error) {
	policy, err := findPolicy(ctx, handler.pool, workspace, policyID)

	if err != nil {
		return nil, err
	}

	if err := requirePolicyTarget(ctx, handler.pool, workspace, policy.Scope, policy.Instance, access.BackupRead); err != nil {
		return nil, err
	}

	const statement = `
		SELECT e.id, e.policy_id, e.instance_id, i.name, e.reason, e.ends_at, e.author_kind, e.author_id,
			e.author_name, e.created_at
		FROM backup_policy_exemptions e JOIN instances i ON i.id = e.instance_id
		WHERE e.workspace_id = $1 AND e.policy_id = $2 ORDER BY e.created_at, e.id`

	return collect(ctx, handler.pool, func(row pgx.CollectableRow) (Exemption, error) {
		var found Exemption
		err := row.Scan(
			&found.ID, &found.PolicyID, &found.InstanceID, &found.InstanceName, &found.Reason, &found.EndsAt,
			&found.AuthorKind, &found.AuthorID, &found.AuthorName, &found.CreatedAt,
		)

		return found, err
	}, statement, workspace, policyID)
}

type ExemptionInput struct {
	Reason string `json:"reason"`

	EndsAt *time.Time `json:"endsAt,omitempty"`
}

func (handler *Handler) addExemption(
	ctx context.Context,
	workspace, policyID, instanceID uuid.UUID,
	input ExemptionInput,
) (*Exemption, error) {
	if len(input.Reason) < 1 || len(input.Reason) > 500 {
		return nil, fault.Invalid("An exemption needs a reason of at most 500 characters.").Detailed(map[string]any{"field": "reason"})
	}

	if input.EndsAt != nil && input.EndsAt.Before(time.Now()) {
		return nil, fault.Invalid("The end of an exemption must be in the future.").Detailed(map[string]any{"field": "endsAt"})
	}

	policy, err := findPolicy(ctx, handler.pool, workspace, policyID)

	if err != nil {
		return nil, err
	}

	if err := requirePolicyTarget(ctx, handler.pool, workspace, policy.Scope, policy.Instance, access.ScheduleManage); err != nil {
		return nil, err
	}

	info, err := loadInstance(ctx, handler.pool, workspace, instanceID)

	if err != nil {
		return nil, err
	}

	author := access.Author(ctx)

	var created *Exemption

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		id, err := uuid.NewV7()

		if err != nil {
			return err
		}

		_, err = tx.Exec(ctx, `
			INSERT INTO backup_policy_exemptions (id, workspace_id, policy_id, instance_id, reason, ends_at,
				author_kind, author_id, author_name)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
			id, workspace, policyID, instanceID, input.Reason, input.EndsAt, author.Kind, author.ID, author.Name,
		)

		if err != nil {
			if database.Constraint(err) == "backup_policy_exemptions_policy_id_instance_id_key" {
				return fault.Conflict("exemption_exists", "The instance already has an exemption from this policy.")
			}

			return err
		}

		_, err = tx.Exec(ctx, "UPDATE backup_policies SET updated_at = now() WHERE workspace_id = $1 AND id = $2", workspace, policyID)

		if err != nil {
			return err
		}

		created = &Exemption{
			ID: id, PolicyID: policyID, InstanceID: instanceID, InstanceName: info.Name, Reason: input.Reason,
			EndsAt: input.EndsAt, AuthorKind: author.Kind, AuthorID: author.ID, AuthorName: author.Name,
			CreatedAt: time.Now(),
		}

		record := audit.Record{
			Workspace: workspace, Action: "backup.exemption_added", Kind: "backup_policy", Resource: policyID,
			Details: map[string]any{
				"exemptionId": id, "instanceId": instanceID, "reason": input.Reason, "endsAt": input.EndsAt,
			},
		}

		if policy.Scope != nil {
			record.Scope = *policy.Scope
		}

		return audit.Write(ctx, tx, record)
	})

	return created, err
}

func (handler *Handler) deleteExemption(ctx context.Context, workspace, policyID, exemptionID uuid.UUID) error {
	policy, err := findPolicy(ctx, handler.pool, workspace, policyID)

	if err != nil {
		return err
	}

	if err := requirePolicyTarget(ctx, handler.pool, workspace, policy.Scope, policy.Instance, access.ScheduleManage); err != nil {
		return err
	}

	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			DELETE FROM backup_policy_exemptions WHERE workspace_id = $1 AND policy_id = $2 AND id = $3`,
			workspace, policyID, exemptionID,
		)

		if err != nil {
			return err
		}

		if tag.RowsAffected() == 0 {
			return fault.Missing("exemption")
		}

		record := audit.Record{
			Workspace: workspace, Action: "backup.exemption_removed", Kind: "backup_policy", Resource: policyID,
			Details: map[string]any{"exemptionId": exemptionID},
		}

		if policy.Scope != nil {
			record.Scope = *policy.Scope
		}

		return audit.Write(ctx, tx, record)
	})
}
