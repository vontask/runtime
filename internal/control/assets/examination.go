package assets

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/intake"
	"github.com/vontask/runtime/internal/sensitive"
)

const (
	examineInterval = 5 * time.Second

	// examineLimit bounds one examination, after which the rest of the content counts as not examined.
	examineLimit = 5 * time.Minute

	// examineLease keeps other servers away for longer than an examination can take.
	examineLease = 10 * time.Minute

	examineRetry = 30 * time.Second

	// promptLimit is how long a completed upload waits for its own examination.
	promptLimit = 15 * time.Second

	findingLimit = 1000
)

// specimen is a version whose content is examined.
type specimen struct {
	workspace uuid.UUID

	asset uuid.UUID

	version int

	scope uuid.UUID

	name string

	object uuid.UUID

	profile string

	key string

	size int64

	digest string
}

// followExaminations examines new versions until the context ends. Several servers may do so at once.
func (handler *Handler) followExaminations(ctx context.Context) {
	ticker := time.NewTicker(examineInterval)

	defer ticker.Stop()

	for ctx.Err() == nil {
		examined, err := handler.ExamineAssets(ctx)

		if err != nil && ctx.Err() == nil {
			handler.logger.WarnContext(ctx, "An asset could not be examined yet.", "error", err)
		}

		if err == nil && examined {
			continue
		}

		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
}

// ExamineAssets examines one version that waits for it, and reports whether there was one.
func (handler *Handler) ExamineAssets(ctx context.Context) (bool, error) {
	found, err := claimSpecimen(ctx, handler.pool, uuid.Nil, 0)

	if err != nil || found == nil {
		return false, err
	}

	return true, handler.examine(ctx, *found, examineLimit)
}

// examinePromptly spares the author of a small upload the wait. A larger one is left to the servers' own loop.
func (handler *Handler) examinePromptly(ctx context.Context, id uuid.UUID, version int) error {
	found, err := claimSpecimen(ctx, handler.pool, id, version)

	if err != nil || found == nil {
		return err
	}

	if found.size > windowSize*64 {
		return releaseSpecimen(ctx, handler.pool, *found, 0)
	}

	if err := handler.examine(ctx, *found, promptLimit); err != nil {
		handler.logger.WarnContext(ctx, "An asset could not be examined yet.", "error", err)
	}

	return nil
}

// claimSpecimen reserves a version. Without an ID it takes the one that has waited longest.
func claimSpecimen(ctx context.Context, source database.Source, id uuid.UUID, version int) (*specimen, error) {
	const statement = `
		UPDATE asset_versions v SET examined_after = now() + $3::interval
		FROM assets a, asset_objects o
		WHERE a.id = v.asset_id AND o.id = v.object_id AND (v.asset_id, v.version) = (
			SELECT w.asset_id, w.version FROM asset_versions w
			WHERE w.examination = 'pending' AND w.object_id IS NOT NULL
				AND (w.examined_after IS NULL OR w.examined_after < now())
				AND ($1::uuid IS NULL OR (w.asset_id = $1 AND w.version = $2))
			ORDER BY w.examined_after NULLS FIRST, w.created_at LIMIT 1 FOR UPDATE SKIP LOCKED
		)
		RETURNING v.workspace_id, v.asset_id, v.version, a.scope_id, a.name, o.id, o.profile, o.key, o.size, o.digest`

	var wanted *uuid.UUID

	if id != uuid.Nil {
		wanted = &id
	}

	found, err := collect(ctx, source, scanSpecimen, statement, wanted, version, examineLease)

	if err != nil || len(found) == 0 {
		return nil, err
	}

	return &found[0], nil
}

func scanSpecimen(row pgx.CollectableRow) (specimen, error) {
	var found specimen

	err := row.Scan(
		&found.workspace, &found.asset, &found.version, &found.scope, &found.name, &found.object, &found.profile,
		&found.key, &found.size, &found.digest,
	)

	return found, err
}

func releaseSpecimen(ctx context.Context, source database.Source, found specimen, delay time.Duration) error {
	const statement = `
		UPDATE asset_versions SET examined_after = now() + $3::interval
		WHERE asset_id = $1 AND version = $2 AND examination = 'pending'`

	if _, err := source.Exec(ctx, statement, found.asset, found.version, delay); err != nil {
		return fmt.Errorf("release examination: %w", err)
	}

	return nil
}

func (handler *Handler) examine(ctx context.Context, found specimen, limit time.Duration) error {
	outcome, err := handler.judge(ctx, found, limit)

	if err == nil {
		err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
			if err := outcome.save(ctx, tx, found); err != nil {
				return err
			}

			return handler.inform(ctx, tx, found.workspace, found.digest)
		})
	}

	if err == nil {
		return nil
	}

	delay := examineRetry

	// A prompt examination that takes too long says nothing about the storage.
	if limit != examineLimit {
		delay = 0
	}

	// The claim ends even if the caller has gone.
	return errors.Join(
		fmt.Errorf("asset %s version %d: %w", found.asset, found.version, err),
		releaseSpecimen(context.WithoutCancel(ctx), handler.pool, found, delay),
	)
}

// verdict is the result of examining a version.
type verdict struct {
	state generated.AssetExamination

	findings []generated.CredentialFinding

	allowed []string

	partial bool
}

// judge examines the content and applies what somebody has allowed in an earlier version of the asset.
func (handler *Handler) judge(ctx context.Context, found specimen, limit time.Duration) (verdict, error) {
	limited, cancel := context.WithTimeout(ctx, limit)

	defer cancel()

	location := intake.Location{Scope: found.scope}
	policy, err := intake.Resolve(ctx, handler.policies, handler.pool, found.workspace, location)

	if err != nil {
		return verdict{}, err
	}

	detector := sensitive.NewDetector(policy.Rules)
	examined, err := handler.open(limited, found, detector)

	if err != nil {
		return verdict{}, err
	}

	err = examined.inspect(limited)

	// Trying again would take as long, so what was read until now has to do.
	if err != nil && limit == examineLimit && ctx.Err() == nil && errors.Is(limited.Err(), context.DeadlineExceeded) {
		examined.partial, err = true, nil
	}

	if err != nil {
		return verdict{}, err
	}

	places := examined.places
	outcome := verdict{state: generated.AssetExaminationClear, allowed: []string{}, partial: examined.partial}

	// What needs a decision must not be cut off by hints.
	slices.SortStableFunc(places, func(first intake.Place, second intake.Place) int {
		return weigh(first) - weigh(second)
	})

	if len(places) > findingLimit {
		places, outcome.partial = places[:findingLimit], true
	}

	outcome.findings = intake.Present(places)

	pressing := slices.DeleteFunc(slices.Clone(places), func(place intake.Place) bool { return !place.Pressing() })

	if len(pressing) == 0 || policy.Warn {
		return outcome, nil
	}

	memory, err := handler.recall(ctx, found, detector, pressing)

	if err != nil {
		return verdict{}, err
	}

	outcome.state = generated.AssetExaminationAllowed

	for _, place := range pressing {
		if memory.Holds(place) {
			outcome.allowed = append(outcome.allowed, place.ID)
		} else {
			outcome.state = generated.AssetExaminationHeld
		}
	}

	return outcome, nil
}

func weigh(place intake.Place) int {
	if place.Pressing() {
		return 0
	}

	return 1
}

func (handler *Handler) open(
	ctx context.Context,
	found specimen,
	detector *sensitive.Detector,
) (*inspector, error) {
	place, err := handler.shelf.Find(ctx, found.profile)

	if err != nil {
		return nil, err
	}

	return &inspector{store: place, key: found.key, size: found.size, name: found.name, detector: detector}, nil
}

// recall reads the files again in which somebody allowed values in the most recent earlier version. No value and no
// digest of one is kept anywhere, so the old content is what a value is compared with.
func (handler *Handler) recall(
	ctx context.Context,
	found specimen,
	detector *sensitive.Detector,
	pressing []intake.Place,
) (intake.Memory, error) {
	const statement = `
		SELECT v.allowed, v.findings, o.profile, o.key, o.size
		FROM asset_versions v JOIN asset_objects o ON o.id = v.object_id
		WHERE v.asset_id = $1 AND v.version < $2 AND cardinality(v.allowed) > 0 AND o.discarded_at IS NULL
		ORDER BY v.version DESC LIMIT 1`

	var allowed []string
	var findings []generated.CredentialFinding

	memory := intake.Memory{}
	earlier := found
	row := handler.pool.QueryRow(ctx, statement, found.asset, found.version)
	err := row.Scan(&allowed, &findings, &earlier.profile, &earlier.key, &earlier.size)

	if errors.Is(err, pgx.ErrNoRows) {
		return memory, nil
	}

	if err != nil {
		return nil, fmt.Errorf("read earlier version: %w", err)
	}

	concerned, only := map[string]bool{}, map[string]bool{}

	for _, place := range pressing {
		concerned[place.Path] = true
	}

	for _, finding := range findings {
		if concerned[finding.Path] && slices.Contains(allowed, finding.ID) {
			only[finding.Path] = true
		}
	}

	if len(only) == 0 {
		return memory, nil
	}

	examined, err := handler.open(ctx, earlier, detector)

	if err != nil {
		return nil, err
	}

	examined.only = only

	// Content that has gone since cannot vouch for anything.
	if err := examined.inspect(ctx); err != nil && !errors.Is(err, asset.ErrMissing) {
		return nil, err
	}

	for _, place := range examined.places {
		if slices.Contains(allowed, place.ID) {
			memory.Learn(place)
		}
	}

	return memory, nil
}

func (verdict verdict) save(ctx context.Context, source database.Source, found specimen) error {
	const statement = `
		UPDATE asset_versions SET examination = $3, findings = $4, allowed = $5, partial = $6, examined_after = NULL
		WHERE asset_id = $1 AND version = $2 AND examination = 'pending'`

	findings, err := json.Marshal(verdict.findings)

	if err != nil {
		return fmt.Errorf("encode findings: %w", err)
	}

	_, err = source.Exec(
		ctx, statement, found.asset, found.version, verdict.state, findings, verdict.allowed, verdict.partial,
	)

	if err != nil {
		return fmt.Errorf("record examination: %w", err)
	}

	return nil
}

func (handler *Handler) AllowAssetCredentials(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.AssetPath,
	version int,
) {
	const content = "SELECT digest FROM asset_versions WHERE asset_id = $1 AND version = $2"

	ctx := r.Context()

	var body generated.CredentialDecisions

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var decided generated.AssetVersion

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		if err := allowFindings(ctx, tx, workspace, id, version, body); err != nil {
			return err
		}

		digest := ""

		if err := tx.QueryRow(ctx, content, id, version).Scan(&digest); err != nil {
			return fmt.Errorf("read asset version: %w", err)
		}

		if err := handler.inform(ctx, tx, workspace, digest); err != nil {
			return err
		}

		decided, err = findVersion(ctx, tx, id, version)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, decided)
}

func allowFindings(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
	version int,
	decisions generated.CredentialDecisions,
) error {
	statement := `
		SELECT a.scope_id, a.name, coalesce(v.examination, 'clear'), coalesce(v.findings, '[]'), v.allowed
		FROM asset_versions v JOIN assets a ON a.id = v.asset_id
		WHERE a.workspace_id = $1 AND a.id = $2 AND v.version = $3 AND ` + configuration.ReadableAsset(ctx, 4) + `
		FOR UPDATE OF v`

	const settle = `
		UPDATE asset_versions SET examination = 'allowed', allowed = $3 WHERE asset_id = $1 AND version = $2`

	var scope uuid.UUID
	var name string
	var state generated.AssetExamination
	var findings []generated.CredentialFinding
	var allowed []string

	subject, roles := access.Subject(ctx), access.Allowed(ctx, access.ConfigRead)
	row := tx.QueryRow(ctx, statement, workspace, id, version, subject, roles)
	err := row.Scan(&scope, &name, &state, &findings, &allowed)

	if errors.Is(err, pgx.ErrNoRows) {
		return fault.Missing("asset")
	}

	if err != nil {
		return fmt.Errorf("read asset version: %w", err)
	}

	for _, permission := range []access.Permission{access.ConfigWrite, access.SecretDeclassify} {
		request := access.Request{Workspace: workspace, Permission: permission, Scope: scope}

		if err := access.Require(ctx, tx, request); err != nil {
			return err
		}
	}

	if state != generated.AssetExaminationHeld {
		return fault.Conflict("nothing_to_decide", "No credentials in this version wait for a decision.")
	}

	var undecided []generated.CredentialFinding
	var agreed []map[string]any

	choice := intake.NewChoice(&decisions)

	for _, finding := range findings {
		if finding.Confidence == generated.ConfidencePossible || slices.Contains(allowed, finding.ID) {
			continue
		}

		switch choice.Decide(finding.ID) {
		case generated.CredentialExtract:
			return fault.Unprocessable(
				"credential_inseparable",
				"An asset is delivered as it was uploaded. Its credentials can only be allowed.",
			).Detailed(map[string]any{"findings": []generated.CredentialFinding{finding}})
		case generated.CredentialAllow:
			allowed = append(allowed, finding.ID)
			agreed = append(agreed, map[string]any{
				"path": finding.Path, "key": finding.Key, "line": finding.Line, "kind": finding.Kind,
				"confidence": finding.Confidence,
			})
		default:
			undecided = append(undecided, finding)
		}
	}

	if err := intake.Refuse(undecided); err != nil {
		return err
	}

	if _, err := tx.Exec(ctx, settle, id, version, allowed); err != nil {
		return fmt.Errorf("allow findings: %w", err)
	}

	return audit.Write(ctx, tx, audit.Record{
		Workspace: workspace,
		Action:    "asset.credentials_allowed",
		Kind:      "asset",
		Resource:  id,
		Scope:     scope,
		Details: map[string]any{
			"name": name, "version": version, "count": len(agreed), "findings": agreed[:min(len(agreed), 100)],
		},
	})
}
