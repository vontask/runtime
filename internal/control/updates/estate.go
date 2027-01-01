package updates

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/update"
	"github.com/vontask/runtime/internal/update/trust"
)

const (
	// patience is how long an agent may say nothing about its updater. It asks every 30 seconds.
	patience = 2 * time.Minute

	// staleness is how old the last successful check may be before the overview warns about it.
	staleness = 3 * 24 * time.Hour

	// versionLimit bounds the versions that the overview counts.
	versionLimit = 20
)

// estate is everything that decides what can be updated, read at one time.
type estate struct {
	now      time.Time
	current  string
	settings generated.UpdateSettings
	calendar calendar
	check    check
	releases []publication
	machines []machine
	servers  int
	applied  []int64

	// updater is that of the server.
	updater generated.Updater
}

// check is how the last looks for releases ended.
type check struct {
	attempted *time.Time
	succeeded *time.Time
	code      *string
	message   *string
	announced *string
}

// publication is a release as the last check found it. One without a manifest was refused.
type publication struct {
	version   string
	parsed    update.Version
	published time.Time
	notes     string
	manifest  *update.Manifest
	signature *trust.Signature
	refusal   *string
}

// machine is an agent that is not revoked.
type machine struct {
	id        uuid.UUID
	name      string
	workspace uuid.UUID
	tenant    string
	build     *string
	platform  *string
	protocol  *int
	reported  *time.Time

	// kind is nil for an agent that has no updater.
	kind    *string
	updater *string
	busy    *bool
	silent  *bool
	heard   *time.Time
}

func (handler *Handler) load(ctx context.Context, source database.Source) (*estate, error) {
	const inspect = `
		SELECT clock_timestamp(), (SELECT count(*) FROM server_replicas WHERE seen_at > now() - interval '1 minute'),
			attempted_at, succeeded_at, failure_code, failure_message, announced
		FROM update_checks`

	found := &estate{current: handler.options.Version, updater: handler.describeUpdater()}

	err := source.QueryRow(ctx, inspect).Scan(
		&found.now, &found.servers, &found.check.attempted, &found.check.succeeded, &found.check.code,
		&found.check.message, &found.check.announced,
	)

	if err != nil {
		return nil, fmt.Errorf("read the last check for updates: %w", err)
	}

	found.settings, found.calendar, err = loadSettings(ctx, source, found.now)

	if err != nil {
		return nil, err
	}

	if found.releases, err = loadReleases(ctx, source); err != nil {
		return nil, err
	}

	if found.machines, err = loadMachines(ctx, source); err != nil {
		return nil, err
	}

	if found.applied, err = database.Applied(ctx, source); err != nil {
		return nil, err
	}

	return found, nil
}

func loadReleases(ctx context.Context, source database.Source) ([]publication, error) {
	const statement = `
		SELECT version, published_at, notes_url, manifest, signature, refusal FROM update_releases`

	rows, err := source.Query(ctx, statement)

	if err != nil {
		return nil, fmt.Errorf("read releases: %w", err)
	}

	releases, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (publication, error) {
		var item publication
		var manifest, signature []byte

		err := row.Scan(&item.version, &item.published, &item.notes, &manifest, &signature, &item.refusal)

		if err != nil {
			return item, err
		}

		if item.parsed, err = update.ParseVersion(item.version); err != nil {
			return item, err
		}

		if manifest != nil {
			err = errors.Join(json.Unmarshal(manifest, &item.manifest), json.Unmarshal(signature, &item.signature))
		}

		return item, err
	})

	if err != nil {
		return nil, fmt.Errorf("read releases: %w", err)
	}

	slices.SortFunc(releases, func(first, second publication) int { return second.parsed.Compare(first.parsed) })

	return releases, nil
}

func loadMachines(ctx context.Context, source database.Source) ([]machine, error) {
	const statement = `
		SELECT a.id, a.name, a.workspace_id, w.name, a.build, a.platform, a.protocol, a.reported_at, u.kind, u.version,
			u.busy, u.silent, u.heard_at
		FROM agents a JOIN workspaces w ON w.id = a.workspace_id LEFT JOIN agent_updaters u ON u.agent_id = a.id
		WHERE a.revoked_at IS NULL ORDER BY w.name, a.name, a.id`

	rows, err := source.Query(ctx, statement)

	if err != nil {
		return nil, fmt.Errorf("read agents: %w", err)
	}

	machines, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (machine, error) {
		var item machine

		err := row.Scan(
			&item.id, &item.name, &item.workspace, &item.tenant, &item.build, &item.platform, &item.protocol,
			&item.reported, &item.kind, &item.updater, &item.busy, &item.silent, &item.heard,
		)

		return item, err
	})

	if err != nil {
		return nil, fmt.Errorf("read agents: %w", err)
	}

	return machines, nil
}

// fresh reports whether the agent is connected.
func (machine machine) fresh(now time.Time) bool {
	return machine.reported != nil && machine.reported.After(now.Add(-protocol.ReportDeadline))
}

// reachable reports whether an order would reach the agent. An agent that speaks a refused protocol cannot report, but
// still asks about updates.
func (machine machine) reachable(now time.Time) bool {
	return machine.fresh(now) || (machine.heard != nil && machine.heard.After(now.Add(-patience)))
}

func (machine machine) compatible() bool {
	return machine.protocol == nil || protocol.Accepts(*machine.protocol)
}

func (machine machine) state(now time.Time) generated.AgentState {
	switch {
	case !machine.compatible():
		return generated.AgentStateIncompatible
	case machine.fresh(now):
		return generated.AgentStateOnline
	default:
		return generated.AgentStateOffline
	}
}

func (machine machine) describeUpdater(now time.Time) generated.Updater {
	if machine.kind == nil {
		return generated.Updater{State: generated.UpdaterMissing}
	}

	described := generated.Updater{
		State: generated.UpdaterReady, Kind: new(generated.UpdaterKind(*machine.kind)), Version: machine.updater,
		ReportedAt: machine.heard,
	}

	switch {
	case *machine.silent || machine.heard.Before(now.Add(-patience)):
		described.State = generated.UpdaterSilent
	case *machine.busy:
		described.State = generated.UpdaterBusy
	}

	return described
}

// standing compares the agent with a version.
func (machine machine) standing(version string) generated.UpdateStanding {
	if machine.build == nil {
		return generated.UpdateStandingUnknown
	}

	if *machine.build == version {
		return generated.UpdateStandingCurrent
	}

	own, err := update.ParseVersion(*machine.build)
	other, failure := update.ParseVersion(version)

	if err != nil || failure != nil {
		return generated.UpdateStandingUnknown
	}

	if own.Compare(other) < 0 {
		return generated.UpdateStandingBehind
	}

	return generated.UpdateStandingAhead
}

func (estate *estate) summarise() generated.UpdateAgentSummary {
	summary := generated.UpdateAgentSummary{Total: len(estate.machines), Versions: []generated.UpdateVersionCount{}}
	counts := make(map[string]int)

	for _, machine := range estate.machines {
		switch machine.standing(estate.current) {
		case generated.UpdateStandingCurrent:
			summary.Current++
		case generated.UpdateStandingBehind:
			summary.Behind++
		case generated.UpdateStandingAhead:
			summary.Ahead++
		default:
			summary.Unknown++
		}

		switch machine.state(estate.now) {
		case generated.AgentStateIncompatible:
			summary.Incompatible++
		case generated.AgentStateOffline:
			summary.Offline++
		}

		if state := machine.describeUpdater(estate.now).State; state != generated.UpdaterReady &&
			state != generated.UpdaterBusy {
			summary.Unmanaged++
		}

		if machine.build != nil {
			counts[*machine.build]++
		}
	}

	versions := slices.SortedFunc(maps.Keys(counts), func(first, second string) int {
		return cmp.Or(cmp.Compare(counts[second], counts[first]), cmp.Compare(first, second))
	})

	for _, version := range versions[:min(len(versions), versionLimit)] {
		summary.Versions = append(summary.Versions, generated.UpdateVersionCount{Version: version, Agents: counts[version]})
	}

	return summary
}

// stranded counts agents whose protocol a server with this range would refuse.
func (estate *estate) stranded(accepted update.Protocol) int {
	count := 0

	for _, machine := range estate.machines {
		if machine.protocol != nil && (*machine.protocol < accepted.Minimum || *machine.protocol > accepted.Maximum) {
			count++
		}
	}

	return count
}

func (estate *estate) notices() []generated.UpdateNotice {
	notices := []generated.UpdateNotice{}
	summary := estate.summarise()

	if notice := estate.unattended(); notice != nil {
		notices = append(notices, *notice)
	}

	if estate.servers > 1 {
		notices = append(notices, severalServers())
	}

	if summary.Incompatible > 0 {
		notices = append(notices, generated.UpdateNotice{
			Code: "agents_incompatible", Count: new(summary.Incompatible),
			Message: "The control plane refuses the protocol of these agents until they are updated.",
		})
	}

	if summary.Unmanaged > 0 {
		notices = append(notices, generated.UpdateNotice{
			Code: "agents_unmanaged", Count: new(summary.Unmanaged),
			Message: "These agents have no working updater, so they have to be updated by hand.",
		})
	}

	if last := estate.check.succeeded; last != nil && estate.now.Sub(*last) > staleness {
		notices = append(notices, generated.UpdateNotice{
			Code: "check_outdated", Message: "No check for releases has succeeded for more than three days.",
		})
	}

	if notice := estate.rejected(); notice != nil {
		notices = append(notices, *notice)
	}

	return notices
}

// rejected names the newest release that would have been offered had it passed verification. Without it such a release
// looks like one that was never published.
func (estate *estate) rejected() *generated.UpdateNotice {
	for _, release := range estate.releases {
		version := release.parsed.String()
		wanted := update.Channel(estate.settings.Channel).Offers(release.parsed.Channel())

		if pin := estate.settings.Pin; pin != nil {
			wanted = version == pin.Version
		}

		current, err := update.ParseVersion(estate.current)

		if release.manifest != nil || !wanted || err != nil || release.parsed.Compare(current) <= 0 {
			continue
		}

		return &generated.UpdateNotice{
			Code: "release_refused",
			Message: "Version " + version + " is not offered. " + *release.refusal +
				" Nothing was changed. Do not install it by hand. The log of the control plane names the failed check.",
		}
	}

	return nil
}

func severalServers() generated.UpdateNotice {
	return generated.UpdateNotice{
		Code: "several_servers", Message: "More than one control-plane server runs, and they have to be updated by hand.",
	}
}

// unattended says why the server itself cannot be replaced, or returns nil.
func (estate *estate) unattended() *generated.UpdateNotice {
	switch estate.updater.State {
	case generated.UpdaterMissing:
		return &generated.UpdateNotice{
			Code: "updater_missing", Message: "The control plane was installed without an updater.",
		}
	case generated.UpdaterSilent:
		return &generated.UpdateNotice{
			Code: "updater_missing", Message: "The updater of the control plane has stopped reporting.",
		}
	default:
		return nil
	}
}

// classify says whether the installation can move to a release directly.
func (estate *estate) classify(release publication) (generated.UpdateReleaseState, *generated.UpdateNotice) {
	if release.manifest == nil {
		return generated.UpdateReleaseRefused, &generated.UpdateNotice{Code: "release_refused", Message: *release.refusal}
	}

	if release.version == estate.current {
		return generated.UpdateReleaseInstalled, nil
	}

	err := release.manifest.Fits(estate.current)

	switch {
	case errors.Is(err, update.ErrOlder):
		return generated.UpdateReleaseOlder, nil
	case errors.Is(err, update.ErrSource):
		return generated.UpdateReleaseBlocked, &generated.UpdateNotice{
			Code:    "source_too_old",
			Message: "Update to version " + release.manifest.MinimumSource + " or a later one first.",
		}
	case err != nil:
		return generated.UpdateReleaseBlocked, &generated.UpdateNotice{
			Code: "development_build", Message: "The running version is no release, so it is never updated.",
		}
	}

	if count := estate.stranded(release.manifest.Protocol); count > 0 {
		return generated.UpdateReleaseBlocked, &generated.UpdateNotice{
			Code: "agents_incompatible", Count: &count,
			Message: "The release refuses the protocol of these agents. Update them first, or revoke those that are gone.",
		}
	}

	return generated.UpdateReleaseApplicable, nil
}

func (estate *estate) describe(release publication) generated.UpdateRelease {
	state, reason := estate.classify(release)

	described := generated.UpdateRelease{
		Version: release.version, Channel: generated.UpdateChannel(release.parsed.Channel()), State: state,
		Reason: reason, PublishedAt: release.published.UTC(),
	}

	if release.notes != "" {
		described.NotesURL = &release.notes
	}

	return described
}

func (estate *estate) find(version string) *publication {
	for index := range estate.releases {
		if estate.releases[index].version == version {
			return &estate.releases[index]
		}
	}

	return nil
}

// candidates returns what the installation may move to, the highest version first. A pin leaves only its own version.
func (estate *estate) candidates() []publication {
	var fitting []publication

	for _, release := range estate.releases {
		wanted := update.Channel(estate.settings.Channel).Offers(release.parsed.Channel())

		if pin := estate.settings.Pin; pin != nil {
			wanted = release.version == pin.Version
		}

		if state, _ := estate.classify(release); wanted && state == generated.UpdateReleaseApplicable {
			fitting = append(fitting, release)
		}
	}

	return fitting
}

func (estate *estate) available() *publication {
	if fitting := estate.candidates(); len(fitting) > 0 {
		return &fitting[0]
	}

	return nil
}

// admitted returns what the automatic policy would install. A pin names a version outright, so only off prevents it.
func (estate *estate) admitted() *publication {
	installed, err := update.ParseVersion(estate.current)

	if err != nil || estate.settings.Automatic == generated.UpdateOff {
		return nil
	}

	for _, release := range estate.candidates() {
		if estate.settings.Pin != nil || update.Policy(estate.settings.Automatic).Admits(installed, release.parsed) {
			return &release
		}
	}

	return nil
}
