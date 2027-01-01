package bundles

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/governance"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
)

const (
	bundleFormat = 1

	// checkInterval bounds how long a change can stay unnoticed that neither the fingerprint nor Refresh reveals.
	checkInterval = 5 * time.Minute

	// idleLifetime applies without a mandate, when there is no freshness to keep.
	idleLifetime = 365 * 24 * time.Hour
)

// fingerprint covers what policy depends on, for the workspace $1 and the agent $2. Every change of a policy raises its
// version, and deletion does too. A deleted scope takes its policies along, which removes their terms from the sum.
const fingerprint = `
	(SELECT coalesce(sum(hashtextextended(id || ':' || version, 0)), 0)::text FROM policies
		WHERE workspace_id = $1 AND kind IN ('loop', 'detection'))
	|| ':' || (
		SELECT coalesce(md5(string_agg(i.id || ' ' || i.placement || ' ' || s.lineage::text, ',' ORDER BY i.id)), '')
		FROM instances i JOIN scopes s ON s.id = i.application_id
		WHERE i.workspace_id = $1 AND i.agent_id = $2 AND i.removed_at IS NULL)`

// rebuild stores a new version when the content changed or its time of issue is due, and returns the current one. The
// lock is held until the transaction ends, so two builders never store the same version for different content.
func (handler *Handler) rebuild(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, agent uuid.UUID) (int64, error) {
	const reserve = `
		INSERT INTO policy_bundles (agent_id, workspace_id, version, payload, content, fingerprint)
		VALUES ($1, $2, 0, '', '', '') ON CONFLICT DO NOTHING`

	const lock = `
		SELECT version, content, renew_at <= clock_timestamp(), clock_timestamp() FROM policy_bundles
		WHERE agent_id = $1 FOR UPDATE`

	const confirm = "UPDATE policy_bundles SET fingerprint = $2, checked_at = $3 WHERE agent_id = $1"

	const store = `
		UPDATE policy_bundles SET version = $2, payload = $3, content = $4, fingerprint = $5, issued_at = $6,
			renew_at = $7, checked_at = $6
		WHERE agent_id = $1`

	if _, err := tx.Exec(ctx, reserve, agent, workspace); err != nil {
		return 0, fmt.Errorf("reserve policy bundle: %w", err)
	}

	var version int64
	var known []byte
	var due bool
	var now time.Time

	if err := tx.QueryRow(ctx, lock, agent).Scan(&version, &known, &due, &now); err != nil {
		return 0, fmt.Errorf("lock policy bundle: %w", err)
	}

	// Read before the content. A change in between then leads to another comparison instead of being missed.
	var current string

	if err := tx.QueryRow(ctx, "SELECT "+fingerprint, workspace, agent).Scan(&current); err != nil {
		return 0, fmt.Errorf("read policy fingerprint: %w", err)
	}

	mandates, err := handler.collectMandates(ctx, tx, workspace, agent)

	if err != nil {
		return 0, err
	}

	bundle := protocol.PolicyBundle{
		Format: bundleFormat, AgentID: agent.String(), WorkspaceID: workspace.String(), Mandates: mandates,
	}

	encoded, err := json.Marshal(bundle)

	if err != nil {
		return 0, fmt.Errorf("encode policy bundle: %w", err)
	}

	content := sha256.Sum256(encoded)
	unchanged := bytes.Equal(content[:], known) && !due

	// An agent that never had a mandate needs no empty bundle.
	if unchanged || (version == 0 && len(mandates) == 0) {
		if _, err := tx.Exec(ctx, confirm, agent, current, now); err != nil {
			return 0, fmt.Errorf("confirm policy bundle: %w", err)
		}

		return version, nil
	}

	// A version from the clock stays ahead of what agents hold after the database was restored from a backup.
	bundle.Version = max(version+1, now.UnixMilli())
	bundle.IssuedAt = now.UTC()

	payload, err := json.Marshal(bundle)

	if err != nil {
		return 0, fmt.Errorf("encode policy bundle: %w", err)
	}

	renewal := now.Add(chooseLifetime(mandates))

	if _, err := tx.Exec(ctx, store, agent, bundle.Version, payload, content[:], current, now, renewal); err != nil {
		return 0, fmt.Errorf("store policy bundle: %w", err)
	}

	return bundle.Version, nil
}

// chooseLifetime renews a bundle long before the shortest freshness limit in it.
func chooseLifetime(mandates []protocol.Mandate) time.Duration {
	lifetime := idleLifetime

	for _, mandate := range mandates {
		lifetime = min(lifetime, time.Duration(mandate.FreshSeconds)*time.Second/4)
	}

	return lifetime
}

// collectMandates returns a mandate for each instance of the agent that a loop policy covers, in a stable order. The
// number of queries does not depend on that of the instances.
func (handler *Handler) collectMandates(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	agent uuid.UUID,
) ([]protocol.Mandate, error) {
	const list = `
		SELECT id, application_id, environment_id, placement FROM instances
		WHERE workspace_id = $1 AND agent_id = $2 AND removed_at IS NULL ORDER BY id`

	mandates := []protocol.Mandate{}
	rows, err := tx.Query(ctx, list, workspace, agent)

	if err != nil {
		return nil, fmt.Errorf("list instances of agent: %w", err)
	}

	var places []governance.LoopPlace
	var place governance.LoopPlace
	var placement int64

	placements := map[uuid.UUID]int64{}
	targets := []any{&place.Instance, &place.Application, &place.Environment, &placement}

	_, err = pgx.ForEachRow(rows, targets, func() error {
		places = append(places, place)
		placements[place.Instance] = placement

		return nil
	})

	if err != nil {
		return nil, fmt.Errorf("list instances of agent: %w", err)
	}

	if len(places) == 0 {
		return mandates, nil
	}

	policies, err := governance.ResolveLoop(ctx, tx, workspace, places)

	if err != nil {
		return nil, err
	}

	detections, err := governance.ResolveDetection(ctx, tx, workspace, places)

	if err != nil {
		return nil, err
	}

	decisions, err := handler.mergeDecisions(ctx, tx, agent)

	if err != nil {
		return nil, err
	}

	for _, place := range places {
		if policy := policies[place]; len(policy.Rules) > 0 {
			mandate := describeMandate(policy, decisions[place.Instance])

			mandate.InstanceID = place.Instance.String()
			mandate.Placement = placements[place.Instance]
			mandate.Detection = detections[place].Rules

			mandates = append(mandates, mandate)
		}
	}

	return mandates, nil
}

// mergeDecisions combines what every source decided. Its order never depends on that of a source, because the content
// would otherwise seem to change.
func (handler *Handler) mergeDecisions(
	ctx context.Context,
	tx pgx.Tx,
	agent uuid.UUID,
) (map[uuid.UUID]Decision, error) {
	merged := map[uuid.UUID]Decision{}

	for _, source := range handler.decisions {
		found, err := source.ListDecisions(ctx, tx, agent)

		if err != nil {
			return nil, fmt.Errorf("list decisions: %w", err)
		}

		for instance, added := range found {
			decision := merged[instance]

			decision.Rulings = append(decision.Rulings, added.Rulings...)
			decision.Uploads = append(decision.Uploads, added.Uploads...)
			decision.Secrets = append(decision.Secrets, added.Secrets...)
			decision.Suspended = decision.Suspended || added.Suspended
			decision.Missing = max(decision.Missing, added.Missing)
			decision.Managed = max(decision.Managed, added.Managed)
			decision.Request = max(decision.Request, added.Request)

			merged[instance] = decision
		}
	}

	for _, decision := range merged {
		slices.SortFunc(decision.Rulings, func(left protocol.Ruling, right protocol.Ruling) int {
			return cmp.Or(strings.Compare(left.Path, right.Path), strings.Compare(left.ChangeID, right.ChangeID))
		})
		slices.SortFunc(decision.Uploads, func(left protocol.WantedFile, right protocol.WantedFile) int {
			return cmp.Or(strings.Compare(left.Path, right.Path), strings.Compare(left.Digest, right.Digest))
		})
		slices.SortFunc(decision.Secrets, func(left protocol.WantedSecret, right protocol.WantedSecret) int {
			return strings.Compare(left.Request, right.Request)
		})
	}

	return merged, nil
}

func describeMandate(policy governance.LoopPolicy, decision Decision) protocol.Mandate {
	// These settings are the same in every rule.
	whole := policy.Rules[0].Settings

	mandate := protocol.Mandate{
		FreshSeconds:  int64(*whole.FreshnessHours) * 3600,
		Noncompliance: protocol.Noncompliance{Action: protocol.Response(whole.Noncompliance.Action)},
		Rulings:       decision.Rulings,
		Uploads:       decision.Uploads,
		Secrets:       decision.Secrets,
		Suspended:     decision.Suspended,
	}

	if whole.Noncompliance.AfterMinutes != nil {
		mandate.Noncompliance.AfterSeconds = int64(*whole.Noncompliance.AfterMinutes) * 60
	}

	limit := protocol.LossLimit{Files: whole.Loss.Files, Percent: whole.Loss.Percent}

	// A loss that is known and did not suspend the instance was accepted, so the agent may restore the files.
	if decision.Suspended || !limit.Reached(decision.Missing, decision.Managed) {
		mandate.Loss = &limit
	}

	if len(policy.Discovery) > 0 {
		mandate.Discovery = &protocol.Discovery{Rules: policy.Discovery, Request: decision.Request}
	}

	for _, rule := range policy.Rules {
		mandate.Rules = append(mandate.Rules, describeRule(rule))
	}

	return mandate
}

// describeRule accepts settings from before the newer properties existed.
func describeRule(rule governance.LoopRule) protocol.LoopRule {
	settings := rule.Settings

	described := protocol.LoopRule{
		PolicyID:      rule.ID.String(),
		PolicyVersion: rule.Version,
		Pattern:       rule.Pattern,
		Within:        rule.Within,
		Mandatory:     rule.Mandatory,
		Mode:          protocol.LoopMode(*settings.Mode),
		Drift:         protocol.DriftAction(*settings.Drift),
		FollowUp:      protocol.DriftAction(*settings.FollowUp),
		SettleSeconds: int64(*settings.SettleSeconds),
	}

	if settings.ToleranceMinutes != nil {
		described.ToleranceSeconds = int64(*settings.ToleranceMinutes) * 60
	}

	if settings.Assets != nil {
		described.Assets = *settings.Assets
	}

	if settings.Representation != nil {
		described.Replace = *settings.Representation == generated.RepresentationFile
	}

	if settings.Credentials != nil {
		described.Credentials = *settings.Credentials == generated.CredentialsAdopt
	}

	for _, volatile := range *settings.Volatile {
		described.Volatile = append(described.Volatile, protocol.Volatile{Pattern: volatile.Path, Key: volatile.Key})
	}

	return described
}
