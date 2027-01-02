package mcp

import (
	"bufio"
	"context"
	"strings"
	"time"

	"github.com/vontask/runtime/internal/client"
)

const (
	sampleDefault = 5
	sampleCeiling = 30
	sampleEvents  = 50
	sampleLine    = 64 << 10
)

type monitoringInput struct {
	Workspace   string `json:"workspace,omitempty" jsonschema:"workspace slug or ID"`
	Scope       string `json:"scope,omitempty" jsonschema:"group or application path or ID; absent means the workspace"`
	Application string `json:"application,omitempty" jsonschema:"only instances of this application"`
	Environment string `json:"environment,omitempty" jsonschema:"only instances in this environment"`
	Provider    string `json:"provider,omitempty" jsonschema:"only instances that run with this"`
	Label       string `json:"label,omitempty" jsonschema:"only instances with this label, as name=value"`
	Limit       int    `json:"limit,omitempty" jsonschema:"members per page, default 25, at most 100"`
	Cursor      string `json:"cursor,omitempty" jsonschema:"nextCursor of the previous page"`
}

type usageInput struct {
	Instance  string `json:"instance" jsonschema:"instance ID from find"`
	Workspace string `json:"workspace,omitempty" jsonschema:"workspace slug or ID"`
	From      string `json:"from,omitempty" jsonschema:"oldest measurement time, in RFC 3339"`
	To        string `json:"to,omitempty" jsonschema:"newest measurement time, in RFC 3339"`
	Bucket    string `json:"bucket,omitempty" jsonschema:"history bucket: 5m, 15m, or 1h"`
	Aggregate string `json:"aggregate,omitempty" jsonschema:"history summary: last, avg, or max"`
}

type sampleInput struct {
	Instance  string `json:"instance" jsonschema:"instance ID from find"`
	Workspace string `json:"workspace,omitempty" jsonschema:"workspace slug or ID"`
	After     string `json:"after,omitempty" jsonschema:"lastEventId of the previous sample, in UTC RFC 3339"`
	Wait      int    `json:"waitSeconds,omitempty" jsonschema:"longest wait, default 5, at most 30"`
}

func (link *bridge) monitoring() {
	register(link, "read_monitoring",
		"Show combined health, current use, what needs attention, and members of a workspace, group, or "+
			"application. Filters and paging are applied by the server, and hidden matching instances set incomplete "+
			"without being named or counted.",
		reads, nil, bounded(link, link.overview))

	register(link, "read_usage",
		"Show an instance's latest measurement and its kept 24-hour history, with an explicit range, bucket, and "+
			"aggregation. Unknown values stay absent and stale measurements keep fresh false.",
		reads, nil, bounded(link, link.usage))

	register(link, "sample_usage",
		"Take a bounded live sample of an instance's usage stream. The wait is at most 30 seconds and the call "+
			"returns events, the latest measurement, and lastEventId for resuming with after. It never follows "+
			"indefinitely.",
		reads, nil, bounded(link, link.sample))
}

func (link *bridge) overview(ctx context.Context, input monitoringInput) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}

	space, err := link.workspace(ctx, input.Workspace)

	if err != nil {
		return result, err
	}

	params := &client.GetMonitoringOverviewParams{}

	if input.Scope != "" {
		found, err := link.scope(ctx, space, input.Scope)

		if err != nil {
			return result, err
		}

		params.ScopeID = &found
	}

	if input.Application != "" {
		found, err := link.scope(ctx, space, input.Application)

		if err != nil {
			return result, err
		}

		value := client.ApplicationFilter(found)
		params.ApplicationID = &value
	}

	if input.Environment != "" {
		found, err := link.environment(ctx, space, input.Environment)

		if err != nil {
			return result, err
		}

		value := client.EnvironmentFilter(found)
		params.EnvironmentID = &value
	}

	if input.Provider != "" {
		params.Provider = &input.Provider
	}

	if input.Label != "" {
		params.Label = &input.Label
	}

	limit := pageSize(input.Limit)
	params.Limit = &limit

	if input.Cursor != "" {
		cursor := client.Cursor(input.Cursor)
		params.Cursor = &cursor
	}

	result.Record, err = record(link.api.GetMonitoringOverview(ctx, space, params))

	if err != nil {
		return result, err
	}

	if next, _ := result.Record["nextCursor"].(string); next != "" {
		result.Next = "Call read_monitoring with the same application, group, or workspace and filters, and cursor set to nextCursor for the next " +
			"page."
	}

	return result, nil
}

func (link *bridge) usage(ctx context.Context, input usageInput) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}

	space, found, err := link.target(ctx, input.Workspace, "instance", input.Instance)

	if err != nil {
		return result, err
	}

	params := &client.GetInstanceUsageParams{}

	if input.From != "" {
		parsed, err := time.Parse(time.RFC3339, input.From)

		if err != nil {
			return result, invalid("From takes an RFC 3339 time.")
		}

		params.From = &parsed
	}

	if input.To != "" {
		parsed, err := time.Parse(time.RFC3339, input.To)

		if err != nil {
			return result, invalid("To takes an RFC 3339 time.")
		}

		params.To = &parsed
	}

	if input.Bucket != "" {
		value := client.UsageBucket(input.Bucket)

		if !value.Valid() {
			return result, invalid("The bucket must be 5m, 15m, or 1h.")
		}

		params.Bucket = &value
	}

	if input.Aggregate != "" {
		value := client.UsageAggregation(input.Aggregate)

		if !value.Valid() {
			return result, invalid("The aggregate must be last, avg, or max.")
		}

		params.Aggregate = &value
	}

	result.Record, err = record(link.api.GetInstanceUsage(ctx, space, found, params))

	return result, err
}

func (link *bridge) sample(ctx context.Context, input sampleInput) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}

	space, found, err := link.target(ctx, input.Workspace, "instance", input.Instance)

	if err != nil {
		return result, err
	}

	if len(input.After) > 64 {
		return result, invalid("After must be at most 64 characters.")
	}

	wait := input.Wait

	if wait <= 0 {
		wait = sampleDefault
	}

	wait = min(wait, sampleCeiling)
	limited, cancel := context.WithTimeout(ctx, time.Duration(wait)*time.Second)

	defer cancel()

	params := &client.StreamInstanceUsageParams{}

	if input.After != "" {
		params.LastEventID = &input.After
	}

	response, err := link.api.StreamInstanceUsage(limited, space, found, params)

	if err != nil {
		if ctx.Err() == nil && limited.Err() != nil {
			result.Record = sampled(wait, []map[string]any{}, nil, "", false)
			result.Next = "Call sample_usage again with after set to lastEventId to continue, or read_usage for history."

			return result, nil
		}

		return result, err
	}

	if response.StatusCode < 200 || response.StatusCode >= 300 {
		_, err := receive(response, nil)

		return result, err
	}

	defer response.Body.Close()

	events := []map[string]any{}
	var latest map[string]any
	var ended *client.SessionEnd
	var kind, id, lastID string
	var data strings.Builder
	finished, truncated := false, false

	scanner := bufio.NewScanner(response.Body)
	scanner.Buffer(make([]byte, 0, 4096), sampleLine)

	for scanner.Scan() {
		line := scanner.Text()

		if line == "" {
			if kind == "" && data.Len() == 0 {
				continue
			}

			switch kind {
			case "usage":
				usage, err := decode[map[string]any]([]byte(data.String()))

				if err != nil {
					return result, err
				}

				clip(usage)

				if len(events) < sampleEvents {
					events = append(events, map[string]any{"kind": "usage", "id": id, "usage": usage})
				} else {
					truncated = true
				}

				latest = usage

				if id != "" {
					lastID = id
				}
			case "usage.reset":
				reset, err := decode[map[string]any]([]byte(data.String()))

				if err != nil {
					return result, err
				}

				clip(reset)

				if len(events) < sampleEvents {
					events = append(events, map[string]any{"kind": "usage.reset", "reset": reset})
				} else {
					truncated = true
				}
			case "end":
				reason, err := decode[client.SessionEnd]([]byte(data.String()))

				if err != nil {
					return result, err
				}

				ended = &reason
				finished = true
			}

			kind, id = "", ""
			data.Reset()

			if finished || len(events) >= sampleEvents {
				truncated = truncated || len(events) >= sampleEvents && ended == nil
				finished = true

				break
			}

			continue
		}

		if strings.HasPrefix(line, ":") {
			continue
		}

		name, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")

		switch name {
		case "event":
			kind = value
		case "id":
			id = value
		case "data":
			if data.Len() > 0 {
				data.WriteByte('\n')
			}

			if data.Len()+len(value) > sampleLine {
				return result, &refusal{
					Code:    "unexpected_response",
					Message: "A usage stream event was larger than 64 KiB.",
				}
			}

			data.WriteString(value)
		}
	}

	if ended != nil {
		next := guidance[ended.Code]

		return result, &refusal{Code: ended.Code, Message: ended.Message, Next: next}
	}

	if ctx.Err() != nil {
		return result, ctx.Err()
	}

	if !finished && limited.Err() == nil {
		if err := scanner.Err(); err != nil {
			return result, err
		}

		return result, &refusal{
			Code:    "session_lost",
			Message: "The usage stream was cut off.",
			Next:    "Call sample_usage again with after set to lastEventId to resume.",
		}
	}

	result.Record = sampled(wait, events, latest, lastID, truncated)

	if truncated {
		result.Next = "The sample reached its event limit. Call sample_usage again with after set to lastEventId " +
			"for newer measurements."
	} else {
		result.Next = "Call sample_usage again with after set to lastEventId to continue, or read_usage for history."
	}

	return result, nil
}

func sampled(wait int, events []map[string]any, latest map[string]any, lastID string, truncated bool) map[string]any {
	record := map[string]any{
		"waitSeconds": wait,
		"events":      events,
		"truncated":   truncated,
	}

	if latest != nil {
		record["usage"] = latest
	}

	if lastID != "" {
		record["lastEventId"] = lastID
	}

	return record
}
