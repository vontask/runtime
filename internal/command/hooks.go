package command

import (
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

// choosing holds the flags that say which change hooks to run.
type choosing struct {
	matched bool
	names   []string
}

func (flags *choosing) bind(cmd *cobra.Command) {
	cmd.Flags().BoolVar(&flags.matched, "matched", false,
		"run the hooks that matched the most recent application of files, including skipped ones")
	cmd.Flags().StringSliceVar(&flags.names, "hook", nil, "run this change hook, by name (repeatable)")
}

// selection chooses the pending hooks unless a flag says otherwise.
func (flags *choosing) selection() (*client.HookSelection, error) {
	switch {
	case flags.matched && len(flags.names) > 0:
		return nil, usage("--matched and --hook cannot be combined.")
	case flags.matched:
		return &client.HookSelection{Select: client.SelectMatched}, nil
	case len(flags.names) > 0:
		return &client.HookSelection{Select: client.SelectNamed, Names: &flags.names}, nil
	default:
		return &client.HookSelection{Select: client.SelectPending}, nil
	}
}
