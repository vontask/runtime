package quotas

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// Snapshot describes the quota that a proposed change concerns, as it stands now. A proposal keeps it, so that it
// still says what was decided after the quota changes or goes. A change of anything but a quota has none.
func Snapshot(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	change generated.ProposalChange,
) (*generated.QuotaSubject, error) {
	var subject generated.QuotaSubject

	switch {
	case change.Action == generated.ActionQuotaCreate && change.Quota != nil:
		body := change.Quota
		limit := body.Limit

		subject = generated.QuotaSubject{
			Resource: body.Resource, ScopeID: body.ScopeID, PrincipalKind: body.PrincipalKind,
			PrincipalID: body.PrincipalID, ProposedLimit: &limit,
		}

		err := source.QueryRow(ctx,
			"SELECT scope_path(lineage) FROM scopes WHERE workspace_id = $1 AND id = $2", workspace, body.ScopeID,
		).Scan(&subject.ScopePath)
		if err != nil {
			return nil, fmt.Errorf("read quota scope: %w", err)
		}

		if body.PrincipalKind != nil && body.PrincipalID != nil {
			name, _, err := principalName(ctx, source, workspace, string(*body.PrincipalKind), *body.PrincipalID)
			if err != nil {
				return nil, err
			}

			subject.PrincipalName = &name
		}
	case (change.Action == generated.ActionQuotaUpdate || change.Action == generated.ActionQuotaDelete) &&
		change.ResourceID != nil:
		current, err := readQuotaRow(ctx, source, workspace, *change.ResourceID)
		if err != nil {
			return nil, err
		}

		limit := current.Limit

		subject = generated.QuotaSubject{
			Resource: current.Resource, ScopeID: current.ScopeID, ScopePath: &current.ScopePath,
			PrincipalKind: current.PrincipalKind, PrincipalID: current.PrincipalID,
			PrincipalName: current.PrincipalName, CurrentLimit: &limit,
		}

		if change.Action == generated.ActionQuotaUpdate && change.QuotaUpdate != nil {
			proposed := change.QuotaUpdate.Limit
			subject.ProposedLimit = &proposed
		}
	default:
		return nil, nil
	}

	subject.Unit = Unit(subject.Resource)

	return &subject, nil
}

// Present prepares a stored quota change for one reader. An open proposal shows the present limit, and usage to those
// who may preview it. The scope path and the principal are left out for readers who may not see them.
func Present(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	change *generated.ProposalChange,
	open bool,
) error {
	if change == nil || change.QuotaSubject == nil {
		return nil
	}

	subject := *change.QuotaSubject
	change.QuotaSubject = &subject

	if open && change.ResourceID != nil {
		current, err := readQuotaRow(ctx, source, workspace, *change.ResourceID)

		var missing *fault.Error

		switch {
		case err == nil:
			subject.CurrentLimit = &current.Limit
		case !errors.As(err, &missing):
			return err
		}
	}

	manages, err := permitted(access.Require(ctx, source, access.Request{
		Workspace: workspace, Permission: access.PolicyManage, Scope: subject.ScopeID,
	}))
	if err != nil {
		return err
	}

	if open && manages {
		var kind *string

		if subject.PrincipalKind != nil {
			value := string(*subject.PrincipalKind)
			kind = &value
		}

		used, err := usage(ctx, source, workspace, subject.Resource, subject.ScopeID, kind, subject.PrincipalID)
		if err != nil {
			return err
		}

		subject.Used = &used
	}

	if !manages {
		readable, err := permitted(access.Require(ctx, source, access.Request{
			Workspace: workspace, Permission: access.ConfigRead, Scope: subject.ScopeID,
		}))
		if err != nil {
			return err
		}

		if !readable {
			subject.ScopePath = nil
		}
	}

	if manages || subject.PrincipalID == nil {
		*change.QuotaSubject = subject

		return nil
	}

	identified, err := identifies(ctx, source, workspace, subject)
	if err != nil {
		return err
	}

	if !identified {
		subject.PrincipalID, subject.PrincipalName = nil, nil

		if change.Quota != nil {
			request := *change.Quota
			request.PrincipalID = nil
			change.Quota = &request
		}
	}

	*change.QuotaSubject = subject

	return nil
}

// identifies reports whether the reader may learn which principal a quota names: their own, or any for somebody who
// manages access and therefore sees the members.
func identifies(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	subject generated.QuotaSubject,
) (bool, error) {
	reader := access.Current(ctx)

	if *subject.PrincipalID == reader.ID || *subject.PrincipalID == reader.Person() {
		return true, nil
	}

	if subject.PrincipalKind != nil && *subject.PrincipalKind == generated.QuotaPrincipalKindToken {
		_, owner, err := principalName(ctx, source, workspace, string(*subject.PrincipalKind), *subject.PrincipalID)

		var missing *fault.Error

		if err != nil && !errors.As(err, &missing) {
			return false, err
		}

		if owner != nil && *owner == reader.Person() {
			return true, nil
		}
	}

	return permitted(access.Anywhere(ctx, source, workspace, access.AccessManage))
}

// permitted turns a permission refusal into a negative answer and keeps every other failure.
func permitted(err error) (bool, error) {
	var refused *fault.Error

	if errors.As(err, &refused) {
		return false, nil
	}

	return err == nil, err
}
