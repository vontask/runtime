package dispatch

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/extension/host"
	"github.com/vontask/runtime/sdk/plugin/abi"
)

type invokeRequest struct {
	kind         abi.RequestType
	invocationID uuid.UUID
	trigger      *access.Principal
	payload      any
}

func (service *Service) invoke(
	ctx context.Context,
	act activation,
	request invokeRequest,
) (json.RawMessage, error) {
	started := time.Now()
	kindLabel := string(request.kind)
	outcome := "ok"

	defer func() {
		service.metrics.observe(kindLabel, outcome, time.Since(started))
	}()

	var caller access.Principal
	if request.trigger != nil {
		caller = *request.trigger
	}

	plugin := access.NewPluginPrincipal(act.ID, act.PackageID, act.Version, act.Workspace, caller)
	pluginCtx := access.Attach(ctx, plugin)

	callCtx, cancel := context.WithCancel(pluginCtx)
	unregister := service.registerCall(act.ID, cancel)
	defer unregister()

	defer cancel()

	settings := service.nonSecretSettings(callCtx, act)
	state := &callState{
		service: service, act: act, invocationID: request.invocationID, trigger: request.trigger,
		settings: settings, depth: apiDepth(ctx),
	}

	module, release, err := service.modules.Acquire(callCtx, act, service.loadWasm)
	if err != nil {
		outcome = "error"
		if isRuntimeFailure(err) {
			kind := string(host.KindOf(err))
			service.recordFailure(ctx, act, kind, failureDetail(err, kind))
		}

		return nil, err
	}

	defer release()

	var payload []byte
	if raw, ok := request.payload.(json.RawMessage); ok {
		payload = raw
	} else if request.payload == nil {
		payload = []byte("null")
	} else {
		payload, err = json.Marshal(request.payload)
		if err != nil {
			outcome = "error"

			return nil, errors.New("encode plugin payload")
		}
	}

	contextPayload := abi.Context{
		PluginID: act.PackageID, PluginVersion: act.Version, ActivationID: act.ID.String(),
		WorkspaceID: act.Workspace.String(), InvocationID: request.invocationID.String(), Settings: settings,
	}

	if request.kind == abi.TypeHTTP && request.trigger != nil {
		contextPayload.Principal = &abi.Principal{ID: request.trigger.ID.String(), Name: request.trigger.Name}
	}

	result, err := module.Invoke(callCtx, abi.Request{
		Type: request.kind, Context: contextPayload, Payload: payload,
	}, state)

	service.metrics.setLoaded(service.modules.loaded())

	if err != nil {
		outcome = "error"
		if isRuntimeFailure(err) {
			kind := string(host.KindOf(err))
			service.recordFailure(ctx, act, kind, failureMessage(kind))
		}

		return nil, err
	}

	if act.FailureCount > 0 {
		service.recordSuccess(ctx, act)
	}

	return result, nil
}

func failureDetail(err error, kind string) string {
	var typed *host.Error
	if errors.As(err, &typed) && typed.Op == "open" && strings.TrimSpace(typed.Message) != "" {
		return typed.Message
	}

	return failureMessage(kind)
}

func isRuntimeFailure(err error) bool {
	switch host.KindOf(err) {
	case host.KindCancelled, host.KindBusy, host.KindCircuitOpen, host.KindClosed, host.KindInvalid, host.KindGuest,
		host.KindHostFailure:
		return false
	default:
		return host.KindOf(err) != ""
	}
}

// InvokeBackend runs the HTTP handler of a plugin backend for an already validated activation and person principal.
func (service *Service) InvokeHTTP(
	ctx context.Context,
	act activation,
	trigger access.Principal,
	request abi.HTTPRequest,
) (json.RawMessage, error) {
	invocationID := uuid.New()

	return service.invoke(ctx, act, invokeRequest{
		kind: abi.TypeHTTP, invocationID: invocationID, trigger: &trigger, payload: request,
	})
}
