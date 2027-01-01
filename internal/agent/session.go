package agent

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/vontask/runtime/internal/agent/files"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/protocol/channel"
)

const (
	// sessions limits how many sessions this machine serves at once, and crowd how many one instance does.
	sessions = 64

	crowd = 16

	// vigilance separates checks that a session may still go on.
	vigilance = time.Second

	// lenience is how long a change waits for an instance that something else is using.
	lenience = 5 * time.Second
)

const (
	codeEnded = "session_ended"

	codeBusy = "instance_busy"

	codeMoving = "instance_moving"

	codeStopped = "instance_stopped"
)

// attune keeps the session channel open. Nothing else depends on it, so losing it is neither lost contact nor a reason
// to repeat the reconnection order.
func (agent *Agent) attune(ctx context.Context) {
	agent.tidy()

	delay := newBackoff()

	for {
		began := agent.clock.Elapsed()
		err := agent.converse(ctx)

		if ctx.Err() != nil {
			return
		}

		agent.logger.Debug("The session channel closed and will be opened again.", "error", err)

		if agent.clock.Elapsed()-began > time.Minute {
			delay.reset()
		}

		if !pause(ctx, agent.clock, delay.next()) {
			return
		}
	}
}

// converse opens the channel once and serves it until it closes.
func (agent *Agent) converse(ctx context.Context) error {
	header := http.Header{}

	header.Set(protocol.HeaderVersion, strconv.Itoa(protocol.Version))
	header.Set("Authorization", "Bearer "+agent.client.credential)

	limited, cancel := context.WithTimeout(ctx, patience)

	defer cancel()

	socket, err := channel.Dial(limited, agent.client.address+protocol.PathSessions, agent.client.http, header)

	if err != nil {
		return err
	}

	budget := channel.NewBudget(channel.LinkLimit)
	link := channel.New(socket, sessions, budget, func(stream *channel.Stream) { agent.serve(ctx, stream) })

	return link.Run(ctx)
}

// serve handles one session. Everything is checked here again, whatever the control plane has checked.
func (agent *Agent) serve(ctx context.Context, stream *channel.Stream) {
	var session protocol.Session

	if err := stream.Opening(&session); err != nil {
		stream.End(codeInvalid, "The session is not valid.")

		return
	}

	if session.Access == protocol.AccessFileJobs {
		if err := agent.account(stream, session); err != nil {
			agent.dismiss(stream, session, err)
		}

		return
	}

	item, err := agent.recognise(session)

	if err == nil && !agent.admission.enter(session.InstanceID) {
		err = &files.Refusal{Code: channel.CodeLimit, Message: "The instance has too many open sessions."}
	}

	if err != nil {
		agent.dismiss(stream, session, err)

		return
	}

	defer agent.admission.leave(session.InstanceID)

	scope, cancel := context.WithDeadline(stream.Context(), session.ExpiresAt)

	var watching sync.WaitGroup

	watching.Go(func() { agent.watch(scope, stream, session) })

	defer watching.Wait()

	defer cancel()

	switch {
	case session.Access == protocol.AccessConsoleRead && session.Console != nil:
		err = agent.recite(scope, stream, item, *session.Console)
	case session.Access == protocol.AccessConsoleWrite && session.Console != nil:
		err = agent.command(scope, stream, item, session.Console.Command)
	case session.Access == protocol.AccessFileRead && session.File != nil:
		err = agent.browse(scope, stream, item, session)
	case session.Access == protocol.AccessFileWrite && session.File != nil:
		err = agent.alter(scope, stream, item, session)
	case session.Access == protocol.AccessFileJob:
		err = agent.engage(scope, stream, session)
	default:
		err = &files.Refusal{Code: codeInvalid, Message: "The session has no such access."}
	}

	if err != nil {
		agent.dismiss(stream, session, err)
	}
}

// dismiss ends a session with a reason. Only refusals may be repeated to a person, because another error can name
// anything on this machine.
func (agent *Agent) dismiss(stream *channel.Stream, session protocol.Session, err error) {
	var refusal *files.Refusal

	if errors.As(err, &refusal) {
		stream.EndDetailed(refusal.Code, refusal.Message, refusal.Details)

		return
	}

	if stream.Context().Err() == nil {
		agent.logger.Warn("A session failed.", "session", session.ID, "instance", session.InstanceID, "error", err)
	}

	stream.End("session_failed", "The agent could not do this. Its log has the reason.")
}

// recognise returns the instance only while this agent holds the placement that the session was opened for. It never
// adds one.
func (agent *Agent) recognise(session protocol.Session) (*instance, error) {
	item, err := agent.placed(session)

	if err == nil && !agent.clock.Now().Before(session.ExpiresAt) {
		return nil, &files.Refusal{Code: codeEnded, Message: "The session has expired."}
	}

	return item, err
}

// placed is recognise for work that continues without contact, whose session may have expired.
func (agent *Agent) placed(session protocol.Session) (*instance, error) {
	agent.mutex.Lock()

	item := agent.instances[session.InstanceID]

	agent.mutex.Unlock()

	ended := &files.Refusal{Code: codeEnded, Message: "The instance is not placed on this agent any more."}

	if session.AgentID != agent.id || item == nil || item.vacant {
		return nil, ended
	}

	item.mutex.Lock()

	defer item.mutex.Unlock()

	if item.vacated || item.settled.Fenced > 0 || item.fence > item.settled.Placement ||
		item.settled.Placement != session.Placement {
		return nil, ended
	}

	return item, nil
}

func (agent *Agent) watch(ctx context.Context, stream *channel.Stream, session protocol.Session) {
	for pause(ctx, agent.clock, vigilance) {
		if _, err := agent.recognise(session); err != nil {
			agent.dismiss(stream, session, err)

			return
		}
	}

	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		stream.End(codeEnded, "The session has expired.")
	}
}

// admission counts the sessions of each instance.
type admission struct {
	mutex sync.Mutex
	open  map[string]int
}

func (admission *admission) enter(instance string) bool {
	admission.mutex.Lock()

	defer admission.mutex.Unlock()

	if admission.open[instance] >= crowd {
		return false
	}

	if admission.open == nil {
		admission.open = make(map[string]int)
	}

	admission.open[instance]++

	return true
}

func (admission *admission) leave(instance string) {
	admission.mutex.Lock()

	defer admission.mutex.Unlock()

	admission.open[instance]--

	if admission.open[instance] <= 0 {
		delete(admission.open, instance)
	}
}
