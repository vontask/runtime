package updates

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"runtime"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/update"
)

// choices is what a person or the policy asks for.
type choices struct {
	version   *string
	selection *generated.UpdateSelection
	workspace *uuid.UUID
	agents    *[]uuid.UUID
	snapshot  *generated.UpdateSnapshot
}

// plan is what a run with these choices would do.
type plan struct {
	generated.UpdatePlan

	// targets are the chosen agents with an older version. Whether each is connected is decided when its turn comes.
	targets []machine
}

// PreviewUpdate shows the outcome of an update without changing anything.
func (handler *Handler) PreviewUpdate(w http.ResponseWriter, r *http.Request) {
	administer(w, r, http.StatusOK, func(ctx context.Context) (generated.UpdatePlan, error) {
		var body generated.UpdatePreviewRequest

		if err := httpapi.Decode(r, &body); err != nil {
			return generated.UpdatePlan{}, err
		}

		found, err := handler.load(ctx, handler.pool)

		if err != nil {
			return generated.UpdatePlan{}, err
		}

		made, err := handler.devise(ctx, handler.pool, found, choices{
			version: body.Version, selection: body.Selection, workspace: body.WorkspaceID, agents: body.AgentIds,
			snapshot: body.Snapshot,
		})

		if err != nil {
			return generated.UpdatePlan{}, err
		}

		active, err := findRun(ctx, handler.pool, "r.finished_at IS NULL")

		if active != nil {
			made.Blockers = append(made.Blockers, generated.UpdateNotice{
				Code: "update_active", Message: "Another run has not ended.",
			})
		}

		if err != nil {
			return generated.UpdatePlan{}, err
		}

		details := map[string]any{
			"from": made.FromVersion, "to": made.ToVersion, "selection": made.Selection, "blockers": len(made.Blockers),
		}

		return made.UpdatePlan, database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
			return record(ctx, tx, "update.previewed", uuid.Nil, details)
		})
	})
}

// devise decides everything that a run would do. It ignores a run that is active.
func (handler *Handler) devise(
	ctx context.Context, source database.Source, found *estate, wish choices,
) (*plan, error) {
	made := &plan{UpdatePlan: generated.UpdatePlan{
		FromVersion: found.current, Selection: generated.UpdateSelectAll, Snapshot: generated.UpdateSnapshotAutomatic,
		Blockers: []generated.UpdateNotice{}, Warnings: []generated.UpdateNotice{},
		Assurances: []generated.UpdateAssurance{},
	}}

	if wish.selection != nil {
		made.Selection = *wish.selection
	}

	if wish.snapshot != nil {
		made.Snapshot = *wish.snapshot
	}

	release, err := choose(found, wish, made.Selection)

	if err != nil {
		return nil, err
	}

	made.ToVersion = release.version
	made.ServerChanges = made.Selection != generated.UpdateSelectAgents && release.version != found.current

	var pending []int64

	if made.ServerChanges {
		pending, err = handler.weigh(ctx, source, found, release, made)

		if err != nil {
			return nil, err
		}
	} else if release.manifest == nil {
		made.Blockers = append(made.Blockers, generated.UpdateNotice{Code: "release_refused", Message: *release.refusal})
	}

	if made.Selection != generated.UpdateSelectServer {
		if err := made.gather(found, wish); err != nil {
			return nil, err
		}
	}

	if !made.ServerChanges && made.Agents == 0 {
		made.Blockers = append(made.Blockers, generated.UpdateNotice{
			Code: "nothing_to_update", Message: "No chosen component can be replaced with this version now.",
		})
	}

	made.Batches = (made.Agents + found.settings.BatchSize - 1) / found.settings.BatchSize

	made.assure()

	return made, made.seal(release, pending)
}

func choose(found *estate, wish choices, selection generated.UpdateSelection) (*publication, error) {
	version := found.current

	switch {
	case wish.version != nil:
		version = *wish.version
	case selection != generated.UpdateSelectAgents:
		available := found.available()

		if available == nil {
			return nil, fault.Conflict("nothing_to_update", "No release is available for this installation.")
		}

		version = available.version
	}

	if selection == generated.UpdateSelectAgents && version != found.current {
		return nil, fault.Invalid("Agents are updated only to the version of the running Runtime server.")
	}

	release := found.find(version)

	if release == nil {
		return nil, fault.Missing("release")
	}

	return release, nil
}

// weigh adds what prevents the replacement of the server, and returns the migrations that it would run.
func (handler *Handler) weigh(
	ctx context.Context, source database.Source, found *estate, release *publication, made *plan,
) ([]int64, error) {
	block := func(notice *generated.UpdateNotice) {
		if notice != nil {
			made.Blockers = append(made.Blockers, *notice)
		}
	}

	state, reason := found.classify(*release)

	if state == generated.UpdateReleaseOlder {
		reason = &generated.UpdateNotice{
			Code: "downgrade_unsupported", Message: "Runtime never installs a version below the installed one.",
		}
	}

	block(reason)
	block(found.unattended())

	if found.servers > 1 {
		block(new(severalServers()))
	}

	if release.manifest == nil {
		return nil, nil
	}

	if kind := found.updater.Kind; kind != nil && !available(release.manifest, *kind) {
		block(&generated.UpdateNotice{
			Code: "artifact_missing", Message: "The release has nothing for the system of the Runtime server.",
		})
	}

	pending := release.manifest.Pending(found.applied)
	made.PendingMigrations = len(pending)

	if len(pending) == 0 {
		return pending, nil
	}

	made.Warnings = append(made.Warnings, generated.UpdateNotice{
		Code:    "migrations_final",
		Message: "Once the new version has been kept, returning to the old one needs a backup and loses later changes.",
	})

	if made.Snapshot == generated.UpdateSnapshotExternal {
		made.Warnings = append(made.Warnings, generated.UpdateNotice{
			Code:    "external_backup",
			Message: "If a migration or the new version fails, a person has to restore the backup that you vouch for.",
		})

		return pending, nil
	}

	size, copyable, err := database.Measure(ctx, source)

	if err != nil {
		return nil, err
	}

	made.DatabaseBytes = &size

	if !copyable {
		block(&generated.UpdateNotice{
			Code: "snapshot_unavailable",
			Message: "The role of the Runtime server needs CREATEDB and ownership of its database to copy it. Grant " +
				"them, or take a backup yourself and choose an external one.",
		})
	}

	return pending, nil
}

func available(manifest *update.Manifest, kind generated.UpdaterKind) bool {
	if kind == generated.UpdaterDocker {
		_, err := manifest.FindImage(update.ServerImage)

		return err == nil
	}

	_, err := manifest.FindArchive(runtime.GOOS, runtime.GOARCH)

	return err == nil
}

// gather sorts the chosen agents into those that are replaced and those that are left out.
func (plan *plan) gather(found *estate, wish choices) error {
	wanted := make(map[uuid.UUID]bool)

	if wish.agents != nil {
		for _, id := range *wish.agents {
			wanted[id] = true
		}
	}

	for _, machine := range found.machines {
		named := wish.agents == nil || wanted[machine.id]

		if !named || (wish.workspace != nil && machine.workspace != *wish.workspace) {
			continue
		}

		delete(wanted, machine.id)

		if machine.standing(plan.ToVersion) != generated.UpdateStandingBehind {
			plan.SkippedAgents++

			continue
		}

		plan.targets = append(plan.targets, machine)

		if machine.obstacle(found.now) == nil {
			plan.Agents++
		} else {
			plan.SkippedAgents++
		}
	}

	if len(wanted) > 0 {
		return fault.Missing("agent")
	}

	if left := len(plan.targets) - plan.Agents; left > 0 {
		plan.Warnings = append(plan.Warnings, generated.UpdateNotice{
			Code: "agents_skipped", Count: &left,
			Message: "These agents are offline or have no working updater. They keep their version.",
		})
	}

	plan.arrange()

	return nil
}

// obstacle says why an agent cannot be replaced now, or returns nil.
func (machine machine) obstacle(now time.Time) *generated.UpdateNotice {
	if !machine.reachable(now) {
		return &generated.UpdateNotice{Code: "agent_offline", Message: "The agent was offline when its turn came."}
	}

	state := machine.describeUpdater(now).State

	if state == generated.UpdaterMissing || state == generated.UpdaterSilent {
		return &generated.UpdateNotice{
			Code: "updater_missing", Message: "The agent has no working updater, so it has to be updated by hand.",
		}
	}

	return nil
}

// arrange puts one agent of each platform first, so that a fault of one platform is found early.
func (plan *plan) arrange() {
	seen := make(map[string]bool)

	var first, rest []machine

	for _, machine := range plan.targets {
		platform := ""

		if machine.platform != nil {
			platform = *machine.platform
		}

		if seen[platform] {
			rest = append(rest, machine)
		} else {
			first = append(first, machine)
		}

		seen[platform] = true
	}

	plan.targets = append(first, rest...)
}

// assure says for each stage who undoes a failure.
func (plan *plan) assure() {
	add := func(stage generated.UpdateStage, automatic bool, message string) {
		plan.Assurances = append(plan.Assurances, generated.UpdateAssurance{
			Stage: stage, Automatic: automatic, Message: message,
		})
	}

	add(generated.UpdateStageStaging, true,
		"If the release cannot be downloaded or verified, nothing changes and the installed version keeps running.")

	if plan.ServerChanges {
		switch {
		case plan.PendingMigrations == 0:
			add(generated.UpdateStageChecking, true,
				"If the new version does not work, the previous one returns. The database stays as it is.")
		case plan.Snapshot == generated.UpdateSnapshotAutomatic:
			add(generated.UpdateStageMigrating, true,
				"If a migration fails, the copy of the database and the previous version return.")
			add(generated.UpdateStageChecking, true,
				"If the new version does not work, the copy of the database and the previous version return.")
		default:
			add(generated.UpdateStageMigrating, false,
				"If a migration fails, a person has to restore the backup before the previous version can start.")
			add(generated.UpdateStageChecking, false,
				"If the new version does not work, a person has to restore the backup before the previous one can start.")
		}

		add(generated.UpdateStageCommitted, false,
			"A fault that appears after the new version was kept needs a later release, or a backup and a person.")
	}

	if len(plan.targets) > 0 {
		add(generated.UpdateStageAgents, true,
			"An agent whose new version does not work returns to the previous one. Applications keep running.")
	}
}

// seal derives the digest from what a person approves. Whether an agent is connected at this moment is not part of it.
func (plan *plan) seal(release *publication, pending []int64) error {
	targets := make([]string, 0, len(plan.targets))

	for _, machine := range plan.targets {
		targets = append(targets, machine.id.String())
	}

	slices.Sort(targets)

	content, err := json.Marshal(map[string]any{
		"from": plan.FromVersion, "to": plan.ToVersion, "manifest": release.manifest, "selection": plan.Selection,
		"snapshot": plan.Snapshot, "pending": pending, "server": plan.ServerChanges, "agents": targets,
		"assurances": plan.Assurances,
	})

	if err != nil {
		return fmt.Errorf("encode plan: %w", err)
	}

	plan.Digest = update.Digest(content)

	return nil
}

// elect returns what the automatic policy would start, or nil. It never repeats a version that has failed or that
// somebody has cancelled.
func (handler *Handler) elect(ctx context.Context, source database.Source, found *estate) (*plan, error) {
	const tried = `
		SELECT EXISTS (
			SELECT FROM update_runs
			WHERE to_version = $1 AND selection <> 'agents' AND state IN ('failed', 'cancelled')
		)`

	release := found.admitted()

	if release == nil {
		return nil, nil
	}

	var settled bool

	if err := source.QueryRow(ctx, tried, release.version).Scan(&settled); err != nil {
		return nil, fmt.Errorf("find earlier runs: %w", err)
	}

	if settled {
		return nil, nil
	}

	made, err := handler.devise(ctx, source, found, choices{version: &release.version})

	if err != nil || len(made.Blockers) > 0 {
		return nil, err
	}

	return made, nil
}
