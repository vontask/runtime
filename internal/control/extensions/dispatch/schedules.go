package dispatch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/schedule"
	"github.com/vontask/runtime/internal/extension"
	"github.com/vontask/runtime/internal/extension/host"
	"github.com/vontask/runtime/sdk/plugin/abi"
)

const scheduleGrace = time.Minute

func (service *Service) ensureApprovedSchedules(ctx context.Context) error {
	now := time.Now().UTC()

	rows, err := service.pool.Query(ctx, `
		SELECT a.workspace_id, a.id, ap.value
		FROM extension_activations a
		JOIN extension_approvals ap ON ap.workspace_id = a.workspace_id AND ap.activation_id = a.id
		WHERE a.state IN ('active', 'update_pending') AND ap.kind = 'schedule' AND ap.state = 'approved'`)
	if err != nil {
		return fmt.Errorf("read approved schedules: %w", err)
	}

	type approvedSchedule struct {
		workspace uuid.UUID
		activation uuid.UUID
		value     string
	}

	var items []approvedSchedule
	for rows.Next() {
		var item approvedSchedule
		if err := rows.Scan(&item.workspace, &item.activation, &item.value); err != nil {
			rows.Close()

			return fmt.Errorf("read approved schedules: %w", err)
		}

		items = append(items, item)
	}
	rows.Close()

	if err := rows.Err(); err != nil {
		return fmt.Errorf("read approved schedules: %w", err)
	}

	for _, item := range items {
		var definition extension.Schedule
		if err := json.Unmarshal([]byte(item.value), &definition); err != nil || definition.Name == "" {
			continue
		}

		next, err := schedule.NextRun(definition.Cron, definition.TimeZone, now, true)
		if err != nil {
			continue
		}

		id, err := uuid.NewV7()
		if err != nil {
			return err
		}

		if _, err := service.pool.Exec(ctx, `
			INSERT INTO extension_schedules (id, workspace_id, activation_id, name, cron, time_zone, next_run_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			ON CONFLICT (activation_id, name) DO NOTHING`,
			id, item.workspace, item.activation, definition.Name, definition.Cron, definition.TimeZone, next); err != nil {
			return fmt.Errorf("store approved schedule: %w", err)
		}
	}

	return nil
}

type scheduleRow struct {
	id         uuid.UUID
	workspace  uuid.UUID
	activation uuid.UUID
	name       string
	cron       string
	timeZone   string
	missed     string
	overlap    string
	nextRunAt  *time.Time
}

func (service *Service) planSchedules(ctx context.Context) error {
	enabled, err := service.effectiveEnabled(ctx, service.pool)
	if err != nil || !enabled {
		return err
	}

	if err := service.ensureApprovedSchedules(ctx); err != nil {
		return err
	}

	now := time.Now().UTC()

	return database.Transact(ctx, service.pool, func(tx pgx.Tx) error {
		const due = `
			SELECT s.id, s.workspace_id, s.activation_id, s.name, s.cron, s.time_zone, s.missed, s.overlap,
				s.next_run_at
			FROM extension_schedules s
			JOIN extension_activations a ON a.id = s.activation_id AND a.state IN ('active', 'update_pending')
			WHERE s.enabled AND s.next_run_at IS NOT NULL AND s.next_run_at <= $1
				AND EXISTS (SELECT 1 FROM extension_settings st WHERE st.singleton AND st.enabled)
			ORDER BY s.next_run_at, s.id LIMIT 20 FOR UPDATE OF s SKIP LOCKED`

		rows, err := tx.Query(ctx, due, now)
		if err != nil {
			return fmt.Errorf("find due extension schedules: %w", err)
		}

		items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (scheduleRow, error) {
			var item scheduleRow
			err := row.Scan(
				&item.id, &item.workspace, &item.activation, &item.name, &item.cron, &item.timeZone,
				&item.missed, &item.overlap, &item.nextRunAt,
			)

			return item, err
		})
		if err != nil {
			return fmt.Errorf("read due extension schedules: %w", err)
		}

		for _, item := range items {
			if item.nextRunAt == nil {
				continue
			}

			outcome, err := schedule.EvaluateDue(
				item.cron, item.timeZone, *item.nextRunAt, now, scheduleGrace, item.missed,
			)
			if err != nil {
				continue
			}

			if _, err := tx.Exec(ctx, `
				UPDATE extension_schedules SET next_run_at = $2, updated_at = now() WHERE id = $1`,
				item.id, outcome.Next); err != nil {
				return fmt.Errorf("advance extension schedule: %w", err)
			}

			if !outcome.Fire {
				continue
			}

			var active bool
			err = tx.QueryRow(ctx, `
				SELECT EXISTS (SELECT 1 FROM extension_schedule_occurrences
					WHERE schedule_id = $1 AND state IN ('pending', 'running'))`, item.id).Scan(&active)
			if err != nil {
				return fmt.Errorf("check extension schedule overlap: %w", err)
			}

			if active && item.overlap == "skip" {
				occurrenceID, err := uuid.NewV7()
				if err != nil {
					return err
				}

				if _, err := tx.Exec(ctx, `
					INSERT INTO extension_schedule_occurrences (id, workspace_id, schedule_id, scheduled_for, state,
						finished_at, error_code)
					VALUES ($1, $2, $3, $4, 'skipped', now(), 'overlap_skipped')
					ON CONFLICT (schedule_id, scheduled_for) DO NOTHING`,
					occurrenceID, item.workspace, item.id, outcome.ScheduledFor.UTC()); err != nil {
					return fmt.Errorf("record skipped extension occurrence: %w", err)
				}

				continue
			}

			if active && item.overlap == "cancel" {
				if _, err := tx.Exec(ctx, `
					UPDATE extension_schedule_occurrences
					SET state = 'cancelled', finished_at = now(), error_code = 'overlap_cancelled',
						lease_id = NULL, leased_until = NULL
					WHERE schedule_id = $1 AND state IN ('pending', 'running')`, item.id); err != nil {
					return fmt.Errorf("cancel overlapped extension occurrences: %w", err)
				}
			}

			occurrenceID, err := uuid.NewV7()
			if err != nil {
				return err
			}

			if _, err := tx.Exec(ctx, `
				INSERT INTO extension_schedule_occurrences (id, workspace_id, schedule_id, scheduled_for, state)
				VALUES ($1, $2, $3, $4, 'pending')
				ON CONFLICT (schedule_id, scheduled_for) DO NOTHING`,
				occurrenceID, item.workspace, item.id, outcome.ScheduledFor.UTC()); err != nil {
				return fmt.Errorf("store extension occurrence: %w", err)
			}
		}

		return nil
	})
}

type occurrenceRow struct {
	id          uuid.UUID
	workspace   uuid.UUID
	schedule    uuid.UUID
	scheduled   time.Time
	attempts    int
	lease       uuid.UUID
}

func (service *Service) claimOccurrence(ctx context.Context) (*occurrenceRow, error) {
	lease := service.deliveryLease()
	leaseID := uuid.New()

	const claim = `
		UPDATE extension_schedule_occurrences o
		SET state = 'running', lease_id = $1, leased_until = now() + make_interval(secs => $2),
			attempts = o.attempts + 1, started_at = coalesce(o.started_at, now())
		WHERE o.id = (
			SELECT c.id FROM extension_schedule_occurrences c
			JOIN extension_schedules s ON s.id = c.schedule_id AND s.enabled
			JOIN extension_activations a ON a.id = s.activation_id AND a.state IN ('active', 'update_pending')
			WHERE (c.state = 'pending' OR (c.state = 'running' AND c.leased_until < now()))
				AND c.attempts < $3
				AND EXISTS (SELECT 1 FROM extension_settings st WHERE st.singleton AND st.enabled)
			ORDER BY c.scheduled_for, c.id LIMIT 1 FOR UPDATE OF c SKIP LOCKED
		)
		RETURNING o.id, o.workspace_id, o.schedule_id, o.scheduled_for, o.attempts, o.lease_id`

	var row occurrenceRow
	err := service.pool.QueryRow(ctx, claim, leaseID, lease.Seconds(), maxScheduledAttempts).Scan(
		&row.id, &row.workspace, &row.schedule, &row.scheduled, &row.attempts, &row.lease,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("claim extension occurrence: %w", err)
	}

	return &row, nil
}

func (service *Service) runSchedules(ctx context.Context) error {
	enabled, err := service.effectiveEnabled(ctx, service.pool)
	if err != nil || !enabled {
		return err
	}

	for range 10 {
		if ctx.Err() != nil {
			return nil
		}

		row, err := service.claimOccurrence(ctx)
		if err != nil || row == nil {
			return err
		}

		if err := service.runOccurrence(ctx, row); err != nil {
			service.logger.WarnContext(
				ctx, "Extension schedule occurrence failed.", "occurrence", row.id, "error", err,
			)
		}
	}

	return nil
}

func (service *Service) runOccurrence(ctx context.Context, row *occurrenceRow) error {
	var (
		activationID uuid.UUID
		name         string
	)

	err := service.pool.QueryRow(ctx, `
		SELECT s.activation_id, s.name FROM extension_schedules s WHERE s.id = $1`, row.schedule).Scan(
		&activationID, &name,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return service.finishOccurrence(ctx, row, "cancelled", "schedule_missing", row.attempts)
	}

	if err != nil {
		return err
	}

	act, err := loadActivationByID(ctx, service.pool, activationID)
	if isMissing(err) {
		return service.finishOccurrence(ctx, row, "cancelled", "activation_missing", row.attempts)
	}

	if err != nil {
		return service.releaseOccurrence(ctx, row)
	}

	runnable, err := service.ensureRunnable(ctx, service.pool, act)
	if err != nil {
		var failure *fault.Error
		if errors.As(err, &failure) {
			if failure.Code == "extension_degraded" {
				delay := service.deliveryLease()
				if failure.Wait > 0 {
					delay = failure.Wait
				}

				return service.delayOccurrence(ctx, row, delay)
			}
		}

		return service.releaseOccurrence(ctx, row)
	}

	act = runnable

	_, invokeErr := service.invoke(ctx, act, invokeRequest{
		kind: abi.TypeSchedule, invocationID: row.id, payload: abi.Schedule{ID: row.schedule.String(), Name: name},
	})
	if ctx.Err() != nil {
		return service.releaseOccurrence(ctx, row)
	}

	if invokeErr != nil {
		if host.KindOf(invokeErr) == host.KindGuest {
			service.recordFailure(ctx, act, "guest_error", "schedule handler returned an error")
		}

		code := failureCode(invokeErr)
		if row.attempts >= maxScheduledAttempts {
			return service.finishOccurrence(ctx, row, "failed", code, row.attempts)
		}

		return service.delayOccurrence(ctx, row, retryDelay(row.attempts))
	}

	service.recordSuccess(ctx, act)

	return service.finishOccurrence(ctx, row, "succeeded", "", row.attempts)
}

func (service *Service) releaseOccurrence(ctx context.Context, row *occurrenceRow) error {
	attempts := row.attempts - 1
	if attempts < 0 {
		attempts = 0
	}

	_, err := service.pool.Exec(ctx, `
		UPDATE extension_schedule_occurrences
		SET state = 'pending', lease_id = NULL, leased_until = NULL, attempts = $3, started_at = NULL
		WHERE id = $1 AND lease_id = $2`, row.id, row.lease, attempts)

	return err
}

func (service *Service) delayOccurrence(ctx context.Context, row *occurrenceRow, delay time.Duration) error {
	_, err := service.pool.Exec(ctx, `
		UPDATE extension_schedule_occurrences
		SET state = 'running', leased_until = now() + make_interval(secs => $3)
		WHERE id = $1 AND lease_id = $2`, row.id, row.lease, delay.Seconds())

	return err
}

func (service *Service) finishOccurrence(
	ctx context.Context,
	row *occurrenceRow,
	state string,
	code string,
	attempts int,
) error {
	_, err := service.pool.Exec(ctx, `
		UPDATE extension_schedule_occurrences
		SET state = $3, finished_at = now(), error_code = nullif($4, ''), attempts = $5,
			lease_id = NULL, leased_until = NULL
		WHERE id = $1 AND lease_id = $2`, row.id, row.lease, state, code, attempts)

	return err
}
