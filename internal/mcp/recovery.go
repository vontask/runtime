package mcp

import (
	"context"
	"net/http"

	"github.com/vontask/runtime/internal/client"
)

type recoveryInput struct {
	Limit  int    `json:"limit,omitempty" jsonschema:"page size of the attempts, default 25, at most 100"`
	Cursor string `json:"cursor,omitempty" jsonschema:"nextCursor of the previous page"`
}

func (link *bridge) recovery() {
	register(link, "read_recovery",
		"Show whether Runtime itself is backed up: the schedule, each destination with its last success, what puts the "+
			"backups at risk, and past attempts, newest first. These are not the backups of instances. Only an "+
			"installation administrator can read this, which an API token never is.",
		reads, nil, bounded(link, link.readRecovery))
}

func (link *bridge) readRecovery(ctx context.Context, input recoveryInput) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}
	found, err := record(link.api.GetRecovery(ctx))

	if err != nil {
		return result, err
	}

	runs, err := gather(func(limit *int, cursor *string) (*http.Response, error) {
		return link.api.ListRecoveryBackups(ctx, &client.ListRecoveryBackupsParams{Limit: limit, Cursor: cursor})
	}, input.Limit, input.Cursor, nil)

	if err != nil {
		return result, err
	}

	result.Record["recovery"], result.Record["runs"] = found, runs.Items

	if runs.Cursor != "" {
		result.Record["nextCursor"] = runs.Cursor
		result.Next = "Call read_recovery with cursor set to nextCursor for the next page."
	}

	return result, nil
}
