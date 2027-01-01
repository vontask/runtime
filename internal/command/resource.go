package command

import (
	"context"
	"net/http"
	"strconv"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
)

type request func(ctx context.Context, arguments []string) (*http.Response, error)

type opener func(ctx context.Context, arguments []string) (pager, error)

// listed builds a command that prints every page of a listing, or as much as --limit allows.
func listed[T any](cli *console, use, short string, count int, shape view[T], open opener) *cobra.Command {
	var limit int

	cmd := leaf(use, short, count, func(ctx context.Context, arguments []string) error {
		if limit < 0 {
			return usage("--limit must not be negative")
		}

		next, err := open(ctx, arguments)

		if err != nil {
			return err
		}

		result, err := collect[T](limit, next)

		if err != nil {
			return err
		}

		return present(cli, shape, result)
	})

	cmd.Flags().IntVar(&limit, "limit", 0, "most items to return (default all)")

	return cmd
}

// shown builds a command that prints the resource one request returns.
func shown[T any](cli *console, use, short string, count int, shape view[T], send request) *cobra.Command {
	return leaf(use, short, count, func(ctx context.Context, arguments []string) error {
		item, err := fetch[T](send(ctx, arguments))

		if err != nil {
			return err
		}

		return show(cli, shape, item)
	})
}

// removal builds a command whose successful request returns nothing.
func removal(use, short string, count int, send request) *cobra.Command {
	return leaf(use, short, count, func(ctx context.Context, arguments []string) error {
		return discard(send(ctx, arguments))
	})
}

func ordinal(reference string) (int, error) {
	parsed, err := strconv.Atoi(reference)

	if err != nil || parsed < 1 {
		return 0, usage("The version must be a positive number.")
	}

	return parsed, nil
}

func identifier(reference string) (uuid.UUID, error) {
	parsed, err := uuid.Parse(reference)

	if err != nil {
		return uuid.Nil, usage("This command takes an ID.")
	}

	return parsed, nil
}

// changed returns a pointer to the value only when the flag was given.
func changed[T any](cmd *cobra.Command, name string, value *T) *T {
	if cmd.Flags().Changed(name) {
		return value
	}

	return nil
}
