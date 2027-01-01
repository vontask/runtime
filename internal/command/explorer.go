package command

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/explorer"
)

// outlineLimit is generous, because a description is read by a program or in a pager.
const outlineLimit = 1 << 20

var endpoints = view[*explorer.Operation]{
	titles: []string{"OPERATION", "METHOD", "PATH", "CALLABLE", "SUMMARY"},
	row: func(item *explorer.Operation) []string {
		return []string{item.Name, item.Method, item.Path, answer(item.Obstacle() == ""), item.Summary}
	},
	name: func(item *explorer.Operation) string { return item.Name },
}

func (cli *console) explorer() *cobra.Command {
	return group("api", "Find, describe, and call operations of the API that have no command of their own.",
		cli.index(), cli.sketch(), cli.invoke())
}

func (cli *console) index() *cobra.Command {
	var search, tag string

	cmd := leaf("list", "List the operations of the API that this client knows.", 0,
		func(context.Context, []string) error {
			catalogue, err := explorer.Load()

			if err != nil {
				return err
			}

			var result listing[*explorer.Operation]

			for _, operation := range catalogue.Search(search, tag) {
				raw, err := encode(map[string]any{
					"operationId": operation.Name, "method": operation.Method, "path": operation.Path,
					"tags": operation.Tags, "summary": operation.Summary, "changes": operation.Changes(),
					"callable": operation.Obstacle() == "",
				})

				if err != nil {
					return err
				}

				result.items = append(result.items, record[*explorer.Operation]{value: operation, raw: raw})
			}

			return present(cli, endpoints, result)
		})

	cmd.Flags().StringVar(&search, "search", "", "words to look for")
	cmd.Flags().StringVar(&tag, "tag", "", "only operations with this tag")

	return cmd
}

func (cli *console) sketch() *cobra.Command {
	return leaf("describe <operation-id>", "Show the parameters, body, and response of an operation.", 1,
		func(_ context.Context, arguments []string) error {
			catalogue, err := explorer.Load()

			if err != nil {
				return err
			}

			operation, err := catalogue.Find(arguments[0])

			if err != nil {
				return unmet(err)
			}

			content, err := encode(operation.Describe(outlineLimit))

			if err != nil {
				return err
			}

			return cli.document(content)
		})
}

func (cli *console) invoke() *cobra.Command {
	var parameters []string
	var source string

	cmd := leaf("call <operation-id>", "Call an operation and print its answer as JSON.", 1,
		func(ctx context.Context, arguments []string) error {
			return cli.dispatch(ctx, arguments[0], parameters, source)
		})

	cmd.Flags().StringArrayVar(&parameters, "param", nil, "parameter as name=value, repeatable")
	cmd.Flags().StringVarP(&source, "file", "f", "", "JSON body, or - for standard input")

	cmd.Long = "Call an operation and print its answer as JSON.\n\nArguments are checked against the API contract before " +
		"anything is sent. Operations that\ninvolve secrets, signing in, or files are refused, because they have commands " +
		"of their own.\nA change is never sent twice."

	cmd.Example = "  runtime api call listHolds --param active=true"

	return cmd
}

func (cli *console) dispatch(ctx context.Context, name string, parameters []string, source string) error {
	catalogue, err := explorer.Load()

	if err != nil {
		return err
	}

	operation, err := catalogue.Find(name)

	if err != nil {
		return unmet(err)
	}

	values := explorer.Arguments{Parameters: map[string]any{}}

	for _, parameter := range parameters {
		key, value, found := strings.Cut(parameter, "=")

		if !found {
			return usage("--param takes name=value.")
		}

		switch earlier := values.Parameters[key].(type) {
		case nil:
			values.Parameters[key] = value
		case []any:
			values.Parameters[key] = append(earlier, value)
		default:
			values.Parameters[key] = []any{earlier, value}
		}
	}

	if source != "" {
		content, err := cli.source(source)

		if err != nil {
			return err
		}

		decoder := json.NewDecoder(bytes.NewReader(content))

		decoder.UseNumber()

		if decoder.Decode(&values.Body) != nil || decoder.More() {
			return usage("The body is not a JSON document.")
		}
	}

	api, err := cli.connect()

	if err != nil {
		return err
	}

	if operation.Obstacle() == "" && operation.Scoped() && values.Parameters["workspaceId"] == nil {
		_, space, err := cli.scoped(ctx)

		if err != nil {
			return err
		}

		values.Parameters["workspaceId"] = space.String()
	}

	request, err := operation.Prepare(ctx, api.Server, values)

	if err != nil {
		return unmet(err)
	}

	for _, edit := range api.RequestEditors {
		if err := edit(ctx, request); err != nil {
			return err
		}
	}

	content, err := receive(api.Client.Do(request))

	var address *url.Error

	if operation.Changes() && errors.As(err, &address) && ctx.Err() == nil {
		return &failure{
			Code: "outcome_unknown", exit: exitUnavailable,
			Message: "The server may have made the change, but its answer did not arrive. Read the current state first.",
		}
	}

	if err != nil || len(bytes.TrimSpace(content)) == 0 {
		return err
	}

	if !json.Valid(content) {
		return errors.New("the answer is not JSON")
	}

	return cli.document(content)
}

// document prints JSON, also where the selected format is a table, because the answer has no columns.
func (cli *console) document(content []byte) error {
	if done, err := cli.structured(content); done {
		return err
	}

	var buffer bytes.Buffer

	if err := json.Indent(&buffer, content, "", "  "); err != nil {
		return fmt.Errorf("format the response: %w", err)
	}

	_, err := fmt.Fprintln(cli.streams.Output, buffer.String())

	return err
}

func unmet(err error) error {
	var fault *explorer.Fault

	if !errors.As(err, &fault) {
		return err
	}

	exit := exitUsage

	if fault.Code == "not_found" {
		exit = exitMissing
	}

	return &failure{Code: fault.Code, Message: fault.Message, exit: exit}
}
