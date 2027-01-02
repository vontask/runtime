package panelimports

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/secrets"
	"github.com/vontask/runtime/internal/egg"
	"github.com/vontask/runtime/internal/template"
)

const (
	pollInterval = 200 * time.Millisecond

	workerSlots = 2

	importTimeout = 10 * time.Minute

	lockDuration = 2 * time.Minute

	allocationLimit = "P_SERVER_ALLOCATION_LIMIT"
)

type job struct {
	ID          uuid.UUID
	Workspace   uuid.UUID
	Connection  uuid.UUID
	Scope       uuid.UUID
	Environment uuid.UUID
	Provider    string
	Product     Product
	DryRun      bool
	HasClient   bool

	AuthorKind string

	AuthorID   *uuid.UUID
	AuthorName string
	OwnerID    *uuid.UUID
	OwnerName  string

	// Until is the end of the current lease. Nobody else writes the same value, so it also identifies the claim.
	Until time.Time
}

func (found job) context(ctx context.Context) context.Context {
	principal := access.Principal{Kind: found.AuthorKind, Name: found.AuthorName}

	if found.AuthorID != nil {
		principal.ID = *found.AuthorID
	}

	if found.OwnerID != nil {
		principal.Owner = *found.OwnerID
		principal.OwnerName = found.OwnerName
	}

	if principal.Kind == access.KindToken || principal.Kind == access.KindPlugin {
		principal.Workspace = found.Workspace
	}

	if principal.Kind == access.KindPlugin {
		principal.Activation = principal.ID
	}

	return access.Attach(ctx, principal)
}

// Run works on queued imports until the context ends.
func (handler *Handler) Run(ctx context.Context) {
	ticker := time.NewTicker(pollInterval)

	defer ticker.Stop()

	slots := make(chan struct{}, workerSlots)

	var workers sync.WaitGroup

	defer workers.Wait()

	for ctx.Err() == nil {
		for len(slots) < workerSlots {
			next, err := handler.claim(ctx)

			if err != nil && ctx.Err() == nil && handler.logger != nil {
				handler.logger.WarnContext(ctx, "Panel imports could not be claimed.", "error", err)
			}

			if next == nil {
				break
			}

			slots <- struct{}{}
			workers.Add(1)

			go func(found job) {
				defer workers.Done()
				defer func() { <-slots }()

				handler.work(ctx, found)
			}(*next)
		}

		select {
		case <-ctx.Done():
			return
		case <-handler.wake:
		case <-ticker.C:
		}
	}
}

// work keeps the lease while the import runs and records its end. A server that loses the lease stops and leaves the
// import to the one that has it.
func (handler *Handler) work(ctx context.Context, found job) {
	limited, cancel := context.WithTimeout(ctx, importTimeout)
	defer cancel()

	results := make(chan conclusion, 1)

	go func() { results <- handler.process(limited, found) }()

	ticker := time.NewTicker(lockDuration / 4)
	defer ticker.Stop()

	for {
		select {
		case result := <-results:
			if ctx.Err() != nil {
				return
			}

			if limited.Err() != nil {
				result = conclusion{
					state: generated.PanelImportFailed, code: "import_timeout",
					message: "The import did not finish in time. Retry it to continue.",
				}
			}

			handler.finish(found.context(ctx), found, result)

			return
		case <-ticker.C:
			until, err := handler.renew(ctx, found)

			if errors.Is(err, pgx.ErrNoRows) {
				cancel()
				<-results

				return
			}

			if err == nil {
				found.Until = until
			}
		}
	}
}

func (handler *Handler) renew(ctx context.Context, found job) (time.Time, error) {
	const statement = `
		UPDATE panel_imports SET locked_until = now() + make_interval(secs => $3), updated_at = now()
		WHERE id = $1 AND state = 'running' AND locked_until = $2
		RETURNING locked_until`

	var until time.Time
	err := handler.pool.QueryRow(ctx, statement, found.ID, found.Until, int(lockDuration.Seconds())).Scan(&until)

	return until, err
}

// authorise checks the author again when the import starts. Publishing has its own checks, but the import writes
// secrets itself.
func (handler *Handler) authorise(ctx context.Context, found job) error {
	if found.AuthorKind == access.KindToken && found.AuthorID != nil {
		const statement = `
			SELECT EXISTS (SELECT 1 FROM tokens WHERE id = $1 AND workspace_id = $2 AND revoked_at IS NULL
				AND (expires_at IS NULL OR expires_at > clock_timestamp()))`

		var active bool

		if err := handler.pool.QueryRow(ctx, statement, *found.AuthorID, found.Workspace).Scan(&active); err != nil {
			return fmt.Errorf("read import author: %w", err)
		}

		if !active {
			return fault.Forbidden("The author's token has been revoked or has expired.")
		}
	}

	return handler.requireImport(ctx, handler.pool, found.Workspace, found.Scope, found.Environment)
}

// conclusion is how an import ended.
type conclusion struct {
	state generated.PanelImportState

	code string

	message string
}

func (handler *Handler) claim(ctx context.Context) (*job, error) {
	const statement = `
		UPDATE panel_imports SET state = 'running', started_at = coalesce(started_at, now()),
			locked_until = now() + make_interval(secs => $1), updated_at = now()
		WHERE id = (
			SELECT id FROM panel_imports
			WHERE state = 'queued' OR (state = 'running' AND coalesce(locked_until, now() - interval '1 second') < now())
			ORDER BY id LIMIT 1 FOR UPDATE SKIP LOCKED
		)
		RETURNING id, workspace_id, connection_id, scope_id, environment_id, provider, dry_run,
			author_kind, author_id, author_name, author_owner_id, coalesce(author_owner_name, ''), locked_until`

	var found job
	var authorKind string
	var authorID, ownerID *uuid.UUID

	err := handler.pool.QueryRow(ctx, statement, int(lockDuration.Seconds())).Scan(
		&found.ID, &found.Workspace, &found.Connection, &found.Scope, &found.Environment, &found.Provider,
		&found.DryRun, &authorKind, &authorID, &found.AuthorName, &ownerID, &found.OwnerName,
		&found.Until,
	)

	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("claim panel import: %w", err)
	}

	found.AuthorKind = authorKind
	found.AuthorID = authorID
	found.OwnerID = ownerID

	return &found, nil
}

func (handler *Handler) process(ctx context.Context, found job) conclusion {
	ctx = found.context(ctx)

	if err := handler.authorise(ctx, found); err != nil {
		return conclusion{
			state: generated.PanelImportFailed, code: "forbidden",
			message: "The author of the import no longer has the permissions it needs.",
		}
	}

	client, connection, credentials, err := handler.clientFor(ctx, found.Workspace, found.Connection)

	if err != nil {
		return conclusion{
			state: generated.PanelImportFailed, code: "connection_unavailable",
			message: "The panel connection credentials could not be opened.",
		}
	}

	found.Product = connection.Product
	found.HasClient = credentials.ClientKey != ""

	panel, err := fetchPanel(ctx, client, connection.Product)

	if err != nil {
		reason := code(err)

		return conclusion{state: generated.PanelImportFailed, code: reason, message: safePanelMessage(reason)}
	}

	handler.markVerified(ctx, found.Workspace, found.Connection)

	if handler.importPanel(ctx, found, panel) {
		return conclusion{
			state: generated.PanelImportFailed, code: "items_failed",
			message: "Some items could not be imported. Review them and retry.",
		}
	}

	return conclusion{state: generated.PanelImportSucceeded}
}

func safePanelMessage(reason string) string {
	switch reason {
	case "panel_unauthorized":
		return "The panel refused the stored credentials."
	case "panel_redirected":
		return "The panel answered with a redirect, which is not followed."
	case "panel_rate_limited":
		return "The panel rate limit did not allow the import to finish."
	case "panel_product_mismatch":
		return "The panel does not match the connection's product or returned no nodes."
	case "panel_unreachable":
		return "The panel could not be reached."
	case "panel_address_forbidden":
		return "The panel is at a private address that the operator has not allowed."
	case "panel_timeout":
		return "The panel did not answer in time."
	case "panel_response_invalid":
		return "The panel answered in a format that could not be read."
	case "panel_pages_exceeded":
		return "The panel returned more pages than an import reads."
	case "panel_document_too_large":
		return "The panel returned a document larger than an import reads."
	default:
		return "The panel request failed before the import could finish."
	}
}

// finish records the end of an import unless another server has claimed it since.
func (handler *Handler) finish(ctx context.Context, found job, result conclusion) {
	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE panel_imports SET state = $3, code = nullif($4, ''), message = nullif($5, ''),
				finished_at = now(), locked_until = NULL, updated_at = now()
			WHERE workspace_id = $1 AND id = $2 AND state = 'running' AND locked_until = $6`,
			found.Workspace, found.ID, string(result.state), result.code, result.message, found.Until)

		if err != nil {
			return fmt.Errorf("finish panel import: %w", err)
		}

		if tag.RowsAffected() == 0 {
			return nil
		}

		action := "panel_import.completed"
		if result.state == generated.PanelImportFailed {
			action = "panel_import.failed"
		}

		environment := found.Environment

		return audit.Write(ctx, tx, audit.Record{
			Workspace: found.Workspace, Action: action, Kind: "panel_import", Resource: found.ID,
			Scope: found.Scope, Environment: &environment,
			Details: map[string]any{"dryRun": found.DryRun, "code": result.code},
		})
	})

	if err != nil && handler.logger != nil {
		handler.logger.WarnContext(ctx, "A panel import could not be finished.", "error", err)
	}
}

type eggInfo struct {
	egg         Egg
	exported    []byte
	conversion  egg.Conversion
	fingerprint string
	templateID  *uuid.UUID
	version     int
	variables   map[string]template.Variable
	failed      bool
	message     string
}

func (handler *Handler) importPanel(ctx context.Context, found job, panel *Panel) bool {
	failed := false

	record := func(item itemSpec) {
		if err := handler.recordItem(ctx, found.Workspace, found.ID, item); err != nil {
			failed = true
		}
	}

	handler.importNodes(ctx, found, panel, record, &failed)

	eggs := map[int]*eggInfo{}
	handler.importTemplates(ctx, found, panel, eggs, record, &failed)

	for index := range panel.Servers {
		if handler.importServer(ctx, found, panel, &panel.Servers[index], eggs, record) {
			failed = true
		}
	}

	return failed
}

func (handler *Handler) importNodes(
	ctx context.Context,
	found job,
	panel *Panel,
	record func(itemSpec),
	failed *bool,
) {
	for _, node := range panel.Nodes {
		sourceID := fmt.Sprintf("node:%d", node.ID)
		tags := node.Tags
		if tags == nil {
			tags = []string{}
		}

		fingerprint := hashValue(map[string]any{
			"name": node.Name, "maintenance": node.Maintenance, "tags": tags, "location": node.Location,
		})

		_, existing, mapped, err := handler.mapping(ctx, handler.pool, found.Connection, "node", sourceID)

		if err != nil {
			*failed = true
		}

		action := generated.PanelImportItemActionCreate
		status := generated.PanelImportItemStatusPlanned

		if mapped && existing == fingerprint {
			action = generated.PanelImportItemActionSkip
			status = generated.PanelImportItemStatusSkipped
		} else if mapped {
			action = generated.PanelImportItemActionUpdate
		}

		details := map[string]any{
			"name": node.Name, "maintenance": node.Maintenance, "tags": tags,
			"allocations": len(node.Allocations),
		}

		if !found.DryRun && (!mapped || existing != fingerprint) {
			err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
				return handler.saveMapping(ctx, tx, found.Workspace, found.Connection, "node", sourceID, nil, fingerprint)
			})

			if err != nil {
				*failed = true
				status = generated.PanelImportItemStatusFailed
			} else {
				status = generated.PanelImportItemStatusApplied
			}
		}

		record(itemSpec{
			Kind: generated.PanelImportItemKindNode, SourceID: sourceID, SourceName: node.Name, Action: action,
			Status: status, TargetKind: "label",
			Message: "Nodes become target labels and allocation ports; add a machine separately.",
			Details: details,
		})

		for _, allocation := range node.Allocations {
			allocID := fmt.Sprintf("allocation:%d", allocation.ID)
			allocDetails := map[string]any{
				"node": node.Name, "nodeId": node.ID, "ip": allocation.IP, "port": allocation.Port,
				"alias": allocation.Alias, "assigned": allocation.Assigned,
			}
			allocFingerprint := hashValue(allocDetails)
			if allocation.ServerID != nil {
				allocDetails["serverId"] = *allocation.ServerID
			}

			_, existingAlloc, mappedAlloc, err := handler.mapping(ctx, handler.pool, found.Connection, "allocation", allocID)

			if err != nil {
				*failed = true
			}

			action := generated.PanelImportItemActionCreate
			allocStatus := generated.PanelImportItemStatusPlanned

			if mappedAlloc && existingAlloc == allocFingerprint {
				action = generated.PanelImportItemActionSkip
				allocStatus = generated.PanelImportItemStatusSkipped
			} else if mappedAlloc {
				action = generated.PanelImportItemActionUpdate
			}

			if !found.DryRun && allocStatus != generated.PanelImportItemStatusSkipped {
				err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
					return handler.saveMapping(ctx, tx, found.Workspace, found.Connection, "allocation", allocID, nil, allocFingerprint)
				})
				if err != nil {
					*failed = true
					allocStatus = generated.PanelImportItemStatusFailed
				} else {
					allocStatus = generated.PanelImportItemStatusApplied
				}
			}

			record(itemSpec{
				Kind: generated.PanelImportItemKindAllocation, SourceID: allocID,
				SourceName: allocation.IP + ":" + strconv.Itoa(allocation.Port),
				Action:     action, Status: allocStatus, TargetKind: "port",
				Message: "An allocation is recorded as a port and a target label.", Details: allocDetails,
			})
		}
	}
}

func (handler *Handler) importTemplates(
	ctx context.Context,
	found job,
	panel *Panel,
	eggs map[int]*eggInfo,
	record func(itemSpec),
	failed *bool,
) {
	for _, panelEgg := range panel.Eggs {
		sourceID := fmt.Sprintf("egg:%d", panelEgg.ID)
		exported, err := panelEgg.export(found.Product)
		info := &eggInfo{egg: panelEgg, exported: exported, variables: map[string]template.Variable{}}

		if err != nil {
			info.failed = true
			info.message = "The Egg could not be encoded."
		} else {
			info.fingerprint = hashBytes(exported)
			converted, convertErr := egg.Convert(exported, egg.DefaultPort)

			if convertErr != nil {
				info.failed = true
				info.message = "The Egg could not be converted into a template."
			} else {
				info.conversion = converted

				// The same Egg becomes another template when Runtime converts it differently than before.
				info.fingerprint = hashBytes(slices.Concat(exported, converted.Definition.Workload))

				for _, variable := range converted.Definition.Variables {
					info.variables[variable.Name] = variable
				}
			}
		}

		eggs[panelEgg.ID] = info

		if info.failed {
			record(itemSpec{
				Kind: generated.PanelImportItemKindTemplate, SourceID: sourceID, SourceName: panelEgg.Name,
				Action: generated.PanelImportItemActionUnsupported, Status: generated.PanelImportItemStatusUnsupported,
				TargetKind: "template", Message: info.message,
				Details: map[string]any{"eggId": panelEgg.ID, "variables": len(panelEgg.Variables)},
			})

			continue
		}

		targetID, existing, mapped, mapErr := handler.mapping(ctx, handler.pool, found.Connection, "template", sourceID)

		if mapErr != nil {
			*failed = true
		}

		action := generated.PanelImportItemActionCreate
		status := generated.PanelImportItemStatusPlanned

		if mapped && existing == info.fingerprint {
			action = generated.PanelImportItemActionSkip
			status = generated.PanelImportItemStatusSkipped
		} else if mapped {
			action = generated.PanelImportItemActionUpdate
		}

		if mapped && targetID != nil {
			info.templateID = targetID
			if err := handler.pool.QueryRow(ctx, `
				SELECT latest_version FROM templates WHERE workspace_id = $1 AND id = $2`,
				found.Workspace, *targetID).Scan(&info.version); err != nil {
				info.templateID = nil
				info.version = 0
				status = generated.PanelImportItemStatusPlanned
				action = generated.PanelImportItemActionCreate
			}
		}

		details := map[string]any{
			"eggId": panelEgg.ID, "origin": info.conversion.Version,
			"variables": len(info.conversion.Definition.Variables),
			"findings":  findingsList(info.conversion.Findings),
		}

		if !found.DryRun && status != generated.PanelImportItemStatusSkipped {
			if info.templateID == nil {
				var existingID uuid.UUID
				err := handler.pool.QueryRow(ctx, `
					SELECT id FROM templates WHERE workspace_id = $1 AND scope_id = $2 AND name = $3 AND archived_at IS NULL
					ORDER BY id LIMIT 1`, found.Workspace, found.Scope, panelEgg.Name).Scan(&existingID)
				if err == nil {
					info.templateID = &existingID
				}
			}

			port := egg.DefaultPort
			name := panelEgg.Name
			note := "Imported from a " + string(found.Product) + " panel"
			body := generated.TemplateImport{
				ScopeID: found.Scope, Content: string(exported), Name: &name, Port: &port, Note: &note,
			}
			if info.templateID != nil {
				id := *info.templateID
				body.TemplateID = &id
			}

			result, err := handler.templates.Import(ctx, found.Workspace, body)

			if err != nil {
				*failed = true
				record(itemSpec{
					Kind: generated.PanelImportItemKindTemplate, SourceID: sourceID, SourceName: panelEgg.Name,
					Action: action, Status: generated.PanelImportItemStatusFailed, TargetKind: "template",
					Message: "The template could not be stored: " + faultMessage(err), Details: details,
				})

				info.failed = true
				info.message = "The template could not be stored."

				continue
			}

			if result.Template == nil {
				*failed = true
				record(itemSpec{
					Kind: generated.PanelImportItemKindTemplate, SourceID: sourceID, SourceName: panelEgg.Name,
					Action: action, Status: generated.PanelImportItemStatusFailed, TargetKind: "template",
					Message: "The template was not stored.", Details: details,
				})

				info.failed = true

				continue
			}

			info.templateID = &result.Template.ID
			info.version = result.Template.LatestVersion
			status = generated.PanelImportItemStatusApplied

			target := result.Template.ID

			if err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
				return handler.saveMapping(ctx, tx, found.Workspace, found.Connection, "template", sourceID, &target, info.fingerprint)
			}); err != nil {
				*failed = true
			}
		}

		var target *uuid.UUID
		if info.templateID != nil {
			id := *info.templateID
			target = &id
		}

		record(itemSpec{
			Kind: generated.PanelImportItemKindTemplate, SourceID: sourceID, SourceName: panelEgg.Name, Action: action,
			Status: status, TargetKind: "template", TargetID: target, Message: templateMessage(status),
			Details: details,
		})
	}
}

func findingsList(findings []egg.Finding) []map[string]any {
	out := make([]map[string]any, 0, len(findings))

	for _, finding := range findings {
		out = append(out, map[string]any{
			"outcome": string(finding.Outcome), "field": finding.Field, "message": finding.Message,
		})
	}

	return out
}

func templateMessage(status generated.PanelImportItemStatus) string {
	switch status {
	case generated.PanelImportItemStatusSkipped:
		return "The template already matches this Egg."
	case generated.PanelImportItemStatusApplied:
		return "The Egg became a template version."
	default:
		return "The Egg would become a template version."
	}
}

func (handler *Handler) importServer(
	ctx context.Context,
	found job,
	panel *Panel,
	server *Server,
	eggs map[int]*eggInfo,
	record func(itemSpec),
) bool {
	failed := false

	appSource := fmt.Sprintf("server:%d", server.ID)
	info, hasEgg := eggs[server.EggID]

	if !hasEgg || info.failed || (!found.DryRun && info.templateID == nil) {
		if !hasEgg {
			info = &eggInfo{failed: true, message: "The server refers to an Egg that the panel did not return."}
		}

		record(itemSpec{
			Kind: generated.PanelImportItemKindApplication, SourceID: appSource, SourceName: server.Name,
			Action: generated.PanelImportItemActionUnsupported, Status: generated.PanelImportItemStatusUnsupported,
			TargetKind: "application", Message: info.message,
		})

		handler.recordUnsupported(ctx, found, panel, server, record)

		return true
	}

	node := nodeByID(panel.Nodes, server.NodeID)
	allocations := orderAllocations(server, node)
	ports := allocationPorts(allocations)
	primaryPort := ports[0]

	appID, _, appMapped, mapErr := handler.mapping(ctx, handler.pool, found.Connection, "application", appSource)
	if mapErr != nil {
		failed = true
	}

	slug := serverSlug(server)

	if appMapped && appID != nil && !scopeExists(ctx, handler.pool, found.Workspace, *appID) {
		appID = nil
		appMapped = false
	}

	if !appMapped && !found.DryRun {
		if existing, err := scopeBySlug(ctx, handler.pool, found.Workspace, found.Scope, slug); err == nil {
			appID = &existing
			appMapped = true
		}
	}

	if !found.DryRun && appID == nil {
		created, err := handler.scopes.AddScope(ctx, found.Workspace, generated.ScopeCreate{
			ParentID: found.Scope, Kind: generated.ScopeCreateKindApplication,
			Slug: generated.Slug(slug), Name: generated.DisplayName(server.Name),
		})

		if err != nil {
			record(itemSpec{
				Kind: generated.PanelImportItemKindApplication, SourceID: appSource, SourceName: server.Name,
				Action: generated.PanelImportItemActionCreate, Status: generated.PanelImportItemStatusFailed,
				TargetKind: "application", Message: "The application could not be created: " + faultMessage(err),
			})

			handler.recordUnsupported(ctx, found, panel, server, record)

			return true
		}

		id := created.ID
		appID = &id
		appMapped = true

		if err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
			return handler.saveMapping(ctx, tx, found.Workspace, found.Connection, "application", appSource, appID, "")
		}); err != nil {
			failed = true
		}
	}

	variables, requiredMissing, varErr := handler.prepareVariables(ctx, found, server, info, appID)
	if varErr != nil {
		failed = true
	}

	if requiredMissing != "" {
		record(itemSpec{
			Kind: generated.PanelImportItemKindApplication, SourceID: appSource, SourceName: server.Name,
			Action: generated.PanelImportItemActionConflict, Status: generated.PanelImportItemStatusFailed,
			TargetKind: "application",
			Message:    "A required secret has no value in the panel: " + requiredMissing + ".",
			Details:    map[string]any{"variable": requiredMissing},
		})

		return true
	}

	fingerprint := serverFingerprint(server, info, ports, variables, found)
	serverMessage := ""

	targetID, _, targetMapped, _ := handler.mapping(ctx, handler.pool, found.Connection, "target", appSource)
	instanceID, _, instanceMapped, _ := handler.mapping(ctx, handler.pool, found.Connection, "instance", appSource)
	releaseID, releaseFp, releaseMapped, _ := handler.mapping(ctx, handler.pool, found.Connection, "release", appSource)

	unchanged := appMapped && releaseMapped && releaseFp == fingerprint && appID != nil

	if !found.DryRun && !unchanged {
		labels := serverLabels(server, node, allocations)

		target, err := handler.fleet.ImportTarget(ctx, found.Workspace, *appID, found.Environment, generated.TargetPut{
			Provider: found.Provider, Replicas: 1, Labels: &labels,
		})

		if err != nil {
			failed = true
			record(itemSpec{
				Kind: generated.PanelImportItemKindTarget, SourceID: appSource, SourceName: server.Name,
				Action: generated.PanelImportItemActionUpdate, Status: generated.PanelImportItemStatusFailed,
				TargetKind: "target", Message: "The deployment target could not be configured: " + faultMessage(err),
			})

			return true
		}

		tid := target.ID
		targetID = &tid
		targetMapped = true

		if err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
			if err := handler.saveMapping(ctx, tx, found.Workspace, found.Connection, "target", appSource, &tid, ""); err != nil {
				return err
			}

			var foundInstance uuid.UUID
			err := tx.QueryRow(ctx, `
				SELECT id FROM instances WHERE workspace_id = $1 AND application_id = $2 AND environment_id = $3
					AND removed_at IS NULL ORDER BY ordinal LIMIT 1`,
				found.Workspace, *appID, found.Environment).Scan(&foundInstance)

			if err != nil {
				return fmt.Errorf("read imported instance: %w", err)
			}

			instanceID = &foundInstance

			// Somebody may have changed the UUID since an earlier import, so only the first one sets it.
			if !instanceMapped {
				serverMessage, err = handler.keepServer(ctx, tx, found, server, *appID, foundInstance)

				if err != nil {
					return err
				}
			}

			return handler.saveMapping(ctx, tx, found.Workspace, found.Connection, "instance", appSource, instanceID, "")
		}); err != nil {
			failed = true
		}

		changes, err := handler.changesFor(*appID, found.Environment, server, info, ports, variables)
		if err != nil {
			failed = true
			record(itemSpec{
				Kind: generated.PanelImportItemKindRelease, SourceID: appSource, SourceName: server.Name,
				Action: generated.PanelImportItemActionCreate, Status: generated.PanelImportItemStatusFailed,
				TargetKind: "release", Message: "The configuration could not be assembled.",
			})

			return true
		}

		title := "Import " + server.Name + " from " + string(found.Product)
		revision, err := handler.config.PublishChanges(ctx, found.Workspace, title, changes)

		if err != nil {
			failed = true
			record(itemSpec{
				Kind: generated.PanelImportItemKindRelease, SourceID: appSource, SourceName: server.Name,
				Action: generated.PanelImportItemActionCreate, Status: generated.PanelImportItemStatusFailed,
				TargetKind: "release", Message: "The configuration could not be published: " + faultMessage(err),
			})

			return true
		}

		key := "panel-import:" + found.Connection.String() + ":" + server.UUID + ":" +
			strconv.FormatInt(revision.Number, 10) + ":" + fingerprint[:16]
		created, err := handler.releases.EnsureRelease(ctx, found.Workspace, *appID, found.Environment, revision.Number, key)

		if err != nil {
			failed = true
			record(itemSpec{
				Kind: generated.PanelImportItemKindRelease, SourceID: appSource, SourceName: server.Name,
				Action: generated.PanelImportItemActionCreate, Status: generated.PanelImportItemStatusFailed,
				TargetKind: "release", Message: "The release could not be created: " + faultMessage(err),
			})

			return true
		}

		rid := created.ID
		releaseID = &rid

		if err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
			return handler.saveMapping(ctx, tx, found.Workspace, found.Connection, "release", appSource, &rid, fingerprint)
		}); err != nil {
			failed = true
		}
	}

	record(itemSpec{
		Kind: generated.PanelImportItemKindApplication, SourceID: appSource, SourceName: server.Name,
		Action: serverAction(appMapped, unchanged, appID != nil), Status: serverStatus(unchanged, found.DryRun, appID != nil),
		TargetKind: "application", TargetID: appID,
		Message: itemMessage(serverStatus(unchanged, found.DryRun, appID != nil), "The server becomes an application."),
		Details: map[string]any{
			"slug": slug, "serverUuid": server.UUID, "node": server.NodeID, "egg": server.EggID,
			"variables": len(variables), "secrets": countSecrets(variables),
		},
	})

	labels := serverLabels(server, node, allocations)
	targetLabels := map[string]any{}
	for name, value := range labels {
		targetLabels[name] = value
	}

	record(itemSpec{
		Kind: generated.PanelImportItemKindTarget, SourceID: appSource, SourceName: server.Name,
		Action:     serverAction(targetMapped, unchanged, targetID != nil),
		Status:     serverStatus(unchanged, found.DryRun, targetID != nil),
		TargetKind: "target", TargetID: targetID,
		Message: itemMessage(serverStatus(unchanged, found.DryRun, targetID != nil), "The deployment target uses the server's node and allocation labels."),
		Details: map[string]any{
			"provider": found.Provider, "replicas": 1, "environmentId": found.Environment, "labels": targetLabels,
			"memoryMiB": server.Memory, "swapMiB": server.Swap, "cpuPercent": server.CPULimit, "diskMiB": server.Disk,
		},
	})

	if serverMessage == "" {
		serverMessage = itemMessage(
			serverStatus(unchanged, found.DryRun, instanceID != nil),
			"One instance is created with the server's UUID and waits for an eligible agent.",
		)
	}

	record(itemSpec{
		Kind: generated.PanelImportItemKindInstance, SourceID: appSource, SourceName: server.Name,
		Action:     serverAction(instanceMapped, unchanged, instanceID != nil),
		Status:     serverStatus(unchanged, found.DryRun, instanceID != nil),
		TargetKind: "instance", TargetID: instanceID, Message: serverMessage,
		Details: map[string]any{
			"environmentId": found.Environment, "provider": found.Provider, "serverUuid": server.UUID,
		},
	})

	releaseAction := generated.PanelImportItemActionCreate
	if unchanged {
		releaseAction = generated.PanelImportItemActionSkip
	} else if releaseMapped || releaseID != nil {
		releaseAction = generated.PanelImportItemActionUpdate
	}

	releaseStatus := serverStatus(unchanged, found.DryRun, releaseID != nil)

	releaseDetails := map[string]any{
		"template": info.egg.Name, "templateVersion": info.version, "port": primaryPort, "ports": ports,
		"variables": len(variables), "secrets": countSecrets(variables), "fingerprint": shortHash(fingerprint),
	}

	if _, unknown := serverStartup(server, info); len(unknown) > 0 {
		releaseDetails["emptyPlaceholders"] = unknown
	}

	if server.Swap < 0 {
		releaseDetails["unsupported"] = []string{"unlimited swap"}
	}

	record(itemSpec{
		Kind: generated.PanelImportItemKindRelease, SourceID: appSource, SourceName: server.Name,
		Action: releaseAction, Status: releaseStatus, TargetKind: "release", TargetID: releaseID,
		Message: itemMessage(releaseStatus, "The release pins the template, variables, secrets, limits, and allocation ports."),
		Details: releaseDetails,
	})

	handler.recordVariables(ctx, found, appSource, server, info, variables, unchanged, record, &failed)
	handler.importPermissions(ctx, found, panel, server, appID, record, &failed)
	handler.recordUnsupported(ctx, found, panel, server, record)

	return failed
}

func serverAction(existed, unchanged, hasTarget bool) generated.PanelImportItemAction {
	if unchanged {
		return generated.PanelImportItemActionSkip
	}

	if existed || hasTarget {
		return generated.PanelImportItemActionUpdate
	}

	return generated.PanelImportItemActionCreate
}

func serverStatus(unchanged, dryRun, exists bool) generated.PanelImportItemStatus {
	if unchanged {
		return generated.PanelImportItemStatusSkipped
	}

	if dryRun {
		return generated.PanelImportItemStatusPlanned
	}

	if exists {
		return generated.PanelImportItemStatusApplied
	}

	return generated.PanelImportItemStatusPlanned
}

func itemMessage(status generated.PanelImportItemStatus, pending string) string {
	switch status {
	case generated.PanelImportItemStatusSkipped:
		return "Already imported and unchanged."
	case generated.PanelImportItemStatusApplied:
		return "Created or updated during this import."
	default:
		return pending
	}
}

type variableOutcome struct {
	EnvVariable string
	Name        string
	Kind        template.Kind
	Literal     *string
	Secret      *uuid.UUID
	Version     int
	Action      generated.PanelImportItemAction
	Status      generated.PanelImportItemStatus
	Message     string
}

func countSecrets(variables []variableOutcome) int {
	count := 0
	for _, variable := range variables {
		if variable.Kind == template.KindSecret {
			count++
		}
	}

	return count
}

func (handler *Handler) prepareVariables(
	ctx context.Context,
	found job,
	server *Server,
	info *eggInfo,
	appID *uuid.UUID,
) ([]variableOutcome, string, error) {
	var outcomes []variableOutcome
	requiredMissing := ""

	envNames := make([]string, 0, len(info.conversion.Variables))
	for envName := range info.conversion.Variables {
		envNames = append(envNames, envName)
	}
	sort.Strings(envNames)

	for _, envName := range envNames {
		varName := info.conversion.Variables[envName]
		declaration, ok := info.variables[varName]

		if !ok {
			continue
		}

		value := server.Environment[envName]

		if declaration.Kind == template.KindSecret {
			if value == "" {
				if declaration.Required {
					requiredMissing = varName
					break
				}

				outcomes = append(outcomes, variableOutcome{
					EnvVariable: envName, Name: varName, Kind: declaration.Kind,
					Action: generated.PanelImportItemActionSkip, Status: generated.PanelImportItemStatusSkipped,
					Message: "The secret has no value in the panel, so the template's optional value applies.",
				})

				continue
			}

			outcome, err := handler.ensureSecret(ctx, found, appID, varName, value)
			if err != nil {
				return nil, "", err
			}

			outcomes = append(outcomes, variableOutcome{
				EnvVariable: envName, Name: varName, Kind: declaration.Kind,
				Secret: outcome.id, Version: outcome.version, Action: outcome.action, Status: outcome.status,
				Message: "Stored as an encrypted secret. Its value is not part of any report.",
			})

			continue
		}

		literal := value

		if literal == "" {
			if declaration.Required {
				requiredMissing = varName
				break
			}

			if declaration.Default == nil {
				continue
			}

			outcomes = append(outcomes, variableOutcome{
				EnvVariable: envName, Name: varName, Kind: declaration.Kind,
				Action: generated.PanelImportItemActionSkip, Status: generated.PanelImportItemStatusSkipped,
				Message: "The panel has no value, so the template default applies.",
			})

			continue
		}

		if declaration.Default != nil && *declaration.Default == literal {
			outcomes = append(outcomes, variableOutcome{
				EnvVariable: envName, Name: varName, Kind: declaration.Kind, Literal: &literal,
				Action: generated.PanelImportItemActionSkip, Status: generated.PanelImportItemStatusSkipped,
				Message: "The value equals the template default.",
			})

			continue
		}

		status := generated.PanelImportItemStatusPlanned
		if !found.DryRun {
			status = generated.PanelImportItemStatusApplied
		}

		outcomes = append(outcomes, variableOutcome{
			EnvVariable: envName, Name: varName, Kind: declaration.Kind, Literal: &literal,
			Action: generated.PanelImportItemActionCreate, Status: status,
			Message: "Stored as a literal configuration variable.",
		})
	}

	if requiredMissing != "" {
		return outcomes, requiredMissing, nil
	}

	return outcomes, "", nil
}

type secretResult struct {
	id      *uuid.UUID
	version int
	action  generated.PanelImportItemAction
	status  generated.PanelImportItemStatus
}

func (handler *Handler) ensureSecret(
	ctx context.Context,
	found job,
	appID *uuid.UUID,
	name string,
	value string,
) (secretResult, error) {
	result := secretResult{
		version: 1, action: generated.PanelImportItemActionCreate, status: generated.PanelImportItemStatusPlanned,
	}

	if !found.DryRun {
		result.status = generated.PanelImportItemStatusApplied
	}

	if appID == nil {
		if !found.DryRun {
			return result, errors.New("application is missing before secret creation")
		}

		return result, nil
	}

	var secretID uuid.UUID
	var latest int
	var sealed secrets.Envelope

	err := handler.pool.QueryRow(ctx, `
		SELECT s.id, s.latest_version, v.ciphertext, v.nonce, v.wrapped_key, v.key_nonce, coalesce(v.key_id, '')
		FROM secrets s
		LEFT JOIN secret_versions v ON v.workspace_id = s.workspace_id AND v.secret_id = s.id
			AND v.version = s.latest_version
		WHERE s.workspace_id = $1 AND s.scope_id = $2 AND s.environment_id = $3 AND s.name = $4`,
		found.Workspace, *appID, found.Environment, name).
		Scan(&secretID, &latest, &sealed.Ciphertext, &sealed.Nonce, &sealed.Wrapped, &sealed.Binding, &sealed.KeyID)

	if errors.Is(err, pgx.ErrNoRows) {
		if found.DryRun {
			return result, nil
		}

		return handler.createSecret(ctx, found, *appID, name, value)
	}

	if err != nil {
		return result, fmt.Errorf("read imported secret: %w", err)
	}

	result.id = &secretID
	result.version = latest

	existing, err := handler.vault.Unseal(ctx, secrets.Versions, found.Workspace, secretID, latest, sealed)
	if err != nil {
		return result, fmt.Errorf("open imported secret: %w", err)
	}

	if existing == value {
		result.action = generated.PanelImportItemActionSkip
		if !found.DryRun {
			result.status = generated.PanelImportItemStatusSkipped
		}

		return result, nil
	}

	result.action = generated.PanelImportItemActionUpdate
	result.version = latest + 1

	if found.DryRun {
		return result, nil
	}

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			UPDATE secrets SET latest_version = latest_version + 1, updated_at = now()
			WHERE workspace_id = $1 AND id = $2`, found.Workspace, secretID); err != nil {
			return fmt.Errorf("advance imported secret: %w", err)
		}

		if err := handler.vault.Store(ctx, tx, found.Workspace, secretID, result.version, value); err != nil {
			return err
		}

		return audit.Write(ctx, tx, audit.Record{
			Workspace: found.Workspace, Action: "secret.rotated", Kind: "secret", Resource: secretID,
			Scope: *appID, Environment: &found.Environment,
			Details: map[string]any{"name": name, "version": result.version},
		})
	})

	if err != nil {
		return result, err
	}

	result.status = generated.PanelImportItemStatusApplied

	return result, nil
}

func (handler *Handler) createSecret(
	ctx context.Context,
	found job,
	appID uuid.UUID,
	name string,
	value string,
) (secretResult, error) {
	result := secretResult{
		version: 1, action: generated.PanelImportItemActionCreate, status: generated.PanelImportItemStatusApplied,
	}

	id, err := uuid.NewV7()
	if err != nil {
		return result, fmt.Errorf("create secret ID: %w", err)
	}

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			INSERT INTO secrets (id, workspace_id, scope_id, environment_id, name, latest_version)
			VALUES ($1, $2, $3, $4, $5, 1)`, id, found.Workspace, appID, found.Environment, name); err != nil {
			return fmt.Errorf("create imported secret: %w", err)
		}

		if err := handler.vault.Store(ctx, tx, found.Workspace, id, 1, value); err != nil {
			return err
		}

		return audit.Write(ctx, tx, audit.Record{
			Workspace: found.Workspace, Action: "secret.created", Kind: "secret", Resource: id,
			Scope: appID, Environment: &found.Environment,
			Details: map[string]any{"name": name, "version": 1},
		})
	})

	if err != nil {
		return result, err
	}

	result.id = &id

	return result, nil
}

func (handler *Handler) recordVariables(
	ctx context.Context,
	found job,
	appSource string,
	server *Server,
	info *eggInfo,
	variables []variableOutcome,
	unchanged bool,
	record func(itemSpec),
	failed *bool,
) {
	for _, variable := range variables {
		if unchanged {
			variable.Action = generated.PanelImportItemActionSkip
			variable.Status = generated.PanelImportItemStatusSkipped
		}

		sourceID := appSource + ":variable:" + variable.EnvVariable
		targetKind := "variable"
		var targetID *uuid.UUID

		if variable.Kind == template.KindSecret {
			targetKind = "secret"
			targetID = variable.Secret
		}

		action := variable.Action
		status := variable.Status
		if found.DryRun {
			status = generated.PanelImportItemStatusPlanned
			if action == generated.PanelImportItemActionSkip {
				status = generated.PanelImportItemStatusSkipped
			}
		}

		details := map[string]any{
			"name": variable.Name, "envVariable": variable.EnvVariable, "type": string(variable.Kind),
		}

		if variable.Secret != nil && !found.DryRun {
			if err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
				return handler.saveMapping(ctx, tx, found.Workspace, found.Connection, "secret", sourceID,
					variable.Secret, strconv.Itoa(variable.Version))
			}); err != nil {
				*failed = true
			}
		}

		record(itemSpec{
			Kind: generated.PanelImportItemKindVariable, SourceID: sourceID, SourceName: variable.Name,
			Action: action, Status: status, TargetKind: targetKind, TargetID: targetID,
			Message: variable.Message, Details: details,
		})
	}
}

// keepServer gives the instance the identity that its application had in the panel. It returns what to report when it
// could not.
func (handler *Handler) keepServer(
	ctx context.Context,
	tx pgx.Tx,
	found job,
	server *Server,
	appID uuid.UUID,
	instance uuid.UUID,
) (string, error) {
	original, err := uuid.Parse(server.UUID)

	if usable := err == nil && original != uuid.Nil; !usable {
		return "The panel returned no usable server UUID, so the instance uses its own.", nil
	}

	kept, err := handler.fleet.KeepServer(ctx, tx, found.Workspace, instance, original)

	if err != nil {
		return "", err
	}

	if !kept {
		return "Another instance of this workspace already has this server UUID, so this one uses its own.", nil
	}

	environment := found.Environment

	return "", audit.Write(ctx, tx, audit.Record{
		Workspace: found.Workspace, Action: "instance.server_uuid_changed", Kind: "instance", Resource: instance,
		Scope: appID, Environment: &environment, Details: map[string]any{"serverUuid": original, "import": found.ID},
	})
}

// workloadPorts publishes every allocation for both protocols, as the panels do. The number names an additional one, so
// that it keeps its name when another is added or removed.
func workloadPorts(ports []int) []map[string]any {
	published := make([]map[string]any, 0, 2*len(ports))

	for index, port := range ports {
		name := "primary"

		if index > 0 {
			name = "port-" + strconv.Itoa(port)
		}

		published = append(
			published,
			map[string]any{"name": name, "container": port, "host": port, "protocol": "tcp"},
			map[string]any{"name": name + "-udp", "container": port, "host": port, "protocol": "udp"},
		)
	}

	return published
}

// serverStartup returns the server's own startup command when it differs from the Egg's, and the placeholders in it that
// have no value.
func serverStartup(server *Server, info *eggInfo) (string, []string) {
	if strings.TrimSpace(server.Startup) == "" || server.Startup == info.egg.Startup {
		return "", nil
	}

	return info.conversion.ConvertStartup(server.Startup)
}

func serverEnvironment(server *Server, info *eggInfo) map[string]string {
	environment := map[string]string{}

	if startup, _ := serverStartup(server, info); startup != "" {
		environment["STARTUP"] = startup
	}

	// Pterodactyl alone sets this, and only a server with a limit differs from what Runtime supplies.
	if limit, err := strconv.Atoi(server.Environment[allocationLimit]); err == nil && limit > 0 {
		environment[allocationLimit] = strconv.Itoa(limit)
	}

	return environment
}

// serverLimits converts the limits of the panel, where zero means that there is none. The template reserves memory, so
// a server without a limit has to remove that.
func serverLimits(server *Server) (map[string]any, map[string]any) {
	const mebibyte = 1 << 20

	resources := map[string]any{"memoryBytes": nil}
	limits := map[string]any{}

	if server.Memory > 0 {
		resources["memoryBytes"] = server.Memory * mebibyte
	}

	if server.Memory > 0 && server.Swap > 0 {
		limits["memoryBytes"] = server.Memory * mebibyte
		limits["swapBytes"] = server.Swap * mebibyte
	}

	if server.CPULimit > 0 {
		resources["cpuMillis"] = server.CPULimit * 10
	}

	if server.Disk > 0 {
		limits["diskBytes"] = server.Disk * mebibyte
	}

	return resources, limits
}

func (handler *Handler) changesFor(
	appID uuid.UUID,
	environment uuid.UUID,
	server *Server,
	info *eggInfo,
	ports []int,
	variables []variableOutcome,
) ([]generated.ChangePut, error) {
	if info.templateID == nil {
		return nil, errors.New("the template is missing")
	}

	resources, limits := serverLimits(server)

	workload := map[string]any{
		"template":  map[string]any{"id": info.templateID.String(), "version": info.version},
		"ports":     workloadPorts(ports),
		"resources": resources,
	}

	if own := serverEnvironment(server, info); len(own) > 0 {
		workload["environment"] = own
	}

	if len(limits) > 0 {
		workload["limits"] = limits
	}

	if server.Image != "" {
		workload["image"] = server.Image
	}

	encoded, err := json.Marshal(workload)
	if err != nil {
		return nil, err
	}

	env := environment
	changes := []generated.ChangePut{{
		ScopeID: appID, EnvironmentID: &env, Kind: generated.EntryKindWorkload,
		Path: resolveWorkloadPath, Workload: (*generated.WorkloadDocument)(&encoded),
	}}

	for _, variable := range variables {
		if variable.Kind == template.KindSecret {
			if variable.Secret == nil {
				continue
			}

			id := *variable.Secret
			version := variable.Version
			changes = append(changes, generated.ChangePut{
				ScopeID: appID, EnvironmentID: &env, Kind: generated.EntryKindVariable, Path: variable.Name,
				Variable: &generated.VariableSource{Secret: &generated.SecretReference{ID: id, Version: &version}},
			})

			continue
		}

		if variable.Literal == nil {
			continue
		}

		if variable.Action == generated.PanelImportItemActionSkip && variable.Status == generated.PanelImportItemStatusSkipped {
			continue
		}

		literal := *variable.Literal
		changes = append(changes, generated.ChangePut{
			ScopeID: appID, EnvironmentID: &env, Kind: generated.EntryKindVariable, Path: variable.Name,
			Variable: &generated.VariableSource{Literal: &literal},
		})
	}

	return changes, nil
}

const resolveWorkloadPath = "workload"

func (handler *Handler) importPermissions(
	ctx context.Context,
	found job,
	panel *Panel,
	server *Server,
	appID *uuid.UUID,
	record func(itemSpec),
	failed *bool,
) {
	appSource := fmt.Sprintf("server:%d", server.ID)
	owner := panel.Users[server.UserID]

	if owner.Email == "" {
		record(itemSpec{
			Kind: generated.PanelImportItemKindPermission, SourceID: appSource + ":owner", SourceName: "Panel owner",
			Action: generated.PanelImportItemActionUnsupported, Status: generated.PanelImportItemStatusUnsupported,
			TargetKind: "grant", Message: "The panel owner could not be read, so no access entry was matched.",
		})
	} else {
		handler.importPermission(ctx, found, appSource+":owner:"+strconv.Itoa(server.UserID), owner.Email, "operator",
			appID, record, failed)
	}

	for index, subuser := range server.Subusers {
		if subuser.Email == "" {
			continue
		}

		role := "viewer"
		if hasControlPermission(subuser.Permissions) {
			role = "operator"
		}

		key := subuser.Email
		if subuser.ID != 0 {
			key = strconv.Itoa(subuser.ID)
		} else if key == "" {
			key = strconv.Itoa(index)
		}

		handler.importPermission(ctx, found, appSource+":subuser:"+key, subuser.Email, role, appID, record, failed)
	}
}

func hasControlPermission(permissions []string) bool {
	for _, permission := range permissions {
		lower := strings.ToLower(permission)
		for _, prefix := range []string{"control.", "console.", "file.", "backup.", "schedule.", "websocket.", "settings."} {
			if strings.HasPrefix(lower, prefix) {
				return true
			}
		}
	}

	return false
}

func (handler *Handler) importPermission(
	ctx context.Context,
	found job,
	sourceID string,
	email string,
	role string,
	appID *uuid.UUID,
	record func(itemSpec),
	failed *bool,
) {
	var memberID uuid.UUID
	var memberName string

	err := handler.pool.QueryRow(ctx, `
		SELECT u.id, u.name FROM members m JOIN users u ON u.id = m.user_id
		WHERE m.workspace_id = $1 AND lower(u.email) = lower($2)`, found.Workspace, email).
		Scan(&memberID, &memberName)

	if errors.Is(err, pgx.ErrNoRows) {
		record(itemSpec{
			Kind: generated.PanelImportItemKindPermission, SourceID: sourceID, SourceName: email,
			Action: generated.PanelImportItemActionUnsupported, Status: generated.PanelImportItemStatusUnsupported,
			TargetKind: "grant", Message: "No Runtime member has this email address; invite the person and give them access by hand.",
			Details: map[string]any{"email": email, "role": role},
		})

		return
	}

	if err != nil {
		*failed = true
		record(itemSpec{
			Kind: generated.PanelImportItemKindPermission, SourceID: sourceID, SourceName: email,
			Action: generated.PanelImportItemActionCreate, Status: generated.PanelImportItemStatusFailed,
			TargetKind: "grant", Message: "The matching Runtime member could not be read.",
			Details: map[string]any{"email": email, "role": role},
		})

		return
	}

	grantID, _, mapped, _ := handler.mapping(ctx, handler.pool, found.Connection, "permission", sourceID)

	action := generated.PanelImportItemActionCreate
	status := generated.PanelImportItemStatusPlanned

	if mapped && grantID != nil {
		action = generated.PanelImportItemActionSkip
		status = generated.PanelImportItemStatusSkipped
	}

	details := map[string]any{
		"email": email, "role": role, "memberId": memberID, "memberName": memberName,
	}

	if !found.DryRun && status != generated.PanelImportItemStatusSkipped {
		if appID == nil {
			*failed = true
			record(itemSpec{
				Kind: generated.PanelImportItemKindPermission, SourceID: sourceID, SourceName: email,
				Action: action, Status: generated.PanelImportItemStatusFailed, TargetKind: "grant",
				Message: "The application is missing, so the access could not be added.", Details: details,
			})

			return
		}

		var createdID uuid.UUID

		err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
			environment := found.Environment
			subject := generated.SubjectKindUser
			roleValue := generated.Role(role)
			environmentCopy := generated.EnvironmentPath(environment)

			grant, err := handler.members.AddGrant(ctx, tx, found.Workspace, generated.GrantCreate{
				SubjectKind: subject, SubjectID: memberID, Role: roleValue,
				ScopeID: *appID, EnvironmentID: &environmentCopy,
			})

			if err != nil {
				return err
			}

			createdID = grant.ID

			return handler.saveMapping(ctx, tx, found.Workspace, found.Connection, "permission", sourceID, &createdID, role)
		})

		if err != nil {
			*failed = true
			record(itemSpec{
				Kind: generated.PanelImportItemKindPermission, SourceID: sourceID, SourceName: email,
				Action: action, Status: generated.PanelImportItemStatusFailed, TargetKind: "grant",
				Message: "The access could not be added: " + faultMessage(err), Details: details,
			})

			return
		}

		grantID = &createdID
		status = generated.PanelImportItemStatusApplied
	}

	record(itemSpec{
		Kind: generated.PanelImportItemKindPermission, SourceID: sourceID, SourceName: email,
		Action: action, Status: status, TargetKind: "grant", TargetID: grantID,
		Message: "Matched by email to a Runtime member.", Details: details,
	})
}

func (handler *Handler) recordUnsupported(
	ctx context.Context,
	found job,
	panel *Panel,
	server *Server,
	record func(itemSpec),
) {
	appSource := fmt.Sprintf("server:%d", server.ID)

	if !found.HasClient {
		record(itemSpec{
			Kind: generated.PanelImportItemKindCapability, SourceID: appSource + ":client",
			SourceName: "Client API",
			Action:     generated.PanelImportItemActionUnsupported, Status: generated.PanelImportItemStatusUnsupported,
			TargetKind: "",
			Message:    "No client key was supplied, so subusers, schedules, databases, and backups were not read.",
		})

		return
	}

	for _, schedule := range server.Schedules {
		record(itemSpec{
			Kind: generated.PanelImportItemKindSchedule, SourceID: appSource + ":schedule:" + schedule.ID,
			SourceName: schedule.Name,
			Action:     generated.PanelImportItemActionUnsupported, Status: generated.PanelImportItemStatusUnsupported,
			TargetKind: "workflow",
			Message:    "Panel schedules are not converted. Create a Runtime workflow schedule instead.",
			Details:    map[string]any{"name": schedule.Name, "cron": schedule.Note},
		})
	}

	for _, database := range server.Databases {
		record(itemSpec{
			Kind: generated.PanelImportItemKindDatabase, SourceID: appSource + ":database:" + database.ID,
			SourceName: database.Name,
			Action:     generated.PanelImportItemActionUnsupported, Status: generated.PanelImportItemStatusUnsupported,
			TargetKind: "datastore",
			Message:    "Panel databases are not imported. Register a database and bind its outputs instead.",
			Details:    map[string]any{"name": database.Name},
		})
	}

	for _, backup := range server.Backups {
		record(itemSpec{
			Kind: generated.PanelImportItemKindBackup, SourceID: appSource + ":backup:" + backup.ID,
			SourceName: backup.Name,
			Action:     generated.PanelImportItemActionUnsupported, Status: generated.PanelImportItemStatusUnsupported,
			TargetKind: "backup",
			Message:    "Panel backups are not copied by a definition import and remain in the source panel.",
			Details:    map[string]any{"name": backup.Name},
		})
	}
}

func nodeByID(nodes []Node, id int) *Node {
	for index := range nodes {
		if nodes[index].ID == id {
			return &nodes[index]
		}
	}

	return nil
}

// orderAllocations returns the allocations of a server with the default one first. The panels name that one by its ID.
func orderAllocations(server *Server, node *Node) []Allocation {
	ordered := slices.Clone(server.Allocations)

	if node != nil {
		for _, allocation := range node.Allocations {
			belongs := allocation.ServerID != nil && *allocation.ServerID == server.ID

			known := slices.ContainsFunc(ordered, func(other Allocation) bool { return other.ID == allocation.ID })

			if !known && (belongs || allocation.ID == server.Allocation) {
				ordered = append(ordered, allocation)
			}
		}
	}

	ordered = slices.DeleteFunc(ordered, func(allocation Allocation) bool {
		return allocation.Port < 1 || allocation.Port > 65535
	})

	position := slices.IndexFunc(ordered, func(allocation Allocation) bool { return allocation.ID == server.Allocation })

	if position > 0 {
		primary := ordered[position]
		ordered = slices.Insert(slices.Delete(ordered, position, position+1), 0, primary)
	}

	return ordered
}

// allocationPorts returns each port once, because Runtime publishes a port on every address of the machine. A server
// without an allocation gets the default port.
func allocationPorts(allocations []Allocation) []int {
	ports := make([]int, 0, len(allocations)+1)

	for _, allocation := range allocations {
		if !slices.Contains(ports, allocation.Port) {
			ports = append(ports, allocation.Port)
		}
	}

	if len(ports) == 0 {
		ports = append(ports, egg.DefaultPort)
	}

	return ports
}

func serverSlug(server *Server) string {
	value := strings.ToLower(strings.ReplaceAll(server.UUID, "-", ""))
	if value == "" {
		value = "server-" + strconv.Itoa(server.ID)
	}

	clean := strings.Map(func(letter rune) rune {
		if letter >= 'a' && letter <= 'z' || letter >= '0' && letter <= '9' {
			return letter
		}

		return '-'
	}, value)

	clean = strings.Trim(clean, "-")
	if clean == "" {
		clean = "server-" + strconv.Itoa(server.ID)
	}

	if len(clean) > 80 {
		clean = clean[:80]
	}

	return clean
}

func scopeExists(ctx context.Context, source interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, workspaceID uuid.UUID, scopeID uuid.UUID) bool {
	var exists bool

	err := source.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM scopes WHERE workspace_id = $1 AND id = $2 AND kind = 'application')`,
		workspaceID, scopeID).Scan(&exists)

	return err == nil && exists
}

func scopeBySlug(ctx context.Context, source interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, workspaceID uuid.UUID, parent uuid.UUID, slug string) (uuid.UUID, error) {
	var id uuid.UUID

	err := source.QueryRow(ctx, `
		SELECT id FROM scopes WHERE workspace_id = $1 AND parent_id = $2 AND slug = $3 AND kind = 'application'`,
		workspaceID, parent, slug).Scan(&id)

	return id, err
}

func serverLabels(server *Server, node *Node, allocations []Allocation) map[string]string {
	labels := map[string]string{
		"panel.server":  server.UUID,
		"panel.name":    trimLabel(server.Name),
		"panel.node":    strconv.Itoa(server.NodeID),
		"panel.egg":     strconv.Itoa(server.EggID),
		"panel.primary": strconv.Itoa(allocationPorts(allocations)[0]),
	}

	if node != nil {
		labels["panel.node.name"] = trimLabel(node.Name)
		if node.Maintenance {
			labels["panel.node.maintenance"] = "true"
		}
	}

	ports := make([]string, 0, len(allocations))
	for _, allocation := range allocations {
		ports = append(ports, strconv.Itoa(allocation.Port))
	}

	if len(ports) > 0 {
		labels["panel.allocations"] = trimLabel(strings.Join(ports, ","))
	}

	return labels
}

func trimLabel(text string) string {
	if len(text) > 250 {
		return text[:250]
	}

	return text
}

func serverFingerprint(
	server *Server,
	info *eggInfo,
	ports []int,
	variables []variableOutcome,
	_ job,
) string {
	variableValues := map[string]string{}

	for _, variable := range variables {
		switch {
		case variable.Kind == template.KindSecret && variable.Secret != nil:
			variableValues[variable.Name] = "secret:" + strconv.Itoa(variable.Version)
		case variable.Literal != nil && variable.Action != generated.PanelImportItemActionSkip:
			variableValues[variable.Name] = "literal:" + *variable.Literal
		}
	}

	document := map[string]any{
		"name": server.Name, "uuid": server.UUID, "node": server.NodeID, "egg": server.EggID,
		"template": info.fingerprint, "ports": ports, "image": server.Image,
		"memory": server.Memory, "cpu": server.CPULimit, "variables": variableValues,
		"swap": server.Swap, "disk": server.Disk, "environment": serverEnvironment(server, info),
	}

	return hashValue(document)
}

func hashValue(value any) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		return ""
	}

	return hashBytes(encoded)
}

func hashBytes(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

func shortHash(value string) string {
	if len(value) > 16 {
		return value[:16]
	}

	return value
}

func faultMessage(err error) string {
	var failure *fault.Error
	if errors.As(err, &failure) {
		if failure.Message != "" {
			return failure.Message
		}

		return failure.Code
	}

	var panelErr *panelError
	if errors.As(err, &panelErr) {
		return panelErr.Code
	}

	return "internal_error"
}
