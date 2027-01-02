package sessions

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/events"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/fleet"
	"github.com/vontask/runtime/internal/control/protections"
	"github.com/vontask/runtime/internal/filesearch"
	"github.com/vontask/runtime/internal/protection"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/protocol/channel"
	"github.com/vontask/runtime/internal/release"
)

const (
	// personLimit bounds the sessions that one person has through one server.
	personLimit = 16

	// checkInterval separates checks that a session is still allowed. An event in the workspace brings the next one
	// forward, but never closer than checkSpacing.
	checkInterval = 5 * time.Second

	checkSpacing = 500 * time.Millisecond

	checkTimeout = 10 * time.Second
)

// Gate judges changes to files that a release owns.
type Gate interface {
	AdmitEdit(
		ctx context.Context,
		reader database.Source,
		workspace uuid.UUID,
		place access.Place,
		names []string,
	) ([]map[string]any, error)
}

// Options holds what sessions borrow from the rest of the control plane.
type Options struct {
	Gate Gate

	Hub *events.Hub

	// Verify repeats authentication, so that a revoked credential ends its sessions.
	Verify func(*http.Request) error

	// Closing ends sessions when the server shuts down.
	Closing <-chan struct{}

	// Limit is the largest file that an upload may bring. Zero means no limit.
	Limit int64

	// Archives is sent with every request to pack or unpack. Zero leaves a limit to the agent.
	Archives Archives

	// Searches limits each search of files. Without it, every limit has its usual value.
	Searches Searches

	Logger *slog.Logger
}

// Archives limits the files and folders of one archive, and their size when it is unpacked.
type Archives struct {
	Entries int

	Bytes int64
}

// Handler serves consoles and files.
type Handler struct {
	Options

	pool *pgxpool.Pool

	exchange *Exchange

	mutex sync.Mutex

	// people counts the open sessions of each person.
	people map[uuid.UUID]int

	jobs *follower
}

func NewHandler(pool *pgxpool.Pool, exchange *Exchange, options Options) *Handler {
	if options.Searches == (Searches{}) {
		options.Searches = Searches{Usual: filesearch.Usual(), Highest: filesearch.Permitted()}
	}

	return &Handler{Options: options, pool: pool, exchange: exchange, people: map[uuid.UUID]int{}, jobs: newFollower()}
}

// visit is what one caller may do with one instance, as decided when the request arrived.
type visit struct {
	id uuid.UUID

	workspace uuid.UUID

	instance uuid.UUID

	place access.Place

	agent uuid.UUID

	placement int64

	permissions []access.Permission

	// reveal allows access to files that may hold secrets.
	reveal bool

	// guard holds the rules that bind the caller, and lifted those that bind other people only.
	guard *protection.Set

	lifted *protection.Set
}

// files reports whether the visit is for files. A console reaches no path.
func (admitted visit) files() bool {
	return slices.Contains(admitted.permissions, access.FileRead) ||
		slices.Contains(admitted.permissions, access.FileWrite)
}

// visible reports whether a listing or search may show a path, and whether it is protected from other people.
func (admitted visit) visible(volume string, name string) (bool, bool) {
	if _, covered := admitted.guard.Match(volume, name); covered {
		return false, true
	}

	_, covered := admitted.lifted.Match(volume, name)

	return true, covered
}

// admit authorises the caller for every permission at the instance's application and environment.
func (handler *Handler) admit(
	ctx context.Context,
	workspace uuid.UUID,
	instance uuid.UUID,
	permissions ...access.Permission,
) (visit, error) {
	const find = `
		SELECT application_id, environment_id, coalesce(agent_id, '00000000-0000-0000-0000-000000000000'), placement
		FROM instances WHERE workspace_id = $1 AND id = $2 AND removed_at IS NULL`

	admitted := visit{id: uuid.New(), workspace: workspace, instance: instance, permissions: permissions}
	place := &admitted.place

	place.Environment = &uuid.UUID{}

	err := handler.pool.QueryRow(ctx, find, workspace, instance).
		Scan(&place.Scope, place.Environment, &admitted.agent, &admitted.placement)

	if errors.Is(err, pgx.ErrNoRows) {
		return visit{}, fault.Missing("instance")
	}

	if err != nil {
		return visit{}, fmt.Errorf("read instance: %w", err)
	}

	if err := handler.authorise(ctx, admitted); err != nil {
		return visit{}, err
	}

	if err := fleet.CheckHeld(ctx, handler.pool, workspace, instance, time.Now().UTC()); err != nil {
		return visit{}, err
	}

	if admitted.agent == uuid.Nil {
		return visit{}, fault.Conflict("instance_unplaced", "The instance has not been placed on a machine yet.")
	}

	if admitted.files() {
		permitted, err := protections.Permit(ctx, handler.pool, workspace, instance)

		if err != nil {
			return visit{}, err
		}

		admitted.reveal = permitted.Reveal
		admitted.guard, err = protection.New(permitted.Rules)

		if err == nil {
			admitted.lifted, err = protection.New(permitted.Lifted)
		}

		if err != nil {
			return visit{}, fmt.Errorf("compile protected paths: %w", err)
		}
	}

	return admitted, nil
}

// CheckVolume refuses a volume that the agent of an instance would not recognise. It would use the live directory
// instead.
func CheckVolume(
	ctx context.Context,
	source database.Source,
	instance uuid.UUID,
	agent uuid.UUID,
	volume string,
) error {
	const find = `
		SELECT EXISTS (SELECT 1 FROM instances i
			JOIN agent_providers p ON p.agent_id = i.agent_id AND p.name = i.provider
			WHERE i.id = $1 AND i.agent_id = $2 AND $3 = ANY (p.capabilities))`

	if volume == "" {
		return nil
	}

	if !release.ValidVolume(volume) {
		return fault.Invalid("The volume's name is invalid.")
	}

	var able bool

	capability := string(protocol.CapabilityBrowsing)

	if err := source.QueryRow(ctx, find, instance, agent, capability).Scan(&able); err != nil {
		return fmt.Errorf("read capabilities: %w", err)
	}

	if !able {
		return fault.Unprocessable("provider_unsupported", "The instance's agent cannot open volumes. Update it first.")
	}

	return nil
}

func (handler *Handler) authorise(ctx context.Context, admitted visit) error {
	for _, permission := range admitted.permissions {
		err := access.Require(ctx, handler.pool, access.Request{
			Workspace: admitted.workspace, Permission: permission, Scope: admitted.place.Scope,
			Environment: admitted.place.Environment, Instance: admitted.instance,
		})

		var failure *fault.Error

		if errors.As(err, &failure) && failure.Status == http.StatusNotFound {
			return fault.Missing("instance")
		}

		if err != nil {
			return err
		}
	}

	return nil
}

// record writes what happened to the audit log. Never pass output, commands, or file content.
func (handler *Handler) record(ctx context.Context, admitted visit, entry audit.Record) error {
	if entry.Details == nil {
		entry.Details = map[string]any{}
	}

	entry.Workspace = admitted.workspace
	entry.Resource = admitted.instance
	entry.Scope = admitted.place.Scope
	entry.Environment = admitted.place.Environment
	entry.Details["sessionId"] = admitted.id

	if transport := transportOf(ctx); transport != "" {
		entry.Details["transport"] = transport
	}

	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		return audit.Write(ctx, tx, entry)
	})
}

// passage is an open session. It ends when the caller loses what admitted them.
type passage struct {
	*channel.Stream

	ctx context.Context

	cancel context.CancelCauseFunc

	watching sync.WaitGroup

	release func()
}

// open starts a session with the instance's agent. The caller must close it.
func (handler *Handler) open(
	r *http.Request,
	admitted visit,
	lifetime time.Duration,
	session protocol.Session,
) (*passage, error) {
	if session.File != nil {
		if name, rule, covered := session.File.Protects(admitted.guard); covered {
			return nil, protections.Refuse(session.File.Volume, name, rule)
		}
	}

	person := access.Current(r.Context()).Person()

	if !handler.enter(person) {
		return nil, fault.New(
			http.StatusTooManyRequests, channel.CodeLimit, "You have too many open sessions. Close one first.",
		)
	}

	session.ID = admitted.id.String()
	session.AgentID = admitted.agent.String()
	session.InstanceID = admitted.instance.String()
	session.Placement = admitted.placement
	session.ExpiresAt = time.Now().Add(lifetime)
	session.Reveal = admitted.reveal
	session.Protected = admitted.guard.Rules()

	limited, stop := context.WithDeadlineCause(r.Context(), session.ExpiresAt, expired())
	ctx, cancel := context.WithCancelCause(limited)
	opened := &passage{ctx: ctx, cancel: cancel, release: func() {
		stop()
		handler.leave(person)
	}}

	stream, err := handler.exchange.open(ctx, admitted.agent, session)

	if err != nil {
		cancel(nil)
		opened.release()

		return nil, translate(err)
	}

	opened.Stream = stream

	opened.watching.Go(func() { handler.watch(r, admitted, opened) })

	return opened, nil
}

// Close ends the session and waits for its checks.
func (passage *passage) Close() {
	passage.cancel(nil)
	passage.Stream.Close()
	passage.watching.Wait()
	passage.release()
}

// explain prefers the reason for which this server ended the session.
func (passage *passage) explain(err error) error {
	var reason *fault.Error

	if errors.As(context.Cause(passage.ctx), &reason) {
		return reason
	}

	return translate(err)
}

func (handler *Handler) watch(r *http.Request, admitted visit, opened *passage) {
	signal, leave := handler.Hub.Watch(admitted.workspace)

	defer leave()

	checked := time.Now()
	timer := time.NewTimer(checkInterval)

	defer timer.Stop()

	for {
		select {
		case <-opened.ctx.Done():
			return
		case <-opened.Context().Done():
			return
		case <-handler.Closing:
			opened.cancel(stopping())

			return
		case <-signal:
			timer.Reset(max(0, checkSpacing-time.Since(checked)))

			continue
		case <-timer.C:
		}

		if err := handler.recheck(r, admitted); err != nil {
			opened.cancel(err)

			return
		}

		checked = time.Now()

		timer.Reset(checkInterval)
	}
}

// recheck repeats every check that admitted the session. One that cannot be made counts as failed.
func (handler *Handler) recheck(r *http.Request, admitted visit) error {
	ctx, cancel := context.WithTimeout(r.Context(), checkTimeout)

	defer cancel()

	var err error

	if verify, _ := ctx.Value(verifierKey{}).(Verifier); verify != nil {
		err = verify(ctx)
	} else if internal, _ := r.Context().Value(internalSessionKey{}).(bool); !internal && handler.Verify != nil {
		err = handler.Verify(r.WithContext(ctx))
	}

	if err == nil {
		err = handler.confirm(ctx, admitted)
	}

	var failure *fault.Error

	if err != nil && !errors.As(err, &failure) {
		return fault.Unavailable("session_unverified", "Your access could not be confirmed. Try again.", err)
	}

	return err
}

// confirm repeats the checks of admit for the principal of the context. An error that is no fault only means that a check
// could not be made.
func (handler *Handler) confirm(ctx context.Context, admitted visit) error {
	const current = `
		SELECT EXISTS (SELECT 1 FROM instances
			WHERE id = $1 AND agent_id = $2 AND placement = $3 AND removed_at IS NULL)`

	var placed bool

	err := handler.authorise(ctx, admitted)

	if err == nil && admitted.files() {
		var permitted protections.Access

		permitted, err = protections.Permit(ctx, handler.pool, admitted.workspace, admitted.instance)

		if err == nil &&
			(!protection.Same(permitted.Rules, admitted.guard.Rules()) || (admitted.reveal && !permitted.Reveal)) {
			return protections.Changed()
		}
	}

	if err == nil {
		err = fleet.CheckHeld(ctx, handler.pool, admitted.workspace, admitted.instance, time.Now().UTC())
	}

	if err == nil {
		err = handler.pool.QueryRow(ctx, current, admitted.instance, admitted.agent, admitted.placement).Scan(&placed)
	}

	if err == nil && !placed {
		return fault.Conflict(codeEnded, "The instance was removed or placed on another agent.")
	}

	return err
}

func (handler *Handler) enter(person uuid.UUID) bool {
	handler.mutex.Lock()

	defer handler.mutex.Unlock()

	if handler.people[person] >= personLimit {
		return false
	}

	handler.people[person]++

	return true
}

func (handler *Handler) leave(person uuid.UUID) {
	handler.mutex.Lock()

	defer handler.mutex.Unlock()

	handler.people[person]--

	if handler.people[person] <= 0 {
		delete(handler.people, person)
	}
}
