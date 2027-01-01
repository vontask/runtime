package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/ledger"
)

const (
	verifyTimeout = 30 * time.Minute

	writeTimeout = 2 * time.Minute
)

// Handler serves the audit history of workspaces and of the installation.
type Handler struct {
	pool *pgxpool.Pool

	sealer *Sealer

	journal *Journal

	gate access.Gate
}

func NewHandler(pool *pgxpool.Pool, sealer *Sealer, journal *Journal, gate access.Gate) *Handler {
	return &Handler{pool: pool, sealer: sealer, journal: journal, gate: gate}
}

// admit allows an action on a whole chain. Records of the installation belong to its administrators alone.
func admit(ctx context.Context, source database.Source, chain uuid.UUID, permission access.Permission) error {
	if chain != installation {
		return access.Require(ctx, source, access.Request{Workspace: chain, Permission: permission})
	}

	if !access.Current(ctx).Administrator {
		return fault.Forbidden("Only an installation administrator can use the installation's audit log.")
	}

	return nil
}

func (handler *Handler) list(
	ctx context.Context,
	chain uuid.UUID,
	filter filter,
	cursor *string,
	bound *int,
) ([]generated.Audit, *string, error) {
	statement := `
		SELECT a.id, a.at, a.actor_kind, a.actor_id, a.actor_name, a.owner_id, a.owner_name, a.reporter_id, a.action,
			a.outcome, a.code, a.occurrences, a.repeats_id, a.resource_kind, a.resource_id,
			coalesce(a.scope_id, '00000000-0000-0000-0000-000000000000'), a.environment_id, a.revision, a.release_id,
			a.operation_id, a.policies, a.request_id, a.details
		FROM audits a LEFT JOIN scopes s ON s.id = a.scope_id
		WHERE ` + owned(chain) + " AND " + matching

	if chain == installation {
		statement += unrestricted
	} else {
		statement += accessPermitted(ctx)
	}

	before, err := httpapi.Position[uuid.UUID](cursor)

	if err != nil {
		return nil, nil, err
	}

	limit := httpapi.Limit(bound)
	arguments := append(filter.arguments(ctx, chain), before, limit+1)

	statement += " AND ($21::uuid IS NULL OR a.id < $21) ORDER BY a.id DESC LIMIT $22"

	rows, err := handler.pool.Query(ctx, statement, arguments...)

	if err != nil {
		return nil, nil, fmt.Errorf("list audit records: %w", err)
	}

	records, err := pgx.CollectRows(rows, scan)

	if err != nil {
		return nil, nil, fmt.Errorf("list audit records: %w", err)
	}

	return httpapi.Paginate(records, limit, func(record generated.Audit) uuid.UUID {
		return record.ID
	})
}

func scan(row pgx.CollectableRow) (generated.Audit, error) {
	var record generated.Audit
	var owner *string

	person := generated.Actor{Kind: generated.ActorKindUser}

	err := row.Scan(
		&record.ID,
		&record.At,
		&record.Actor.Kind,
		&record.Actor.ID,
		&record.Actor.Name,
		&person.ID,
		&owner,
		&record.ReporterID,
		&record.Action,
		&record.Outcome,
		&record.Code,
		&record.Occurrences,
		&record.RepeatsID,
		&record.ResourceKind,
		&record.ResourceID,
		&record.ScopeID,
		&record.EnvironmentID,
		&record.Revision,
		&record.ReleaseID,
		&record.OperationID,
		&record.Policies,
		&record.RequestID,
		&record.Details,
	)

	if owner != nil {
		person.Name = *owner
		record.Owner = &person
	}

	return record, err
}

func (handler *Handler) verify(
	w http.ResponseWriter,
	r *http.Request,
	chain uuid.UUID,
	sequence *int64,
	digest *string,
) {
	ctx := r.Context()

	if err := admit(ctx, handler.pool, chain, access.AuditRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	known, err := parseKnown(sequence, digest)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	select {
	case handler.sealer.slots <- struct{}{}:
	default:
		httpapi.Fail(w, r, fault.New(
			http.StatusTooManyRequests, "verification_busy", "Other verifications are running. Try again later.",
		))

		return
	}

	defer func() {
		<-handler.sealer.slots
	}()

	limited, cancel := context.WithTimeout(ctx, verifyTimeout)

	defer cancel()

	started := false

	// A long chain takes minutes, so the response starts at once. JSON allows spaces before the value.
	result, err := handler.sealer.Verify(limited, chain, known, func() error {
		if !started {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusOK)

			started = true
		}

		return deliver(w, []byte(" "))
	})

	if err != nil {
		if started {
			abort(ctx, "An audit verification stopped before it finished.", chain, err)
		}

		httpapi.Fail(w, r, err)

		return
	}

	content, err := json.Marshal(generated.AuditVerification{
		Valid:      result.Problem == nil,
		Intact:     result.Problem == nil && len(result.Breaks) == 0,
		Unproven:   result.Unproven,
		Segments:   outlineSegments(result.Segments),
		Breaks:     outlineBreaks(result.Breaks),
		Checked:    result.Checked,
		Pending:    result.Pending,
		Problem:    present(result.Problem),
		Checkpoint: convert(result.Head),
		Pruned:     convert(result.Pruned),
	})

	if err != nil {
		abort(ctx, "An audit verification could not be encoded.", chain, err)
	}

	// The client has gone if this fails, and the status is already sent.
	_ = deliver(w, content)
}

func parseKnown(sequence *int64, digest *string) (*ledger.Link, error) {
	if sequence == nil && digest == nil {
		return nil, nil
	}

	if sequence == nil || digest == nil {
		return nil, fault.Invalid("A checkpoint needs both its sequence and its hash.")
	}

	known := &ledger.Link{Sequence: *sequence}

	if err := known.Hash.UnmarshalText([]byte(*digest)); err != nil {
		return nil, fault.Invalid("The hash is not valid.")
	}

	return known, nil
}

func (handler *Handler) checkpoint(w http.ResponseWriter, r *http.Request, chain uuid.UUID) {
	ctx := r.Context()

	if err := admit(ctx, handler.pool, chain, access.AuditRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	current, _, err := readState(ctx, handler.pool, chain, "")

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if current.head.Sequence == 0 {
		httpapi.Fail(w, r, fault.Missing("checkpoint"))

		return
	}

	httpapi.Respond(w, r, http.StatusOK, convert(&current.head))
}

func (handler *Handler) retention(w http.ResponseWriter, r *http.Request, chain uuid.UUID) {
	ctx := r.Context()

	if err := admit(ctx, handler.pool, chain, access.AuditRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	setting, err := handler.readRetention(ctx, handler.pool, chain)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, setting)
}

func (handler *Handler) replace(w http.ResponseWriter, r *http.Request, chain uuid.UUID) {
	ctx := r.Context()

	var body generated.AuditRetentionPut
	var setting generated.AuditRetention

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		if err := handler.ChangeRetention(ctx, tx, chain, body.Days); err != nil {
			return err
		}

		setting, err = handler.readRetention(ctx, tx, chain)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, setting)
}

// ChangeRetention changes how long a chain's records are kept, as the context's principal.
func (handler *Handler) ChangeRetention(ctx context.Context, tx pgx.Tx, chain uuid.UUID, days *int) error {
	if err := admit(ctx, tx, chain, access.PolicyManage); err != nil {
		return err
	}

	return handler.sealer.retain(ctx, tx, chain, days, func(details map[string]any) error {
		// Policies belong to workspaces, so none can govern the installation.
		if chain == installation {
			return nil
		}

		return handler.gate.AdmitChange(ctx, tx, access.Change{
			Workspace: chain,
			Action:    "retention.update",
			Places:    []access.Place{{}},
			Content:   details,
		})
	})
}

func (handler *Handler) readRetention(
	ctx context.Context,
	source database.Source,
	chain uuid.UUID,
) (generated.AuditRetention, error) {
	var setting generated.AuditRetention

	current, _, err := readState(ctx, source, chain, "")

	if err != nil {
		return setting, err
	}

	// Any copy of the anchor states the same place, so this read needs no key.
	anchor, err := readAnchor(ctx, source, chain, nil)

	if err != nil {
		return setting, err
	}

	if current.retention != nil {
		days := int(current.retention.Sequence)

		setting.Days = &days
		setting.ChangedAt = &current.retention.At
	}

	if anchor.Sequence > 0 {
		setting.Pruned = convert(&anchor)
	}

	return setting, nil
}

func convert(checkpoint *ledger.Checkpoint) *generated.AuditCheckpoint {
	if checkpoint == nil {
		return nil
	}

	return &generated.AuditCheckpoint{
		Purpose:   checkpoint.Purpose,
		Chain:     checkpoint.Chain,
		Sequence:  checkpoint.Sequence,
		Hash:      checkpoint.Hash.String(),
		At:        checkpoint.At,
		KeyID:     checkpoint.KeyID,
		Signature: checkpoint.Signature,
	}
}

func present(problem *ledger.Problem) *generated.AuditProblem {
	if problem == nil {
		return nil
	}

	return &generated.AuditProblem{Code: problem.Code, Sequence: problem.Sequence, Message: problem.Message}
}

func outlineSegments(segments []ledger.Segment) *[]generated.AuditSegment {
	if len(segments) == 0 {
		return nil
	}

	outlines := make([]generated.AuditSegment, 0, len(segments))

	for _, segment := range segments {
		outlines = append(outlines, generated.AuditSegment{
			Number:          segment.Number,
			After:           segment.Start.Sequence,
			ProvenThrough:   segment.Proven.Sequence,
			End:             segment.End,
			UnprovenRecords: segment.Unproven.Records,
		})
	}

	return &outlines
}

func outlineBreaks(breaks []ledger.Break) *[]generated.AuditBreak {
	if len(breaks) == 0 {
		return nil
	}

	outlines := make([]generated.AuditBreak, 0, len(breaks))

	for _, broken := range breaks {
		outline := generated.AuditBreak{
			Segment:  broken.Segment,
			Cause:    broken.Cause,
			Code:     broken.Code,
			Sequence: broken.Sequence,
			Reason:   optional(broken.Reason),
			Actor:    broken.Actor.Name,
			At:       broken.At,
			Strays:   broken.Strays,
		}

		if broken.Known != nil {
			outline.LostThrough = &broken.Known.Sequence
		}

		outlines = append(outlines, outline)
	}

	return &outlines
}

// deliver sends part of a long response and gives a slow client a limited time to take it.
func deliver(w http.ResponseWriter, content []byte) error {
	controller := http.NewResponseController(w)

	if err := controller.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
		return fmt.Errorf("extend response: %w", err)
	}

	if _, err := w.Write(content); err != nil {
		return fmt.Errorf("write response: %w", err)
	}

	return controller.Flush()
}

// abort closes the connection because the success status is already sent. It does not return.
func abort(ctx context.Context, message string, chain uuid.UUID, err error) {
	if ctx.Err() == nil {
		slog.ErrorContext(
			ctx, message, "chain", title(chain), "error", err, "requestId", httpapi.Correlation(ctx),
		)
	}

	panic(http.ErrAbortHandler)
}
