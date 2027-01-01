package command

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

func (cli *console) plugin() *cobra.Command {
	return group("plugin", "Call an installed plugin for tests by hand.", cli.pluginCall())
}

func (cli *console) pluginCall() *cobra.Command {
	var (
		method       string
		rawParams    string
		operation    string
		rawArguments string
		rawBody      string
		key          string
	)

	cmd := leaf("call <activationId>", "Call an activation's backend or a public API operation.", 1,
		func(ctx context.Context, arguments []string) error {
			activationID, err := uuid.Parse(arguments[0])
			if err != nil {
				return usage("The activation ID must be a UUID.")
			}

			request := client.ExtensionRequest{}

			switch {
			case method != "" && operation != "":
				return usage("Use either --method or --operation, not both.")
			case method != "":
				value := method
				request.Method = &value

				if rawParams != "" {
					decoded, err := decodeFlagJSON(rawParams)
					if err != nil {
						return usage("--params must be valid JSON.")
					}

					request.Params = decoded
				}
			case operation != "":
				value := operation
				request.OperationID = &value

				if rawArguments != "" {
					decoded, err := decodeFlagJSON(rawArguments)
					if err != nil {
						return usage("--parameters must be valid JSON.")
					}

					object, ok := decoded.(map[string]any)
					if !ok {
						return usage("--parameters must be a JSON object.")
					}

					request.Parameters = &object
				}
			default:
				return usage("Name --method or --operation.")
			}

			if rawBody != "" {
				decoded, err := decodeFlagJSON(rawBody)
				if err != nil {
					return usage("--body must be valid JSON.")
				}

				request.Body = decoded
			}

			api, space, err := cli.scoped(ctx)
			if err != nil {
				return err
			}

			var editor client.RequestEditorFn
			if key != "" {
				editor = func(_ context.Context, request *http.Request) error {
					request.Header.Set("Idempotency-Key", key)

					return nil
				}
			}

			if editor != nil {
				return presentPluginCall(cli, api, ctx, space, activationID, request, editor)
			}

			return presentPluginCall(cli, api, ctx, space, activationID, request)
		})

	cmd.Flags().StringVar(&method, "method", "", "backend HTTP method, or a plugin method name")
	cmd.Flags().StringVar(&rawParams, "params", "", "JSON parameters for the backend call")
	cmd.Flags().StringVar(&operation, "operation", "", "operationId of a public API operation to dispatch")
	cmd.Flags().StringVar(&rawArguments, "parameters", "", "JSON object of parameters for the API operation")
	cmd.Flags().StringVar(&rawBody, "body", "", "JSON body for the backend or API operation")
	cmd.Flags().StringVar(&key, "idempotency-key", "", "idempotency key for a dispatched operation")

	return cmd
}

func presentPluginCall(
	cli *console,
	api *client.Client,
	ctx context.Context,
	space uuid.UUID,
	activationID uuid.UUID,
	request client.ExtensionRequest,
	editors ...client.RequestEditorFn,
) error {
	result, err := fetch[client.ExtensionRequestReply](api.CreateExtensionActivationRequest(
		ctx, space, activationID, request, editors...,
	))
	if err != nil {
		return err
	}

	content, err := json.Marshal(result.value.Result)
	if err != nil {
		return fmt.Errorf("encode plugin result: %w", err)
	}

	if done, err := cli.structured(content); done {
		return err
	}

	_, err = fmt.Fprintln(cli.streams.Output, string(bytes.TrimSpace(content)))

	return err
}

func decodeFlagJSON(value string) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader([]byte(value)))
	decoder.UseNumber()

	var decoded any
	if err := decoder.Decode(&decoded); err != nil {
		return nil, err
	}

	return decoded, nil
}
