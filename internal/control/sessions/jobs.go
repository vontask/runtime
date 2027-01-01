package sessions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/fleet"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/idempotency"
	"github.com/vontask/runtime/internal/protection"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/protocol/channel"
)

const (
	// jobLifetime is when an unfinished job ends.
	jobLifetime = 24 * time.Hour

	// jobLimit bounds the unfinished jobs of one instance.
	jobLimit = 20

	// jobLease is how long a job may change its instance after the author's access was last confirmed.
	jobLease = 30 * time.Second

	// jobHandover bounds the request that gives a job to its agent.
	jobHandover = 10 * time.Second

	jobColumns = `
		j.id, j.workspace_id, j.instance_id, j.application_id, j.environment_id, j.agent_id, j.placement, j.action,
		j.volume, j.path, j.paths, j.target, j.source, j.replace, j.managed, j.reveal, j.protected, j.sensitive, j.state,
		j.phase, j.items, j.bytes, j.total_items, j.total_bytes, j.changed, j.skipped, j.partial, j.digest, j.result,
		j.code, j.message, j.cancel_code, j.author, j.created_at, j.accepted_at, j.contact_at, j.started_at,
		j.expires_at, j.finished_at`
)

// fileJob is one long change to live files. Its ID is also the session that the audit log names.
type fileJob struct {
	ID uuid.UUID

	Workspace uuid.UUID

	Instance uuid.UUID

	Application uuid.UUID

	Environment uuid.UUID

	Agent uuid.UUID

	Placement int64

	Action protocol.FileAction

	Volume string

	Path string

	Paths []string

	Target string

	// Source is the scheme and host of a fetched address. Nothing else of it is stored.
	Source string

	Replace bool

	Managed bool

	// Reveal and Protected are what the author was admitted with.
	Reveal bool

	Protected []protection.Rule

	// Sensitive is true when a rule covers a path of the job for somebody.
	Sensitive bool

	State protocol.JobState

	Phase *string

	Items int64

	Bytes int64

	TotalItems *int64

	TotalBytes *int64

	Changed int

	Skipped int

	Partial bool

	Digest *string

	Result *string

	Code *string

	Message *string

	Stop *string

	Author access.Principal

	Created time.Time

	Accepted *time.Time

	Contact time.Time

	Started *time.Time

	Expires time.Time

	Finished *time.Time
}

func scanJob(row pgx.CollectableRow) (*fileJob, error) {
	found := &fileJob{}

	err := row.Scan(
		&found.ID, &found.Workspace, &found.Instance, &found.Application, &found.Environment, &found.Agent,
		&found.Placement, &found.Action, &found.Volume, &found.Path, &found.Paths, &found.Target, &found.Source,
		&found.Replace, &found.Managed, &found.Reveal, &found.Protected, &found.Sensitive, &found.State, &found.Phase,
		&found.Items, &found.Bytes, &found.TotalItems, &found.TotalBytes, &found.Changed, &found.Skipped, &found.Partial,
		&found.Digest, &found.Result, &found.Code, &found.Message, &found.Stop, &found.Author, &found.Created,
		&found.Accepted, &found.Contact, &found.Started, &found.Expires, &found.Finished,
	)

	return found, err
}

// outcomes names what each action is called in the audit log.
var outcomes = map[protocol.FileAction]string{
	protocol.FileDelete: "file.deleted", protocol.FileCopy: "file.copied", protocol.FileCompress: "file.compressed",
	protocol.FileExtract: "file.extracted", protocol.FileFetch: "file.fetched",
}

// compose turns a request into the change that it asks for.
func (handler *Handler) compose(body generated.FileJobCreate, volume string) (change, error) {
	request := protocol.FileRequest{
		Action: protocol.FileAction(body.Action), Volume: volume, Path: optional(body.Path, ""),
		Paths: optional(body.Paths, nil), Target: optional(body.Target, ""), URL: optional(body.URL, ""),
		Digest: optional(body.Digest, ""), Replace: optional(body.Replace, false),
	}

	// Each action names what it needs, and refuses what would have no effect.
	needed, allowed := map[string]bool{}, map[string]bool{}

	switch request.Action {
	case protocol.FileDelete:
		needed["paths"] = true
	case protocol.FileCopy:
		needed["path"], needed["target"] = true, true
	case protocol.FileCompress:
		needed["paths"], needed["target"] = true, true
	case protocol.FileExtract:
		needed["path"], allowed["target"] = true, true
	case protocol.FileFetch:
		needed["url"], allowed["path"], allowed["digest"] = true, true, true
	default:
		return change{}, fault.Invalid("The action is not known.")
	}

	given := map[string]bool{
		"path": request.Path != "", "paths": len(request.Paths) > 0, "target": request.Target != "",
		"url": request.URL != "", "digest": request.Digest != "",
	}

	for _, name := range []string{"path", "paths", "target", "url", "digest"} {
		if needed[name] && !given[name] {
			return change{}, fault.Invalid(fmt.Sprintf("The action %s needs %s.", request.Action, name))
		}

		if given[name] && !needed[name] && !allowed[name] {
			return change{}, fault.Invalid(fmt.Sprintf("The action %s does not take %s.", request.Action, name))
		}
	}

	for _, name := range append([]string{request.Path, request.Target, request.Volume}, request.Paths...) {
		if strings.ContainsRune(name, 0) {
			return change{}, fault.Invalid("The path is not valid.")
		}
	}

	switch request.Action {
	case protocol.FileCopy, protocol.FileCompress, protocol.FileExtract:
		request.Limit = handler.Archives.Bytes
		request.Entries = handler.Archives.Entries
	case protocol.FileFetch:
		request.Limit = handler.Limit
	}

	return change{
		FileRequest: request, action: outcomes[request.Action], managed: optional(body.Managed, false), whole: true,
	}, nil
}

// StartFileJob records a change and hands it to the agent.
func (handler *Handler) StartFileJob(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	instance generated.InstancePath,
	params generated.StartFileJobParams,
) {
	var body generated.FileJobCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	wanted, err := handler.compose(body, optional(params.Volume, ""))

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	admitted, policies, err := handler.vet(r.Context(), workspace, instance, &wanted)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	// Lists order jobs by their IDs, so these must follow time.
	admitted.id, err = uuid.NewV7()

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("create file job ID: %w", err))

		return
	}

	claim := idempotency.Claim{
		Workspace: workspace, Action: "file_job.create", Key: params.IdempotencyKey,
		Body: []any{instance, wanted.Volume, body}, Resource: admitted.id,
	}

	found, created, err := handler.enlist(r.Context(), admitted, wanted, policies, claim)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if created {
		// From here on the job exists, so neither a client that leaves nor an agent that does not answer undoes it.
		found = handler.handOver(context.WithoutCancel(r.Context()), admitted, wanted, found)
	}

	httpapi.Respond(w, r, http.StatusAccepted, found.present(r.Context()))
}

// enlist stores a job, unless the same request was made before. It returns whether the job is new.
func (handler *Handler) enlist(
	ctx context.Context,
	admitted visit,
	change change,
	policies any,
	claim idempotency.Claim,
) (*fileJob, bool, error) {
	// Two requests at once must not both take the last place.
	const queue = "SELECT pg_advisory_xact_lock(hashtextextended('file_jobs:' || $1::text, 0))"

	const inspect = `
		SELECT $2 = ANY (a.capabilities),
			EXISTS (SELECT 1 FROM agent_channels c WHERE c.agent_id = a.id AND c.seen_at > now() - interval '30 seconds'),
			(SELECT count(*) FROM file_jobs j WHERE j.instance_id = $3 AND j.finished_at IS NULL)
		FROM agents a WHERE a.id = $1`

	const insert = `
		INSERT INTO file_jobs (id, workspace_id, instance_id, application_id, environment_id, agent_id, placement, action,
			volume, path, paths, target, source, replace, managed, reveal, protected, sensitive, author_kind, author_id,
			author_name, author, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22,
			now() + $23::interval)`

	var found *fileJob
	var created bool

	rules := admitted.guard.Rules()

	if rules == nil {
		rules = []protection.Rule{}
	}

	names := change.Paths

	if names == nil {
		names = []string{}
	}

	_, _, sensitive := change.Protects(admitted.lifted)

	// The browser session may end long before the job does, and its ID means nothing here.
	author := access.Current(ctx)
	author.Session = uuid.Nil

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		id, fresh, err := idempotency.Reserve(ctx, tx, claim)

		if err != nil {
			return err
		}

		if !fresh {
			found, err = findJob(ctx, tx, admitted.workspace, id, false)

			return err
		}

		if err := fleet.CheckMoving(ctx, tx, admitted.instance); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, queue, admitted.instance); err != nil {
			return fmt.Errorf("queue for file jobs: %w", err)
		}

		var able, connected bool
		var unfinished int

		err = tx.QueryRow(ctx, inspect, admitted.agent, string(protocol.CapabilityFileJobs), admitted.instance).
			Scan(&able, &connected, &unfinished)

		if err != nil {
			return fmt.Errorf("read agent of file job: %w", err)
		}

		switch {
		case !able:
			return fault.Unprocessable(
				"agent_unsupported", "The instance's agent cannot work on files in the background. Update it first.",
			)
		case !connected:
			return unreachable(nil)
		case unfinished >= jobLimit:
			return fault.Conflict(
				"file_job_limit", "The instance has too many unfinished file jobs. Wait for one to end, or cancel one.",
			)
		}

		_, err = tx.Exec(
			ctx, insert, id, admitted.workspace, admitted.instance, admitted.place.Scope, admitted.place.Environment,
			admitted.agent, admitted.placement, change.Action, change.Volume, change.Path, names, change.Target,
			change.source, change.Replace, change.managed, admitted.reveal, rules, sensitive, author.Kind, author.ID,
			author.Name, author, jobLifetime,
		)

		if err != nil {
			return fmt.Errorf("insert file job: %w", err)
		}

		found, err = findJob(ctx, tx, admitted.workspace, id, false)

		if err != nil {
			return err
		}

		created = true

		return audit.Write(ctx, tx, found.describe("file.change_requested", policies))
	})

	return found, created, err
}

// handOver gives a new job to its agent and returns what is known afterwards. A lost answer changes nothing, because
// the agent is asked about the job again.
func (handler *Handler) handOver(ctx context.Context, admitted visit, change change, job *fileJob) *fileJob {
	limited, cancel := context.WithTimeout(ctx, jobHandover)

	defer cancel()

	report := protocol.JobReport{ID: job.ID.String()}

	err := handler.exchange.ask(limited, admitted.agent, protocol.Session{
		ID: report.ID, AgentID: admitted.agent.String(), InstanceID: admitted.instance.String(),
		Placement: admitted.placement, Access: protocol.AccessFileJob, ExpiresAt: time.Now().Add(jobLease),
		Reveal: admitted.reveal, Managed: change.managed, Protected: admitted.guard.Rules(), File: &change.FileRequest,
		Until: job.Expires,
	}, &report)

	var failure *fault.Error

	switch {
	case err == nil:
		err = handler.absorb(limited, job, report)
	case errors.As(err, &failure) && failure.Status < http.StatusInternalServerError:
		// The agent refused the job, so nothing else will end it.
		err = handler.finish(limited, job, protocol.JobReport{
			ID: report.ID, State: protocol.JobFailed, Code: failure.Code, Message: failure.Message,
		})
	}

	if err != nil {
		handler.Logger.WarnContext(ctx, "A file job waits for its agent.", "job", job.ID, "error", err)
	}

	latest, err := findJob(limited, handler.pool, job.Workspace, job.ID, false)

	if err != nil {
		handler.Logger.WarnContext(ctx, "A file job could not be read again.", "job", job.ID, "error", err)

		return job
	}

	return latest
}

// ask sends a session that carries everything in its opening, and reads the one message that answers it.
func (exchange *Exchange) ask(ctx context.Context, agent uuid.UUID, session protocol.Session, reply any) error {
	stream, err := exchange.open(ctx, agent, session)

	if err == nil {
		defer stream.Close()

		err = stream.Finish()
	}

	if err == nil {
		err = channel.ReadMessage(stream, reply)
	}

	if err != nil {
		return translate(err)
	}

	return nil
}

func findJob(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	id uuid.UUID,
	lock bool,
) (*fileJob, error) {
	statement := "SELECT " + jobColumns + " FROM file_jobs j WHERE j.workspace_id = $1 AND j.id = $2"

	if lock {
		statement += " FOR UPDATE"
	}

	rows, err := source.Query(ctx, statement, workspace, id)

	if err != nil {
		return nil, fmt.Errorf("read file job: %w", err)
	}

	found, err := pgx.CollectExactlyOneRow(rows, scanJob)

	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fault.Missing("file job")
	}

	if err != nil {
		return nil, fmt.Errorf("read file job: %w", err)
	}

	return found, nil
}

// seen selects the jobs, j, that the caller began or whose instance's files the caller may read. The parameters from
// first are the caller and the roles that may read files, and the one after them is the caller as an author.
func seen(ctx context.Context, first int) string {
	return fmt.Sprintf(
		"(j.author_id = $%d OR %s)", first+2,
		access.ScopedInstanceClause(ctx, "j.instance_id", "j.application_id", "j.environment_id", first),
	)
}

// ListFileJobs returns the jobs of every instance whose files the caller may read, and the caller's own.
func (handler *Handler) ListFileJobs(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.ListFileJobsParams,
) {
	ctx := r.Context()
	statement := "SELECT " + jobColumns + ` FROM file_jobs j
		WHERE j.workspace_id = $1 AND ($2::uuid IS NULL OR j.id < $2)
			AND ($3::uuid IS NULL OR EXISTS (
				SELECT 1 FROM scopes s WHERE s.id = j.application_id AND $3 = ANY (s.lineage)))
			AND ($4::uuid IS NULL OR EXISTS (
				SELECT 1 FROM scopes s WHERE s.id = j.application_id AND $4 = ANY (s.lineage)
			) OR EXISTS (
				SELECT 1 FROM included_members($4) m WHERE m.application_id = j.application_id
					AND (m.environment_id IS NULL OR m.environment_id = j.environment_id)
					AND (m.instance_id IS NULL OR m.instance_id = j.instance_id)))
			AND ($5::uuid IS NULL OR j.environment_id = $5) AND ($6::uuid IS NULL OR j.agent_id = $6)
			AND ($7::uuid IS NULL OR j.instance_id = $7) AND ($8::text IS NULL OR j.action = $8)
			AND ($9::text[] IS NULL OR j.state = ANY ($9)) AND ` + seen(ctx, 10) + `
		ORDER BY j.id DESC LIMIT $13`

	if err := access.Enter(ctx, handler.pool, workspace); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	before, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err == nil {
		err = handler.requireGroup(ctx, workspace, params.GroupID)
	}

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)

	rows, err := handler.pool.Query(
		ctx, statement, workspace, before, params.ScopeID, params.GroupID, params.EnvironmentID, params.AgentID,
		params.InstanceID, params.Action, params.State, access.Subject(ctx), access.Allowed(ctx, access.FileRead),
		access.Current(ctx).ID, limit+1,
	)

	var found []*fileJob

	if err == nil {
		found, err = pgx.CollectRows(rows, scanJob)
	}

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list file jobs: %w", err))

		return
	}

	shown := make([]generated.FileJob, len(found))

	for index, job := range found {
		shown[index] = job.present(ctx)
	}

	items, next, err := httpapi.Paginate(shown, limit, func(item generated.FileJob) uuid.UUID { return item.ID })

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.FileJobPage{Items: items, NextCursor: next})
}

// requireGroup refuses a group that the caller cannot see, whose members would otherwise be revealed.
func (handler *Handler) requireGroup(ctx context.Context, workspace uuid.UUID, group *uuid.UUID) error {
	statement := "SELECT EXISTS (SELECT 1 FROM scopes s WHERE s.workspace_id = $1 AND s.id = $2 AND " +
		access.ScopedVisible(ctx, "s", 3) + ")"

	if group == nil {
		return nil
	}

	var visible bool

	if err := handler.pool.QueryRow(ctx, statement, workspace, *group, access.Subject(ctx)).Scan(&visible); err != nil {
		return fmt.Errorf("read group: %w", err)
	}

	if !visible {
		return fault.Missing("group")
	}

	return nil
}

// observe returns a job that the caller may see.
func (handler *Handler) observe(ctx context.Context, workspace uuid.UUID, id uuid.UUID) (*fileJob, error) {
	statement := "SELECT EXISTS (SELECT 1 FROM file_jobs j WHERE j.workspace_id = $1 AND j.id = $2 AND " +
		seen(ctx, 3) + ")"

	if err := access.Enter(ctx, handler.pool, workspace); err != nil {
		return nil, err
	}

	var visible bool

	err := handler.pool.QueryRow(
		ctx, statement, workspace, id, access.Subject(ctx), access.Allowed(ctx, access.FileRead), access.Current(ctx).ID,
	).Scan(&visible)

	if err != nil {
		return nil, fmt.Errorf("read visibility of file job: %w", err)
	}

	if !visible {
		return nil, fault.Missing("file job")
	}

	return findJob(ctx, handler.pool, workspace, id, false)
}

// GetFileJob returns one job.
func (handler *Handler) GetFileJob(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.FileJobPath,
) {
	found, err := handler.observe(r.Context(), workspace, id)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, found.present(r.Context()))
}

// CancelFileJob stores that a job should stop. The server that holds the agent's channel passes it on.
func (handler *Handler) CancelFileJob(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.FileJobPath,
) {
	const stop = "UPDATE file_jobs SET cancel_code = $2 WHERE id = $1"

	ctx := r.Context()

	found, err := handler.observe(ctx, workspace, id)

	if err == nil {
		err = access.Require(ctx, handler.pool, access.Request{
			Workspace: workspace, Permission: access.FileWrite, Scope: found.Application, Environment: &found.Environment,
			Instance: found.Instance,
		})
	}

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		found, err = findJob(ctx, tx, workspace, id, true)

		if err != nil {
			return err
		}

		if found.Finished != nil {
			return fault.Conflict("file_job_finished", "The job has already ended.").
				Detailed(map[string]any{"state": found.State})
		}

		if found.Stop != nil {
			return nil
		}

		if _, err := tx.Exec(ctx, stop, id, protocol.JobStop); err != nil {
			return fmt.Errorf("cancel file job: %w", err)
		}

		code := protocol.JobStop
		found.Stop = &code

		return audit.Write(ctx, tx, found.describe("file.cancel_requested", nil))
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusAccepted, found.present(ctx))
}

// describe begins an audit record about a job.
func (job *fileJob) describe(action string, policies any) audit.Record {
	request := change{FileRequest: protocol.FileRequest{
		Action: job.Action, Path: job.Path, Paths: job.Paths, Target: job.Target,
	}}

	details := map[string]any{
		"action": job.Action, "paths": request.paths(), "managed": job.Managed, "sessionId": job.ID, "background": true,
	}

	if job.Volume != "" {
		details["volume"] = job.Volume
	}

	if job.Source != "" {
		details["url"] = job.Source
	}

	return audit.Record{
		Workspace: job.Workspace, Action: action, Kind: "file", Resource: job.Instance, Scope: job.Application,
		Environment: &job.Environment, Details: details, Policies: policies,
	}
}

// present describes a job for the caller. Somebody else than the author does not learn which protected paths it names.
func (job *fileJob) present(ctx context.Context) generated.FileJob {
	author := job.Author
	finished := job.Finished != nil

	shown := generated.FileJob{
		ID: job.ID, InstanceID: job.Instance, ApplicationID: job.Application, EnvironmentID: job.Environment,
		AgentID: job.Agent, Action: generated.FileJobAction(job.Action), State: generated.FileJobState(job.State),
		Cancelling: !finished && job.Stop != nil, Connected: finished || time.Since(job.Contact) < jobLease,
		Volume: given(job.Volume), Source: given(job.Source), Replace: job.Replace, Managed: job.Managed,
		Concealed: job.Sensitive && author.ID != access.Current(ctx).ID, Items: job.Items, Bytes: job.Bytes,
		TotalItems: job.TotalItems, TotalBytes: job.TotalBytes, Changed: job.Changed, Skipped: job.Skipped,
		Partial: job.Partial, Digest: job.Digest, Code: job.Code,
		Author:    generated.Actor{Kind: generated.ActorKind(author.Kind), ID: author.Identifier(), Name: author.Name},
		CreatedAt: job.Created, StartedAt: job.Started, FinishedAt: job.Finished, ExpiresAt: job.Expires,
	}

	if job.Phase != nil && !finished {
		phase := generated.FileJobPhase(*job.Phase)
		shown.Phase = &phase
	}

	if shown.Concealed {
		return shown
	}

	shown.Path = given(job.Path)
	shown.Target = given(job.Target)
	shown.Result = job.Result
	shown.Message = job.Message

	if len(job.Paths) > 0 {
		shown.Paths = &job.Paths
	}

	return shown
}

func given(text string) *string {
	if text == "" {
		return nil
	}

	return &text
}

// stored is the part of a report that a batch of updates writes. Its names match the columns.
type stored struct {
	ID string `json:"id"`

	State protocol.JobState `json:"state"`

	Phase protocol.JobPhase `json:"phase"`

	Items int64 `json:"items"`

	Bytes int64 `json:"bytes"`

	TotalItems *int64 `json:"total_items"`

	TotalBytes *int64 `json:"total_bytes"`

	Started *time.Time `json:"started_at"`
}

// advance stores the progress of unfinished jobs in one statement. A job that only counts on is written every other
// second, and one that reports nothing new just often enough to show that its agent is there.
func (handler *Handler) advance(ctx context.Context, reports []protocol.JobReport) error {
	const statement = `
		UPDATE file_jobs j SET state = r.state, phase = nullif(r.phase, ''), items = greatest(r.items, 0),
			bytes = greatest(r.bytes, 0), total_items = r.total_items, total_bytes = r.total_bytes,
			started_at = coalesce(j.started_at, r.started_at), accepted_at = coalesce(j.accepted_at, now()),
			contact_at = now()
		FROM jsonb_to_recordset($1::jsonb) AS r (id uuid, state text, phase text, items bigint, bytes bigint,
			total_items bigint, total_bytes bigint, started_at timestamptz)
		WHERE j.id = r.id AND j.finished_at IS NULL AND (
			j.accepted_at IS NULL OR j.state <> r.state OR j.phase IS DISTINCT FROM nullif(r.phase, '')
			OR (j.contact_at < now() - interval '2 seconds' AND (j.items <> r.items OR j.bytes <> r.bytes))
			OR j.contact_at < now() - interval '10 seconds')`

	if len(reports) == 0 {
		return nil
	}

	rows := make([]stored, len(reports))

	for index, report := range reports {
		rows[index] = stored{
			ID: report.ID, State: report.State, Phase: report.Phase, Items: report.Items, Bytes: report.Bytes,
			TotalItems: report.TotalItems, TotalBytes: report.TotalBytes,
		}

		if !report.StartedAt.IsZero() {
			rows[index].Started = &reports[index].StartedAt
		}
	}

	content, err := json.Marshal(rows)

	if err != nil {
		return fmt.Errorf("encode progress of file jobs: %w", err)
	}

	if _, err := handler.pool.Exec(ctx, statement, content); err != nil {
		return fmt.Errorf("store progress of file jobs: %w", err)
	}

	return nil
}

// absorb stores what an agent reports about one job.
func (handler *Handler) absorb(ctx context.Context, job *fileJob, report protocol.JobReport) error {
	if report.State.Ended() {
		return handler.finish(ctx, job, report)
	}

	if report.State != protocol.JobQueued && report.State != protocol.JobRunning {
		return nil
	}

	return handler.advance(ctx, []protocol.JobReport{report})
}

// finish stores how a job ended together with its audit record. The first end counts.
func (handler *Handler) finish(ctx context.Context, job *fileJob, report protocol.JobReport) error {
	const statement = `
		UPDATE file_jobs SET state = $2, phase = NULL, items = greatest($3, 0), bytes = greatest($4, 0), total_items = $5,
			total_bytes = $6, changed = greatest($7, 0), skipped = greatest($8, 0), partial = $9, digest = nullif($10, ''),
			result = nullif($11, ''), code = nullif($12, ''), message = nullif($13, ''),
			started_at = coalesce(started_at, $14), contact_at = now(), finished_at = now()
		WHERE id = $1`

	// The author asked for the change, whoever finds out how it ended.
	ctx = access.Attach(ctx, job.Author)

	var started *time.Time

	if !report.StartedAt.IsZero() {
		started = &report.StartedAt
	}

	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		found, err := findJob(ctx, tx, job.Workspace, job.ID, true)

		if err != nil || found.Finished != nil {
			return err
		}

		message := cleanMessage(report.Message)
		code := cleanMessage(report.Code)

		_, err = tx.Exec(
			ctx, statement, job.ID, report.State, report.Items, report.Bytes, report.TotalItems, report.TotalBytes,
			report.Changed, report.Skipped, report.Partial, cleanMessage(report.Digest), cleanPath(report.Result), code,
			message, started,
		)

		if err != nil {
			return fmt.Errorf("finish file job: %w", err)
		}

		entry := found.describe(outcomes[found.Action], nil)

		entry.Details["changed"] = report.Changed

		if report.Partial {
			entry.Details["partial"] = true
		}

		if report.State != protocol.JobSucceeded {
			entry.Outcome = audit.Failed
			entry.Code = code

			if code == "" {
				entry.Code = string(report.State)
			}
		}

		return audit.Write(ctx, tx, entry)
	})
}
