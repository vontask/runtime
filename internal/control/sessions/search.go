package sessions

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/filesearch"
	"github.com/vontask/runtime/internal/protocol"
)

// formerResults is the most that an agent without protocol.CapabilitySearch returns.
const formerResults = 200

// Searches holds what the operator allows a search of files.
type Searches struct {
	// Usual applies to whatever a search leaves out.
	Usual protocol.SearchLimits

	Highest protocol.SearchLimits
}

// check refuses a limit above its maximum, as the contract does for limits that are the same everywhere.
func (searches Searches) check(wanted protocol.SearchLimits) error {
	highest := filesearch.Fields(&searches.Highest)

	for index, field := range filesearch.Fields(&wanted) {
		if *field.Value > *highest[index].Value {
			return fault.Invalid(fmt.Sprintf(
				"The limit %s must not be above %d in this installation.", field.Name, *highest[index].Value,
			))
		}
	}

	return nil
}

// prepareSearch checks the options of a search and completes its limits. An agent that does not know the options would
// ignore them, and its answer would look like one to the question that was asked.
func (handler *Handler) prepareSearch(
	ctx context.Context,
	agent uuid.UUID,
	filter *protocol.FileFilter,
	params generated.SearchFilesParams,
) error {
	const find = "SELECT $2 = ANY (capabilities) FROM agents WHERE id = $1"

	wanted := protocol.SearchLimits{
		Entries: optional(params.Entries, 0), FileBytes: optional(params.FileBytes, 0),
		TotalBytes: optional(params.TotalBytes, 0), Results: int64(optional(params.Limit, 0)),
		FileMatches: optional(params.FileMatches, 0), Seconds: optional(params.Seconds, 0),
	}

	filter.NameRegex = optional(params.NameRegex, false) && filter.Name != ""
	filter.ContentRegex = optional(params.ContentRegex, false) && filter.Content != ""
	filter.CaseSensitive = optional(params.CaseSensitive, false)

	if _, err := filesearch.Compile(filter.Name, filter.NameRegex, filter.CaseSensitive); err != nil {
		return fault.Invalid("Name: " + err.Error() + ".")
	}

	if _, err := filesearch.Compile(filter.Content, filter.ContentRegex, filter.CaseSensitive); err != nil {
		return fault.Invalid("Content: " + err.Error() + ".")
	}

	if err := handler.Searches.check(wanted); err != nil {
		return err
	}

	var able bool

	if err := handler.pool.QueryRow(ctx, find, agent, protocol.CapabilitySearch).Scan(&able); err != nil {
		return fmt.Errorf("read agent capabilities: %w", err)
	}

	limits, _ := filesearch.Settle(wanted, handler.Searches.Usual, handler.Searches.Highest)

	if able {
		filter.Limits = &limits

		return nil
	}

	special := filter.NameRegex || filter.ContentRegex || filter.CaseSensitive || wanted.Results > formerResults

	wanted.Results = 0

	if special || wanted != (protocol.SearchLimits{}) {
		return fault.Conflict(
			"agent_unsupported", "The agent of this instance is too old for advanced search options. Update it, or search "+
				"without regular expressions, letter case, and limits other than the number of results.",
		)
	}

	filter.Limit = int(min(limits.Results, formerResults))

	return nil
}

// searchTime is how long the agent may search before it answers.
func searchTime(filter *protocol.FileFilter) time.Duration {
	if filter == nil || filter.Limits == nil {
		return 0
	}

	return time.Duration(filter.Limits.Seconds) * time.Second
}

// describeSearch reports what the agent did. An older agent applies limits that are known, but does not say which one
// ended a search.
func describeSearch(filter protocol.FileFilter, reply protocol.FileReply) generated.FileSearchResult {
	result := generated.FileSearchResult{
		Truncated: reply.Truncated, Skipped: reply.Skipped, Scanned: reply.Scanned,
		LimitedBy: []generated.FileSearchLimit{},
	}

	report := reply.Search

	if report == nil {
		limits := filesearch.Usual()
		limits.Results = int64(filter.Limit)
		result.Limits = describeLimits(limits)

		if reply.Truncated {
			result.LimitedBy = append(result.LimitedBy, filesearch.LimitUnknown)
		}

		return result
	}

	for _, name := range report.LimitedBy {
		limit := generated.FileSearchLimit(name)

		if !limit.Valid() {
			limit = filesearch.LimitUnknown
		}

		result.LimitedBy = append(result.LimitedBy, limit)
	}

	skips := report.Skips

	result.Limits = describeLimits(report.Limits)
	result.ScannedBytes, result.PartialFiles = &report.Bytes, &report.Partial
	result.Skips = &generated.FileSearchSkips{
		Protected: skips.Protected, Secret: skips.Secret, Link: skips.Link, Special: skips.Special,
		Unreadable: skips.Unreadable,
	}

	return result
}

func describeLimits(limits protocol.SearchLimits) generated.FileSearchLimits {
	return generated.FileSearchLimits{
		Entries: limits.Entries, FileBytes: limits.FileBytes, TotalBytes: limits.TotalBytes, Results: limits.Results,
		FileMatches: limits.FileMatches, Seconds: limits.Seconds,
	}
}

// GetFileSearchOptions returns what the caller saved, as far as the operator still allows it.
func (handler *Handler) GetFileSearchOptions(w http.ResponseWriter, r *http.Request) {
	const find = "SELECT coalesce(file_search, '{}') FROM users WHERE id = $1"

	principal, err := signedIn(r.Context())

	var stored []byte

	if err == nil {
		err = handler.pool.QueryRow(r.Context(), find, principal.ID).Scan(&stored)
	}

	var options generated.FileSearchOptions

	if err == nil {
		err = json.Unmarshal(stored, &options)
	}

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, handler.Searches.describe(options))
}

// SetFileSearchOptions replaces what the caller saved.
func (handler *Handler) SetFileSearchOptions(w http.ResponseWriter, r *http.Request) {
	const save = "UPDATE users SET file_search = nullif($2::jsonb, '{}') WHERE id = $1"

	ctx := r.Context()

	var body generated.FileSearchOptions

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		principal, err := signedIn(ctx)

		if err != nil {
			return err
		}

		if err := handler.Searches.check(readLimits(body)); err != nil {
			return err
		}

		content, err := json.Marshal(body)

		if err != nil {
			return fmt.Errorf("encode search options: %w", err)
		}

		if _, err := tx.Exec(ctx, save, principal.ID, content); err != nil {
			return fmt.Errorf("save search options: %w", err)
		}

		return audit.Write(ctx, tx, audit.Record{
			Action: "file_search_options.updated", Kind: "user", Resource: principal.ID,
			Details: map[string]any{"options": body},
		})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, handler.Searches.describe(body))
}

func signedIn(ctx context.Context) (access.Principal, error) {
	principal := access.Current(ctx)

	if principal.Kind != access.KindUser || principal.Session == uuid.Nil {
		return principal, fault.Forbidden("Only a signed-in user can do this.")
	}

	return principal, nil
}

func readLimits(options generated.FileSearchOptions) protocol.SearchLimits {
	return protocol.SearchLimits{
		Entries: optional(options.Entries, 0), FileBytes: optional(options.FileBytes, 0),
		TotalBytes: optional(options.TotalBytes, 0), Results: optional(options.Results, 0),
		FileMatches: optional(options.FileMatches, 0), Seconds: optional(options.Seconds, 0),
	}
}

// describe lowers each saved limit to a maximum that the operator has lowered since.
func (searches Searches) describe(options generated.FileSearchOptions) generated.FileSearchPreferences {
	lowered := []string{}
	highest := searches.Highest

	for index, saved := range []*int64{
		options.Entries, options.FileBytes, options.TotalBytes, options.Results, options.FileMatches, options.Seconds,
	} {
		most := filesearch.Fields(&highest)[index]

		if saved != nil && *saved > *most.Value {
			*saved = *most.Value
			lowered = append(lowered, most.Name)
		}
	}

	return generated.FileSearchPreferences{
		Options: options, Defaults: describeLimits(searches.Usual), Maxima: describeLimits(highest), Lowered: lowered,
	}
}
