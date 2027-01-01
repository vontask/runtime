package fleet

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

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
)

const (
	usageStreamPoll = 2 * time.Second

	usageStreamVerify = 5 * time.Second

	usageStreamPulse = 15 * time.Second

	usageStreamWrite = 15 * time.Second
)

// StreamInstanceUsage follows an instance's latest measurement. A stream starts with the latest value, then sends a
// new event when the measurement changes or its freshness does.
func (handler *Handler) StreamInstanceUsage(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	instanceID uuid.UUID,
	params generated.StreamInstanceUsageParams,
) {
	ctx := r.Context()
	now, err := handler.clock(ctx, handler.pool)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var cursor *time.Time

	if params.LastEventID != nil && *params.LastEventID != "" {
		parsed, parseErr := time.Parse(time.RFC3339Nano, *params.LastEventID)

		if parseErr != nil {
			httpapi.Fail(w, r, fault.Invalid("The Last-Event-ID header is not a measurement time."))

			return
		}

		cursor = &parsed
	}

	request, holder, reporting, err := handler.usageAccess(ctx, workspaceID, instanceID, now)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if err := requireResource(ctx, handler.pool, request, "instance"); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	header := w.Header()
	header.Set("Content-Type", "text/event-stream")
	header.Set("Cache-Control", "no-store")
	header.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	if err := flushUsage(w, ": connected\n\n"); err != nil {
		return
	}

	lastWritten := time.Now()
	lastChecked := lastWritten
	var sent *generated.Usage

	if cursor != nil && (cursor.Before(now.Add(-usageRetention)) || cursor.After(now.Add(time.Minute))) {
		notice := generated.UsageStreamReset{At: now.UTC(), Reason: optionalText("The previous position is outside the retention window.")}

		if err := sendUsageEvent(w, "usage.reset", "", notice); err != nil {
			return
		}

		lastWritten = time.Now()
		cursor = nil
	}

	latest, found, err := readLatestUsage(ctx, handler.pool, instanceID, holder, now)

	if err != nil {
		return
	}

	current := usageRow{}.describe(false, now)

	if found {
		current = latest.describe(reporting && latest.held, now)
	}

	sendInitial := cursor == nil || (found && current.MeasuredAt != nil && current.MeasuredAt.After(*cursor))

	if sendInitial {
		if err := emitUsage(w, current, &sent); err != nil {
			return
		}

		lastWritten = time.Now()
	}

	ticker := time.NewTicker(usageStreamPoll)

	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-handler.closing:
			_ = sendUsageEvent(w, "end", "", generated.SessionEnd{
				Code: "server_stopping", Message: "The server is stopping.",
			})

			return
		case <-ticker.C:
		}

		now, err = handler.clock(ctx, handler.pool)

		if err != nil {
			return
		}

		request, holder, reporting, err = handler.usageAccess(ctx, workspaceID, instanceID, now)

		if err != nil {
			_ = sendUsageEvent(w, "end", "", generated.SessionEnd{
				Code: failureCode(err, "not_found"), Message: "The instance or your access to it ended.",
			})

			return
		}

		if time.Since(lastChecked) >= usageStreamVerify {
			if handler.verify != nil {
				if err := handler.verify(r); err != nil {
					_ = sendUsageEvent(w, "end", "", generated.SessionEnd{
						Code: failureCode(err, "unauthenticated"), Message: "The credential is no longer valid.",
					})

					return
				}
			}

			if err := requireResource(ctx, handler.pool, request, "instance"); err != nil {
				_ = sendUsageEvent(w, "end", "", generated.SessionEnd{
					Code: failureCode(err, "forbidden"), Message: "You may no longer read this instance.",
				})

				return
			}

			lastChecked = time.Now()
		}

		latest, found, err = readLatestUsage(ctx, handler.pool, instanceID, holder, now)

		if err != nil {
			return
		}

		current = usageRow{}.describe(false, now)

		if found {
			current = latest.describe(reporting && latest.held, now)
		}

		if sent == nil || !sameUsage(*sent, current) {
			if err := emitUsage(w, current, &sent); err != nil {
				return
			}

			lastWritten = time.Now()
		}

		if time.Since(lastWritten) >= usageStreamPulse {
			if err := flushUsage(w, ": waiting\n\n"); err != nil {
				return
			}

			lastWritten = time.Now()
		}
	}
}

// usageAccess loads what the caller may read and who holds the instance. It uses the same query as the history.
func (handler *Handler) usageAccess(
	ctx context.Context,
	workspaceID uuid.UUID,
	instanceID uuid.UUID,
	now time.Time,
) (access.Request, *uuid.UUID, bool, error) {
	const statement = `
		SELECT i.application_id, i.environment_id, i.agent_id,
			coalesce(a.revoked_at IS NULL AND a.protocol = ANY ($3) AND a.reported_at > $4, false)
		FROM instances i LEFT JOIN agents a ON a.id = i.agent_id
		WHERE i.workspace_id = $1 AND i.id = $2 AND i.removed_at IS NULL`

	request := access.Request{Workspace: workspaceID, Permission: access.InstanceRead, Instance: instanceID}

	var holder *uuid.UUID
	var reporting bool

	scan := func(row pgx.CollectableRow) (environment uuid.UUID, err error) {
		err = row.Scan(&request.Scope, &environment, &holder, &reporting)

		return environment, err
	}

	environment, err := collectOne(
		ctx, handler.pool, scan, "instance", statement, workspaceID, instanceID, protocol.Supported(), freshAfter(now),
	)

	if err != nil {
		return request, nil, false, err
	}

	request.Environment = &environment

	return request, holder, reporting, nil
}

// readLatestUsage returns the newest stored measurement within retention.
func readLatestUsage(
	ctx context.Context,
	source database.Source,
	instanceID uuid.UUID,
	holder *uuid.UUID,
	now time.Time,
) (usageRow, bool, error) {
	const statement = `
		SELECT ` + usageColumns + `, u.agent_id IS NOT DISTINCT FROM $3 FROM usage_points u
		WHERE u.subject_id = $1 AND u.measured_at > $2 ORDER BY u.bucket DESC LIMIT 1`

	var item usageRow

	rows, err := source.Query(ctx, statement, instanceID, now.Add(-usageRetention), holder)

	if err != nil {
		return item, false, fmt.Errorf("read latest usage: %w", err)
	}

	found := false

	_, err = pgx.ForEachRow(rows, append(item.targets(), &item.held), func() error {
		found = true

		return nil
	})

	if err != nil {
		return item, false, fmt.Errorf("read latest usage: %w", err)
	}

	return item, found, nil
}

func emitUsage(w http.ResponseWriter, usage generated.Usage, sent **generated.Usage) error {
	id := ""

	if usage.MeasuredAt != nil {
		id = usage.MeasuredAt.UTC().Format(time.RFC3339Nano)
	}

	if err := sendUsageEvent(w, "usage", id, usage); err != nil {
		return err
	}

	*sent = &usage

	return nil
}

func sendUsageEvent(w http.ResponseWriter, kind, id string, data any) error {
	content, err := json.Marshal(data)

	if err != nil {
		return err
	}

	message := ""

	if id != "" {
		message += "id: " + id + "\n"
	}

	message += "event: " + kind + "\ndata: " + string(content) + "\n\n"

	return flushUsage(w, message)
}

func flushUsage(w http.ResponseWriter, message string) error {
	controller := http.NewResponseController(w)

	err := controller.SetWriteDeadline(time.Now().Add(usageStreamWrite))

	if err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}

	if _, err := w.Write([]byte(message)); err != nil {
		return err
	}

	return controller.Flush()
}

func sameUsage(first, second generated.Usage) bool {
	if first.Fresh != second.Fresh || !sameText(first.Source, second.Source) ||
		!sameTime(first.MeasuredAt, second.MeasuredAt) || !slices.Equal(first.Unknown, second.Unknown) {
		return false
	}

	return sameValue(first.CPUMillis, second.CPUMillis) && sameValue(first.MemoryBytes, second.MemoryBytes) &&
		sameValue(first.MemoryTotalBytes, second.MemoryTotalBytes) && sameValue(first.DiskBytes, second.DiskBytes) &&
		sameValue(first.DiskTotalBytes, second.DiskTotalBytes) &&
		sameValue(first.ReceivedBytesPerSecond, second.ReceivedBytesPerSecond) &&
		sameValue(first.SentBytesPerSecond, second.SentBytesPerSecond)
}

func sameText(first, second *string) bool {
	if first == nil || second == nil {
		return first == second
	}

	return *first == *second
}

func sameTime(first, second *time.Time) bool {
	if first == nil || second == nil {
		return first == second
	}

	return first.Equal(*second)
}

func sameValue(first, second *int64) bool {
	if first == nil || second == nil {
		return first == second
	}

	return *first == *second
}

func failureCode(err error, fallback string) string {
	var failure *fault.Error

	if errors.As(err, &failure) && failure.Code != "" {
		return failure.Code
	}

	return fallback
}
