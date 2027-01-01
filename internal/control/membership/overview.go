package membership

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// accessFilter is what an access overview query narrows its findings to.
type accessFilter struct {
	Subject *uuid.UUID

	Role string

	Permission access.Permission

	Scope *uuid.UUID

	Group *uuid.UUID

	Instance *uuid.UUID

	Environment *uuid.UUID

	Origin generated.AccessOrigin

	Reader *uuid.UUID

	Self bool
}

type accessCursor struct {
	ScopeSubject *uuid.UUID `json:"ss,omitempty"`

	Scope *uuid.UUID `json:"s,omitempty"`

	InstanceSubject *uuid.UUID `json:"is,omitempty"`

	Instance *uuid.UUID `json:"i,omitempty"`
}

// rawAccessFinding keeps the source finding in one of the two ordered streams until the page is merged.
type rawAccessFinding struct {
	kind string

	subject uuid.UUID

	target uuid.UUID

	scopes *access.ScopeFinding

	instances *access.Finding
}

func (raw rawAccessFinding) orderKey() (int, uuid.UUID, uuid.UUID) {
	rank := 1

	if raw.kind == "scope" {
		rank = 0
	}

	return rank, raw.subject, raw.target
}

func compareUUID(first, second uuid.UUID) int {
	return bytes.Compare(first[:], second[:])
}

func compareRaw(first, second rawAccessFinding) int {
	firstRank, firstSubject, firstTarget := first.orderKey()
	secondRank, secondSubject, secondTarget := second.orderKey()

	return cmp.Or(
		compareUUID(firstSubject, secondSubject), cmp.Compare(firstRank, secondRank),
		compareUUID(firstTarget, secondTarget),
	)
}

func readFilter(params generated.GetAccessOverviewParams) accessFilter {
	filter := accessFilter{
		Subject: params.SubjectID, Permission: permissionValue(params.Permission), Scope: params.ScopeID,
		Group: params.GroupID, Instance: params.InstanceID, Environment: params.EnvironmentID,
	}

	if params.Role != nil {
		filter.Role = *params.Role
	}

	if params.Origin != nil {
		filter.Origin = *params.Origin
	}

	return filter
}

func permissionValue(permission *generated.Permission) access.Permission {
	if permission == nil {
		return ""
	}

	return *permission
}

func selfFilter(params generated.GetSelfAccessParams) accessFilter {
	filter := accessFilter{
		Permission: permissionValue(params.Permission), Scope: params.ScopeID, Group: params.GroupID,
		Instance: params.InstanceID, Environment: params.EnvironmentID, Self: true,
	}

	if params.Role != nil {
		filter.Role = *params.Role
	}

	if params.Origin != nil {
		filter.Origin = *params.Origin
	}

	return filter
}

func (filter accessFilter) inquiry(subject *uuid.UUID, after *access.Pair, limit int) access.Inquiry {
	return access.Inquiry{
		Subject: subject, Instance: filter.Instance, Group: filter.Group,
		Scope: filter.Scope, Environment: filter.Environment, Role: filter.Role, Permission: filter.Permission,
		Origin: string(filter.Origin), Reader: filter.Reader, After: after, Limit: limit,
	}
}

// readerAccess requires permission to read other people's access. self skips it.
func readerAccess(ctx context.Context, source database.Source, workspace uuid.UUID) error {
	if access.Current(ctx).Kind == access.KindPlugin {
		return fault.Forbidden("Only a person can read the access of others.")
	}

	if err := access.Anywhere(ctx, source, workspace, access.AccessManage); err == nil {
		return nil
	}

	var granted, auditor bool
	query := `SELECT count(*) > 0, coalesce(bool_or(role = 'auditor'), false)
		FROM grants WHERE workspace_id = $1 AND subject_id = $2`

	if err := source.QueryRow(ctx, query, workspace, access.Subject(ctx)).Scan(&granted, &auditor); err != nil {
		return fmt.Errorf("read overview grants: %w", err)
	}

	if !granted {
		return fault.Missing("workspace")
	}

	if !auditor {
		return fault.Forbidden("You need the access.manage permission or the auditor role.")
	}

	return nil
}

func readerFull(ctx context.Context, source database.Source, workspace uuid.UUID) (bool, error) {
	const query = `
		SELECT EXISTS (
			SELECT 1 FROM grants g JOIN workspaces w ON w.id = g.workspace_id AND w.root_scope_id = g.scope_id
			WHERE g.workspace_id = $1 AND g.subject_id = $2 AND g.environment_id IS NULL
				AND (g.authority && $3::text[] OR g.role = 'auditor')
		)`

	var full bool

	err := source.QueryRow(
		ctx, query, workspace, access.Subject(ctx), access.Allowed(ctx, access.AccessManage),
	).Scan(&full)

	if err != nil {
		return false, fmt.Errorf("read overview coverage: %w", err)
	}

	return full, nil
}

func (handler *Handler) GetAccessOverview(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.GetAccessOverviewParams,
) {
	ctx := r.Context()

	if err := readerAccess(ctx, handler.pool, workspace); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	filter := readFilter(params)
	filter.Reader = new(uuid.UUID)
	*filter.Reader = access.Subject(ctx)

	page, err := handler.readAccessPage(ctx, handler.pool, workspace, filter, params.Cursor, params.Limit, true)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, page)
}

func (handler *Handler) GetSelfAccess(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.GetSelfAccessParams,
) {
	ctx := r.Context()
	principal := access.Current(ctx)

	var belongs bool

	switch principal.Kind {
	case access.KindToken:
		belongs = principal.Workspace == workspace
	case access.KindUser:
		if err := handler.pool.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM members WHERE workspace_id = $1 AND user_id = $2)`,
			workspace, principal.ID).Scan(&belongs); err != nil {
			httpapi.Fail(w, r, fmt.Errorf("read membership: %w", err))

			return
		}
	}

	if !belongs {
		httpapi.Fail(w, r, fault.Missing("workspace"))

		return
	}

	filter := selfFilter(params)
	subject := principal.ID
	filter.Subject = &subject

	page, err := handler.readAccessPage(ctx, handler.pool, workspace, filter, params.Cursor, params.Limit, false)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, page)
}

// readAccessPage reads both ordered streams and merges one page. With summary, it also adds the workspace summary.
func (handler *Handler) readAccessPage(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	filter accessFilter,
	cursor *string,
	rawLimit *int,
	withSummary bool,
) (generated.AccessOverviewPage, error) {
	page := generated.AccessOverviewPage{Items: []generated.AccessFinding{}}
	limit := httpapi.Limit(rawLimit)

	after, err := httpapi.Position[accessCursor](cursor)

	if err != nil {
		return page, err
	}

	if filter.Self {
		page.Incomplete = false
	} else {
		full, err := readerFull(ctx, source, workspace)

		if err != nil {
			return page, err
		}

		page.Incomplete = !full
	}

	var scopeAfter, instanceAfter *access.Pair

	if after != nil {
		if after.ScopeSubject != nil && after.Scope != nil {
			scopeAfter = &access.Pair{Subject: *after.ScopeSubject, Instance: *after.Scope}
		}

		if after.InstanceSubject != nil && after.Instance != nil {
			instanceAfter = &access.Pair{Subject: *after.InstanceSubject, Instance: *after.Instance}
		}
	}

	base := filter.inquiry(filter.Subject, nil, limit+1)
	base.Workspace = workspace

	scopeInquiry := base
	scopeInquiry.After = scopeAfter

	instanceInquiry := base
	instanceInquiry.After = instanceAfter

	scopeFindings, err := access.ExplainScopes(ctx, source, scopeInquiry)

	if err != nil {
		return page, err
	}

	instanceFindings, err := access.Explain(ctx, source, instanceInquiry)

	if err != nil {
		return page, err
	}

	raw := make([]rawAccessFinding, 0, len(scopeFindings)+len(instanceFindings))

	for index := range scopeFindings {
		finding := &scopeFindings[index]
		raw = append(raw, rawAccessFinding{
			kind: "scope", subject: finding.Subject, target: finding.Scope, scopes: finding,
		})
	}

	for index := range instanceFindings {
		finding := &instanceFindings[index]
		raw = append(raw, rawAccessFinding{
			kind: "instance", subject: finding.Subject, target: finding.Instance, instances: finding,
		})
	}

	slices.SortFunc(raw, compareRaw)

	more := len(raw) > limit

	if more {
		raw = raw[:limit]
	}

	var nextScope, nextInstance *uuid.UUID
	var nextScopeSubject, nextInstanceSubject *uuid.UUID

	if after != nil {
		nextScope, nextScopeSubject = after.Scope, after.ScopeSubject
		nextInstance, nextInstanceSubject = after.Instance, after.InstanceSubject
	}

	for _, item := range raw {
		if item.kind == "scope" {
			nextScopeSubject = &item.subject
			nextScope = &item.target
		} else {
			nextInstanceSubject = &item.subject
			nextInstance = &item.target
		}
	}

	if more {
		encoded, err := json.Marshal(accessCursor{
			ScopeSubject: nextScopeSubject, Scope: nextScope, InstanceSubject: nextInstanceSubject,
			Instance: nextInstance,
		})

		if err != nil {
			return page, err
		}

		token := encodeCursor(encoded)
		page.NextCursor = &token
	}

	findings, redacted, err := handler.materialize(ctx, source, workspace, raw)

	if err != nil {
		return page, err
	}

	page.Items = findings
	page.Incomplete = page.Incomplete || redacted

	if withSummary && !filter.Self {
		summary, err := readAccessSummary(ctx, source, workspace, !page.Incomplete)

		if err != nil {
			return page, err
		}

		page.Summary = &summary
	}

	return page, nil
}

func encodeCursor(content []byte) string {
	return base64.RawURLEncoding.EncodeToString(content)
}

func (handler *Handler) materialize(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	raw []rawAccessFinding,
) ([]generated.AccessFinding, bool, error) {
	if len(raw) == 0 {
		return []generated.AccessFinding{}, false, nil
	}

	findings := make([]generated.AccessFinding, len(raw))
	for index := range findings {
		findings[index] = generated.AccessFinding{
			Permissions: []generated.Permission{}, Reasons: []generated.AccessReason{},
		}
	}

	subjects := map[uuid.UUID]bool{}
	instances := map[uuid.UUID]bool{}
	roles := map[uuid.UUID]bool{}
	instanceIDs := []uuid.UUID{}

	for index, item := range raw {
		subjects[item.subject] = true
		findings[index].Subject.ID = item.subject

		if item.kind == "scope" {
			target := &findings[index].Target
			target.Kind = generated.AccessTargetKindScope
			target.ID = item.target
		} else {
			target := &findings[index].Target
			target.Kind = generated.AccessTargetKindInstance
			target.ID = item.target
			instances[item.target] = true
			instanceIDs = append(instanceIDs, item.target)
		}

		for _, reason := range item.reasons() {
			if reason.RoleID != nil {
				roles[*reason.RoleID] = true
			}
		}

		findings[index].Permissions = item.permissions()
	}

	subjectIDs := keys(subjects)
	roleIDs := keys(roles)
	slices.SortFunc(instanceIDs, compareUUID)
	instanceIDs = slices.Compact(instanceIDs)

	names, err := readSubjectNames(ctx, source, workspace, subjectIDs)

	if err != nil {
		return nil, false, err
	}

	roleNames, err := readRoleNames(ctx, source, workspace, roleIDs)

	if err != nil {
		return nil, false, err
	}

	instanceInfo, err := readInstanceInfo(ctx, source, workspace, instanceIDs)

	if err != nil {
		return nil, false, err
	}

	allScopes, err := readScopeInfo(ctx, source, workspace)

	if err != nil {
		return nil, false, err
	}

	edges, err := readGroupEdges(ctx, source, workspace)

	if err != nil {
		return nil, false, err
	}

	direct, err := readDirectMatches(ctx, source, workspace, instanceIDs)

	if err != nil {
		return nil, false, err
	}

	graph := provenanceGraph{scopes: allScopes, children: graphChildren(edges)}
	redacted := false

	for index, item := range raw {
		finding := &findings[index]
		subject, ok := names[item.subject]

		if !ok {
			subject = generated.Subject{ID: item.subject, Kind: generated.SubjectKindUser, Name: item.subject.String()}
		}

		finding.Subject = subject

		if item.kind == "scope" {
			info, ok := allScopes[item.target]

			if !ok {
				continue
			}

			finding.Target.Name = info.name
			finding.Target.Path = optionalString(scopePath(info))
			kind := info.kind
			finding.Target.ScopeKind = &kind

			if !info.visible {
				redacted = true
				finding.Target.Name = hiddenName(info.kind)
				finding.Target.Path = nil
			}
		} else {
			info, ok := instanceInfo[item.target]

			if !ok {
				continue
			}

			finding.Target.Name = info.name
			application := info.application
			environment := info.environment
			finding.Target.ApplicationID = &application
			finding.Target.EnvironmentID = &environment
		}

		reasons := item.reasons()

		for reasonIndex := range reasons {
			reason := reasons[reasonIndex]
			converted, hidden := convertReason(reason, allScopes, roleNames)

			if hidden {
				redacted = true
			}

			if item.kind == "instance" {
				converted.Membership = &[]generated.AccessMembership{}
				membership, hidden := graph.explain(
					allScopes, direct, item.target, reason, instanceInfo[item.target],
				)

				if hidden {
					redacted = true
				}

				if len(membership) > 0 {
					converted.Membership = &membership
				}
			}

			finding.Reasons = append(finding.Reasons, converted)
		}
	}

	return findings, redacted, nil
}

func (item rawAccessFinding) reasons() []access.Reason {
	if item.kind == "scope" && item.scopes != nil {
		return item.scopes.Reasons
	}

	if item.instances != nil {
		return item.instances.Reasons
	}

	return nil
}

func (item rawAccessFinding) permissions() []generated.Permission {
	var permissions []generated.Permission

	if item.kind == "scope" && item.scopes != nil {
		permissions = item.scopes.Permissions
	} else if item.instances != nil {
		permissions = item.instances.Permissions
	}

	if permissions == nil {
		return []generated.Permission{}
	}

	return permissions
}

func keys(set map[uuid.UUID]bool) []uuid.UUID {
	found := make([]uuid.UUID, 0, len(set))

	for id := range set {
		found = append(found, id)
	}

	slices.SortFunc(found, compareUUID)

	return found
}

func optionalString(text string) *string {
	if text == "" {
		return nil
	}

	return &text
}

func hiddenName(kind generated.ScopeKind) string {
	switch kind {
	case generated.ScopeKindGroup:
		return "Hidden group"
	case generated.ScopeKindApplication:
		return "Hidden application"
	default:
		return "Hidden workspace"
	}
}

type scopeInfo struct {
	id uuid.UUID

	kind generated.ScopeKind

	name string

	path string

	lineage []uuid.UUID

	visible bool
}

func scopePath(info scopeInfo) string {
	if !info.visible {
		return ""
	}

	return info.path
}

func readScopeInfo(ctx context.Context, source database.Source, workspace uuid.UUID) (map[uuid.UUID]scopeInfo, error) {
	statement := `
		SELECT s.id, s.kind, s.name, scope_path(s.lineage), s.lineage, ` + access.ScopedNameable(ctx, "s", 2) + `
		FROM scopes s WHERE s.workspace_id = $1`

	rows, err := source.Query(ctx, statement, workspace, access.Subject(ctx))

	if err != nil {
		return nil, fmt.Errorf("read scopes for access: %w", err)
	}

	defer rows.Close()

	scopes := map[uuid.UUID]scopeInfo{}

	for rows.Next() {
		var info scopeInfo

		if err := rows.Scan(&info.id, &info.kind, &info.name, &info.path, &info.lineage, &info.visible); err != nil {
			return nil, fmt.Errorf("read scopes for access: %w", err)
		}

		scopes[info.id] = info
	}

	return scopes, rows.Err()
}

func readSubjectNames(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	ids []uuid.UUID,
) (map[uuid.UUID]generated.Subject, error) {
	const statement = `
		SELECT s.id, 'user'::text, u.name FROM unnest($2::uuid[]) AS s (id) JOIN users u ON u.id = s.id
		UNION ALL
		SELECT s.id, 'token'::text, t.name FROM unnest($2::uuid[]) AS s (id)
		JOIN tokens t ON t.id = s.id AND t.workspace_id = $1`

	rows, err := source.Query(ctx, statement, workspace, ids)

	if err != nil {
		return nil, fmt.Errorf("read subjects for access: %w", err)
	}

	defer rows.Close()

	names := map[uuid.UUID]generated.Subject{}

	for rows.Next() {
		var subject generated.Subject

		if err := rows.Scan(&subject.ID, &subject.Kind, &subject.Name); err != nil {
			return nil, fmt.Errorf("read subjects for access: %w", err)
		}

		names[subject.ID] = subject
	}

	return names, rows.Err()
}

func readRoleNames(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	ids []uuid.UUID,
) (map[uuid.UUID]string, error) {
	const statement = "SELECT id, name FROM roles WHERE workspace_id = $1 AND id = ANY ($2)"

	rows, err := source.Query(ctx, statement, workspace, ids)

	if err != nil {
		return nil, fmt.Errorf("read roles for access: %w", err)
	}

	defer rows.Close()

	names := map[uuid.UUID]string{}

	for rows.Next() {
		var id uuid.UUID
		var name string

		if err := rows.Scan(&id, &name); err != nil {
			return nil, fmt.Errorf("read roles for access: %w", err)
		}

		names[id] = name
	}

	return names, rows.Err()
}

type instanceInfo struct {
	name string

	application uuid.UUID

	environment uuid.UUID
}

func readInstanceInfo(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	ids []uuid.UUID,
) (map[uuid.UUID]instanceInfo, error) {
	const statement = "SELECT id, name, application_id, environment_id FROM instances WHERE workspace_id = $1 AND id = ANY ($2)"

	rows, err := source.Query(ctx, statement, workspace, ids)

	if err != nil {
		return nil, fmt.Errorf("read instances for access: %w", err)
	}

	defer rows.Close()

	found := map[uuid.UUID]instanceInfo{}

	for rows.Next() {
		var id uuid.UUID
		var info instanceInfo

		if err := rows.Scan(&id, &info.name, &info.application, &info.environment); err != nil {
			return nil, fmt.Errorf("read instances for access: %w", err)
		}

		found[id] = info
	}

	return found, rows.Err()
}

func readGroupEdges(ctx context.Context, source database.Source, workspace uuid.UUID) ([][2]uuid.UUID, error) {
	const statement = "SELECT parent_id, child_id FROM group_edges WHERE workspace_id = $1"

	rows, err := source.Query(ctx, statement, workspace)

	if err != nil {
		return nil, fmt.Errorf("read group edges for access: %w", err)
	}

	defer rows.Close()

	var edges [][2]uuid.UUID

	for rows.Next() {
		var edge [2]uuid.UUID

		if err := rows.Scan(&edge[0], &edge[1]); err != nil {
			return nil, fmt.Errorf("read group edges for access: %w", err)
		}

		edges = append(edges, edge)
	}

	return edges, rows.Err()
}

type directMatch struct {
	group uuid.UUID

	cause generated.AccessCause
}

func readDirectMatches(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	instanceIDs []uuid.UUID,
) (map[uuid.UUID][]directMatch, error) {
	const statement = `
		SELECT instance_id, group_id, cause FROM group_matches
		WHERE workspace_id = $1 AND instance_id = ANY ($2)`

	rows, err := source.Query(ctx, statement, workspace, instanceIDs)

	if err != nil {
		return nil, fmt.Errorf("read group matches for access: %w", err)
	}

	defer rows.Close()

	found := map[uuid.UUID][]directMatch{}

	for rows.Next() {
		var instance uuid.UUID
		var match directMatch
		var cause string

		if err := rows.Scan(&instance, &match.group, &cause); err != nil {
			return nil, fmt.Errorf("read group matches for access: %w", err)
		}

		match.cause = generated.AccessCause(cause)
		found[instance] = append(found[instance], match)
	}

	return found, rows.Err()
}

func graphChildren(edges [][2]uuid.UUID) map[uuid.UUID][]uuid.UUID {
	children := map[uuid.UUID][]uuid.UUID{}

	for _, edge := range edges {
		children[edge[0]] = append(children[edge[0]], edge[1])
	}

	return children
}

type provenanceGraph struct {
	scopes map[uuid.UUID]scopeInfo

	children map[uuid.UUID][]uuid.UUID
}

func (graph provenanceGraph) shortPaths(root uuid.UUID, goals map[uuid.UUID]bool) map[uuid.UUID][]uuid.UUID {
	paths := map[uuid.UUID][]uuid.UUID{root: {root}}
	queue := []uuid.UUID{root}

	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]

		for _, child := range graph.children[current] {
			if _, seen := paths[child]; seen {
				continue
			}

			paths[child] = append(slices.Clone(paths[current]), child)
			queue = append(queue, child)
		}
	}

	return paths
}

// explain returns why an instance belongs beneath a grant's scope, as direct holders and shortest paths from the scope.
func (graph provenanceGraph) explain(
	scopes map[uuid.UUID]scopeInfo,
	direct map[uuid.UUID][]directMatch,
	instance uuid.UUID,
	reason access.Reason,
	info instanceInfo,
) ([]generated.AccessMembership, bool) {
	// A grant on one instance reaches it directly; it has no group provenance of its own.
	if reason.Instance != nil || reason.Scope == nil {
		return nil, false
	}

	grantScope := *reason.Scope

	if reason.Home {
		application, ok := scopes[info.application]

		if !ok {
			return nil, false
		}

		start := slices.Index(application.lineage, grantScope)

		if start < 0 {
			return nil, false
		}

		membership, hidden := graph.membership(
			scopes, grantScope, info.application, generated.AccessCause("home"), application.lineage[start:],
		)

		return []generated.AccessMembership{membership}, hidden
	}

	matches := direct[instance]
	goals := map[uuid.UUID]bool{}

	for _, match := range matches {
		goals[match.group] = true
	}

	paths := graph.shortPaths(grantScope, goals)
	var found []generated.AccessMembership
	hidden := false
	listed := map[string]bool{}

	for _, match := range matches {
		path, reached := paths[match.group]

		if !reached {
			continue
		}

		key := match.group.String() + "/" + string(match.cause)

		if listed[key] {
			continue
		}

		listed[key] = true

		item, concealed := graph.membership(scopes, grantScope, match.group, match.cause, path)
		hidden = hidden || concealed
		found = append(found, item)
	}

	return found, hidden
}

func (graph provenanceGraph) membership(
	scopes map[uuid.UUID]scopeInfo,
	grantScope uuid.UUID,
	holder uuid.UUID,
	cause generated.AccessCause,
	path []uuid.UUID,
) (generated.AccessMembership, bool) {
	hidden := false
	references := make([]generated.ScopeReference, 0, len(path))

	for _, id := range path {
		info, ok := scopes[id]

		if !ok {
			continue
		}

		reference, concealed := scopeReference(info)
		hidden = hidden || concealed
		references = append(references, reference)
	}

	holderInfo, ok := scopes[holder]
	scope := generated.ScopeReference{ID: holder, Kind: generated.ScopeKindGroup, Name: holder.String()}

	if ok {
		reference, concealed := scopeReference(holderInfo)
		hidden = hidden || concealed
		scope = reference
	}

	_ = grantScope

	return generated.AccessMembership{Scope: scope, Cause: cause, Path: references}, hidden
}

func scopeReference(info scopeInfo) (generated.ScopeReference, bool) {
	if !info.visible {
		return generated.ScopeReference{
			ID: info.id, Kind: info.kind, Name: hiddenName(info.kind), Path: "",
		}, true
	}

	return generated.ScopeReference{ID: info.id, Kind: info.kind, Name: info.name, Path: info.path}, false
}

func convertReason(
	reason access.Reason,
	scopes map[uuid.UUID]scopeInfo,
	roleNames map[uuid.UUID]string,
) (generated.AccessReason, bool) {
	converted := generated.AccessReason{
		GrantID: reason.Grant, Role: generated.Role(reason.Role), RoleID: reason.RoleID, State: generated.AccessReasonState(reason.State),
		Home: reason.Home, Permissions: reason.Permissions, Origin: generated.AccessOriginDirect,
	}

	if converted.Permissions == nil {
		converted.Permissions = []generated.Permission{}
	}

	if reason.Mapping != nil {
		converted.Origin = generated.AccessOriginMapped
		converted.MappingID = reason.Mapping
	}

	if reason.RoleID != nil {
		if name, ok := roleNames[*reason.RoleID]; ok {
			converted.RoleName = &name
		}
	}

	converted.Effect = effectOf(reason)

	if reason.Included != nil {
		included := generated.IncludedAccess(*reason.Included)
		converted.Included = &included
	}

	converted.EnvironmentID = reason.Environment
	converted.InstanceID = reason.Instance
	hidden := false

	if reason.Scope != nil {
		if info, ok := scopes[*reason.Scope]; ok {
			reference, concealed := scopeReference(info)
			hidden = hidden || concealed
			converted.Scope = &reference
		}
	}

	return converted, hidden
}

func effectOf(reason access.Reason) generated.AccessEffectState {
	if reason.State != "approved" {
		if reason.State == "rejected" {
			return generated.AccessEffectStateRejected
		}

		return generated.AccessEffectStateWaiting
	}

	if len(reason.Permissions) == 0 {
		return generated.AccessEffectStateNoEffect
	}

	return generated.AccessEffectStateEffective
}

func (handler *Handler) GetAccessSummary(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
) {
	ctx := r.Context()

	if err := readerAccess(ctx, handler.pool, workspace); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	full, err := readerFull(ctx, handler.pool, workspace)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	summary, err := readAccessSummary(ctx, handler.pool, workspace, full)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, summary)
}

func readAccessSummary(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	full bool,
) (generated.AccessSummary, error) {
	summary := generated.AccessSummary{
		UnusedRoles: []generated.AccessRoleUse{}, Incomplete: !full,
	}

	reader := access.Subject(ctx)
	manage := access.Allowed(ctx, access.AccessManage)

	if err := source.QueryRow(ctx, `
		SELECT count(*) FROM members m
		WHERE m.workspace_id = $1
			AND NOT EXISTS (SELECT 1 FROM grants g WHERE g.workspace_id = $1 AND g.user_id = m.user_id)
			AND NOT EXISTS (
				SELECT 1 FROM instance_grants g WHERE g.workspace_id = $1 AND g.user_id = m.user_id
			)`, workspace).Scan(&summary.PeopleWithoutAccess); err != nil {
		return summary, fmt.Errorf("count people without access: %w", err)
	}

	future := access.OverviewClause("g.scope_id", "g.environment_id", 2)

	if err := source.QueryRow(ctx, `
		SELECT count(*) FROM grants g
		WHERE g.workspace_id = $1 AND g.included <> 'none' AND `+future+`
			AND (
				EXISTS (SELECT 1 FROM scope_inclusions n WHERE n.workspace_id = $1 AND n.group_id = g.scope_id)
				OR EXISTS (SELECT 1 FROM included_instances n WHERE n.workspace_id = $1 AND n.group_id = g.scope_id)
				OR EXISTS (SELECT 1 FROM group_rules r WHERE r.workspace_id = $1 AND r.group_id = g.scope_id AND r.ruled)
			)`, workspace, reader, manage).Scan(&summary.FutureMemberGrants); err != nil {
		return summary, fmt.Errorf("count grants with future members: %w", err)
	}

	waiting := access.OverviewClause("g.scope_id", "g.environment_id", 2)

	if err := source.QueryRow(ctx, `
		WITH waiting AS (
			SELECT a.request_id FROM instance_access a JOIN grants g ON g.id = a.grant_id
			WHERE a.workspace_id = $1 AND a.state = 'waiting' AND a.request_id IS NOT NULL AND `+waiting+`
			UNION ALL
			SELECT a.request_id FROM application_access a JOIN grants g ON g.id = a.grant_id
			WHERE a.workspace_id = $1 AND a.state = 'waiting' AND a.request_id IS NOT NULL AND `+waiting+`
		)
		SELECT count(DISTINCT request_id) FROM waiting`, workspace, reader, manage).Scan(&summary.WaitingRequests); err != nil {
		return summary, fmt.Errorf("count waiting access requests: %w", err)
	}

	roles, err := unusedRoles(ctx, source, workspace, full)

	if err != nil {
		return summary, err
	}

	summary.UnusedRoles = roles

	return summary, nil
}

func unusedRoles(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	full bool,
) ([]generated.AccessRoleUse, error) {
	usedBuiltin := map[string]bool{}
	usedCustom := map[uuid.UUID]bool{}

	add := func(role string, roleID *uuid.UUID) {
		if roleID != nil {
			usedCustom[*roleID] = true
		} else {
			usedBuiltin[role] = true
		}
	}

	collect := func(statement string) error {
		rows, err := source.Query(ctx, statement, workspace)

		if err != nil {
			return fmt.Errorf("read used roles: %w", err)
		}

		defer rows.Close()

		for rows.Next() {
			var role string
			var id *uuid.UUID

			if err := rows.Scan(&role, &id); err != nil {
				return fmt.Errorf("read used roles: %w", err)
			}

			add(role, id)
		}

		return rows.Err()
	}

	for _, statement := range []string{
		"SELECT role, role_id FROM grants WHERE workspace_id = $1",
		"SELECT role, role_id FROM instance_grants WHERE workspace_id = $1",
		"SELECT role, role_id FROM group_mappings WHERE workspace_id = $1",
	} {
		if err := collect(statement); err != nil {
			return nil, err
		}
	}

	unused := []generated.AccessRoleUse{}

	for _, name := range access.Builtin() {
		if !usedBuiltin[name] {
			unused = append(unused, generated.AccessRoleUse{Role: generated.Role(name), Name: name})
		}
	}

	// Custom roles belong to the whole workspace, so a reader who cannot see all of it is not shown them.
	if !full {
		return unused, nil
	}

	rows, err := source.Query(ctx, "SELECT id, name FROM roles WHERE workspace_id = $1 ORDER BY lower(name), id", workspace)

	if err != nil {
		return nil, fmt.Errorf("read custom roles: %w", err)
	}

	defer rows.Close()

	for rows.Next() {
		var id uuid.UUID
		var name string

		if err := rows.Scan(&id, &name); err != nil {
			return nil, fmt.Errorf("read custom roles: %w", err)
		}

		if !usedCustom[id] {
			role := generated.AccessRoleUse{Role: generated.Custom, RoleID: &id, Name: name}
			unused = append(unused, role)
		}
	}

	return unused, rows.Err()
}

func (handler *Handler) ExportAccess(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.ExportAccessParams,
) {
	ctx := r.Context()

	if err := readerAccess(ctx, handler.pool, workspace); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	format := generated.ExportAccessParamsFormat("json")

	if params.Format != nil {
		format = *params.Format
	}

	filter := accessFilter{
		Subject: params.SubjectID, Permission: permissionValue(params.Permission), Scope: params.ScopeID,
		Group: params.GroupID, Instance: params.InstanceID, Environment: params.EnvironmentID,
	}

	if params.Role != nil {
		filter.Role = *params.Role
	}

	if params.Origin != nil {
		filter.Origin = *params.Origin
	}

	reader := access.Subject(ctx)
	filter.Reader = &reader

	var items []generated.AccessFinding
	var err error

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		items, err = handler.allAccessFindings(ctx, tx, workspace, filter)

		if err != nil {
			return err
		}

		// Identifiers from a request are not repeated into the audit log, where they could outlive their workspace.
		details := map[string]any{
			"format": string(format), "filtered": filter.Subject != nil || filter.Scope != nil ||
				filter.Group != nil || filter.Instance != nil || filter.Environment != nil,
		}

		if filter.Role != "" {
			details["role"] = filter.Role
		}

		if filter.Permission != "" {
			details["permission"] = string(filter.Permission)
		}

		if filter.Origin != "" {
			details["origin"] = string(filter.Origin)
		}

		return audit.Write(ctx, tx, audit.Record{
			Workspace: workspace, Action: "access.exported", Kind: "access", Details: details,
		})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if items == nil {
		items = []generated.AccessFinding{}
	}

	w.Header().Set("Cache-Control", "no-store")

	if format == generated.ExportAccessParamsFormat("csv") {
		content, err := accessCSV(items)

		if err != nil {
			httpapi.Fail(w, r, err)

			return
		}

		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="access.csv"`)
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, content)

		return
	}

	w.Header().Set("Content-Disposition", `attachment; filename="access.json"`)
	httpapi.Respond(w, r, http.StatusOK, generated.AccessExport{Items: items})
}

func accessCSV(items []generated.AccessFinding) (string, error) {
	var builder strings.Builder
	writer := csv.NewWriter(&builder)

	if err := writer.Write([]string{
		"subjectKind", "subjectId", "subjectName", "targetKind", "targetId", "targetName", "targetPath",
		"permissions", "grantId", "role", "roleName", "origin", "state", "effect", "included", "environmentId",
		"instanceId", "scopeId", "home",
	}); err != nil {
		return "", err
	}

	for _, item := range items {
		for _, reason := range item.Reasons {
			roleName := ""
			if reason.RoleName != nil {
				roleName = *reason.RoleName
			}

			included := ""
			if reason.Included != nil {
				included = string(*reason.Included)
			}

			scopeID := ""
			if reason.Scope != nil {
				scopeID = reason.Scope.ID.String()
			}

			environment := ""
			if reason.EnvironmentID != nil {
				environment = reason.EnvironmentID.String()
			}

			instance := ""
			if reason.InstanceID != nil {
				instance = reason.InstanceID.String()
			}

			path := ""
			if item.Target.Path != nil {
				path = *item.Target.Path
			}

			permissions := make([]string, len(item.Permissions))
			for index, permission := range item.Permissions {
				permissions[index] = string(permission)
			}

			if err := writer.Write([]string{
				string(item.Subject.Kind), item.Subject.ID.String(), item.Subject.Name,
				string(item.Target.Kind), item.Target.ID.String(), item.Target.Name, path,
				strings.Join(permissions, " "), reason.GrantID.String(), string(reason.Role), roleName,
				string(reason.Origin), string(reason.State), string(reason.Effect), included, environment,
				instance, scopeID, fmt.Sprint(reason.Home),
			}); err != nil {
				return "", err
			}
		}
	}

	writer.Flush()

	if err := writer.Error(); err != nil {
		return "", err
	}

	return builder.String(), nil
}

func (handler *Handler) allAccessFindings(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	filter accessFilter,
) ([]generated.AccessFinding, error) {
	var all []generated.AccessFinding
	var cursor *string

	for range 1000 {
		limit := 200
		page, err := handler.readAccessPageSource(ctx, source, workspace, filter, cursor, limit)

		if err != nil {
			return nil, err
		}

		all = append(all, page.Items...)

		if page.NextCursor == nil {
			return all, nil
		}

		cursor = page.NextCursor
	}

	return nil, fault.Unprocessable("too_many_findings", "The access export is too large. Filter it further.")
}

// readAccessPageSource is readAccessPage without requiring a pool, so preview can use the transaction.
func (handler *Handler) readAccessPageSource(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	filter accessFilter,
	cursor *string,
	limit int,
) (generated.AccessOverviewPage, error) {
	// readAccessPage only reads through its source, so forward directly.
	return handler.readAccessPage(ctx, source, workspace, filter, cursor, &limit, false)
}
