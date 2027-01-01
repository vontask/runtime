package dispatch

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/sdk/plugin/abi"
)

const lifecycleTimeout = 10 * time.Second

// Lifecycle invokes a bounded lifecycle handler of an activation's running backend. Activation and update callers
// ignore the error after recording it, and a person removing or deactivating the plugin is never blocked by it.
func (service *Service) Lifecycle(ctx context.Context, workspace uuid.UUID, id uuid.UUID, event string) error {
	if event != abi.LifecycleActivate && event != abi.LifecycleDeactivate {
		return nil
	}

	enabled, err := service.effectiveEnabled(ctx, service.pool)
	if err != nil || !enabled {
		return err
	}

	act, err := loadActivation(ctx, service.pool, workspace, id)
	if err != nil {
		return nil
	}

	if act.Manifest.Backend == "" {
		return nil
	}

	limited, cancel := context.WithTimeout(ctx, lifecycleTimeout)
	defer cancel()

	_, err = service.invoke(limited, act, invokeRequest{
		kind: abi.TypeLifecycle, invocationID: uuid.New(), payload: abi.Lifecycle{Event: event},
	})

	if err == nil {
		service.recordSuccess(ctx, act)

		return nil
	}

	service.logger.WarnContext(
		ctx, "Extension lifecycle call failed.", "activation", act.ID, "event", event, "error", err,
	)

	return err
}
