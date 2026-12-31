package command

import (
	"context"
	"errors"
	"io"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/mcp"
)

// keptOpen leaves the process's standard output open when a session ends.
type keptOpen struct {
	io.Writer
}

func (keptOpen) Close() error {
	return nil
}

func (cli *console) protocol() *cobra.Command {
	var restricted bool
	var limit time.Duration

	cmd := leaf("mcp", "Serve the Model Context Protocol over standard input and output.", 0,
		func(ctx context.Context, _ []string) error {
			api, err := cli.connect()

			if err != nil {
				return err
			}

			chosen, err := cli.destination()

			if err != nil {
				return err
			}

			server := mcp.New(api, mcp.Options{
				Workspace: first(
					cli.flags.workspace, cli.streams.Environment("RUNTIME_WORKSPACE"), chosen.profile.Workspace),
				Restricted: restricted,
				Timeout:    limit,
			})

			source, closable := cli.streams.Input.(io.ReadCloser)

			if !closable {
				source = io.NopCloser(cli.streams.Input)
			}

			err = server.Run(ctx, &sdk.IOTransport{Reader: source, Writer: keptOpen{cli.streams.Output}})

			if errors.Is(err, io.EOF) {
				return nil
			}

			return err
		})

	// The session lasts as long as the client wants, so the whole command has no default limit.
	cmd.Annotations = map[string]string{annotationStream: "true"}

	cmd.Flags().BoolVar(&restricted, "read-only", false, "offer only tools that change nothing")
	cmd.Flags().DurationVar(&limit, "call-timeout", time.Minute, "limit on one tool call")

	cmd.Example = "  RUNTIME_SERVER=https://runtime.example.com RUNTIME_TOKEN=... runtime mcp --read-only"

	return cmd
}
