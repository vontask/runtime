package mcp

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/vontask/runtime/internal/client"
)

const (
	waitDefault = 30
	waitCeiling = 600

	pollDelay   = 500 * time.Millisecond
	pollCeiling = 5 * time.Second

	awaiting = "A policy requires approval before this deployment starts. A reviewer reads it with inspect and " +
		"approves it with decide, then someone allowed to deploy starts it with control. Do not try another route."
)

var settled = []string{"succeeded", "failed", "cancelled", "awaiting_approval"}

type deployInput struct {
	Application string `json:"application" jsonschema:"application path or ID"`
	Environment string `json:"environment" jsonschema:"environment slug or ID"`

	Workspace string `json:"workspace,omitempty" jsonschema:"workspace slug or ID"`
	Release   string `json:"release,omitempty" jsonschema:"existing release ID to deploy"`
	Revision  int64  `json:"revision,omitempty" jsonschema:"revision to release, default latest"`
	Key       string `json:"idempotencyKey,omitempty" jsonschema:"repeat the same request safely"`

	Live  bool   `json:"live,omitempty" jsonschema:"replace files while the application keeps running"`
	Hooks string `json:"changeHooks,omitempty" jsonschema:"skip, automatic, or deferred, instead of the configured mode"`
}

type rollbackInput struct {
	Application string `json:"application" jsonschema:"application path or ID"`
	Environment string `json:"environment" jsonschema:"environment slug or ID"`

	Workspace string `json:"workspace,omitempty" jsonschema:"workspace slug or ID"`
	Release   string `json:"release,omitempty" jsonschema:"release ID, default the previous successful one"`
	Key       string `json:"idempotencyKey,omitempty" jsonschema:"repeat the same request safely"`
}

type followInput struct {
	Kind      string `json:"kind" jsonschema:"what to follow"`
	Reference string `json:"id" jsonschema:"deployment or operation ID"`
	Workspace string `json:"workspace,omitempty" jsonschema:"workspace slug or ID"`
	Wait      int    `json:"waitSeconds,omitempty" jsonschema:"longest wait, default 30, at most 600"`
}

type controlInput struct {
	Kind      string `json:"kind" jsonschema:"what to act on"`
	Reference string `json:"id" jsonschema:"deployment or instance ID, or application path or ID"`
	Action    string `json:"action" jsonschema:"deployment: start or cancel. instance: start, stop, restart, or run-hooks. application: restart"`

	Others      []string `json:"others,omitempty" jsonschema:"up to 99 further instance IDs that take the same action at once"`
	Environment string   `json:"environment,omitempty" jsonschema:"environment slug or ID, needed for an application"`
	Workspace   string   `json:"workspace,omitempty" jsonschema:"workspace slug or ID"`
	Key         string   `json:"idempotencyKey,omitempty" jsonschema:"repeat an instance command or application restart safely"`

	Select string   `json:"hooks,omitempty" jsonschema:"run-hooks: pending (default), matched, or named change hooks"`
	Names  []string `json:"hookNames,omitempty" jsonschema:"run-hooks: the change hooks to run, with hooks named"`
}

func (link *bridge) deployment() {
	register(link, "follow",
		"Wait for a deployment, operation, backup, restore, or workflow run to finish, reporting progress. Returns "+
			"the current state if it is still running when the wait ends.",
		reads, choices[followInput](map[string][]string{
			"kind": {"deployment", "operation", "backup", "restore", "workflowRun"},
		}), link.follow)

	register(link, "deploy", "Release a revision of an application and roll it out to an environment.",
		replaces, nil, bounded(link, link.deploy))

	register(link, "rollback", "Deploy an earlier release again. It passes the same policy checks as a deployment.",
		replaces, nil, bounded(link, link.rollback))

	register(link, "control",
		"Start an approved deployment or cancel one, start, stop, or restart instances, run their change hooks, or "+
			"restart an application a few instances at a time so that it stays available.",
		replaces, choices[controlInput](map[string][]string{
			"kind":   {"deployment", "instance", "application"},
			"action": {"start", "stop", "restart", "cancel", "run-hooks"},
		}), bounded(link, link.control))
}

func (link *bridge) follow(ctx context.Context, request *sdk.CallToolRequest, input followInput) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}

	seconds := input.Wait

	if seconds <= 0 {
		seconds = waitDefault
	}

	wait := time.Duration(min(seconds, waitCeiling)) * time.Second

	limited, cancel := context.WithTimeout(ctx, link.options.Timeout+wait)

	defer cancel()

	space, found, err := link.target(limited, input.Workspace, input.Kind, input.Reference)

	if err != nil {
		return result, err
	}

	deadline := time.Now().Add(wait)
	token := request.Params.GetProgressToken()
	delay := pollDelay

	for attempt := 1; ; attempt++ {
		switch input.Kind {
		case "operation":
			result.Record, err = record(link.api.GetOperation(limited, space, found))
		case "deployment":
			result.Record, err = record(link.api.GetDeployment(limited, space, found))
		case "backup":
			result.Record, err = record(link.api.GetBackup(limited, space, found))
		case "restore":
			result.Record, err = record(link.api.GetRestore(limited, space, found))
		default:
			result.Record, err = record(link.api.GetWorkflowRun(limited, space, found))
		}

		if err != nil {
			return result, err
		}

		state, _ := result.Record["state"].(string)

		if finished(input.Kind, state) {
			if state == "awaiting_approval" {
				result.Next = awaiting
			}

			if input.Kind == "restore" && state == "restored" {
				result.Next = "Restore replaced the data. Accept it with manage_backup action accept to remove the replaced data."
			}

			return result, nil
		}

		if !time.Now().Before(deadline) {
			result.Next = "Still " + state + ". Call follow again to keep waiting."

			return result, nil
		}

		if token != nil {
			// A client that stops listening does not end the wait.
			_ = request.Session.NotifyProgress(limited, &sdk.ProgressNotificationParams{
				ProgressToken: token, Progress: float64(attempt), Message: state,
			})
		}

		select {
		case <-limited.Done():
			return result, limited.Err()
		case <-time.After(min(delay, time.Until(deadline))):
		}

		delay = min(delay*2, pollCeiling)
	}
}

// launch creates the deployment and says what is outstanding.
func (link *bridge) launch(
	ctx context.Context,
	space uuid.UUID,
	body client.DeploymentCreate,
	key string,
) (report, error) {
	result := report{Record: map[string]any{}, Related: map[string]any{"idempotencyKey": key}, Notice: notice}

	params := &client.CreateDeploymentParams{IdempotencyKey: &key}

	var err error

	result.Record, err = record(link.api.CreateDeployment(ctx, space, params, body))

	if err != nil {
		return result, err
	}

	return result.await(), nil
}

func (link *bridge) deploy(ctx context.Context, input deployInput) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}

	if input.Release != "" && input.Revision > 0 {
		return result, invalid("Give a release or a revision, not both.")
	}

	var body client.DeploymentCreate

	if input.Live {
		body.Live = &input.Live
	}

	if input.Hooks != "" {
		mode := client.ChangeHookMode(input.Hooks)

		if !mode.Valid() {
			return result, invalid("changeHooks is skip, automatic, or deferred.")
		}

		body.ChangeHooks = &mode
	}

	space, err := link.workspace(ctx, input.Workspace)

	if err != nil {
		return result, err
	}

	scope, stage, err := link.pair(ctx, space, input.Application, input.Environment)

	if err != nil {
		return result, err
	}

	key := input.Key

	if key == "" {
		key = uuid.NewString()
	}

	if input.Release == "" {
		requested := client.ReleaseDeploymentCreate{
			ApplicationID: scope, EnvironmentID: stage, Live: body.Live, ChangeHooks: body.ChangeHooks,
		}

		if input.Revision > 0 {
			requested.Revision = &input.Revision
		}

		return link.ship(ctx, space, requested, key)
	}

	body.ReleaseID, err = link.owned(ctx, space, scope, stage, input.Release)

	if err != nil {
		return result, err
	}

	return link.launch(ctx, space, body, key)
}

// ship creates the release and its deployment in one request, so a refusal leaves no release behind.
func (link *bridge) ship(
	ctx context.Context,
	space uuid.UUID,
	body client.ReleaseDeploymentCreate,
	key string,
) (report, error) {
	result := report{Record: map[string]any{}, Related: map[string]any{"idempotencyKey": key}, Notice: notice}
	params := &client.CreateReleaseDeploymentParams{IdempotencyKey: &key}

	both, err := fetch[struct {
		Deployment map[string]any `json:"deployment"`
	}](link.api.CreateReleaseDeployment(ctx, space, params, body))

	if err != nil {
		return result, err
	}

	clip(both.Deployment)

	result.Record = both.Deployment

	return result.await(), nil
}

// await says what is outstanding for a deployment that was just requested.
func (result report) await() report {
	result.Next = "Call follow with this deployment ID."

	if result.Record["state"] == "awaiting_approval" {
		result.Next = awaiting
	}

	return result
}

// owned checks that a named release belongs to the application and environment the caller meant.
func (link *bridge) owned(ctx context.Context, space, scope, stage uuid.UUID, reference string) (uuid.UUID, error) {
	release, err := identifier("release", reference)

	if err != nil {
		return uuid.Nil, err
	}

	found, err := fetch[client.Release](link.api.GetRelease(ctx, space, release))

	if err != nil {
		return uuid.Nil, err
	}

	if found.ApplicationID != scope || found.EnvironmentID != stage {
		return uuid.Nil, invalid("That release belongs to another application or environment.")
	}

	return release, nil
}

// earlier finds the most recent successfully deployed release other than the active one.
func (link *bridge) earlier(ctx context.Context, space, scope, stage uuid.UUID) (uuid.UUID, error) {
	target, err := fetch[client.Target](link.api.GetTarget(ctx, space, scope, stage))

	if err != nil {
		return uuid.Nil, err
	}

	history, err := drain[client.Deployment](func(limit *int, cursor *string) (*http.Response, error) {
		state := client.DeploymentStateSucceeded

		return link.api.ListDeployments(ctx, space, &client.ListDeploymentsParams{
			Limit: limit, Cursor: cursor, ApplicationID: &scope, EnvironmentID: &stage, State: &state,
		})
	})

	if err != nil {
		return uuid.Nil, err
	}

	active := target.ActiveReleaseID

	for _, item := range history {
		if active == nil || item.ReleaseID != *active {
			return item.ReleaseID, nil
		}
	}

	return uuid.Nil, &refusal{
		Code: "not_found", Message: "There is no earlier successful release.", Next: "Name a release to roll back to.",
	}
}

func (link *bridge) rollback(ctx context.Context, input rollbackInput) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}

	space, err := link.workspace(ctx, input.Workspace)

	if err != nil {
		return result, err
	}

	scope, stage, err := link.pair(ctx, space, input.Application, input.Environment)

	if err != nil {
		return result, err
	}

	var release uuid.UUID

	if input.Release != "" {
		release, err = link.owned(ctx, space, scope, stage, input.Release)
	} else {
		release, err = link.earlier(ctx, space, scope, stage)
	}

	if err != nil {
		return result, err
	}

	key := input.Key

	if key == "" {
		key = uuid.NewString()
	}

	return link.launch(ctx, space, client.DeploymentCreate{ReleaseID: release}, key)
}

func (link *bridge) control(ctx context.Context, input controlInput) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}

	allowed := []string{"start", "stop", "restart"}

	switch input.Kind {
	case "instance":
		allowed = append(allowed, "run-hooks")
	case "deployment":
		allowed = []string{"start", "cancel"}
	case "application":
		allowed = []string{"restart"}
	}

	if !slices.Contains(allowed, input.Action) {
		return result, invalid("For this kind the action is one of " + strings.Join(allowed, ", ") + ".")
	}

	if len(input.Others) > 0 && input.Kind != "instance" {
		return result, invalid("Only instances can be named together.")
	}

	key := input.Key

	if key == "" {
		key = uuid.NewString()
	}

	hooks, err := input.selection()

	if err != nil {
		return result, err
	}

	if input.Kind == "application" {
		return link.restart(ctx, input, key)
	}

	space, found, err := link.target(ctx, input.Workspace, input.Kind, input.Reference)

	if err != nil {
		return result, err
	}

	switch {
	case len(input.Others) > 0:
		return link.batch(ctx, input, hooks, space, found, key)
	case input.Kind == "instance":
		params := &client.CommandInstanceParams{IdempotencyKey: &key}
		body := client.InstanceCommand{Action: client.InstanceCommandAction(input.Action), Hooks: hooks}

		result.Related = map[string]any{"idempotencyKey": key}
		result.Record, err = record(link.api.CommandInstance(ctx, space, found, params, body))
		result.Next = "Call follow with this operation ID."
	case input.Action == "start":
		result.Record, err = record(link.api.ResumeDeployment(ctx, space, found))
		result.Next = "Call follow with this deployment ID."
	default:
		result.Record, err = record(link.api.CancelDeployment(ctx, space, found))
	}

	if err != nil {
		result.Next = ""
	}

	return result, err
}

func (link *bridge) restart(ctx context.Context, input controlInput, key string) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}

	if input.Environment == "" {
		return result, invalid("Name the environment to restart the application in.")
	}

	space, err := link.workspace(ctx, input.Workspace)

	if err != nil {
		return result, err
	}

	scope, stage, err := link.pair(ctx, space, input.Reference, input.Environment)

	if err != nil {
		return result, err
	}

	params := &client.RestartTargetParams{IdempotencyKey: &key}

	result.Related = map[string]any{"idempotencyKey": key}
	result.Record, err = record(link.api.RestartTarget(ctx, space, scope, stage, params))

	if err == nil {
		result.Next = "Call follow with this deployment ID."
	}

	return result, err
}

// batch commands several instances at once. The server answers for each one.
func (link *bridge) batch(
	ctx context.Context,
	input controlInput,
	hooks *client.HookSelection,
	space uuid.UUID,
	first uuid.UUID,
	key string,
) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}
	chosen := []uuid.UUID{first}

	for _, reference := range input.Others {
		found, err := identifier("instance", reference)

		if err != nil {
			return result, err
		}

		if !slices.Contains(chosen, found) {
			chosen = append(chosen, found)
		}
	}

	params := &client.CommandInstancesParams{IdempotencyKey: &key}
	action := client.InstanceBatchAction(input.Action)
	body := client.InstanceBatch{Action: action, Hooks: hooks, InstanceIds: chosen}

	var err error

	result.Related = map[string]any{"idempotencyKey": key}
	result.Record, err = record(link.api.CommandInstances(ctx, space, params, body))

	if err == nil {
		result.Next = "Call follow with each operation ID. Items with an error were refused."
	}

	return result, err
}

// selection returns the change hooks that run-hooks runs, and refuses them with another action.
func (input controlInput) selection() (*client.HookSelection, error) {
	if input.Action != "run-hooks" {
		if input.Select != "" || len(input.Names) > 0 {
			return nil, invalid("Only run-hooks takes hooks.")
		}

		return nil, nil
	}

	chosen := client.HookSelection{Select: client.HookSelectionSelect(cmp.Or(input.Select, "pending"))}

	if len(input.Names) > 0 {
		chosen.Names = &input.Names
	}

	return &chosen, nil
}
