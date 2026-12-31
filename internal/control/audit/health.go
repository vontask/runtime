package audit

import (
	"context"
	"fmt"
	"net/http"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// lagLimit is the age in seconds at which an unsealed record means that sealing has stopped or fallen behind.
const lagLimit = 60

// Healthy reports whether auditing needs attention. It serves callers without a credential, so it gives no reason.
func (handler *Handler) Healthy(w http.ResponseWriter, r *http.Request) {
	status := http.StatusNoContent

	if health, err := handler.measure(r.Context()); err != nil || !health.Healthy {
		status = http.StatusServiceUnavailable
	}

	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
}

func (handler *Handler) measure(ctx context.Context) (generated.AuditHealth, error) {
	const statement = `
		SELECT coalesce(extract(epoch FROM now() - (SELECT min(queued_at) FROM audit_queue)), 0)::bigint,
			(SELECT count(*) FROM audit_chains WHERE fault IS NOT NULL)`

	health := generated.AuditHealth{
		LostRefusals:         handler.journal.Lost(),
		VerificationFailures: handler.sealer.failures.Load(),
	}

	err := handler.pool.QueryRow(ctx, statement).Scan(&health.SealingLagSeconds, &health.BrokenChains)

	if err != nil {
		return generated.AuditHealth{}, fmt.Errorf("measure audit health: %w", err)
	}

	health.Healthy = health.SealingLagSeconds < lagLimit && health.BrokenChains == 0 && !handler.journal.losing()

	return health, nil
}
