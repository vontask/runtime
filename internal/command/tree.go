package command

import (
	"io"
	"strings"

	"github.com/spf13/cobra"
)

// CommandTree returns the command-line client's command tree without running anything. The documentation
// generator uses it so that the reference is rendered from the same definitions as the program.
func CommandTree() *cobra.Command {
	cli := &console{
		streams: Streams{
			Input:  strings.NewReader(""),
			Output: io.Discard,
			Errors: io.Discard,
		},
	}

	return cli.root()
}
