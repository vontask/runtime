package audit

import (
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/keyring"
	"github.com/vontask/runtime/internal/ledger"
)

func (handler *Handler) ListAudits(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.ListAuditsParams,
) {
	ctx := r.Context()

	if err := access.Anywhere(ctx, handler.pool, workspace, access.AuditRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	selected := filter{
		principal:   params.PrincipalID,
		kind:        params.ActorKind,
		resource:    params.ResourceID,
		action:      params.Action,
		outcome:     params.Outcome,
		scope:       params.ScopeID,
		group:       params.GroupID,
		instance:    params.InstanceID,
		environment: params.EnvironmentID,
		request:     params.RequestID,
		from:        params.From,
		to:          params.To,
	}

	if err := selected.resolve(ctx, handler.pool, workspace); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items, next, err := handler.list(ctx, workspace, selected, params.Cursor, params.Limit)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.AuditPage{Items: items, NextCursor: next})
}

func (handler *Handler) ListInstallationAudits(
	w http.ResponseWriter,
	r *http.Request,
	params generated.ListInstallationAuditsParams,
) {
	ctx := r.Context()

	if err := admit(ctx, handler.pool, installation, access.AuditRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	selected := filter{
		principal: params.PrincipalID,
		kind:      params.ActorKind,
		resource:  params.ResourceID,
		action:    params.Action,
		outcome:   params.Outcome,
		request:   params.RequestID,
		from:      params.From,
		to:        params.To,
	}

	records, next, err := handler.list(ctx, installation, selected, params.Cursor, params.Limit)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items := make([]generated.InstallationAudit, len(records))

	for index, record := range records {
		items[index] = generated.InstallationAudit{
			ID:           record.ID,
			At:           record.At,
			Actor:        record.Actor,
			Owner:        record.Owner,
			ReporterID:   record.ReporterID,
			Action:       record.Action,
			Outcome:      record.Outcome,
			Code:         record.Code,
			Occurrences:  record.Occurrences,
			RepeatsID:    record.RepeatsID,
			ResourceKind: record.ResourceKind,
			ResourceID:   record.ResourceID,
			RequestID:    record.RequestID,
			Details:      record.Details,
		}
	}

	httpapi.Respond(w, r, http.StatusOK, generated.InstallationAuditPage{Items: items, NextCursor: next})
}

func (handler *Handler) ExportAudits(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.ExportAuditsParams,
) {
	handler.export(w, r, workspace, params.After, filter{
		principal:   params.PrincipalID,
		kind:        params.ActorKind,
		resource:    params.ResourceID,
		action:      params.Action,
		outcome:     params.Outcome,
		scope:       params.ScopeID,
		group:       params.GroupID,
		instance:    params.InstanceID,
		environment: params.EnvironmentID,
		request:     params.RequestID,
		from:        params.From,
		to:          params.To,
	})
}

func (handler *Handler) ExportInstallationAudits(
	w http.ResponseWriter,
	r *http.Request,
	params generated.ExportInstallationAuditsParams,
) {
	handler.export(w, r, installation, params.After, filter{
		principal: params.PrincipalID,
		kind:      params.ActorKind,
		resource:  params.ResourceID,
		action:    params.Action,
		outcome:   params.Outcome,
		request:   params.RequestID,
		from:      params.From,
		to:        params.To,
	})
}

func (handler *Handler) VerifyAudits(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.VerifyAuditsParams,
) {
	handler.verify(w, r, workspace, params.Sequence, params.Hash)
}

func (handler *Handler) VerifyInstallationAudits(
	w http.ResponseWriter,
	r *http.Request,
	params generated.VerifyInstallationAuditsParams,
) {
	handler.verify(w, r, installation, params.Sequence, params.Hash)
}

func (handler *Handler) GetCheckpoint(w http.ResponseWriter, r *http.Request, workspace generated.WorkspaceID) {
	handler.checkpoint(w, r, workspace)
}

func (handler *Handler) GetInstallationCheckpoint(w http.ResponseWriter, r *http.Request) {
	handler.checkpoint(w, r, installation)
}

func (handler *Handler) GetRetention(w http.ResponseWriter, r *http.Request, workspace generated.WorkspaceID) {
	handler.retention(w, r, workspace)
}

func (handler *Handler) GetInstallationRetention(w http.ResponseWriter, r *http.Request) {
	handler.retention(w, r, installation)
}

func (handler *Handler) SetRetention(w http.ResponseWriter, r *http.Request, workspace generated.WorkspaceID) {
	handler.replace(w, r, workspace)
}

func (handler *Handler) SetInstallationRetention(w http.ResponseWriter, r *http.Request) {
	handler.replace(w, r, installation)
}

func (handler *Handler) RestartAudits(w http.ResponseWriter, r *http.Request, workspace generated.WorkspaceID) {
	handler.restart(w, r, workspace)
}

func (handler *Handler) RestartInstallationAudits(w http.ResponseWriter, r *http.Request) {
	handler.restart(w, r, installation)
}

func (handler *Handler) restart(w http.ResponseWriter, r *http.Request, chain uuid.UUID) {
	ctx := r.Context()

	var body generated.AuditRestart

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		return handler.RestartChain(ctx, tx, chain, body)
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (handler *Handler) GetAuditKey(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	key, err := handler.sealer.ring.Active(ctx, handler.pool)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	statements, err := keyring.ReadStatements(ctx, handler.pool)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	answer := generated.AuditKey{KeyID: key.ID, Algorithm: ledger.Algorithm, PublicKey: key.Bytes()}

	if len(statements) > 0 {
		signed := make([]generated.AuditCheckpoint, len(statements))

		for index := range statements {
			signed[index] = *convert(&statements[index])
		}

		answer.Statements = &signed
	}

	httpapi.Respond(w, r, http.StatusOK, answer)
}

func (handler *Handler) GetAuditHealth(w http.ResponseWriter, r *http.Request) {
	const statement = "SELECT count(*) FROM audit_queue"

	ctx := r.Context()

	if err := admit(ctx, handler.pool, installation, access.AuditRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	health, err := handler.measure(ctx)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if err := handler.pool.QueryRow(ctx, statement).Scan(&health.PendingRecords); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, health)
}
