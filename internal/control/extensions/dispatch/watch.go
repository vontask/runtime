package dispatch

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const notificationChannel = "runtime_extensions"

func (service *Service) watch(ctx context.Context) {
	for ctx.Err() == nil {
		if err := service.listen(ctx); err != nil && ctx.Err() == nil {
			service.logger.WarnContext(ctx, "Plugin change notifications were interrupted.", "error", err)
		}

		if ctx.Err() != nil {
			return
		}

		timer := time.NewTimer(2 * time.Second)

		select {
		case <-ctx.Done():
			timer.Stop()

			return
		case <-timer.C:
		}
	}
}

func (service *Service) listen(ctx context.Context) error {
	connection, err := service.pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("acquire extension listener: %w", err)
	}

	raw := connection.Hijack()

	defer func() {
		_ = raw.Close(context.WithoutCancel(ctx))
	}()

	if _, err := raw.Exec(ctx, "LISTEN "+notificationChannel); err != nil {
		return fmt.Errorf("listen for extension changes: %w", err)
	}

	for {
		notification, err := raw.WaitForNotification(ctx)
		if err != nil {
			return fmt.Errorf("wait for extension change: %w", err)
		}

		service.handleNotification(ctx, notification.Payload)
	}
}

func (service *Service) handleNotification(ctx context.Context, payload string) {
	changed, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	switch {
	case payload == "settings":
		enabled, err := service.effectiveEnabled(changed, service.pool)
		if err != nil {
			service.logger.WarnContext(changed, "Plugin and theme setting change could not be read.", "error", err)

			return
		}

		if !enabled {
			service.cancelAll()
		}
	case strings.HasPrefix(payload, "activation:"):
		id, err := uuid.Parse(strings.TrimPrefix(payload, "activation:"))
		if err != nil {
			return
		}

		var state string
		err = service.pool.QueryRow(
			changed, "SELECT state FROM extension_activations WHERE id = $1", id,
		).Scan(&state)
		if errors.Is(err, pgx.ErrNoRows) {
			service.cancelActivation(id)

			return
		}

		if err != nil {
			return
		}

		if state != "active" && state != "update_pending" {
			service.cancelActivation(id)
		}
	}
}
