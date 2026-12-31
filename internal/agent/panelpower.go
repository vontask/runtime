package agent

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
)

const (
	signalStart = "start"

	signalStop = "stop"

	signalKill = "kill"
)

// courtesy is the time a stop may take when the workload sets none.
const courtesy = 30 * time.Second

// look returns the state of the server's container, which is nil before its first start.
func (panel *Panel) look(ctx context.Context, server panelServer) (*container.State, string, error) {
	item, err := panel.inspect(ctx, server.UUID)

	if errdefs.IsNotFound(err) {
		return nil, "", nil
	}

	if err != nil {
		return nil, "", fmt.Errorf("inspect container: %w", err)
	}

	if item.Config != nil && item.Config.Labels["Service"] != panel.product.service {
		return nil, "", fmt.Errorf("container %s was not made by %s", server.UUID, panel.product.title)
	}

	if item.State == nil {
		return nil, "", nil
	}

	return item.State, item.ID + "@" + item.State.StartedAt, nil
}

func (panel *Panel) signal(ctx context.Context, server panelServer, name string) error {
	path := "/servers/" + server.UUID + "/power"
	err := panel.client.call(ctx, clientSide, http.MethodPost, path, map[string]string{"signal": name}, nil)

	if hasStatus(err, http.StatusNotFound) || hasStatus(err, http.StatusForbidden) {
		return fmt.Errorf("the client key may not control the server: %w", err)
	}

	return err
}

// Start releases the agent's own hold and returns once Wings has started a container. Wings drops an action without a
// word when it is busy with another one, so the request is repeated until its effect shows.
func (panel *Panel) Start(ctx context.Context, instance string) error {
	server, err := panel.find(ctx, instance)

	if err != nil {
		return err
	}

	if err := panel.Release(ctx, instance); err != nil {
		return err
	}

	state, before, err := panel.look(ctx, server)

	if err != nil || (state != nil && state.Running) {
		return err
	}

	deadline := time.Now().Add(panel.tempo.launch)

	var asked time.Time

	for {
		if time.Since(asked) >= panel.tempo.repeat {
			// A node that is briefly busy or unreachable answers with a server error.
			if err := panel.signal(ctx, server, signalStart); err != nil && !isPassing(err) {
				return fmt.Errorf("start the server: %w", err)
			}

			asked = time.Now()
		}

		if err := sleep(ctx, panel.tempo.poll); err != nil {
			return err
		}

		_, process, err := panel.look(ctx, server)

		if err != nil {
			return err
		}

		// A container that has already ended again was started too, and the caller judges it.
		if process != "" && process != before && !strings.HasSuffix(process, "@0001-01-01T00:00:00Z") {
			return nil
		}

		if time.Now().After(deadline) {
			return fmt.Errorf("the server did not start within %s, so check the log of Wings", panel.tempo.launch)
		}
	}
}

// isPassing reports a failure that may end without anybody's help.
func isPassing(err error) bool {
	var failure *panelFailure

	return errors.As(err, &failure) && failure.status >= http.StatusInternalServerError
}

// Stop asks Wings to stop the server, so that it does not count the exit as a crash, and waits for the container.
func (panel *Panel) Stop(ctx context.Context, instance string) error {
	server, err := panel.find(ctx, instance)

	if errors.Is(err, ErrAbsent) {
		return nil
	}

	if err != nil {
		return err
	}

	known, err := panel.recall(instance)

	if err != nil {
		return err
	}

	allowed := courtesy

	if known.Patience > 0 {
		allowed = time.Duration(known.Patience) * time.Second
	}

	began := time.Now()
	wanted := signalStop

	var asked time.Time

	for {
		state, _, err := panel.look(ctx, server)

		if err != nil {
			return err
		}

		if state == nil || !state.Running {
			return nil
		}

		spent := time.Since(began)

		if spent >= allowed+panel.tempo.leave {
			return fmt.Errorf("the server was still running %s after it was asked to stop", spent.Round(time.Second))
		}

		if spent >= allowed && wanted != signalKill {
			wanted = signalKill
			asked = time.Time{}
		}

		if time.Since(asked) >= panel.tempo.repeat {
			if err := panel.signal(ctx, server, wanted); err != nil && !isPassing(err) {
				return fmt.Errorf("stop the server: %w", err)
			}

			asked = time.Now()
		}

		if err := sleep(ctx, panel.tempo.poll); err != nil {
			return err
		}
	}
}

// Hold suspends the server, which refuses starts, file changes, and logins of everybody else. The panel does not say
// who suspended a server, so the agent's record decides whose hold it is.
func (panel *Panel) Hold(ctx context.Context, instance string) error {
	server, err := panel.find(ctx, instance)

	if err != nil {
		return err
	}

	known, err := panel.recall(instance)

	if err != nil {
		return err
	}

	if err := server.usable(known.Held); err != nil {
		return err
	}

	if server.Status == "" {
		known.Server = server.ID
		known.UUID = server.UUID
		known.Held = true

		if err := panel.retain(instance, known); err != nil {
			return err
		}

		path := "/servers/" + strconv.Itoa(server.ID) + "/suspend"

		if err := panel.client.call(ctx, applicationSide, http.MethodPost, path, nil, nil); err != nil {
			return fmt.Errorf("hold the server: %w", err)
		}
	}

	// Somebody may have started the server just before. Wings then ends it because of the suspension.
	deadline := time.Now().Add(panel.tempo.leave)

	for {
		state, _, err := panel.look(ctx, server)

		if err != nil || state == nil || !state.Running {
			return err
		}

		if time.Now().After(deadline) {
			return errors.New("the server is still running although it is suspended")
		}

		if err := sleep(ctx, panel.tempo.poll); err != nil {
			return err
		}
	}
}

// Release ends the suspension that Hold recorded, and never one that an administrator placed.
func (panel *Panel) Release(ctx context.Context, instance string) error {
	known, err := panel.recall(instance)

	if err != nil || !known.Held {
		return err
	}

	server, err := panel.find(ctx, instance)

	if errors.Is(err, ErrAbsent) {
		return nil
	}

	if err != nil {
		return err
	}

	if server.Status == statusSuspended {
		path := "/servers/" + strconv.Itoa(server.ID) + "/unsuspend"

		if err := panel.client.call(ctx, applicationSide, http.MethodPost, path, nil, nil); err != nil {
			return fmt.Errorf("release the server: %w", err)
		}
	}

	known.Held = false

	return panel.retain(instance, known)
}
