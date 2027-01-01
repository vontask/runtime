package backups

import (
	"encoding/base64"
	"encoding/json"
	"net/http"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func presentActor(kind string, id uuid.UUID, name string) generated.Actor {
	actor := generated.Actor{Kind: generated.ActorKind(kind), Name: name}

	if id != uuid.Nil {
		value := openapi_types.UUID(id)
		actor.ID = &value
	}

	return actor
}

func (policy *policyRow) present() generated.BackupPolicy {
	shown := generated.BackupPolicy{
		ID: policy.ID, Name: policy.Name, Enabled: policy.Enabled, RetentionDays: policy.RetentionDays,
		RetentionCount: policy.RetentionCount, Exclude: policy.Exclude, Protect: policy.Protect,
		Author: presentActor(policy.AuthorKind, policy.AuthorID, policy.AuthorName), CreatedAt: policy.CreatedAt,
		UpdatedAt: policy.UpdatedAt,
	}

	if shown.Exclude == nil {
		shown.Exclude = []string{}
	}

	if policy.Scope != nil {
		copied := openapi_types.UUID(*policy.Scope)
		shown.ScopeID = &copied
	}

	if policy.Instance != nil {
		copied := openapi_types.UUID(*policy.Instance)
		shown.InstanceID = &copied
	}

	if policy.Schedule != nil {
		schedule := policy.Schedule.present()
		shown.Schedule = &schedule
	}

	return shown
}

func (backup *backupRow) present() generated.Backup {
	shown := generated.Backup{
		ID: backup.ID, WorkspaceID: backup.Workspace, InstanceID: backup.Instance, ApplicationID: backup.Application,
		EnvironmentID: backup.Environment, Source: generated.BackupSource(backup.Source),
		Owner: generated.BackupOwner(backup.Owner), Label: backup.Label, Protected: backup.Protected,
		State: generated.BackupState(backup.State), Code: backup.Code, Running: backup.Running,
		ArchiveDigest: backup.ArchiveDigest, ArchiveSize: backup.ArchiveSize, ArchiveProfile: backup.ArchiveProfile,
		ManifestDigest: backup.ManifestDigest, ManifestSize: backup.ManifestSize,
		ManifestProfile: backup.ManifestProfile, Author: presentActor(backup.AuthorKind, backup.AuthorID, backup.AuthorName),
		CreatedAt: backup.CreatedAt, UpdatedAt: backup.UpdatedAt, CompletedAt: backup.CompletedAt,
	}

	if backup.Policy != nil {
		copied := openapi_types.UUID(*backup.Policy)
		shown.PolicyID = &copied
	}

	if backup.ArchiveTransfer != nil {
		copied := openapi_types.UUID(*backup.ArchiveTransfer)
		shown.ArchiveTransferID = &copied
	}

	if backup.ManifestTransfer != nil {
		copied := openapi_types.UUID(*backup.ManifestTransfer)
		shown.ManifestTransferID = &copied
	}

	if len(backup.Volumes) > 0 {
		copied := append([]string(nil), backup.Volumes...)
		shown.Volumes = &copied
	}

	if backup.ExternalPanel != nil {
		panel := generated.BackupExternalPanel(*backup.ExternalPanel)
		shown.ExternalPanel = &panel
		shown.ExternalLocked = &backup.ExternalLocked
	}

	if backup.ExternalUUID != nil {
		copied := openapi_types.UUID(*backup.ExternalUUID)
		shown.ExternalBackupID = &copied
	}

	if backup.ExternalServer != nil {
		copied := openapi_types.UUID(*backup.ExternalServer)
		shown.ExternalServerID = &copied
	}

	if backup.ExternalName != nil {
		shown.ExternalName = backup.ExternalName
	}

	if backup.ExternalChecksum != nil {
		shown.ExternalChecksum = backup.ExternalChecksum
	}

	if backup.ExternalSize != nil {
		shown.ExternalSize = backup.ExternalSize
	}

	if backup.ExternalCompletedAt != nil {
		shown.ExternalCompletedAt = backup.ExternalCompletedAt
	}

	if backup.ExternalIgnoredFiles != nil {
		ignored := backup.ExternalIgnoredFiles
		shown.ExternalIgnoredFiles = &ignored
	}

	if backup.ExternalVerifiedAt != nil {
		shown.ExternalVerifiedAt = backup.ExternalVerifiedAt
	}

	if backup.OriginalProfile != nil {
		shown.OriginalProfile = backup.OriginalProfile
	}

	if backup.HandoverAt != nil {
		shown.HandoverAt = backup.HandoverAt
	}

	if backup.HandoverByName != nil {
		shown.HandoverBy = backup.HandoverByName
	}

	return shown
}

func (restore *restoreRow) present() generated.BackupRestore {
	shown := generated.BackupRestore{
		ID: restore.ID, WorkspaceID: restore.Workspace, BackupID: restore.BackupID, InstanceID: restore.Instance,
		ApplicationID: restore.Application, EnvironmentID: restore.Environment, ArchiveTransferID: restore.ArchiveTransfer,
		ManifestTransferID: restore.ManifestTransfer, OperationID: restore.Operation,
		State: generated.BackupRestoreState(restore.State), Code: restore.Code, Running: restore.Running,
		Author: presentActor(restore.AuthorKind, restore.AuthorID, restore.AuthorName), CreatedAt: restore.CreatedAt,
		UpdatedAt: restore.UpdatedAt, FinishedAt: restore.FinishedAt, AcceptedAt: restore.AcceptedAt,
		AcceptedBy: restore.AcceptedBy, UndoneAt: restore.UndoneAt, UndoneBy: restore.UndoneBy,
		UndoReason: restore.UndoReason, Undoable: restore.reversible(), DataKept: restore.Kept,
		KeptUntil: restore.KeptUntil, DataDeleting: restore.Kept && restore.Deletion != nil,
		DataDeletedAt: restore.DeletedAt,
	}

	if restore.State == stateAccepted && shown.Undoable {
		shown.UndoUntil = restore.KeptUntil
	}

	return shown
}

func (batch *Batch) present() generated.BackupBatch {
	shown := generated.BackupBatch{
		ID: batch.ID, Action: generated.BackupBatchAction(batch.Action), BackupID: batch.BackupID,
		State: generated.BackupBatchState(batch.State), AllOrNothing: batch.AllOrNothing,
		Author: presentActor(batch.AuthorKind, batch.AuthorID, batch.AuthorName), CreatedAt: batch.CreatedAt,
		FinishedAt: batch.FinishedAt, Items: make([]generated.BackupBatchItem, len(batch.Items)),
	}

	for index, item := range batch.Items {
		shown.Items[index] = generated.BackupBatchItem{
			InstanceID: item.InstanceID, ApplicationID: item.Application, EnvironmentID: item.Environment,
			Position: item.Position, State: generated.BackupBatchItemState(item.State), Code: item.Code,
			Message: item.Message, BackupID: item.BackupID, RestoreID: item.RestoreID,
		}
	}

	return shown
}

func policyInputOf(body generated.BackupPolicyInput) PolicyInput {
	input := PolicyInput{
		Name: body.Name, Enabled: body.Enabled, RetentionDays: body.RetentionDays,
		RetentionCount: body.RetentionCount, ScopeID: (*uuid.UUID)(body.ScopeID),
		InstanceID: (*uuid.UUID)(body.InstanceID),
	}

	if body.Exclude != nil {
		input.Exclude = *body.Exclude
	}

	if body.Protect != nil {
		input.Protect = *body.Protect
	}

	return input
}

func (handler *Handler) ListBackupPolicies(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.ListBackupPoliciesParams,
) {
	found, err := handler.listPolicies(r.Context(), workspace, (*uuid.UUID)(params.InstanceID))

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items := make([]generated.BackupPolicy, len(found))

	for index, policy := range found {
		items[index] = policy.present()
	}

	httpapi.Respond(w, r, http.StatusOK, generated.BackupPolicyList{Items: items})
}

func (handler *Handler) CreateBackupPolicy(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
) {
	var body generated.BackupPolicyInput

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	created, err := handler.createPolicy(r.Context(), workspace, policyInputOf(body))

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, created.present())
}

func (handler *Handler) PreviewBackupPolicy(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
) {
	var body generated.BackupPolicyPreviewInput

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	input := PolicyInput{
		Name: body.Name, Enabled: body.Enabled, RetentionDays: body.RetentionDays,
		RetentionCount: body.RetentionCount, ScopeID: (*uuid.UUID)(body.ScopeID),
		InstanceID: (*uuid.UUID)(body.InstanceID),
	}

	if body.Exclude != nil {
		input.Exclude = *body.Exclude
	}

	if body.Protect != nil {
		input.Protect = *body.Protect
	}

	preview, err := handler.previewPolicy(r.Context(), workspace, (*uuid.UUID)(body.ID), input)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	shown := generated.BackupPolicyPreview{
		Gained: make([]generated.BackupInstanceRef, len(preview.Gained)),
		Lost:   make([]generated.BackupInstanceRef, len(preview.Lost)),
	}

	for index, item := range preview.Gained {
		shown.Gained[index] = generated.BackupInstanceRef{
			ID: item.ID, ApplicationID: item.Application, EnvironmentID: item.Environment, Name: item.Name,
		}
	}

	for index, item := range preview.Lost {
		shown.Lost[index] = generated.BackupInstanceRef{
			ID: item.ID, ApplicationID: item.Application, EnvironmentID: item.Environment, Name: item.Name,
		}
	}

	httpapi.Respond(w, r, http.StatusOK, shown)
}

func (handler *Handler) GetBackupPolicy(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	policyID openapi_types.UUID,
) {
	found, err := handler.getPolicy(r.Context(), workspace, policyID)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, found.present())
}

func (handler *Handler) UpdateBackupPolicy(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	policyID openapi_types.UUID,
) {
	var body generated.BackupPolicyInput

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	updated, err := handler.updatePolicy(r.Context(), workspace, policyID, policyInputOf(body))

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, updated.present())
}

func (handler *Handler) DeleteBackupPolicy(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	policyID openapi_types.UUID,
) {
	if err := handler.deletePolicy(r.Context(), workspace, policyID); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusNoContent, nil)
}

func (handler *Handler) ListBackupPolicyExemptions(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	policyID openapi_types.UUID,
) {
	found, err := handler.listExemptions(r.Context(), workspace, policyID)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items := make([]generated.BackupExemption, len(found))

	for index, item := range found {
		items[index] = generated.BackupExemption{
			ID: item.ID, PolicyID: item.PolicyID, InstanceID: item.InstanceID, InstanceName: item.InstanceName,
			Reason: item.Reason, EndsAt: item.EndsAt, Author: presentActor(item.AuthorKind, item.AuthorID, item.AuthorName),
			CreatedAt: item.CreatedAt,
		}
	}

	httpapi.Respond(w, r, http.StatusOK, generated.BackupExemptionList{Items: items})
}

func (handler *Handler) CreateBackupPolicyExemption(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	policyID openapi_types.UUID,
) {
	var body generated.BackupExemptionCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	created, err := handler.addExemption(r.Context(), workspace, policyID, body.InstanceID, ExemptionInput{
		Reason: body.Reason, EndsAt: body.EndsAt,
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, generated.BackupExemption{
		ID: created.ID, PolicyID: created.PolicyID, InstanceID: created.InstanceID,
		InstanceName: created.InstanceName, Reason: created.Reason, EndsAt: created.EndsAt,
		Author: presentActor(created.AuthorKind, created.AuthorID, created.AuthorName), CreatedAt: created.CreatedAt,
	})
}

func (handler *Handler) DeleteBackupPolicyExemption(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	policyID openapi_types.UUID,
	exemptionID openapi_types.UUID,
) {
	if err := handler.deleteExemption(r.Context(), workspace, policyID, exemptionID); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusNoContent, nil)
}

func (handler *Handler) ListBackups(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.ListBackupsParams,
) {
	before, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	filter := BackupFilter{
		InstanceID: (*uuid.UUID)(params.InstanceID), ScopeID: (*uuid.UUID)(params.ScopeID),
		Before: before, Limit: httpapi.Limit(params.Limit),
	}

	if params.State != nil {
		state := string(*params.State)
		filter.State = &state
	}

	if params.Protected != nil {
		value := bool(*params.Protected)
		filter.Protected = &value
	}

	found, next, err := handler.listBackups(r.Context(), workspace, filter)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	respondBackups(w, r, found, next)
}

func respondBackups(w http.ResponseWriter, r *http.Request, found []*backupRow, next *uuid.UUID) {
	items := make([]generated.Backup, len(found))

	for index, backup := range found {
		items[index] = backup.present()
	}

	shown := generated.BackupPage{Items: items}

	if next != nil {
		cursor := encodeCursor(*next)
		shown.NextCursor = &cursor
	}

	httpapi.Respond(w, r, http.StatusOK, shown)
}

func encodeCursor(id uuid.UUID) string {
	content, _ := json.Marshal(id)

	return base64.RawURLEncoding.EncodeToString(content)
}

func (handler *Handler) ListInstanceBackups(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	instanceID generated.InstancePath,
	params generated.ListInstanceBackupsParams,
) {
	ctx := r.Context()
	instance := uuid.UUID(instanceID)
	info, err := loadInstance(ctx, handler.pool, workspace, instance)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if err := requireInstance(ctx, handler.pool, workspace, info, access.BackupRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	before, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	found, next, err := handler.listBackups(ctx, workspace, BackupFilter{
		InstanceID: &instance, Before: before, Limit: httpapi.Limit(params.Limit),
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	respondBackups(w, r, found, next)
}

func (handler *Handler) CreateBackup(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
) {
	var body generated.BackupCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	input := CreateBackupInput{Label: body.Label, Protect: boolValue(body.Protect)}

	if body.Exclude != nil {
		input.Exclude = *body.Exclude
	}

	if body.Volumes != nil {
		input.Volumes = *body.Volumes
	}

	created, err := handler.createBackup(r.Context(), workspace, body.InstanceID, input)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, created.present())
}

func (handler *Handler) CreateInstanceBackup(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	instanceID generated.InstancePath,
) {
	var body generated.BackupCreateOptions

	if r.ContentLength != 0 {
		if err := httpapi.Decode(r, &body); err != nil {
			httpapi.Fail(w, r, err)

			return
		}
	}

	input := CreateBackupInput{Label: body.Label, Protect: boolValue(body.Protect)}

	if body.Exclude != nil {
		input.Exclude = *body.Exclude
	}

	if body.Volumes != nil {
		input.Volumes = *body.Volumes
	}

	created, err := handler.createBackup(r.Context(), workspace, instanceID, input)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, created.present())
}

func boolValue(value *bool) bool {
	return value != nil && *value
}

func (handler *Handler) GetBackup(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	backupID openapi_types.UUID,
) {
	found, err := handler.getBackup(r.Context(), workspace, backupID)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, found.present())
}

func (handler *Handler) DeleteBackup(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	backupID openapi_types.UUID,
) {
	if err := handler.deleteBackupAuthorised(r.Context(), workspace, backupID, "requested"); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusNoContent, nil)
}

func (handler *Handler) ProtectBackup(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	backupID openapi_types.UUID,
) {
	var body generated.BackupProtection

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	updated, err := handler.setProtection(r.Context(), workspace, backupID, body.Protected)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, updated.present())
}

func (handler *Handler) RestoreBackup(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	backupID openapi_types.UUID,
) {
	var body generated.BackupRestoreCreate

	if r.ContentLength != 0 {
		if err := httpapi.Decode(r, &body); err != nil {
			httpapi.Fail(w, r, err)

			return
		}
	}

	created, err := handler.createRestore(
		r.Context(), workspace, backupID, (*uuid.UUID)(body.InstanceID), boolValue(body.ConfirmUnverified), nil,
	)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, created.present())
}

func (handler *Handler) ImportBackup(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
) {
	var body generated.BackupImport

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	input := ImportInput{
		InstanceID: body.InstanceID, Panel: string(body.Panel), PanelBackupID: body.PanelBackupID,
		ServerID: body.ServerID, Name: body.Name, Size: body.Size, CompletedAt: body.CompletedAt,
		Locked: boolValue(body.Locked), Profile: body.Profile, Key: body.Key,
	}

	if body.Checksum != nil {
		input.Checksum = *body.Checksum
	}

	if body.IgnoredFiles != nil {
		input.IgnoredFiles = *body.IgnoredFiles
	}

	imported, created, err := handler.importBackup(r.Context(), workspace, input)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	status := http.StatusOK

	if created {
		status = http.StatusCreated
	}

	httpapi.Respond(w, r, status, imported.present())
}

func (handler *Handler) HandoverBackup(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	backupID openapi_types.UUID,
) {
	var body generated.BackupHandover

	if r.ContentLength != 0 {
		if err := httpapi.Decode(r, &body); err != nil {
			httpapi.Fail(w, r, err)

			return
		}
	}

	profile := ""

	if body.Profile != nil {
		profile = *body.Profile
	}

	handed, err := handler.handoverBackup(r.Context(), workspace, backupID, HandoverInput{Profile: profile})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, handed.present())
}

func (handler *Handler) GetBackupSummary(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.GetBackupSummaryParams,
) {
	summary, err := handler.overview(
		r.Context(), workspace, (*uuid.UUID)(params.InstanceID), (*uuid.UUID)(params.ScopeID),
	)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.BackupSummary{
		Instances: summary.Instances, Covered: summary.Covered, WithoutBackup: summary.WithoutBackup,
		Available: summary.Available, Failed: summary.Failed, InProgress: summary.InProgress,
		Protected: summary.Protected, StorageBytes: summary.StorageBytes,
	})
}

func (handler *Handler) GetInstanceBackupPolicies(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	instanceID generated.InstancePath,
) {
	found, exempt, err := handler.effectiveInstancePolicies(r.Context(), workspace, instanceID)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items := make([]generated.EffectiveBackupPolicy, len(found))

	for index, policy := range found {
		items[index] = generated.EffectiveBackupPolicy{
			ID: policy.ID, Name: policy.Name, ScopeID: policy.ScopeID, InstanceID: policy.InstanceID,
			RetentionDays: policy.RetentionDays, RetentionCount: policy.RetentionCount,
			Exclude: policy.Exclude, Protect: policy.Protect,
		}

		if items[index].Exclude == nil {
			items[index].Exclude = []string{}
		}
	}

	httpapi.Respond(w, r, http.StatusOK, generated.EffectiveBackupPolicies{Items: items, Exempt: exempt})
}

func (handler *Handler) ListRestores(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.ListRestoresParams,
) {
	found, err := handler.listRestores(
		r.Context(), workspace, (*uuid.UUID)(params.InstanceID), (*uuid.UUID)(params.BackupID),
	)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items := make([]generated.BackupRestore, len(found))

	for index, restore := range found {
		items[index] = restore.present()
	}

	httpapi.Respond(w, r, http.StatusOK, generated.BackupRestorePage{Items: items})
}

func (handler *Handler) GetRestore(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	restoreID openapi_types.UUID,
) {
	found, err := handler.getRestore(r.Context(), workspace, restoreID)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, found.present())
}

func (handler *Handler) AcceptRestore(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	restoreID openapi_types.UUID,
) {
	updated, err := handler.acceptRestore(r.Context(), workspace, restoreID)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, updated.present())
}

func (handler *Handler) UndoRestore(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	restoreID openapi_types.UUID,
) {
	var body generated.BackupRestoreUndo

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	updated, err := handler.undoRestore(r.Context(), workspace, restoreID, body.Reason)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusAccepted, updated.present())
}

func (handler *Handler) DeleteRestoreData(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	restoreID openapi_types.UUID,
) {
	updated, err := handler.deleteData(r.Context(), workspace, restoreID)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusAccepted, updated.present())
}

func (handler *Handler) ListBackupBatches(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
) {
	found, err := handler.listBatches(r.Context(), workspace)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items := make([]generated.BackupBatch, len(found))

	for index, batch := range found {
		items[index] = batch.present()
	}

	httpapi.Respond(w, r, http.StatusOK, generated.BackupBatchPage{Items: items})
}

func (handler *Handler) CreateBackupBatch(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
) {
	var body generated.BackupBatchCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	input := BatchInput{
		Action: string(body.Action), BackupID: (*uuid.UUID)(body.BackupID),
		ScopeID: (*uuid.UUID)(body.ScopeID), AllOrNothing: boolValue(body.AllOrNothing),
	}

	if body.InstanceIds != nil {
		input.InstanceIDs = make([]uuid.UUID, len(*body.InstanceIds))
		copy(input.InstanceIDs, *body.InstanceIds)
	}

	created, err := handler.createBatch(r.Context(), workspace, input)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, created.present())
}

func (handler *Handler) GetBackupBatch(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	batchID openapi_types.UUID,
) {
	found, err := handler.getBatch(r.Context(), workspace, batchID)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, found.present())
}

func (handler *Handler) RetryBackupBatch(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	batchID openapi_types.UUID,
) {
	updated, err := handler.retryBatch(r.Context(), workspace, batchID)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, updated.present())
}
