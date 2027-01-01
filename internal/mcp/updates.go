package mcp

import (
	"context"
	"net/http"

	"github.com/vontask/runtime/internal/client"
)

type updateInput struct {
	Run    string `json:"run,omitempty" jsonschema:"run ID, for the run with the result for each agent, failures first"`
	Limit  int    `json:"limit,omitempty" jsonschema:"page size of the results, default 25, at most 100"`
	Cursor string `json:"cursor,omitempty" jsonschema:"nextCursor of the previous page"`
}

func (link *bridge) updates() {
	register(link, "read_updates",
		"Show which version of Runtime is installed, which one is available, how many agents are behind, and the "+
			"active or last update run with its recovery instructions. With a run ID, show that run and its agents. "+
			"Only an installation administrator can read this, which an API token never is.",
		reads, nil, bounded(link, link.readUpdates))
}

func (link *bridge) readUpdates(ctx context.Context, input updateInput) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}

	if input.Run == "" {
		found, err := record(link.api.GetUpdates(ctx))

		if err == nil {
			result.Record = found
		}

		return result, err
	}

	run, err := identifier("run", input.Run)

	if err != nil {
		return result, err
	}

	found, err := record(link.api.GetUpdateRun(ctx, run))

	if err != nil {
		return result, err
	}

	agents, err := gather(func(limit *int, cursor *string) (*http.Response, error) {
		return link.api.ListUpdateResults(ctx, run, &client.ListUpdateResultsParams{Limit: limit, Cursor: cursor})
	}, input.Limit, input.Cursor, nil)

	if err != nil {
		return result, err
	}

	result.Record["run"], result.Record["agents"] = found, agents.Items

	if agents.Cursor != "" {
		result.Record["nextCursor"] = agents.Cursor
		result.Next = "Call read_updates with the same run and cursor set to nextCursor for the next page."
	}

	return result, nil
}
