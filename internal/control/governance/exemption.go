package governance

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/sensitive"
)

// exceptionLimit is how many rules a detection policy can hold.
const exceptionLimit = 100

// ExemptPlace is one value of one file. Without a key, it is the whole file.
type ExemptPlace struct {
	Path string

	Key []string
}

// Exempted names what an exemption led to. Policy is nil when another policy allowed everything already.
type Exempted struct {
	Policy *uuid.UUID

	Proposal *uuid.UUID
}

// Exemption declares that values are no credentials at a scope, for one environment or all of them.
type Exemption struct {
	Workspace uuid.UUID

	Scope uuid.UUID

	Environment *uuid.UUID

	// Application and Stage are where the exception must have an effect.
	Application uuid.UUID

	Stage uuid.UUID

	Places []ExemptPlace

	Reason string

	// Propose asks for a review instead of changing the policy at once.
	Propose bool

	// Record stores who decided this. A change of policy commits only together with it.
	Record func(tx pgx.Tx, result Exempted) error
}

// ExemptCredentials adds one exact rule for every place to the detection policy of the scope. It is an edit of that
// policy like any other, with the same permissions, floors, and approvals.
func (handler *Handler) ExemptCredentials(ctx context.Context, exemption Exemption) error {
	var change *generated.ProposalChange

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		if err := lockWorkspace(ctx, tx, exemption.Workspace); err != nil {
			return err
		}

		var held Exempted

		change, held.Policy, err = exemption.draftChange(ctx, tx)

		if err != nil {
			return err
		}

		if change == nil {
			return exemption.Record(tx, held)
		}

		if exemption.Propose {
			return nil
		}

		stored, err := handler.applyException(ctx, tx, exemption.Workspace, *change)

		if err != nil {
			return err
		}

		return exemption.Record(tx, Exempted{Policy: &stored})
	})

	if err != nil || change == nil || !exemption.Propose {
		return protectReading(err)
	}

	proposal, err := handler.submitProposal(ctx, exemption.Workspace, generated.ProposalCreate{
		Change: change, Reason: exemption.Reason,
	})

	if err != nil {
		return protectReading(err)
	}

	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		return exemption.Record(tx, Exempted{Policy: change.ResourceID, Proposal: &proposal})
	})
}

func (handler *Handler) applyException(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	change generated.ProposalChange,
) (uuid.UUID, error) {
	if change.Policy != nil {
		created, err := handler.addPolicy(ctx, tx, workspace, *change.Policy)

		return created.ID, err
	}

	updated, err := handler.changePolicy(ctx, tx, workspace, *change.ResourceID, *change.Update)

	return updated.ID, err
}

// draftChange returns the edit that the exemption needs, or nil when every place is exempt already. It also returns the
// policy that the scope has.
func (exemption Exemption) draftChange(
	ctx context.Context,
	tx pgx.Tx,
) (*generated.ProposalChange, *uuid.UUID, error) {
	for _, permission := range []access.Permission{access.PolicyManage, access.SecretDeclassify} {
		err := access.Require(ctx, tx, access.Request{
			Workspace: exemption.Workspace, Permission: permission, Scope: exemption.Scope,
			Environment: exemption.Environment,
		})

		if err != nil {
			return nil, nil, err
		}
	}

	found, err := exemption.readHolder(ctx, tx)

	if err != nil {
		return nil, nil, err
	}

	scopes := []uuid.UUID{exemption.Application, exemption.Scope}
	book, err := loadRules(ctx, tx, exemption.Workspace, scopes, generated.PolicyDetection)

	if err != nil {
		return nil, nil, err
	}

	trial := policy{
		kind: generated.PolicyDetection, scope: exemption.Scope, environment: exemption.Environment,
		settings: settings{Detection: &generated.DetectionSettings{}},
	}

	var holder *uuid.UUID

	if found != nil {
		trial = restorePolicy(*found)
		holder = &found.ID
	}

	added := exemption.listMissing(sensitive.NewDetector(exemption.deriveWith(book, nil)))

	if len(added) == 0 {
		return nil, holder, nil
	}

	detection := *trial.settings.Detection
	rules := added

	if detection.Rules != nil {
		rules = append(slices.Clone(*detection.Rules), added...)
	}

	if len(rules) > exceptionLimit {
		return nil, holder, fault.Conflict(
			"policy_full", fmt.Sprintf("The detection policy of this place cannot hold more than %d rules.", exceptionLimit),
		)
	}

	detection.Rules = &rules
	trial.settings.Detection = &detection

	if err := exemption.checkEffect(exemption.deriveWith(book, &trial)); err != nil {
		return nil, holder, err
	}

	chosen := generated.PolicySettings{Mandatory: trial.settings.Mandatory, Detection: &detection}

	if found != nil {
		return &generated.ProposalChange{
			Action: generated.ActionPolicyUpdate, ResourceID: holder,
			Update: &generated.PolicyUpdate{Settings: chosen, Version: found.Version},
		}, holder, nil
	}

	return &generated.ProposalChange{
		Action: generated.ActionPolicyCreate,
		Policy: &generated.PolicyCreate{
			Kind: generated.PolicyDetection, ScopeID: exemption.Scope, EnvironmentID: exemption.Environment,
			Settings: chosen,
		},
	}, nil, nil
}

// readHolder returns the detection policy of exactly this place, or nil.
func (exemption Exemption) readHolder(ctx context.Context, tx pgx.Tx) (*generated.Policy, error) {
	const statement = describePolicy + `
		AND p.kind = 'detection' AND p.scope_id = $2 AND p.environment_id IS NOT DISTINCT FROM $3`

	rows, err := tx.Query(ctx, statement, exemption.Workspace, exemption.Scope, exemption.Environment)

	if err != nil {
		return nil, fmt.Errorf("read detection policy: %w", err)
	}

	found, err := pgx.CollectExactlyOneRow(rows, scanPolicy)

	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("read detection policy: %w", err)
	}

	return &found, nil
}

// deriveWith returns the rules of the application and environment, as they are or with a changed policy.
func (exemption Exemption) deriveWith(book rulebook, trial *policy) []protocol.DetectionRule {
	if trial != nil {
		// Without any policy, the rulebook knows nothing of the workspace's structure.
		if len(book.policies) == 0 {
			return deriveRules([]policy{*trial})
		}

		kept := slices.DeleteFunc(slices.Clone(book.policies), func(policy policy) bool { return policy.id == trial.id })
		book.policies = append(kept, *trial)
	}

	return deriveRules(book.coverPlace(generated.PolicyDetection, exemption.Application, &exemption.Stage, nil))
}

func (exemption Exemption) listMissing(detector *sensitive.Detector) []generated.DetectionRule {
	missing := []generated.DetectionRule{}

	for _, place := range exemption.Places {
		if detector.Exempts(place.Path, place.Key) {
			continue
		}

		rule := generated.DetectionRule{
			Pattern: place.Path, Treatment: generated.TreatmentOrdinary, Reason: exemption.Reason,
		}

		if len(place.Key) > 0 {
			rule.Key = &place.Key
		}

		missing = append(missing, rule)
	}

	return missing
}

// checkEffect refuses an exception that another policy would undo, because it would only mislead.
func (exemption Exemption) checkEffect(rules []protocol.DetectionRule) error {
	optional := slices.DeleteFunc(slices.Clone(rules), func(rule protocol.DetectionRule) bool {
		return rule.Mandatory && !rule.Ordinary
	})

	if len(exemption.listMissing(sensitive.NewDetector(rules))) == 0 {
		return nil
	}

	if len(exemption.listMissing(sensitive.NewDetector(optional))) == 0 {
		return fault.Conflict("mandatory_policy", "A mandatory policy declares this value a credential.")
	}

	return fault.Conflict(
		"exception_overridden", "A more specific policy declares this value a credential. Choose its place instead.",
	)
}
