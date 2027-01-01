package sessions

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/protection"
	"github.com/vontask/runtime/internal/protocol"
)

const (
	// followInterval separates questions to an agent about its jobs.
	followInterval = time.Second

	followTimeout = 10 * time.Second

	// followLimit bounds the agents that one server asks at once, and followBatch the jobs in one question.
	followLimit = 16

	followBatch = 200

	// tidyInterval separates searches for jobs that no agent will end, and for old records.
	tidyInterval = time.Minute

	// jobSilence is how long a job may be unknown to its agent after it was created. No agent accepts it later.
	jobSilence = time.Minute

	// jobMargin is how long after the latest end an agent may still report on a job. It exceeds the time that the agent
	// takes to put items back.
	jobMargin = 90 * time.Minute

	jobRetention = 30 * 24 * time.Hour
)

// follower is what one server remembers between two questions to an agent. Losing it costs only a repetition.
type follower struct {
	// place limits the agents that are asked at once.
	place chan struct{}

	mutex sync.Mutex

	// asking holds the agents with a question on its way, and checked when the access of each job's author was last
	// confirmed.
	asking  map[uuid.UUID]bool
	checked map[uuid.UUID]time.Time
}

func newFollower() *follower {
	return &follower{
		place: make(chan struct{}, followLimit), asking: map[uuid.UUID]bool{}, checked: map[uuid.UUID]time.Time{},
	}
}

// RunJobs follows the jobs of the agents that are connected to this server until the context ends.
func (handler *Handler) RunJobs(ctx context.Context) {
	var asking sync.WaitGroup

	defer asking.Wait()

	ticker := time.NewTicker(followInterval)

	defer ticker.Stop()

	var tidied time.Time

	for {
		if time.Since(tidied) >= tidyInterval {
			if err := handler.tidyJobs(ctx); err != nil && ctx.Err() == nil {
				handler.Logger.WarnContext(ctx, "Forgotten file jobs could not be ended.", "error", err)
			}

			tidied = time.Now()
		}

		if err := handler.followAll(ctx, &asking); err != nil && ctx.Err() == nil {
			handler.Logger.WarnContext(ctx, "File jobs could not be read.", "error", err)
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// connected returns the agents whose channels this server holds.
func (exchange *Exchange) connected() []uuid.UUID {
	exchange.mutex.Lock()

	defer exchange.mutex.Unlock()

	agents := make([]uuid.UUID, 0, len(exchange.lines))

	for agent := range exchange.lines {
		agents = append(agents, agent)
	}

	return agents
}

// followAll asks every connected agent about its unfinished jobs, and lets it forget the finished ones. An agent that has
// not answered yet is left alone.
func (handler *Handler) followAll(ctx context.Context, asking *sync.WaitGroup) error {
	const statement = "SELECT " + jobColumns + ` FROM file_jobs j
		WHERE NOT j.released AND j.agent_id = ANY ($1) ORDER BY j.agent_id, j.id`

	agents := handler.exchange.connected()

	handler.jobs.expire()

	if len(agents) == 0 {
		return nil
	}

	rows, err := handler.pool.Query(ctx, statement, agents)

	if err != nil {
		return fmt.Errorf("read held file jobs: %w", err)
	}

	found, err := pgx.CollectRows(rows, scanJob)

	if err != nil {
		return fmt.Errorf("read held file jobs: %w", err)
	}

	held := map[uuid.UUID][]*fileJob{}

	for _, job := range found {
		if len(held[job.Agent]) < followBatch {
			held[job.Agent] = append(held[job.Agent], job)
		}
	}

	for agent, jobs := range held {
		if !handler.jobs.begin(agent) {
			continue
		}

		select {
		case handler.jobs.place <- struct{}{}:
		case <-ctx.Done():
			handler.jobs.end(agent)

			return nil
		}

		asking.Go(func() {
			defer func() {
				handler.jobs.end(agent)

				<-handler.jobs.place
			}()

			limited, cancel := context.WithTimeout(ctx, followTimeout)

			defer cancel()

			// The agent may have gone, in which case its jobs wait for its return.
			if err := handler.pursue(limited, agent, jobs); err != nil && ctx.Err() == nil {
				handler.Logger.DebugContext(ctx, "An agent's file jobs could not be followed.", "agent", agent, "error", err)
			}
		})
	}

	return nil
}

// expire forgets confirmations that are no longer recent.
func (follower *follower) expire() {
	follower.mutex.Lock()

	defer follower.mutex.Unlock()

	maps.DeleteFunc(follower.checked, func(_ uuid.UUID, at time.Time) bool { return time.Since(at) > checkInterval })
}

// begin reserves an agent for one question. It returns false when one is on its way already.
func (follower *follower) begin(agent uuid.UUID) bool {
	follower.mutex.Lock()

	defer follower.mutex.Unlock()

	if follower.asking[agent] {
		return false
	}

	follower.asking[agent] = true

	return true
}

func (follower *follower) end(agent uuid.UUID) {
	follower.mutex.Lock()

	defer follower.mutex.Unlock()

	delete(follower.asking, agent)
}

// fresh reports whether the access of a job's author was confirmed a moment ago.
func (follower *follower) fresh(job uuid.UUID) bool {
	follower.mutex.Lock()

	defer follower.mutex.Unlock()

	return time.Since(follower.checked[job]) < checkInterval
}

func (follower *follower) confirm(job uuid.UUID) {
	follower.mutex.Lock()

	defer follower.mutex.Unlock()

	follower.checked[job] = time.Now()
}

// pursue passes orders on to one agent and stores what it reports.
func (handler *Handler) pursue(ctx context.Context, agent uuid.UUID, held []*fileJob) error {
	const release = "UPDATE file_jobs SET released = true WHERE id = ANY ($1)"

	orders := make([]protocol.JobOrder, 0, len(held))
	known := make(map[string]*fileJob, len(held))

	var farewells []uuid.UUID

	for _, job := range held {
		if job.Finished != nil {
			farewells = append(farewells, job.ID)
			orders = append(orders, protocol.JobOrder{ID: job.ID.String(), Forget: true})

			continue
		}

		known[job.ID.String()] = job

		orders = append(orders, handler.instruct(ctx, job))
	}

	var reply protocol.JobsReply

	err := handler.exchange.ask(ctx, agent, protocol.Session{
		ID: uuid.NewString(), AgentID: agent.String(), Access: protocol.AccessFileJobs,
		ExpiresAt: time.Now().Add(followTimeout), Jobs: orders,
	}, &reply)

	if err != nil {
		return err
	}

	var advanced []protocol.JobReport
	var failures []error

	if len(farewells) > 0 {
		if _, err := handler.pool.Exec(ctx, release, farewells); err != nil {
			failures = append(failures, fmt.Errorf("release file jobs: %w", err))
		}
	}

	for _, report := range reply.Jobs {
		job := known[report.ID]

		if job == nil {
			continue
		}

		if report.State == protocol.JobUnknown {
			if time.Since(job.Created) < jobSilence {
				continue
			}

			report = job.forgotten()
		}

		if !report.State.Ended() {
			if report.State == protocol.JobQueued || report.State == protocol.JobRunning {
				advanced = append(advanced, report)
			}

			continue
		}

		if err := handler.finish(ctx, job, report); err != nil {
			failures = append(failures, err)
		}
	}

	return errors.Join(append(failures, handler.advance(ctx, advanced))...)
}

// forgotten says how a job ended that its agent does not know. One that the agent once had may have changed anything.
func (job *fileJob) forgotten() protocol.JobReport {
	report := protocol.JobReport{
		ID: job.ID.String(), State: protocol.JobFailed, Code: "not_started",
		Message: "The job never reached the agent, so nothing was changed.",
	}

	if job.Accepted != nil {
		report.Code = protocol.JobUncertain
		report.Message = "The agent has lost its record of the job. Check the files before you repeat it."
		report.Partial = true
		report.Items = job.Items
		report.Bytes = job.Bytes
	}

	return report
}

// instruct confirms the author's access and returns what the agent should do. Access that cannot be confirmed now only
// keeps the job from being extended.
func (handler *Handler) instruct(ctx context.Context, job *fileJob) protocol.JobOrder {
	const stop = `
		UPDATE file_jobs SET cancel_code = $2 WHERE id = $1 AND finished_at IS NULL AND cancel_code IS NULL`

	order := protocol.JobOrder{ID: job.ID.String()}

	// A stopped job still needs the instance to put back what it has not deleted.
	if job.Stop != nil {
		order.Stop = *job.Stop
		order.ExpiresAt = time.Now().Add(jobLease)

		return order
	}

	if !handler.jobs.fresh(job.ID) {
		err := handler.reconfirm(ctx, job)

		var failure *fault.Error

		if err != nil && (!errors.As(err, &failure) || failure.Status >= http.StatusInternalServerError) {
			handler.Logger.WarnContext(ctx, "The access of a file job could not be confirmed.", "job", job.ID, "error", err)

			return order
		}

		if err != nil {
			order.Stop = failure.Code

			// Somebody without any access is told that the instance does not exist, which is not why the job ends.
			if failure.Status == http.StatusNotFound {
				order.Stop = "forbidden"
			}

			if _, err := handler.pool.Exec(ctx, stop, job.ID, order.Stop); err != nil {
				handler.Logger.WarnContext(ctx, "A file job could not be stopped.", "job", job.ID, "error", err)
			}
		} else {
			handler.jobs.confirm(job.ID)
		}
	}

	order.ExpiresAt = time.Now().Add(jobLease)

	return order
}

// reconfirm repeats, in the name of the author, the checks that admitted a job.
func (handler *Handler) reconfirm(ctx context.Context, job *fileJob) error {
	ctx = access.Attach(ctx, job.Author)

	if err := access.Usable(ctx, handler.pool, job.Author); err != nil {
		return err
	}

	guard, err := protection.New(job.Protected)

	if err != nil {
		return fmt.Errorf("compile protected paths: %w", err)
	}

	admitted := visit{
		id: job.ID, workspace: job.Workspace, instance: job.Instance, agent: job.Agent, placement: job.Placement,
		place:       access.Place{Scope: job.Application, Environment: &job.Environment},
		permissions: []access.Permission{access.FileWrite}, reveal: job.Reveal, guard: guard,
	}

	if job.Managed {
		admitted.permissions = append(admitted.permissions, access.ConfigWrite)
	}

	if err := handler.confirm(ctx, admitted); err != nil {
		return err
	}

	_, err = handler.judge(ctx, admitted, change{managed: job.Managed, whole: true})

	return err
}

// tidyJobs ends the jobs that no agent can report on any more, and deletes old records.
func (handler *Handler) tidyJobs(ctx context.Context) error {
	const lost = "SELECT " + jobColumns + ` FROM file_jobs j JOIN agents a ON a.id = j.agent_id
		WHERE j.finished_at IS NULL AND (
			a.revoked_at IS NOT NULL OR (j.expires_at < now() - $1::interval AND j.contact_at < now() - $2::interval))
		LIMIT $3`

	const remove = "DELETE FROM file_jobs WHERE finished_at < now() - $1::interval"

	rows, err := handler.pool.Query(ctx, lost, jobMargin, jobSilence, followBatch)

	if err != nil {
		return fmt.Errorf("read lost file jobs: %w", err)
	}

	found, err := pgx.CollectRows(rows, scanJob)

	if err != nil {
		return fmt.Errorf("read lost file jobs: %w", err)
	}

	var failures []error

	for _, job := range found {
		failures = append(failures, handler.finish(ctx, job, protocol.JobReport{
			ID: job.ID.String(), State: protocol.JobFailed, Code: protocol.JobUncertain, Partial: true, Items: job.Items,
			Bytes: job.Bytes, Message: "The agent never reported how the job ended. Check the files before you repeat it.",
		}))
	}

	if _, err := handler.pool.Exec(ctx, remove, jobRetention); err != nil {
		failures = append(failures, fmt.Errorf("delete old file jobs: %w", err))
	}

	return errors.Join(failures...)
}
