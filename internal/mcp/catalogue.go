package mcp

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/client"
)

var (
	findable = []string{
		"workspace", "scope", "application", "environment", "instance", "agent", "secret", "draft", "revision",
		"release", "deployment", "operation", "proposal", "asset", "discovered_file", "inventory", "metric", "backup",
		"backupPolicy", "workflow", "workflowRun", "datastore", "instanceMigration", "bulkOperation",
		"importSource",
	}
	inspectable = []string{
		"workspace", "scope", "application", "instance", "agent", "draft", "revision", "release", "deployment",
		"operation", "backup", "backupPolicy", "workflow", "workflowRun", "datastore", "instanceMigration",
		"bulkOperation",
	}
)

type findInput struct {
	Kind      string `json:"kind" jsonschema:"what to list"`
	Workspace string `json:"workspace,omitempty" jsonschema:"workspace slug or ID"`
	Query     string `json:"query,omitempty" jsonschema:"keep items whose name, slug, path, title, or reason has this"`
	State     string `json:"state,omitempty" jsonschema:"only this state, for drafts, deployments, operations, change requests, discovered files and their automatic adoption"`
	Limit     int    `json:"limit,omitempty" jsonschema:"page size, default 25, at most 100"`
	Cursor    string `json:"cursor,omitempty" jsonschema:"nextCursor of the previous page"`

	Application string `json:"application,omitempty" jsonschema:"application path or ID to filter by, or a group for metrics"`
	Environment string `json:"environment,omitempty" jsonschema:"environment slug or ID to filter by"`
	Instance    string `json:"instance,omitempty" jsonschema:"instance ID to filter by"`
	Workflow    string `json:"workflow,omitempty" jsonschema:"workflow ID to filter runs by"`
}

type inspectInput struct {
	Kind      string `json:"kind" jsonschema:"what the ID names"`
	Reference string `json:"id" jsonschema:"ID; workspaces also accept a slug, and groups and applications accept a path"`
	Workspace string `json:"workspace,omitempty" jsonschema:"workspace slug or ID"`
}

func (link *bridge) catalogue() {
	register(link, "find",
		"List workspaces, groups and applications (scope), applications, environments, instances, machines (agent), "+
			"secret names, drafts, revisions, "+
			"releases, deployments, operations, change requests (proposal), assets, backups, backup policies, "+
			"workflows, workflow runs, "+
			"databases (datastore), instance migrations, bulk actions, or import sources, whose reference an import "+
			"takes as its "+
			"profile. A discovered_file is a file on a machine that no "+
			"release owns, and its adoption says whether and why Runtime holds it back. An inventory is the latest search "+
			"of an instance for them. For metrics, summarise what applications publish about themselves over the "+
			"instances you may read. Results are paged.",
		reads, choices[findInput](map[string][]string{"kind": findable}), bounded(link, link.find))

	register(link, "inspect",
		"Show one resource. For an application the result includes its deployment targets, for an instance the application's "+
			"own metrics, for a draft its changes, and for a deployment waiting for approval what it still needs.",
		reads, choices[inspectInput](map[string][]string{"kind": inspectable}), bounded(link, link.inspect))
}

func (link *bridge) find(ctx context.Context, input findInput) (listing, error) {
	next, keep, err := link.source(ctx, input)

	if err != nil {
		return listing{Items: []map[string]any{}}, err
	}

	if query := strings.ToLower(input.Query); query != "" {
		kept := keep

		keep = func(item map[string]any) bool {
			if kept != nil && !kept(item) {
				return false
			}

			for _, field := range []string{
				"name", "slug", "path", "title", "reason", "message", "instanceName",
			} {
				if text, _ := item[field].(string); strings.Contains(strings.ToLower(text), query) {
					return true
				}
			}

			return false
		}
	}

	return gather(next, input.Limit, input.Cursor, keep)
}

// source chooses the listing endpoint and the filter the endpoint lacks.
func (link *bridge) source(ctx context.Context, input findInput) (pager, func(map[string]any) bool, error) {
	api := link.api

	if input.Kind == "workspace" {
		return func(limit *int, cursor *string) (*http.Response, error) {
			return api.ListWorkspaces(ctx, &client.ListWorkspacesParams{Limit: limit, Cursor: cursor})
		}, nil, nil
	}

	space, err := link.workspace(ctx, input.Workspace)

	if err != nil {
		return nil, nil, err
	}

	var scope, stage, target *uuid.UUID

	if input.Application != "" {
		found, err := link.scope(ctx, space, input.Application)

		if err != nil {
			return nil, nil, err
		}

		scope = &found
	}

	if input.Environment != "" {
		found, err := link.environment(ctx, space, input.Environment)

		if err != nil {
			return nil, nil, err
		}

		stage = &found
	}

	if input.Instance != "" {
		found, err := identifier("instance", input.Instance)

		if err != nil {
			return nil, nil, err
		}

		target = &found
	}

	var keep func(map[string]any) bool

	if input.Kind == "application" {
		keep = func(item map[string]any) bool { return item["kind"] == "application" }
	}

	return func(limit *int, cursor *string) (*http.Response, error) {
		switch input.Kind {
		case "scope", "application":
			return api.ListScopes(ctx, space, &client.ListScopesParams{Limit: limit, Cursor: cursor})
		case "environment":
			return api.ListEnvironments(ctx, space, &client.ListEnvironmentsParams{Limit: limit, Cursor: cursor})
		case "instance":
			return api.ListInstances(ctx, space, &client.ListInstancesParams{
				Limit: limit, Cursor: cursor, ApplicationID: scope, EnvironmentID: stage,
			})
		case "agent":
			return api.ListAgents(ctx, space, &client.ListAgentsParams{Limit: limit, Cursor: cursor})
		case "asset":
			return api.ListAssets(ctx, space, &client.ListAssetsParams{Limit: limit, Cursor: cursor})
		case "secret":
			return api.ListSecrets(ctx, space, &client.ListSecretsParams{Limit: limit, Cursor: cursor})
		case "draft":
			params := &client.ListDraftsParams{Limit: limit, Cursor: cursor}

			if input.State != "" {
				state := client.DraftState(input.State)

				params.State = &state
			}

			return api.ListDrafts(ctx, space, params)
		case "revision":
			return api.ListRevisions(ctx, space, &client.ListRevisionsParams{Limit: limit, Cursor: cursor})
		case "release":
			return api.ListReleases(ctx, space, &client.ListReleasesParams{
				Limit: limit, Cursor: cursor, ApplicationID: scope, EnvironmentID: stage,
			})
		case "metric":
			return api.ListMetrics(ctx, space, &client.ListMetricsParams{
				Limit: limit, Cursor: cursor, ScopeID: scope, EnvironmentID: stage,
			})
		case "deployment":
			params := &client.ListDeploymentsParams{
				Limit: limit, Cursor: cursor, ApplicationID: scope, EnvironmentID: stage,
			}

			if input.State != "" {
				state := client.DeploymentState(input.State)

				params.State = &state
			}

			return api.ListDeployments(ctx, space, params)
		case "operation":
			params := &client.ListOperationsParams{
				Limit: limit, Cursor: cursor, ApplicationID: scope, EnvironmentID: stage,
			}

			if input.State != "" {
				state := client.OperationState(input.State)

				params.State = &state
			}

			return api.ListOperations(ctx, space, params)
		case "discovered_file":
			params := &client.ListDiscoveredFilesParams{
				Limit: limit, Cursor: cursor, ScopeID: scope, EnvironmentID: stage,
			}

			if input.Query != "" {
				params.Path = &input.Query
			}

			// The states of a file and of its adoption have no name in common.
			if adoption := client.DiscoveredAdoptionState(input.State); adoption.Valid() {
				params.Adoption = &[]client.DiscoveredAdoptionState{adoption}
			} else if input.State != "" {
				params.State = &[]client.DiscoveredState{client.DiscoveredState(input.State)}
			}

			return api.ListDiscoveredFiles(ctx, space, params)
		case "inventory":
			return api.ListInventories(ctx, space, &client.ListInventoriesParams{
				Limit: limit, Cursor: cursor, ScopeID: scope, EnvironmentID: stage,
			})
		case "backup":
			params := &client.ListBackupsParams{Limit: limit, Cursor: cursor}

			if scope != nil {
				filter := client.ScopeFilter(*scope)
				params.ScopeID = &filter
			}

			if target != nil {
				filter := client.InstanceFilter(*target)
				params.InstanceID = &filter
			}

			if input.State != "" {
				state := client.ListBackupsParamsState(input.State)
				params.State = &state
			}

			return api.ListBackups(ctx, space, params)
		case "backupPolicy":
			params := &client.ListBackupPoliciesParams{}

			if target != nil {
				filter := client.InstanceFilter(*target)
				params.InstanceID = &filter
			}

			return api.ListBackupPolicies(ctx, space, params)
		case "workflow":
			params := &client.ListWorkflowsParams{Limit: limit, Cursor: cursor}

			if scope != nil {
				params.ScopeID = scope
			}

			return api.ListWorkflows(ctx, space, params)
		case "workflowRun":
			params := &client.ListWorkflowRunsParams{Limit: limit, Cursor: cursor}

			if input.Workflow != "" {
				found, err := identifier("workflow", input.Workflow)

				if err != nil {
					return nil, err
				}

				params.WorkflowID = &found
			}

			if target != nil {
				params.InstanceID = target
			}

			if input.State != "" {
				state := client.WorkflowRunState(input.State)
				params.State = &state
			}

			return api.ListWorkflowRuns(ctx, space, params)
		case "datastore":
			params := &client.ListDatastoresParams{Limit: limit, Cursor: cursor}

			if scope != nil {
				filter := client.ScopeFilter(*scope)
				params.ScopeID = &filter
			}

			return api.ListDatastores(ctx, space, params)
		case "instanceMigration":
			params := &client.ListInstanceMigrationsParams{Limit: limit, Cursor: cursor}

			if target != nil {
				params.InstanceID = target
			}

			if input.State != "" {
				state := client.InstanceMigrationState(input.State)
				params.State = &state
			}

			return api.ListInstanceMigrations(ctx, space, params)
		case "importSource":
			return api.ListImportSources(ctx, space)
		case "bulkOperation":
			return api.ListBulkOperations(ctx, space, &client.ListBulkOperationsParams{Limit: limit, Cursor: cursor})
		default:
			params := &client.ListProposalsParams{Limit: limit, Cursor: cursor}

			if input.State != "" {
				state := client.ProposalState(input.State)

				params.State = &state
			}

			return api.ListProposals(ctx, space, params)
		}
	}, keep, nil
}

func (link *bridge) inspect(ctx context.Context, input inspectInput) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}
	api := link.api

	if input.Kind == "workspace" {
		space, err := link.workspace(ctx, input.Reference)

		if err != nil {
			return result, err
		}

		result.Record, err = record(api.GetWorkspace(ctx, space))

		return result, err
	}

	space, err := link.workspace(ctx, input.Workspace)

	if err != nil {
		return result, err
	}

	if input.Kind == "scope" || input.Kind == "application" {
		scope, err := link.scope(ctx, space, input.Reference)

		if err != nil {
			return result, err
		}

		result.Record, err = record(api.GetScope(ctx, space, scope))

		if err != nil || input.Kind == "scope" {
			return result, err
		}

		result.Related, err = record(api.ListTargets(ctx, space, &client.ListTargetsParams{ApplicationID: &scope}))

		return result, err
	}

	if input.Kind == "revision" {
		number, err := strconv.ParseInt(input.Reference, 10, 64)

		if err != nil {
			return result, invalid("A revision is named by its number.")
		}

		result.Record, err = record(api.GetRevision(ctx, space, number))

		return result, err
	}

	found, err := identifier(input.Kind, input.Reference)

	if err != nil {
		return result, err
	}

	switch input.Kind {
	case "instance":
		result.Record, err = record(api.GetInstance(ctx, space, found))

		if err == nil {
			result.Related, err = record(api.GetInstanceMetrics(ctx, space, found))

			withoutHistory(result.Related)
		}
	case "agent":
		result.Record, err = record(api.GetAgent(ctx, space, found))
	case "release":
		result.Record, err = record(api.GetRelease(ctx, space, found))
	case "operation":
		result.Record, err = record(api.GetOperation(ctx, space, found))
	case "draft":
		result.Record, err = record(api.GetDraft(ctx, space, found))

		if err == nil {
			result.Related, err = record(api.ListChanges(ctx, space, found, &client.ListChangesParams{}))
		}
	case "backup":
		result.Record, err = record(api.GetBackup(ctx, space, found))
	case "backupPolicy":
		result.Record, err = record(api.GetBackupPolicy(ctx, space, found))
	case "workflow":
		result.Record, err = record(api.GetWorkflow(ctx, space, found))

		if err == nil {
			result.Related, err = record(api.ListWorkflowSchedules(ctx, space, found))
		}
	case "workflowRun":
		result.Record, err = record(api.GetWorkflowRun(ctx, space, found))
	case "datastore":
		result.Record, err = record(api.GetDatastore(ctx, space, found))

		if err == nil {
			result.Related, err = record(api.ListDatastoreOutputs(ctx, space, found))
		}
	case "instanceMigration":
		result.Record, err = record(api.GetInstanceMigration(ctx, space, found))
	case "bulkOperation":
		result.Record, err = record(api.GetBulkOperation(ctx, space, found))

		if err == nil {
			result.Related, err = record(api.ListBulkResults(ctx, space, found, &client.ListBulkResultsParams{}))
		}
	default:
		result.Record, err = record(api.GetDeployment(ctx, space, found))

		if err == nil && result.Record["state"] == "awaiting_approval" {
			result.Next = awaiting
			result.Related, err = record(api.GetDeploymentApproval(ctx, space, found))
		}
	}

	return result, err
}

// withoutHistory keeps the latest metrics. Their history would fill the result.
func withoutHistory(related map[string]any) {
	items, _ := related["items"].([]any)

	for _, item := range items {
		if metric, ok := item.(map[string]any); ok {
			delete(metric, "points")
		}
	}
}
