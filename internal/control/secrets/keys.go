package secrets

import (
	"context"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func requireAdministrator(ctx context.Context) error {
	if !access.Current(ctx).Administrator {
		return fault.Forbidden("Only an installation administrator can manage master keys.")
	}

	return nil
}

func (handler *Handler) ListMasterKeys(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	if err := requireAdministrator(ctx); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.respondKeys(w, r)
}

func (handler *Handler) respondKeys(w http.ResponseWriter, r *http.Request) {
	report, err := handler.ring.Inspect(r.Context(), handler.pool)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	list := generated.MasterKeyList{
		Items: make([]generated.MasterKey, 0, len(report.Keys)), Replicas: report.Replicas,
		Unassigned: outlineUsage(report.Unassigned),
	}

	for _, status := range report.Keys {
		list.Items = append(list.Items, generated.MasterKey{
			KeyID:       status.ID,
			State:       generated.MasterKeyState(status.State),
			Held:        status.Held,
			Replicas:    status.Replicas,
			ActivatedAt: status.ActivatedAt,
			RetiredAt:   status.RetiredAt,
			Usage:       outlineUsage(status.Usage),
		})
	}

	httpapi.Respond(w, r, http.StatusOK, list)
}

func outlineUsage(counts map[string]int64) generated.MasterKeyUsage {
	return generated.MasterKeyUsage{
		SecretVersions: counts["secretVersions"] + counts["stagedSecrets"], AuditChains: counts["auditChains"],
		Credentials: counts["credentials"] + counts["webhookSecrets"] + counts["registryPasswords"] +
			counts["discoveredContent"] + counts["panelCredentials"] + counts["importCredentials"] +
			counts["mirrorCredentials"] + counts["recoverySigners"],
		SignInSecrets: counts["clientSecrets"] + counts["authenticatorKeys"],
	}
}

func (handler *Handler) ActivateMasterKey(w http.ResponseWriter, r *http.Request, id string) {
	ctx := r.Context()

	var body generated.MasterKeyActivation

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		return handler.activateKey(ctx, tx, id, body)
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.respondKeys(w, r)
}

func (handler *Handler) activateKey(
	ctx context.Context,
	tx pgx.Tx,
	id string,
	body generated.MasterKeyActivation,
) error {
	if err := requireAdministrator(ctx); err != nil {
		return err
	}

	reason := strings.TrimSpace(body.Reason)

	if reason == "" {
		return fault.Invalid("Give the reason for changing the master key.")
	}

	abandon := body.Abandon != nil && *body.Abandon
	previous, err := handler.ring.Activate(ctx, tx, id, abandon)

	if err != nil {
		return err
	}

	return audit.Write(ctx, tx, audit.Record{
		Action:  "master_key.activated",
		Kind:    "master_key",
		Details: map[string]any{"keyId": id, "previousKeyId": previous, "abandoned": abandon, "reason": reason},
	})
}

// RecordRetirement writes the audit record of a key that nothing needs any more.
func RecordRetirement(ctx context.Context, tx pgx.Tx, id string) error {
	return audit.Write(access.Attach(ctx, access.System), tx, audit.Record{
		Action: "master_key.retired", Kind: "master_key", Details: map[string]any{"keyId": id},
	})
}
