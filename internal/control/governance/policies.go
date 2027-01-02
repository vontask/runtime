package governance

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protection"
)

const describePolicy = `
	SELECT p.id, p.kind, p.scope_id, p.environment_id, p.instance_id, nullif(p.path, ''),
		CASE WHEN p.volume <> '*' THEN p.volume END, p.note, p.version, v.mandatory,
		v.approvals, v.reviewers, v.separate_authors, v.separate_publisher, v.loop, v.detection, v.author_kind,
		v.author_id, v.author_name, p.created_at, v.created_at
	FROM policies p JOIN policy_versions v ON v.policy_id = p.id AND v.version = p.version
	WHERE p.workspace_id = $1 AND p.deleted_at IS NULL`

func (handler *Handler) ListPolicies(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.ListPoliciesParams,
) {
	ctx := r.Context()
	statement := describePolicy + `
		AND ($2::uuid IS NULL OR p.id > $2) AND ($3::uuid IS NULL OR p.scope_id = $3)
		AND ($4::text IS NULL OR p.kind = $4) AND ` + access.ScopedClause(ctx, "p.scope_id", "p.environment_id", 5) + `
		ORDER BY p.id LIMIT $7`

	if err := access.Anywhere(ctx, handler.pool, workspace, access.ConfigRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	after, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)
	subject := access.Subject(ctx)
	roles := access.Allowed(ctx, access.ConfigRead)

	rows, err := handler.pool.Query(
		ctx, statement, workspace, after, params.ScopeID, params.Kind, subject, roles, limit+1,
	)

	if err != nil {
		httpapi.Fail(w, r, protectReading(err))

		return
	}

	policies, err := pgx.CollectRows(rows, scanPolicy)

	if err != nil {
		httpapi.Fail(w, r, protectReading(err))

		return
	}

	items, next, err := httpapi.Paginate(policies, limit, func(policy generated.Policy) uuid.UUID {
		return policy.ID
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.PolicyPage{Items: items, NextCursor: next})
}

func (handler *Handler) GetPolicy(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.PolicyPath,
) {
	policy, err := findPolicy(r.Context(), handler.pool, workspace, id, access.ConfigRead)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, policy)
}

func (handler *Handler) ListPolicyVersions(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.PolicyPath,
	params generated.ListPolicyVersionsParams,
) {
	// A deleted policy keeps its history, so this does not go through the policies in effect.
	const find = "SELECT scope_id, environment_id FROM policies WHERE workspace_id = $1 AND id = $2"

	const list = `
		SELECT version, mandatory, approvals, reviewers, separate_authors, separate_publisher, loop, detection,
			deleted, author_kind, author_id, author_name, created_at
		FROM policy_versions WHERE policy_id = $1 AND ($2::integer IS NULL OR version < $2)
		ORDER BY version DESC LIMIT $3`

	ctx := r.Context()
	request := access.Request{Workspace: workspace, Permission: access.ConfigRead}

	err := handler.pool.QueryRow(ctx, find, workspace, id).Scan(&request.Scope, &request.Environment)

	if errors.Is(err, pgx.ErrNoRows) {
		err = fault.Missing("policy")
	} else if err == nil {
		err = requireResource(ctx, handler.pool, request, "policy")
	}

	if err != nil {
		httpapi.Fail(w, r, protectReading(err))

		return
	}

	before, err := httpapi.Position[int](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)
	rows, err := handler.pool.Query(ctx, list, id, before, limit+1)

	if err != nil {
		httpapi.Fail(w, r, protectReading(err))

		return
	}

	versions, err := pgx.CollectRows(rows, scanVersion)

	if err != nil {
		httpapi.Fail(w, r, protectReading(err))

		return
	}

	items, next, err := httpapi.Paginate(versions, limit, func(version generated.PolicyVersion) int {
		return version.Version
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.PolicyVersionPage{Items: items, NextCursor: next})
}

func (handler *Handler) GetEffectivePolicy(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.GetEffectivePolicyParams,
) {
	ctx := r.Context()

	asked := policy{scope: params.ScopeID, environment: params.EnvironmentID, instance: params.InstanceID}

	known := true

	if asked.instance != nil {
		var err error

		if known, err = locateInstance(ctx, handler.pool, workspace, &asked); err != nil {
			httpapi.Fail(w, r, protectReading(err))

			return
		}
	}

	request := access.Request{
		Workspace:   workspace,
		Permission:  access.ConfigRead,
		Scope:       asked.scope,
		Environment: asked.environment,
	}

	err := access.Require(ctx, handler.pool, request)

	if err == nil && !known {
		err = fault.Missing("instance")
	}

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	book, err := loadRules(ctx, handler.pool, workspace, []uuid.UUID{params.ScopeID}, params.Kind)

	if err != nil {
		httpapi.Fail(w, r, protectReading(err))

		return
	}

	name := ""

	if params.Path != nil {
		name = *params.Path
	}

	sources := []generated.PolicySource{}

	for _, source := range book.explainPlace(params.Kind, asked.scope, asked.environment, asked.instance, name) {
		// An ancestor's policy decides here, so whoever reads this place may read it.
		policy, err := readPolicy(ctx, handler.pool, workspace, source.policy.id)

		if err != nil {
			httpapi.Fail(w, r, protectReading(err))

			return
		}

		sources = append(sources, generated.PolicySource{
			Policy: policy, Applies: source.reason != generated.ReasonReplaced, Reason: source.reason,
		})
	}

	effective := generated.EffectivePolicy{Sources: sources}

	if params.Kind == generated.PolicyLoop {
		combined := combineLoop(book.coverPlace(params.Kind, asked.scope, asked.environment, asked.instance))

		if rule, found := combined.Match(name); found {
			effective.Loop = &rule.Settings
			effective.Loop.Discovery = describeDiscovery(combined.Discovery)
		}
	}

	if params.Kind == generated.PolicyDetection {
		effective.Detection = combineDetection(book.coverPlace(params.Kind, asked.scope, asked.environment, nil))
	}

	httpapi.Respond(w, r, http.StatusOK, effective)
}

func (handler *Handler) CreatePolicy(w http.ResponseWriter, r *http.Request, workspace generated.WorkspaceID) {
	ctx := r.Context()

	var body generated.PolicyCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var policy generated.Policy

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		policy, err = handler.addPolicy(ctx, tx, workspace, body)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, protectReading(err))

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, policy)
}

func (handler *Handler) UpdatePolicy(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.PolicyPath,
) {
	ctx := r.Context()

	var body generated.PolicyUpdate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var policy generated.Policy

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		policy, err = handler.changePolicy(ctx, tx, workspace, id, body)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, protectReading(err))

		return
	}

	httpapi.Respond(w, r, http.StatusOK, policy)
}

func (handler *Handler) DeletePolicy(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.PolicyPath,
) {
	ctx := r.Context()

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		return handler.removePolicy(ctx, tx, workspace, id)
	})

	if err != nil {
		httpapi.Fail(w, r, protectReading(err))

		return
	}

	httpapi.Respond(w, r, http.StatusNoContent, nil)
}

func (handler *Handler) addPolicy(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	body generated.PolicyCreate,
) (generated.Policy, error) {
	const insert = `
		INSERT INTO policies (id, workspace_id, kind, scope_id, environment_id, instance_id, volume, path, note)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`

	if err := lockWorkspace(ctx, tx, workspace); err != nil {
		return generated.Policy{}, err
	}

	if body.ScopeID == uuid.Nil {
		return generated.Policy{}, fault.Missing("scope")
	}

	created := policy{
		kind: body.Kind, scope: body.ScopeID, environment: body.EnvironmentID, instance: body.InstanceID, version: 1,
		volume: protection.Everywhere,
	}

	var known bool
	var err error

	if created.instance != nil {
		if known, err = locateInstance(ctx, tx, workspace, &created); err != nil {
			return generated.Policy{}, err
		}
	}

	request := access.Request{
		Workspace:   workspace,
		Permission:  access.PolicyManage,
		Scope:       created.scope,
		Environment: created.environment,
	}

	if err := access.Require(ctx, tx, request); err != nil {
		return generated.Policy{}, err
	}

	if created.instance != nil {
		if created.kind != generated.PolicyLoop && created.kind != generated.PolicyProtected {
			return generated.Policy{}, fault.Invalid("Only live change and protected policies can be limited to an instance.")
		}

		if !known {
			return generated.Policy{}, fault.Missing("instance")
		}
	}

	if created.kind == generated.PolicyProtected {
		if err := created.protectPlace(body); err != nil {
			return generated.Policy{}, err
		}
	} else if body.Volume != nil || body.Note != nil {
		return generated.Policy{}, fault.Invalid("Only a protected policy has a volume or a note.")
	} else if body.Path != nil {
		created.path = *body.Path

		if created.kind != generated.PolicyPublication && created.kind != generated.PolicyLoop {
			return generated.Policy{}, fault.Invalid("Only a publication or live change policy can be limited to a path.")
		}

		if err := checkPattern(created.path); err != nil {
			return generated.Policy{}, err
		}
	}

	created.settings, err = checkSettings(ctx, tx, workspace, created.kind, body.Settings)

	if err != nil {
		return generated.Policy{}, err
	}

	if err := admitDetection(ctx, tx, workspace, created); err != nil {
		return generated.Policy{}, err
	}

	if err := admitLoop(ctx, tx, workspace, created, nil); err != nil {
		return generated.Policy{}, err
	}

	if err := checkFloors(ctx, tx, workspace, created); err != nil {
		return generated.Policy{}, err
	}

	err = handler.gate.AdmitChange(ctx, tx, created.describeChange(workspace, "policy.create", nil, &created.settings))

	if err != nil {
		return generated.Policy{}, err
	}

	created.id, err = uuid.NewV7()

	if err != nil {
		return generated.Policy{}, fmt.Errorf("create policy ID: %w", err)
	}

	_, err = tx.Exec(
		ctx, insert, created.id, workspace, created.kind, created.scope, created.environment, created.instance,
		created.volume, created.path, created.note,
	)

	if database.Constraint(err) == "policies_place" {
		return generated.Policy{}, fault.Conflict("policy_exists", "A policy of this kind already covers this place.")
	}

	if err != nil {
		return generated.Policy{}, fmt.Errorf("create policy: %w", err)
	}

	return finishPolicy(ctx, tx, workspace, created, "policy.created", false)
}

func (handler *Handler) changePolicy(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
	body generated.PolicyUpdate,
) (generated.Policy, error) {
	if err := lockWorkspace(ctx, tx, workspace); err != nil {
		return generated.Policy{}, err
	}

	found, err := findPolicy(ctx, tx, workspace, id, access.PolicyManage)

	if err != nil {
		return generated.Policy{}, err
	}

	if found.Version != body.Version {
		return generated.Policy{}, fault.Conflict("policy_changed", "Someone changed this policy. Read it again.")
	}

	changed := restorePolicy(found)
	before := changed.settings

	changed.settings, err = checkSettings(ctx, tx, workspace, changed.kind, body.Settings)

	if err != nil {
		return generated.Policy{}, err
	}

	if err := admitDetection(ctx, tx, workspace, changed); err != nil {
		return generated.Policy{}, err
	}

	if err := admitLoop(ctx, tx, workspace, changed, before.Loop); err != nil {
		return generated.Policy{}, err
	}

	if err := checkFloors(ctx, tx, workspace, changed); err != nil {
		return generated.Policy{}, err
	}

	err = handler.gate.AdmitChange(
		ctx, tx, changed.describeChange(workspace, "policy.update", &before, &changed.settings),
	)

	if err != nil {
		return generated.Policy{}, err
	}

	changed.version++

	return finishPolicy(ctx, tx, workspace, changed, "policy.updated", false)
}

func (handler *Handler) removePolicy(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, id uuid.UUID) error {
	if err := lockWorkspace(ctx, tx, workspace); err != nil {
		return err
	}

	found, err := findPolicy(ctx, tx, workspace, id, access.PolicyManage)

	if err != nil {
		return err
	}

	removed := restorePolicy(found)

	if removed.kind == generated.PolicyProtected {
		err = access.Require(ctx, tx, access.Request{
			Workspace: workspace, Scope: removed.scope, Environment: removed.environment,
			Permission: access.SecretDeclassify,
		})

		if err != nil {
			return err
		}
	}

	err = handler.gate.AdmitChange(ctx, tx, removed.describeChange(workspace, "policy.delete", &removed.settings, nil))

	if err != nil {
		return err
	}

	removed.version++

	_, err = finishPolicy(ctx, tx, workspace, removed, "policy.deleted", true)

	return err
}

// protectPlace takes the place that a new protected policy covers.
func (policy *policy) protectPlace(body generated.PolicyCreate) error {
	if body.Path == nil || *body.Path == "" {
		return fault.Invalid("A protected policy needs a path. A single dot covers the whole place.")
	}

	if body.Volume != nil {
		policy.volume = *body.Volume
	}

	policy.path, policy.note = *body.Path, body.Note

	if err := protection.Validate(protection.Pattern{Volume: policy.volume, Path: policy.path}); err != nil {
		return fault.Unprocessable("protected_path_invalid", "The policy cannot be used: "+err.Error()+".")
	}

	if policy.note != nil && (*policy.note == "" || utf8.RuneCountInString(*policy.note) > 500 ||
		strings.ContainsFunc(*policy.note, unicode.IsControl)) {
		return fault.Invalid("A note has 1 to 500 printable characters.")
	}

	return nil
}

// finishPolicy stores the policy's version as the current one and records it. Earlier versions never change.
func finishPolicy(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	stored policy,
	action string,
	deleted bool,
) (generated.Policy, error) {
	const insert = `
		INSERT INTO policy_versions (policy_id, version, mandatory, approvals, reviewers, separate_authors,
			separate_publisher, loop, detection, deleted, author_kind, author_id, author_name)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`

	const advance = "UPDATE policies SET version = $2, deleted_at = CASE WHEN $3 THEN now() END WHERE id = $1"

	author, settings := access.Current(ctx), stored.settings

	_, err := tx.Exec(
		ctx, insert, stored.id, stored.version, settings.Mandatory, settings.Approvals, settings.Reviewers,
		settings.Authors, settings.Publisher, settings.Loop, settings.Detection, deleted, author.Kind,
		author.Identifier(), author.Name,
	)

	if err != nil {
		return generated.Policy{}, fmt.Errorf("store policy version: %w", err)
	}

	if _, err := tx.Exec(ctx, advance, stored.id, stored.version, deleted); err != nil {
		return generated.Policy{}, fmt.Errorf("advance policy: %w", err)
	}

	details := map[string]any{
		"kind": stored.kind, "path": stored.path, "version": stored.version, "settings": settings,
	}

	if stored.instance != nil {
		details["instanceId"] = stored.instance
	}

	if stored.kind == generated.PolicyProtected {
		details["volume"], details["note"] = stored.volume, stored.note
	}

	err = audit.Write(ctx, tx, audit.Record{
		Workspace:   workspace,
		Action:      action,
		Kind:        "policy",
		Resource:    stored.id,
		Scope:       stored.scope,
		Environment: stored.environment,
		Details:     details,
	})

	if err != nil || deleted {
		return generated.Policy{}, err
	}

	return readPolicy(ctx, tx, workspace, stored.id)
}

func (policy policy) describeChange(
	workspace uuid.UUID,
	action string,
	before *settings,
	after *settings,
) access.Change {
	content := map[string]any{
		"kind": policy.kind, "path": policy.path, "version": policy.version, "before": before, "after": after,
	}

	// Left out elsewhere, so that approvals from before policies had instances still count.
	if policy.instance != nil {
		content["instance"] = policy.instance
	}

	if policy.kind == generated.PolicyProtected {
		content["volume"], content["note"] = policy.volume, policy.note
	}

	return access.Change{
		Workspace: workspace,
		Action:    action,
		Resource:  policy.id,
		Places:    []access.Place{{Scope: policy.scope, Environment: policy.environment}},
		Content:   content,
	}
}

func checkSettings(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	kind generated.PolicyKind,
	body generated.PolicySettings,
) (settings, error) {
	const count = "SELECT count(*) FROM members WHERE workspace_id = $1 AND user_id = ANY ($2)"

	checked := settings{
		Mandatory: body.Mandatory,
		Approvals: body.Approvals,
		Reviewers: []uuid.UUID{},
		Authors:   body.SeparateAuthors,
		Publisher: body.SeparatePublisher,
	}

	named := body.Reviewers != nil && len(*body.Reviewers) > 0

	if kind == generated.PolicyProtected {
		if body.Approvals != 0 || body.SeparateAuthors || body.SeparatePublisher || named || body.Loop != nil ||
			body.Detection != nil {
			return settings{}, fault.Invalid("A protected path takes no other settings.")
		}

		checked.Mandatory = true

		return checked, nil
	}

	if kind == generated.PolicyLoop || kind == generated.PolicyDetection {
		if body.Approvals > 0 || body.SeparateAuthors || body.SeparatePublisher || named {
			return settings{}, fault.Invalid(
				"This kind of policy asks for no approvals. A publication policy decides what needs them.",
			)
		}
	}

	if kind != generated.PolicyLoop && body.Loop != nil {
		return settings{}, fault.Invalid("Only a live change policy can have live change settings.")
	}

	if kind != generated.PolicyDetection && body.Detection != nil {
		return settings{}, fault.Invalid("Only a detection policy can have settings in detection.")
	}

	if kind == generated.PolicyDetection {
		if body.Detection == nil {
			return settings{}, fault.Invalid("A detection policy needs its settings in detection.")
		}

		completed, err := completeDetection(*body.Detection)
		checked.Detection = &completed

		return checked, err
	}

	if kind == generated.PolicyLoop {
		if body.Loop == nil {
			return settings{}, fault.Invalid("A live change policy needs its live change settings.")
		}

		completed, err := completeLoop(*body.Loop)
		checked.Loop = &completed

		return checked, err
	}

	if !named {
		return checked, nil
	}

	checked.Reviewers = slices.Clone(*body.Reviewers)

	slices.SortFunc(checked.Reviewers, func(left uuid.UUID, right uuid.UUID) int {
		return slices.Compare(left[:], right[:])
	})

	checked.Reviewers = slices.Compact(checked.Reviewers)

	if len(checked.Reviewers) < checked.Approvals {
		return settings{}, fault.Unprocessable(
			"too_few_reviewers", "The policy asks for more approvals than it names reviewers.",
		)
	}

	var members int

	if err := tx.QueryRow(ctx, count, workspace, checked.Reviewers).Scan(&members); err != nil {
		return settings{}, fmt.Errorf("read reviewers: %w", err)
	}

	if members != len(checked.Reviewers) {
		return settings{}, fault.Unprocessable("reviewer_unknown", "Every named reviewer must be a member.")
	}

	return checked, nil
}

// checkFloors refuses a policy that asks for less than a mandatory one covering the same place. The mandatory policy
// would still apply, so the weaker settings would only mislead.
func checkFloors(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, changed policy) error {
	book, err := loadRules(ctx, tx, workspace, []uuid.UUID{changed.scope}, changed.kind)

	if err != nil {
		return err
	}

	var floors []policy

	for _, floor := range book.coverPlace(changed.kind, changed.scope, changed.environment, changed.instance) {
		if floor.settings.Mandatory && floor.id != changed.id && (floor.path == "" || floor.path == changed.path) {
			floors = append(floors, floor)
		}
	}

	if changed.kind == generated.PolicyLoop {
		return checkFixed(floors, *changed.settings.Loop)
	}

	if changed.kind == generated.PolicyDetection {
		return checkIntake(floors, *changed.settings.Detection)
	}

	for _, floor := range floors {
		if changed.settings.Approvals < floor.settings.Approvals || floor.settings.Authors && !changed.settings.Authors ||
			floor.settings.Publisher && !changed.settings.Publisher {
			return fault.Conflict(
				"mandatory_policy", "A mandatory policy that covers this place asks for more than these settings.",
			).Detailed(map[string]any{"policyId": floor.id, "version": floor.version})
		}
	}

	return nil
}

// findPolicy returns a policy in effect when the caller holds the permission where it applies.
func findPolicy(
	ctx context.Context,
	reader database.Source,
	workspace uuid.UUID,
	id uuid.UUID,
	permission access.Permission,
) (generated.Policy, error) {
	found, err := readPolicy(ctx, reader, workspace, id)

	if err != nil {
		return generated.Policy{}, protectReading(err)
	}

	request := access.Request{
		Workspace: workspace, Permission: permission, Scope: found.ScopeID, Environment: found.EnvironmentID,
	}

	if err := requireResource(ctx, reader, request, "policy"); err != nil {
		return generated.Policy{}, err
	}

	return found, nil
}

func readPolicy(
	ctx context.Context,
	reader database.Source,
	workspace uuid.UUID,
	id uuid.UUID,
) (generated.Policy, error) {
	rows, err := reader.Query(ctx, describePolicy+" AND p.id = $2", workspace, id)

	if err != nil {
		return generated.Policy{}, fmt.Errorf("read policy: %w", err)
	}

	found, err := pgx.CollectExactlyOneRow(rows, scanPolicy)

	if errors.Is(err, pgx.ErrNoRows) {
		return generated.Policy{}, fault.Missing("policy")
	}

	if err != nil {
		return generated.Policy{}, fmt.Errorf("read policy: %w", err)
	}

	return found, nil
}

func scanPolicy(row pgx.CollectableRow) (generated.Policy, error) {
	var found generated.Policy
	var reviewers []uuid.UUID

	author, settings := &found.Author, &found.Settings

	err := row.Scan(
		&found.ID,
		&found.Kind,
		&found.ScopeID,
		&found.EnvironmentID,
		&found.InstanceID,
		&found.Path,
		&found.Volume,
		&found.Note,
		&found.Version,
		&settings.Mandatory,
		&settings.Approvals,
		&reviewers,
		&settings.SeparateAuthors,
		&settings.SeparatePublisher,
		&settings.Loop,
		&settings.Detection,
		&author.Kind,
		&author.ID,
		&author.Name,
		&found.CreatedAt,
		&found.UpdatedAt,
	)

	if len(reviewers) > 0 {
		settings.Reviewers = &reviewers
	}

	return found, err
}

func scanVersion(row pgx.CollectableRow) (generated.PolicyVersion, error) {
	var found generated.PolicyVersion
	var reviewers []uuid.UUID

	author, settings := &found.Author, &found.Settings

	err := row.Scan(
		&found.Version,
		&settings.Mandatory,
		&settings.Approvals,
		&reviewers,
		&settings.SeparateAuthors,
		&settings.SeparatePublisher,
		&settings.Loop,
		&settings.Detection,
		&found.Deleted,
		&author.Kind,
		&author.ID,
		&author.Name,
		&found.CreatedAt,
	)

	if len(reviewers) > 0 {
		settings.Reviewers = &reviewers
	}

	return found, err
}

func restorePolicy(found generated.Policy) policy {
	restored := policy{
		id:          found.ID,
		version:     found.Version,
		kind:        found.Kind,
		scope:       found.ScopeID,
		environment: found.EnvironmentID,
		instance:    found.InstanceID,
		volume:      protection.Everywhere,
		note:        found.Note,
		settings: settings{
			Mandatory: found.Settings.Mandatory,
			Approvals: found.Settings.Approvals,
			Reviewers: []uuid.UUID{},
			Authors:   found.Settings.SeparateAuthors,
			Publisher: found.Settings.SeparatePublisher,
			Loop:      found.Settings.Loop,
			Detection: found.Settings.Detection,
		},
	}

	if found.Path != nil {
		restored.path = *found.Path
	}

	if found.Volume != nil {
		restored.volume = *found.Volume
	}

	if found.Settings.Reviewers != nil {
		restored.settings.Reviewers = *found.Settings.Reviewers
	}

	return restored
}

// lockWorkspace takes the lock publication uses, so a revision is never committed under a policy being replaced.
func lockWorkspace(ctx context.Context, tx pgx.Tx, workspace uuid.UUID) error {
	if _, err := tx.Exec(ctx, "SELECT 1 FROM workspaces WHERE id = $1 FOR NO KEY UPDATE", workspace); err != nil {
		return fmt.Errorf("lock workspace: %w", err)
	}

	return nil
}

// requireResource names the resource that was asked for instead of a scope the caller cannot see.
func requireResource(ctx context.Context, reader database.Source, request access.Request, name string) error {
	err := access.Require(ctx, reader, request)

	var refused *fault.Error

	if errors.As(err, &refused) && refused.Status == http.StatusNotFound {
		return fault.Missing(name)
	}

	return err
}
