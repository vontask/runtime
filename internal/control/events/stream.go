package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

const (
	batchSize = 200

	pollInterval = 5 * time.Second

	// settleDelay covers a notification that arrives while an older transaction still hides the event.
	settleDelay = 250 * time.Millisecond

	writeTimeout = 15 * time.Second
)

// Handler serves the event stream.
type Handler struct {
	pool *pgxpool.Pool

	hub *Hub

	// verify repeats authentication so a revoked credential ends its stream.
	verify func(*http.Request) error

	// closing ends streams when the server shuts down.
	closing <-chan struct{}
}

func NewHandler(
	pool *pgxpool.Pool,
	hub *Hub,
	closing <-chan struct{},
	verify func(*http.Request) error,
) *Handler {
	return &Handler{pool: pool, hub: hub, closing: closing, verify: verify}
}

// position orders events by transaction and then ID. Transaction IDs are kept as text because they are unsigned.
type position struct {
	transaction uint64

	id int64
}

func (position position) String() string {
	return fmt.Sprintf("%d-%d", position.transaction, position.id)
}

func (handler *Handler) StreamEvents(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.StreamEventsParams,
) {
	ctx := r.Context()

	if err := access.Enter(ctx, handler.pool, workspace); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	signal, leave := handler.hub.join(workspace)

	defer leave()

	current, opening, err := handler.start(ctx, params.LastEventID)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	header := w.Header()
	header.Set("Content-Type", "text/event-stream")
	header.Set("Cache-Control", "no-store")
	header.Set("X-Accel-Buffering", "no")

	w.WriteHeader(http.StatusOK)

	if opening != "" {
		if err := send(w, current, generated.Event{Type: opening, At: time.Now().UTC()}); err != nil {
			return
		}
	} else if err := flush(w, ": resumed\n\n"); err != nil {
		return
	}

	delay := time.NewTimer(0)

	defer delay.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-handler.closing:
			return
		case <-signal:
			delay.Reset(settleDelay)
		case <-delay.C:
			if handler.verify(r) != nil {
				return
			}

			delay.Reset(pollInterval)
		}

		current, err = handler.deliver(ctx, w, workspace, current)

		if err != nil {
			return
		}
	}
}

// start returns the position to read from and the type of the opening message, if one is needed.
func (handler *Handler) start(ctx context.Context, cursor *string) (position, string, error) {
	const latest = "SELECT " + database.Settled + "::text"

	const newest = "SELECT pg_snapshot_xmax(pg_current_snapshot())::text"

	const pruned = "SELECT transaction::text FROM event_horizon"

	// Every event of a transaction still running sorts after this position.
	oldest, err := handler.transaction(ctx, latest)

	if err != nil {
		return position{}, "", err
	}

	present := position{transaction: oldest}

	if cursor == nil || *cursor == "" {
		return present, "stream.ready", nil
	}

	requested, err := parse(*cursor)

	if err != nil {
		return position{}, "", err
	}

	horizon, err := handler.transaction(ctx, pruned)

	if err != nil {
		return position{}, "", err
	}

	next, err := handler.transaction(ctx, newest)

	if err != nil {
		return position{}, "", err
	}

	// A position ahead of the database came from before a restore.
	if requested.transaction <= horizon || requested.transaction > next {
		return present, "stream.reset", nil
	}

	return requested, "", nil
}

func (handler *Handler) transaction(ctx context.Context, statement string) (uint64, error) {
	var text string

	if err := handler.pool.QueryRow(ctx, statement).Scan(&text); err != nil {
		return 0, fmt.Errorf("read event position: %w", err)
	}

	return strconv.ParseUint(text, 10, 64)
}

func (handler *Handler) deliver(
	ctx context.Context,
	w http.ResponseWriter,
	workspace uuid.UUID,
	current position,
) (position, error) {
	// An event without an environment concerns all of them, so an environment-limited grant still receives it. Somebody
	// with access to single or included instances receives what happens to those.
	statement := `
		SELECT e.transaction::text, e.id, e.type, e.resource_id, e.scope_id, e.environment_id, e.at
		FROM events e
		WHERE e.workspace_id = $1
			AND (e.transaction, e.id) > ($2::text::xid8, $3::bigint)
			AND e.transaction < ` + database.Settled + `
			AND (CASE WHEN e.scope_id IS NULL
				THEN EXISTS (SELECT 1 FROM grants g WHERE g.workspace_id = $1 AND g.subject_id = $4)
					OR EXISTS (SELECT 1 FROM instance_grants g WHERE g.workspace_id = $1 AND g.subject_id = $4)
				ELSE ` + access.ScopedClause(ctx, "e.scope_id", "coalesce(e.environment_id, held.environment_id)", 4) + `
					OR ` + access.ScopedSharedClause(ctx, "e.resource_id", 7) + `
					OR (e.type LIKE 'operation.%' AND EXISTS (
						SELECT 1 FROM operations o
						WHERE o.id = e.resource_id AND ` + access.ScopedSharedClause(ctx, "o.instance_id", 9) + `)) END)
		ORDER BY e.transaction, e.id LIMIT $6`

	for {
		after := strconv.FormatUint(current.transaction, 10)
		subject := access.Subject(ctx)

		rows, err := handler.pool.Query(
			ctx, statement, workspace, after, current.id, subject, access.Allowed(ctx, access.ConfigRead), batchSize,
			subject, access.Allowed(ctx, access.InstanceRead), subject, access.Allowed(ctx, access.OperationRead),
		)

		if err != nil {
			return current, fmt.Errorf("read events: %w", err)
		}

		batch, err := pgx.CollectRows(rows, scan)

		if err != nil {
			return current, fmt.Errorf("read events: %w", err)
		}

		for _, item := range batch {
			if err := send(w, item.position, item.event); err != nil {
				return current, err
			}

			current = item.position
		}

		if len(batch) == batchSize {
			continue
		}

		if len(batch) > 0 {
			return current, nil
		}

		// A comment keeps idle proxies from closing the stream and detects a client that has gone.
		return current, flush(w, ": waiting\n\n")
	}
}

type delivery struct {
	position position

	event generated.Event
}

func scan(row pgx.CollectableRow) (delivery, error) {
	var item delivery
	var text string

	event := &item.event

	err := row.Scan(
		&text,
		&item.position.id,
		&event.Type,
		&event.ResourceID,
		&event.ScopeID,
		&event.EnvironmentID,
		&event.At,
	)

	if err != nil {
		return delivery{}, err
	}

	item.position.transaction, err = strconv.ParseUint(text, 10, 64)

	return item, err
}

func parse(cursor string) (position, error) {
	transaction, id, found := strings.Cut(cursor, "-")
	number, invalid := strconv.ParseUint(transaction, 10, 64)
	sequence, malformed := strconv.ParseInt(id, 10, 64)

	if !found || invalid != nil || malformed != nil {
		return position{}, fault.Invalid("The Last-Event-ID header is not valid.")
	}

	return position{transaction: number, id: sequence}, nil
}

func send(w http.ResponseWriter, current position, event generated.Event) error {
	event.ID = current.String()

	content, err := json.Marshal(event)

	if err != nil {
		return err
	}

	return flush(w, "id: "+event.ID+"\nevent: "+event.Type+"\ndata: "+string(content)+"\n\n")
}

func flush(w http.ResponseWriter, message string) error {
	controller := http.NewResponseController(w)

	err := controller.SetWriteDeadline(time.Now().Add(writeTimeout))

	if err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}

	if _, err := w.Write([]byte(message)); err != nil {
		return err
	}

	return controller.Flush()
}
