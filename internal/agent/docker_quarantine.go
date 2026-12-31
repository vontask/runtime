package agent

import (
	"context"
	"fmt"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

// Quarantine takes the running container off the instance's network, because the engine cannot withdraw a published port
// in any other way. The application also loses its own connections.
func (docker *Docker) Quarantine(ctx context.Context, instance string) error {
	return docker.rewire(ctx, instance, func(item container.Summary, name string, joined bool) error {
		if !joined || item.State != container.StateRunning {
			return nil
		}

		_, err := docker.engine.NetworkDisconnect(ctx, name, client.NetworkDisconnectOptions{Container: item.ID})

		if err != nil && !errdefs.IsNotFound(err) {
			return fmt.Errorf("withdraw ports: %w", err)
		}

		return nil
	})
}

// Readmit puts the container back on the instance's network, where the engine publishes its ports again.
func (docker *Docker) Readmit(ctx context.Context, instance string) error {
	return docker.rewire(ctx, instance, func(item container.Summary, name string, joined bool) error {
		if joined {
			return nil
		}

		_, err := docker.engine.NetworkConnect(ctx, name, client.NetworkConnectOptions{Container: item.ID})

		if err != nil && !errdefs.IsNotFound(err) {
			return fmt.Errorf("publish ports: %w", err)
		}

		return nil
	})
}

func (docker *Docker) rewire(
	ctx context.Context,
	instance string,
	change func(item container.Summary, name string, joined bool) error,
) error {
	items, err := docker.mine(ctx, instance)

	if err != nil || len(items) == 0 {
		return err
	}

	networks, err := docker.networks(ctx, labelInstance+"="+instance)

	if err != nil || len(networks) == 0 {
		return err
	}

	name := networks[0].ID

	for _, item := range items {
		joined := false

		if item.NetworkSettings != nil {
			for _, endpoint := range item.NetworkSettings.Networks {
				joined = joined || (endpoint != nil && endpoint.NetworkID == name)
			}
		}

		if err := change(item, name, joined); err != nil {
			return err
		}
	}

	return nil
}
