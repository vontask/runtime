package mirrors

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strconv"
	"time"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/intake"
	"github.com/vontask/runtime/internal/control/mirrors/remote"
)

const (
	// recoveryTimeout bounds one pass, which ends when it waits for a person.
	recoveryTimeout = 30 * time.Minute

	codeInvalid    = "mirror_invalid"
	codeOccupied   = "workspace_not_empty"
	codeForbidden  = "forbidden"
	codeContent    = "content_withheld"
	codeArchived   = "archived"
	codeDatastore  = "datastore_required"
	codeDependency = "dependency_missing"
	codeRedirected = "mirror_changed"
)

// task is a claimed recovery.
type task struct {
	id uuid.UUID

	workspace uuid.UUID

	lease uuid.UUID

	address string

	branch string

	commit *string

	dryRun bool

	skipMissing bool

	started bool

	author access.Principal
}

// item is one line of a plan. The place names where it goes in this workspace.
type item struct {
	kind generated.MirrorRecoveryItemKind

	source string

	action generated.MirrorRecoveryItemAction

	status generated.MirrorRecoveryItemStatus

	name string

	path string

	environment *string

	original *uuid.UUID

	scope *uuid.UUID

	place *uuid.UUID

	target *uuid.UUID

	// held is the version of the target, which has nothing to do with the one in the commit.
	held *int

	version *int

	digest *string

	size *int64

	uses *int

	code *string
}

func (item *item) key() string {
	return string(item.kind) + ":" + item.source
}

// Recover carries out every recovery that is waiting for a server.
func (handler *Handler) Recover(ctx context.Context) error {
	const renew = `
		UPDATE mirror_recoveries SET leased_until = now() + make_interval(secs => $3)
		WHERE id = $1 AND lease_id = $2 AND state = 'running'`

	for ctx.Err() == nil {
		claimed, err := handler.take(ctx)

		if err != nil || claimed == nil {
			return err
		}

		held, release := handler.sustain(ctx, renew, claimed.id, claimed.lease)
		limited, cancel := context.WithTimeout(held, recoveryTimeout)
		err = handler.rebuild(access.Attach(limited, claimed.author), claimed)
		lost := held.Err() != nil

		cancel()
		release()

		if ctx.Err() != nil || lost || errors.Is(err, errLost) {
			continue
		}

		if err == nil {
			continue
		}

		if err := handler.abandon(ctx, claimed, err); err != nil {
			return err
		}
	}

	return nil
}

func (handler *Handler) take(ctx context.Context) (*task, error) {
	const statement = `
		UPDATE mirror_recoveries r SET state = 'running', lease_id = $1, started_at = coalesce(started_at, now()),
			leased_until = now() + make_interval(secs => $2), updated_at = now()
		WHERE id = (
			SELECT id FROM mirror_recoveries
			WHERE state = 'queued' OR (state = 'running' AND (leased_until IS NULL OR leased_until < now()))
			ORDER BY id LIMIT 1 FOR UPDATE SKIP LOCKED
		)
		RETURNING id, workspace_id, lease_id, url, branch, commit, dry_run, skip_missing, started, author_kind,
			coalesce(author_id, '00000000-0000-0000-0000-000000000000'), author_name,
			coalesce(author_owner_id, '00000000-0000-0000-0000-000000000000'), coalesce(author_owner_name, '')`

	var claimed task

	author := &claimed.author

	err := handler.pool.QueryRow(ctx, statement, uuid.New(), leaseTime.Seconds()).Scan(
		&claimed.id, &claimed.workspace, &claimed.lease, &claimed.address, &claimed.branch, &claimed.commit,
		&claimed.dryRun, &claimed.skipMissing, &claimed.started, &author.Kind, &author.ID, &author.Name, &author.Owner,
		&author.OwnerName,
	)

	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("claim mirror recovery: %w", err)
	}

	return &claimed, nil
}

// authorise checks the permissions that every recovery needs.
func authorise(ctx context.Context, source database.Source, workspace uuid.UUID) error {
	return admit(
		ctx, source, workspace, access.WorkspaceManage, access.EnvironmentManage, access.ScopeManage,
		access.ConfigWrite, access.SecretUse,
	)
}

// revisit checks the author again, because time has passed since the request.
func (handler *Handler) revisit(ctx context.Context, claimed *task) error {
	const statement = `
		SELECT EXISTS (SELECT 1 FROM tokens WHERE id = $1 AND workspace_id = $2 AND revoked_at IS NULL
			AND (expires_at IS NULL OR expires_at > clock_timestamp()))`

	if claimed.author.Kind == access.KindToken {
		var active bool

		err := handler.pool.QueryRow(ctx, statement, claimed.author.ID, claimed.workspace).Scan(&active)

		if err != nil {
			return fmt.Errorf("read recovery author: %w", err)
		}

		if !active {
			return fault.Forbidden("The author's token has been revoked or has expired.")
		}
	}

	return authorise(ctx, handler.pool, claimed.workspace)
}

// rebuild goes on with a recovery from wherever it stopped. Every step finds what an earlier pass has already made.
func (handler *Handler) rebuild(ctx context.Context, claimed *task) error {
	if err := handler.revisit(ctx, claimed); err != nil {
		return err
	}

	read, err := handler.download(ctx, claimed)

	if err != nil {
		return err
	}

	assembly := newAssembly(handler, claimed, read)

	if err := assembly.plan(ctx); err != nil {
		return err
	}

	if claimed.dryRun {
		if !claimed.started {
			if err := refuseContent(ctx, handler.pool, claimed.workspace); err != nil {
				return err
			}
		}

		return handler.conclude(ctx, claimed, nil)
	}

	if err := handler.begin(ctx, claimed); err != nil {
		return err
	}

	if err := assembly.raise(ctx); err != nil {
		return err
	}

	missing, err := assembly.match(ctx)

	if err != nil {
		return err
	}

	if missing > 0 && !claimed.skipMissing {
		return handler.wait(ctx, claimed)
	}

	return assembly.draft(ctx)
}

// download reads the planned commit, or the end of the branch for a new plan. The credential goes only to the address
// that it was stored for.
func (handler *Handler) download(ctx context.Context, claimed *task) (*source, error) {
	const keep = `
		UPDATE mirror_recoveries SET commit = $3, source = $4, updated_at = now() WHERE id = $1 AND lease_id = $2`

	mirror, err := load(ctx, handler.pool, claimed.workspace, "")

	if err != nil {
		return nil, err
	}

	if mirror.address != claimed.address {
		return nil, fault.Conflict(codeRedirected, messages[codeRedirected])
	}

	mirror.branch = claimed.branch
	target, err := handler.reach(ctx, mirror)

	if err != nil {
		return nil, err
	}

	selection := remote.Selection{Depth: 1}

	if claimed.commit != nil {
		selection.Commit = plumbing.NewHash(*claimed.commit)
	}

	limited, cancel := context.WithTimeout(ctx, transferTimeout)

	defer cancel()

	hash, objects, err := handler.client.FetchObjects(limited, target, selection)

	if err != nil {
		return nil, err
	}

	if hash.IsZero() {
		return nil, &remote.Failure{Code: remote.CodeCommit}
	}

	read, err := readSource(objects, hash)

	if err != nil {
		return nil, err
	}

	claimed.commit = new(hash.String())
	origin := read.origin
	tag, err := handler.pool.Exec(ctx, keep, claimed.id, claimed.lease, hash.String(), generated.MirrorRecoverySource{
		Format: origin.Format, WorkspaceID: origin.Workspace.ID, Name: origin.Workspace.Name, Slug: origin.Workspace.Slug,
		Revision: origin.Revision.Number, PublishedAt: origin.Revision.PublishedAt,
	})

	if err != nil {
		return nil, fmt.Errorf("record mirror origin: %w", err)
	}

	if tag.RowsAffected() == 0 {
		return nil, errLost
	}

	return read, nil
}

// refuseContent makes sure that a recovery meets nothing that it could mix with.
func refuseContent(ctx context.Context, source database.Source, workspace uuid.UUID) error {
	const statement = `
		SELECT w.revision > 0 OR EXISTS (
			SELECT 1 FROM scopes WHERE workspace_id = w.id AND kind <> 'root' AND deleted_at IS NULL
		) OR EXISTS (SELECT 1 FROM templates WHERE workspace_id = w.id)
		FROM workspaces w WHERE w.id = $1`

	var occupied bool

	if err := source.QueryRow(ctx, statement, workspace).Scan(&occupied); err != nil {
		return fmt.Errorf("read workspace content: %w", err)
	}

	if occupied {
		return fault.Conflict(codeOccupied, "The workspace must have no revision, group, application, or template.")
	}

	return nil
}

// begin marks the moment from which the workspace has content of this recovery.
func (handler *Handler) begin(ctx context.Context, claimed *task) error {
	const statement = "UPDATE mirror_recoveries SET started = true WHERE id = $1 AND lease_id = $2"

	if claimed.started {
		return nil
	}

	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := refuseContent(ctx, tx, claimed.workspace); err != nil {
			return err
		}

		tag, err := tx.Exec(ctx, statement, claimed.id, claimed.lease)

		if err != nil {
			return fmt.Errorf("begin mirror recovery: %w", err)
		}

		if tag.RowsAffected() == 0 {
			return errLost
		}

		claimed.started = true

		return nil
	})
}

// assembly translates a commit into the objects of this workspace.
type assembly struct {
	handler *Handler

	task *task

	source *source

	items []*item

	index map[string]*item

	// environments, scopes, and templates map the IDs in the commit to those here.
	environments map[uuid.UUID]uuid.UUID

	scopes map[uuid.UUID]uuid.UUID

	templates map[uuid.UUID]uuid.UUID

	// versions maps each version of a template to its number here.
	versions map[uuid.UUID]map[int]int
}

func newAssembly(handler *Handler, claimed *task, read *source) *assembly {
	return &assembly{
		handler: handler, task: claimed, source: read, index: map[string]*item{},
		environments: map[uuid.UUID]uuid.UUID{}, scopes: map[uuid.UUID]uuid.UUID{},
		templates: map[uuid.UUID]uuid.UUID{}, versions: map[uuid.UUID]map[int]int{},
	}
}

func (assembly *assembly) add(planned item) *item {
	existing := assembly.index[planned.key()]

	if existing != nil {
		return existing
	}

	assembly.items = append(assembly.items, &planned)
	assembly.index[planned.key()] = &planned

	return &planned
}

func (assembly *assembly) find(kind generated.MirrorRecoveryItemKind, source string) *item {
	return assembly.index[string(kind)+":"+source]
}

// plan lists one item for each object of the commit, and keeps what an earlier pass has done.
func (assembly *assembly) plan(ctx context.Context) error {
	skipped := map[uuid.UUID]bool{}
	paths := map[uuid.UUID]string{}

	for _, environment := range assembly.source.environments {
		assembly.add(item{
			kind: generated.MirrorItemEnvironment, source: environment.ID.String(), name: environment.Slug,
			original: &environment.ID, action: generated.MirrorActionCreate, status: generated.MirrorItemPlanned,
		}).leave(environment.Archived)

		skipped[environment.ID] = environment.Archived
	}

	for _, scope := range assembly.source.scopes {
		paths[scope.ID] = scope.path

		if scope.parent == nil {
			continue
		}

		skipped[scope.ID] = scope.Archived || skipped[*scope.parent]

		assembly.add(item{
			kind: generated.MirrorItemScope, source: scope.ID.String(), name: scope.Name, path: scope.path,
			original: &scope.ID, action: generated.MirrorActionCreate, status: generated.MirrorItemPlanned,
		}).leave(skipped[scope.ID])
	}

	for _, found := range assembly.source.templates {
		assembly.planTemplate(found, paths[found.Scope], skipped[found.Scope])
	}

	enforced := false

	for _, scope := range assembly.source.scopes {
		if skipped[scope.ID] {
			continue
		}

		for _, layer := range scope.layers {
			if layer.environment != nil && skipped[layer.environment.ID] {
				continue
			}

			for _, entry := range layer.entries {
				enforced = enforced || entry.Mandatory

				assembly.planEntry(scope, layer, entry, paths)
			}
		}
	}

	for _, binding := range assembly.source.datastores {
		if skipped[binding.Scope] || (binding.Environment != nil && skipped[*binding.Environment]) {
			continue
		}

		assembly.add(item{
			kind: generated.MirrorItemDatastore, source: binding.ID.String(), name: binding.Datastore,
			path: paths[binding.Scope], environment: assembly.slug(binding.Environment), original: &binding.ID,
			action: generated.MirrorActionRestore, status: generated.MirrorItemSkipped, code: new(codeDatastore),
		})
	}

	if enforced {
		if err := admit(ctx, assembly.handler.pool, assembly.task.workspace, access.ConfigEnforce); err != nil {
			return err
		}
	}

	return assembly.save(ctx)
}

// leave marks something archived, which does not come back.
func (item *item) leave(archived bool) {
	if archived {
		item.action, item.status = generated.MirrorActionSkip, generated.MirrorItemSkipped
		item.code = new(codeArchived)
	}
}

func (assembly *assembly) slug(environment *uuid.UUID) *string {
	if environment == nil {
		return nil
	}

	for _, found := range assembly.source.environments {
		if found.ID == *environment {
			return &found.Slug
		}
	}

	return nil
}

func (assembly *assembly) planTemplate(found templateSource, home string, skipped bool) {
	planned := assembly.add(item{
		kind: generated.MirrorItemTemplate, source: found.ID.String(), name: found.Name, path: home,
		original: &found.ID, action: generated.MirrorActionCreate, status: generated.MirrorItemPlanned,
	})

	planned.leave(skipped)

	if skipped {
		return
	}

	for _, version := range found.Versions {
		if version.Withheld == "" {
			continue
		}

		assembly.add(item{
			kind: generated.MirrorItemContent, source: found.ID.String() + "/" + strconv.Itoa(version.Version),
			name: found.Name, path: home, original: &found.ID, version: new(version.Version),
			action: generated.MirrorActionRestore, status: generated.MirrorItemSkipped, code: new(codeContent),
		})
	}

	if len(found.definitions) == 0 {
		planned.action, planned.status = generated.MirrorActionSkip, generated.MirrorItemSkipped
		planned.code = new(codeContent)
	}
}

func (assembly *assembly) planEntry(
	scope scopeSource,
	layer layerSource,
	entry entrySource,
	paths map[uuid.UUID]string,
) {
	place := item{path: scope.path}

	if layer.environment != nil {
		place.environment = &layer.environment.Slug
	}

	line := place
	line.kind, line.source, line.name = generated.MirrorItemEntry, entry.ID.String(), entry.Path
	line.original = &entry.ID
	line.action, line.status = generated.MirrorActionCreate, generated.MirrorItemPlanned

	variable := generated.EntryKind(entry.Kind) == generated.EntryKindVariable

	if entry.Withheld != "" && !variable {
		line.kind, line.action = generated.MirrorItemContent, generated.MirrorActionRestore
		line.status, line.code = generated.MirrorItemSkipped, new(codeContent)
	}

	assembly.add(line)

	needed := place
	needed.action, needed.status = generated.MirrorActionSupply, generated.MirrorItemMissing

	switch {
	case entry.Asset != nil:
		holder := assembly.source.holder(entry.Asset.ID, scope.ID)
		needed.kind, needed.source = generated.MirrorItemAsset, entry.Asset.Digest+"/"+holder.String()
		needed.path = paths[holder]
		needed.name, needed.original = entry.Asset.Name, &entry.Asset.ID
		needed.version, needed.digest, needed.size = &entry.Asset.Version, &entry.Asset.Digest, entry.Size
		needed.environment = nil
	case entry.Withheld != "" && variable:
		// The value has to come back, and a secret is where it belongs.
		needed.kind, needed.source, needed.name = generated.MirrorItemSecret, entry.ID.String(), entry.Path
	case entry.variable != nil && entry.variable.Secret != nil:
		use := entry.variable.Secret
		secret, known := assembly.source.secrets[use.ID]

		if !known {
			return
		}

		needed.kind, needed.source, needed.name = generated.MirrorItemSecret, use.ID.String(), secret.Name
		needed.path, needed.environment = paths[secret.Scope], assembly.slug(secret.Environment)
		needed.original, needed.version = &secret.ID, use.Version

		if needed.version == nil {
			needed.version = &secret.Version
		}
	default:
		return
	}

	listed := assembly.add(needed)

	if listed.uses == nil {
		listed.uses = new(int)
	}

	*listed.uses++
}

// save stores the plan. An item that an earlier pass has settled keeps its target.
func (assembly *assembly) save(ctx context.Context) error {
	const statement = `
		INSERT INTO mirror_recovery_items AS i (id, workspace_id, recovery_id, kind, source, action, status, name,
			scope_path, environment, source_id, version, digest, size, uses, code)
		SELECT v.id, $1, $2, v.kind, v.source, v.action, v.status, v.name, v.scope_path, v.environment, v.source_id,
			v.version, v.digest, v.size, v.uses, v.code
		FROM jsonb_to_recordset($3) AS v (id uuid, kind text, source text, action text, status text, name text,
			scope_path text, environment text, source_id uuid, version int, digest text, size bigint, uses int, code text)
		ON CONFLICT (recovery_id, kind, source) DO UPDATE SET status = excluded.status, action = excluded.action,
			code = excluded.code WHERE i.target_id IS NULL`

	const read = `
		SELECT kind, source, action, status, scope_id, environment_id, target_id FROM mirror_recovery_items
		WHERE recovery_id = $1 AND target_id IS NOT NULL`

	rows := make([]map[string]any, 0, len(assembly.items))

	for _, line := range assembly.items {
		id, err := uuid.NewV7()

		if err != nil {
			return fmt.Errorf("create item ID: %w", err)
		}

		rows = append(rows, map[string]any{
			"id": id, "kind": line.kind, "source": line.source, "action": line.action, "status": line.status,
			"name": line.name, "scope_path": line.path, "environment": line.environment, "source_id": line.original,
			"version": line.version, "digest": line.digest, "size": line.size, "uses": line.uses, "code": line.code,
		})
	}

	task := assembly.task

	if _, err := assembly.handler.pool.Exec(ctx, statement, task.workspace, task.id, rows); err != nil {
		return fmt.Errorf("store recovery plan: %w", err)
	}

	settled, err := collect(ctx, assembly.handler.pool, func(row pgx.CollectableRow) (found item, err error) {
		err = row.Scan(
			&found.kind, &found.source, &found.action, &found.status, &found.scope, &found.place, &found.target,
		)

		return found, err
	}, read, task.id)

	if err != nil {
		return err
	}

	for _, found := range settled {
		if line := assembly.index[found.key()]; line != nil {
			line.action, line.status, line.target = found.action, found.status, found.target
			line.scope, line.place = found.scope, found.place
		}
	}

	return nil
}

// settle stores what became of an item, unless another server has the recovery now.
func (assembly *assembly) settle(ctx context.Context, source database.Source, line *item) error {
	const statement = `
		UPDATE mirror_recovery_items i SET action = $5, status = $6, scope_id = $7, environment_id = $8, target_id = $9,
			code = $10
		FROM mirror_recoveries r
		WHERE i.recovery_id = r.id AND r.id = $1 AND r.lease_id = $2 AND r.state = 'running' AND i.kind = $3
			AND i.source = $4`

	tag, err := source.Exec(
		ctx, statement, assembly.task.id, assembly.task.lease, line.kind, line.source, line.action, line.status,
		line.scope, line.place, line.target, line.code,
	)

	if err != nil {
		return fmt.Errorf("record recovered object: %w", err)
	}

	if tag.RowsAffected() == 0 {
		return errLost
	}

	return nil
}

func (line *item) apply(target uuid.UUID) {
	line.status, line.target = generated.MirrorItemApplied, &target
}

// raise creates environments, scopes, and templates.
func (assembly *assembly) raise(ctx context.Context) error {
	if err := assembly.raiseEnvironments(ctx); err != nil {
		return err
	}

	if err := assembly.raiseScopes(ctx); err != nil {
		return err
	}

	for _, found := range assembly.source.templates {
		line := assembly.find(generated.MirrorItemTemplate, found.ID.String())

		if line.status == generated.MirrorItemSkipped {
			continue
		}

		if err := assembly.raiseTemplate(ctx, found, line); err != nil {
			return err
		}
	}

	return nil
}

func (assembly *assembly) raiseEnvironments(ctx context.Context) error {
	const existing = "SELECT id FROM environments WHERE workspace_id = $1 AND slug = $2 AND archived_at IS NULL"

	handler, workspace := assembly.handler, assembly.task.workspace

	for _, environment := range assembly.source.environments {
		line := assembly.find(generated.MirrorItemEnvironment, environment.ID.String())

		if line.status == generated.MirrorItemSkipped {
			continue
		}

		if line.target == nil {
			err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
				var target uuid.UUID

				err := tx.QueryRow(ctx, existing, workspace, environment.Slug).Scan(&target)

				if err == nil {
					line.action = generated.MirrorActionMatch
				}

				if errors.Is(err, pgx.ErrNoRows) {
					var created generated.Environment

					created, err = handler.options.Scopes.AddEnvironment(ctx, tx, workspace, generated.EnvironmentCreate{
						Name: environment.Name, Slug: environment.Slug,
					})
					target = created.ID
				}

				if err != nil {
					return err
				}

				line.apply(target)

				return assembly.settle(ctx, tx, line)
			})

			if err != nil {
				return err
			}
		}

		assembly.environments[environment.ID] = *line.target
	}

	return nil
}

func (assembly *assembly) raiseScopes(ctx context.Context) error {
	const root = "SELECT id FROM scopes WHERE workspace_id = $1 AND kind = 'root'"

	const existing = `
		SELECT id FROM scopes WHERE workspace_id = $1 AND parent_id = $2 AND slug = $3 AND deleted_at IS NULL`

	handler, workspace := assembly.handler, assembly.task.workspace

	for _, scope := range assembly.source.scopes {
		var target uuid.UUID

		if scope.parent == nil {
			if err := handler.pool.QueryRow(ctx, root, workspace).Scan(&target); err != nil {
				return fmt.Errorf("read root scope: %w", err)
			}

			assembly.scopes[scope.ID] = target

			continue
		}

		line := assembly.find(generated.MirrorItemScope, scope.ID.String())

		if line.status == generated.MirrorItemSkipped {
			continue
		}

		if line.target == nil {
			parent := assembly.scopes[*scope.parent]
			slug := path.Base(scope.path)
			err := handler.pool.QueryRow(ctx, existing, workspace, parent, slug).Scan(&target)

			// A pass that stopped in between may have created it without recording that.
			if errors.Is(err, pgx.ErrNoRows) {
				var created generated.Scope

				created, err = handler.options.Scopes.AddScope(ctx, workspace, generated.ScopeCreate{
					Kind: generated.ScopeCreateKind(scope.Kind), Name: scope.Name, Slug: slug, ParentID: parent,
				})
				target = created.ID
			}

			if err != nil {
				return err
			}

			line.scope = &parent
			line.apply(target)

			if err := assembly.settle(ctx, handler.pool, line); err != nil {
				return err
			}
		}

		assembly.scopes[scope.ID] = *line.target
	}

	return nil
}

// raiseTemplate creates a template with all of its versions at once, so their numbers can be read from it again.
func (assembly *assembly) raiseTemplate(ctx context.Context, found templateSource, line *item) error {
	handler, workspace := assembly.handler, assembly.task.workspace
	numbers := map[int]int{}
	assembly.versions[found.ID] = numbers

	if line.target != nil {
		assembly.templates[found.ID] = *line.target

		return assembly.recall(ctx, found, *line.target)
	}

	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		var target uuid.UUID

		for _, version := range found.Versions {
			definition, held := found.definitions[version.Version]

			if !held {
				continue
			}

			body := generated.TemplateVersionCreate{
				Definition: definition, Note: nonempty(version.Note), Credentials: allow(version.Allowed),
			}

			if target == uuid.Nil {
				created, err := handler.options.Templates.AddTemplate(ctx, tx, workspace, generated.TemplateCreate{
					ScopeID: assembly.scopes[found.Scope], Name: found.Name, Description: &found.Description,
					Definition: body.Definition, Note: body.Note, Credentials: body.Credentials,
				})

				if err != nil {
					return err
				}

				target = created.ID
				numbers[version.Version] = 1

				continue
			}

			stored, err := handler.options.Templates.AddVersion(ctx, tx, workspace, target, body)

			if err != nil {
				return err
			}

			numbers[version.Version] = stored.Version
		}

		line.scope = new(assembly.scopes[found.Scope])
		line.apply(target)

		assembly.templates[found.ID] = target

		return assembly.settle(ctx, tx, line)
	})
}

// recall counts the versions as they were created. One that repeats its predecessor did not get a number of its own.
func (assembly *assembly) recall(ctx context.Context, found templateSource, target uuid.UUID) error {
	const statement = "SELECT latest_version FROM templates WHERE id = $1"

	var latest int

	if err := assembly.handler.pool.QueryRow(ctx, statement, target).Scan(&latest); err != nil {
		return fmt.Errorf("read recovered template: %w", err)
	}

	number := 0
	former := ""

	for _, version := range found.Versions {
		if _, held := found.definitions[version.Version]; !held {
			continue
		}

		if version.Digest != former {
			number++
		}

		former = version.Digest
		assembly.versions[found.ID][version.Version] = min(number, latest)
	}

	return nil
}

func nonempty(text string) *string {
	if text == "" {
		return nil
	}

	return &text
}

// allow repeats the decision that somebody made about the same content. It needs the permission to make it.
func allow(decided bool) *generated.CredentialDecisions {
	if !decided {
		return nil
	}

	return &generated.CredentialDecisions{All: new(generated.CredentialAllow)}
}

// match looks for the secrets and assets that the entries need, and counts those that are still missing.
func (assembly *assembly) match(ctx context.Context) (int, error) {
	const secret = `
		SELECT id, latest_version FROM secrets
		WHERE workspace_id = $1 AND scope_id = $2 AND environment_id IS NOT DISTINCT FROM $3 AND name = $4
			AND latest_version > 0`

	const asset = `
		SELECT a.id, v.version FROM assets a JOIN asset_versions v ON v.asset_id = a.id
		WHERE a.workspace_id = $1 AND a.scope_id = $2 AND a.archived_at IS NULL AND v.digest = $3
		ORDER BY v.created_at DESC LIMIT 1`

	places := map[string]uuid.UUID{}
	missing := 0

	for _, scope := range assembly.source.scopes {
		if target, reached := assembly.scopes[scope.ID]; reached {
			places[scope.path] = target
		}
	}

	for _, line := range assembly.items {
		needed := line.kind == generated.MirrorItemSecret || line.kind == generated.MirrorItemAsset
		place, reached := places[line.path]

		if !needed {
			continue
		}

		line.scope, line.place = &place, assembly.locate(line.environment)
		line.target = nil

		var target uuid.UUID

		err := pgx.ErrNoRows

		switch {
		case !reached || (line.environment != nil && line.place == nil):
			// Its place was not recovered, so nobody could put it there.
			line.scope = nil
		case line.kind == generated.MirrorItemSecret:
			err = assembly.handler.pool.QueryRow(
				ctx, secret, assembly.task.workspace, place, line.place, line.name,
			).Scan(&target, &line.held)
		default:
			err = assembly.handler.pool.QueryRow(
				ctx, asset, assembly.task.workspace, place, line.digest,
			).Scan(&target, &line.held)
		}

		switch {
		case errors.Is(err, pgx.ErrNoRows):
			line.action, line.status = generated.MirrorActionSupply, generated.MirrorItemMissing
			missing++
		case err != nil:
			return 0, fmt.Errorf("match recovered object: %w", err)
		default:
			line.action = generated.MirrorActionMatch
			line.apply(target)
		}

		if err := assembly.settle(ctx, assembly.handler.pool, line); err != nil {
			return 0, err
		}
	}

	return missing, nil
}

func (assembly *assembly) locate(slug *string) *uuid.UUID {
	if slug == nil {
		return nil
	}

	for _, environment := range assembly.source.environments {
		if target, reached := assembly.environments[environment.ID]; reached && environment.Slug == *slug {
			return &target
		}
	}

	return nil
}

// contribution is a change with the item that it comes from.
type contribution struct {
	line *item

	change generated.ChangePut
}

// draft writes every entry to one draft, which the normal review and publication follow.
func (assembly *assembly) draft(ctx context.Context) error {
	handler, task := assembly.handler, assembly.task

	declassifies := admit(ctx, handler.pool, task.workspace, access.SecretDeclassify) == nil

	var contributions []contribution
	var lines []*item

	for _, scope := range assembly.source.scopes {
		target, reached := assembly.scopes[scope.ID]

		if !reached {
			continue
		}

		for _, layer := range scope.layers {
			var environment *uuid.UUID

			if layer.environment != nil {
				place, reached := assembly.environments[layer.environment.ID]

				if !reached {
					continue
				}

				environment = &place
			}

			for _, entry := range layer.entries {
				line := assembly.find(generated.MirrorItemEntry, entry.ID.String())

				// Withheld content has an item of its own.
				if line == nil {
					continue
				}

				lines = append(lines, line)
				line.scope, line.place = &target, environment

				change, code, err := assembly.translate(entry, scope.ID)

				if err != nil {
					return err
				}

				if entry.Allowed && !declassifies {
					code = codeContent
				}

				if code != "" {
					line.leaveOut(code)

					continue
				}

				change.ScopeID, change.EnvironmentID = target, environment
				contributions = append(contributions, contribution{line: line, change: change})
			}
		}
	}

	changes := make([]generated.ChangePut, 0, len(contributions))

	for _, found := range contributions {
		found.line.status, found.line.code = generated.MirrorItemApplied, nil
		changes = append(changes, found.change)
	}

	var failed *item

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		title := fmt.Sprintf("Recover revision %d of %s", assembly.source.origin.Revision.Number, assembly.title())

		draft, err := handler.options.Drafts.DraftChanges(
			ctx, tx, task.workspace, title, changes, func(position int, err error) error {
				var refusal *fault.Error

				// Other rules can find a credential where those of the mirrored workspace found none.
				if errors.As(err, &refusal) && refusal.Code == intake.CodeDetected {
					contributions[position].line.leaveOut(codeContent)

					return nil
				}

				failed = contributions[position].line

				return err
			},
		)

		if err != nil {
			return err
		}

		for _, line := range lines {
			if err := assembly.settle(ctx, tx, line); err != nil {
				return err
			}
		}

		return handler.finish(ctx, tx, task, &draft.ID)
	})

	if err != nil && failed != nil {
		failed.status, failed.code = generated.MirrorItemFailed, new(codeOf(err))

		if err := assembly.settle(ctx, handler.pool, failed); err != nil {
			return err
		}
	}

	return err
}

// title is the name of the mirrored workspace, which comes from outside.
func (assembly *assembly) title() string {
	name := []rune(plainName(assembly.source.origin.Workspace.Name))

	return string(name[:min(len(name), 80)])
}

func (line *item) leaveOut(code string) {
	line.status, line.code, line.action = generated.MirrorItemSkipped, &code, generated.MirrorActionRestore
}

// translate makes a change of an entry, or returns a code when something that it needs is not here.
func (assembly *assembly) translate(entry entrySource, scope uuid.UUID) (generated.ChangePut, string, error) {
	change := generated.ChangePut{
		Kind: generated.EntryKind(entry.Kind), Path: entry.Path, Mandatory: &entry.Mandatory,
		Credentials: allow(entry.Allowed),
	}

	for _, selector := range []struct {
		from []uuid.UUID

		into **[]uuid.UUID
	}{{entry.Include, &change.Include}, {entry.Exclude, &change.Exclude}} {
		found := []uuid.UUID{}

		for _, id := range selector.from {
			if target, reached := assembly.scopes[id]; reached {
				found = append(found, target)
			}
		}

		if len(found) > 0 {
			*selector.into = &found
		}
	}

	// Without any of its applications, the entry would apply to all of them.
	if len(entry.Include) > 0 && change.Include == nil {
		return change, codeDependency, nil
	}

	switch change.Kind {
	case generated.EntryKindFile:
		change.File = &generated.FileInput{
			Base64:     new(base64.StdEncoding.EncodeToString(entry.content)),
			Executable: &entry.Executable, Template: &entry.Template,
		}
	case generated.EntryKindPatch:
		change.Patch, change.Template = new(json.RawMessage(entry.content)), &entry.Template
	case generated.EntryKindWorkload:
		workload, code, err := assembly.pin(entry.content)
		change.Workload = &workload

		return change, code, err
	case generated.EntryKindAsset:
		holder := assembly.source.holder(entry.Asset.ID, scope)
		line := assembly.find(generated.MirrorItemAsset, entry.Asset.Digest+"/"+holder.String())

		if line == nil || line.target == nil {
			return change, codeDependency, nil
		}

		change.Asset = &generated.AssetReference{ID: *line.target, Version: line.held, Executable: &entry.Executable}
	case generated.EntryKindVariable:
		return assembly.translateVariable(change, entry)
	}

	return change, "", nil
}

func (assembly *assembly) translateVariable(
	change generated.ChangePut,
	entry entrySource,
) (generated.ChangePut, string, error) {
	if entry.variable != nil && entry.variable.Literal != nil {
		change.Variable = &generated.VariableSource{Literal: entry.variable.Literal}

		return change, "", nil
	}

	source := entry.ID.String()

	if entry.variable != nil {
		source = entry.variable.Secret.ID.String()
	}

	line := assembly.find(generated.MirrorItemSecret, source)

	if line == nil || line.target == nil {
		return change, codeDependency, nil
	}

	reference := &generated.SecretReference{ID: *line.target}

	// Versions begin again with the new secret, so a fixed one becomes the newest.
	if entry.variable != nil && entry.variable.Secret.Version != nil {
		reference.Version = line.held
	}

	change.Variable = &generated.VariableSource{Secret: reference}

	return change, "", nil
}

// pin translates the template beneath a workload.
func (assembly *assembly) pin(content []byte) (json.RawMessage, string, error) {
	const name = "template"

	var members map[string]json.RawMessage

	if json.Unmarshal(content, &members) != nil {
		return nil, "", &flaw{path: fileWorkload}
	}

	pinned, found := members[name]

	if !found || string(pinned) == "null" {
		return content, "", nil
	}

	var reference struct {
		ID uuid.UUID `json:"id"`

		Version int `json:"version"`
	}

	if json.Unmarshal(pinned, &reference) != nil {
		return nil, "", &flaw{path: fileWorkload}
	}

	target, known := assembly.templates[reference.ID]
	version, held := assembly.versions[reference.ID][reference.Version]

	if !known || !held {
		return content, codeDependency, nil
	}

	var err error

	members[name], err = json.Marshal(map[string]any{"id": target, "version": version})

	if err != nil {
		return nil, "", fmt.Errorf("encode template reference: %w", err)
	}

	changed, err := json.Marshal(members)

	if err != nil {
		return nil, "", fmt.Errorf("encode workload: %w", err)
	}

	return changed, "", nil
}

// wait leaves a recovery until somebody has supplied what is missing.
func (handler *Handler) wait(ctx context.Context, claimed *task) error {
	const statement = `
		UPDATE mirror_recoveries SET state = 'waiting', lease_id = NULL, leased_until = NULL, updated_at = now()
		WHERE id = $1 AND lease_id = $2`

	if _, err := handler.pool.Exec(ctx, statement, claimed.id, claimed.lease); err != nil {
		return fmt.Errorf("pause mirror recovery: %w", err)
	}

	return nil
}

func (handler *Handler) conclude(ctx context.Context, claimed *task, draft *uuid.UUID) error {
	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		return handler.finish(ctx, tx, claimed, draft)
	})
}

func (handler *Handler) finish(ctx context.Context, tx pgx.Tx, claimed *task, draft *uuid.UUID) error {
	const statement = `
		UPDATE mirror_recoveries SET state = 'succeeded', draft_id = $3, code = NULL, message = NULL, finished_at = now(),
			lease_id = NULL, leased_until = NULL, updated_at = now()
		WHERE id = $1 AND lease_id = $2`

	tag, err := tx.Exec(ctx, statement, claimed.id, claimed.lease, draft)

	if err != nil {
		return fmt.Errorf("finish mirror recovery: %w", err)
	}

	if tag.RowsAffected() == 0 {
		return errLost
	}

	details := map[string]any{"dryRun": claimed.dryRun}

	if draft != nil {
		details["draftId"] = *draft
	}

	return chronicle(ctx, tx, claimed, audit.Record{Action: "mirror_recovery.completed", Details: details})
}

// abandon records why a recovery stopped. What it has created stays, and a later attempt finds it.
func (handler *Handler) abandon(ctx context.Context, claimed *task, failure error) error {
	const statement = `
		UPDATE mirror_recoveries SET state = 'failed', code = $3, message = $4, finished_at = now(), lease_id = NULL,
			leased_until = NULL, updated_at = now()
		WHERE id = $1 AND lease_id = $2`

	code := codeOf(failure)
	message := explain(&code)

	var refusal *fault.Error
	var wrong *flaw

	switch {
	case errors.As(failure, &wrong):
		message = new("The file " + strconv.Quote(clip(wrong.path)) + " is missing, damaged, or was edited.")
	case code != codeForbidden && errors.As(failure, &refusal):
		message = &refusal.Message
	case code == codeInternal:
		handler.options.Logger.ErrorContext(
			ctx, "A recovery from a Git mirror failed.", "recovery", claimed.id, "error", failure,
		)
	}

	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, statement, claimed.id, claimed.lease, code, message)

		if err != nil {
			return fmt.Errorf("stop mirror recovery: %w", err)
		}

		if tag.RowsAffected() == 0 {
			return nil
		}

		return chronicle(access.Attach(ctx, claimed.author), tx, claimed, audit.Record{
			Action: "mirror_recovery.failed", Outcome: audit.Failed, Code: code,
			Details: map[string]any{"dryRun": claimed.dryRun},
		})
	})
}

func clip(text string) string {
	letters := []rune(text)

	return string(letters[:min(len(letters), 200)])
}

func codeOf(err error) string {
	var refusal *fault.Error
	var wrong *flaw

	code := remote.Code(err)

	switch {
	case code != "":
		return code
	case errors.Is(err, errFormat):
		return codeFormat
	case errors.As(err, &wrong):
		return codeInvalid
	case errors.As(err, &refusal):
		return refusal.Code
	default:
		return codeInternal
	}
}

func chronicle(ctx context.Context, tx pgx.Tx, claimed *task, record audit.Record) error {
	record.Workspace, record.Kind, record.Resource = claimed.workspace, "mirror_recovery", claimed.id
	record.Details["host"] = hostOf(claimed.address)
	record.Details["branch"] = claimed.branch

	if claimed.commit != nil {
		record.Details["commit"] = *claimed.commit
	}

	return audit.Write(ctx, tx, record)
}
