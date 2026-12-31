package discovery

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/discovery"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/resolve"
	"github.com/vontask/runtime/internal/sensitive"
)

const (
	defaultTitle = "Import discovered files"

	codeDetected = "credentials_detected"
)

// slot is where an imported file belongs. The environment is zero for a file of every environment.
type slot struct {
	scope uuid.UUID

	environment uuid.UUID

	path string
}

// parcel is the content for one slot, and every chosen file that holds it.
type parcel struct {
	slot slot

	content string

	template bool

	// asset is set when the content is already in asset storage, and the text is empty then.
	asset *configuration.AssetPin

	// digest is that of the content as the draft stores it.
	digest string

	files []*stored
}

// intake collects the outcome of one request.
type intake struct {
	workspace uuid.UUID

	body generated.FileImport

	outcomes map[uuid.UUID]generated.FileOutcome
}

func (handler *Handler) ImportFiles(w http.ResponseWriter, r *http.Request, workspace generated.WorkspaceID) {
	ctx := r.Context()

	var body generated.FileImport
	var result generated.FileImportResult

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if body.DraftID != nil && body.Title != nil {
		httpapi.Fail(w, r, fault.Invalid("Only a new draft can be given a title."))

		return
	}

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		result, err = handler.Import(ctx, tx, workspace, body)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, result)
}

// Import decides every file on its own. When none can be imported it fails, which also undoes a new draft. It needs the
// permissions of the caller, or a context from configuration.Entrust when a policy asks for the import.
func (handler *Handler) Import(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	body generated.FileImport,
) (generated.FileImportResult, error) {
	var result generated.FileImportResult

	title := defaultTitle

	if body.Title != nil {
		title = *body.Title
	}

	if body.ScopeID != nil && !configuration.Entrusted(ctx) {
		request := access.Request{
			Workspace: workspace, Scope: *body.ScopeID, Environment: body.EnvironmentID, Permission: access.ConfigWrite,
		}

		if err := access.Require(ctx, tx, request); err != nil {
			return result, err
		}
	}

	// Discarding a draft locks it before its files, so this does as well.
	draft, err := configuration.OpenDraft(ctx, tx, workspace, body.DraftID, title)

	if err != nil {
		return result, err
	}

	files, err := findFiles(ctx, tx, workspace, body.FileIds, "FOR UPDATE OF f")

	if err != nil {
		return result, err
	}

	work := &intake{workspace: workspace, body: body, outcomes: make(map[uuid.UUID]generated.FileOutcome, len(files))}
	assets, err := work.stock(ctx, tx, files)

	if err != nil {
		return result, err
	}

	parcels, err := handler.sort(ctx, tx, work, files, assets)

	if err != nil {
		return result, err
	}

	if err := work.contribute(ctx, tx, draft, parcels); err != nil {
		return result, err
	}

	result.DraftID = draft
	result.Items = make([]generated.FileOutcome, len(body.FileIds))

	accepted := false

	for index, id := range body.FileIds {
		result.Items[index] = work.outcomes[id]
		accepted = accepted || result.Items[index].Accepted
	}

	if !accepted {
		return result, fault.Conflict("nothing_imported", "None of the files can be imported.").
			Detailed(map[string]any{"items": result.Items})
	}

	return result, nil
}

func (work *intake) refuse(id uuid.UUID, code string, message string) {
	work.outcomes[id] = generated.FileOutcome{FileID: id, Code: &code, Message: &message}
}

// stock finds the assets that hold what the binary and large files do.
func (work *intake) stock(
	ctx context.Context,
	source database.Source,
	files map[uuid.UUID]*stored,
) (map[string]configuration.AssetPin, error) {
	var digests []string
	var scopes []uuid.UUID

	for _, file := range files {
		if file.bulky() && file.digest != nil {
			digests = append(digests, *file.digest)
			scopes = append(scopes, file.lineage...)
		}
	}

	return configuration.FindAssets(ctx, source, work.workspace, digests, scopes)
}

// sort refuses the files that cannot be imported at all, and groups the others by where they belong.
func (handler *Handler) sort(
	ctx context.Context,
	source database.Source,
	work *intake,
	files map[uuid.UUID]*stored,
	assets map[string]configuration.AssetPin,
) ([]*parcel, error) {
	const differs = "The chosen files hold different content for this path. Choose one."

	groups := map[slot]*parcel{}
	differing := map[slot]bool{}

	for _, id := range work.body.FileIds {
		file, visible := files[id]

		if !visible {
			work.refuse(id, codeMissing, "The file does not exist.")

			continue
		}

		if failure := file.examine(); failure != nil {
			work.refuse(id, failure.Code, failure.Message)

			continue
		}

		key, failure := work.direct(file)

		if failure != nil {
			work.refuse(id, failure.Code, failure.Message)

			continue
		}

		held, failure, err := handler.pack(ctx, source, file, assets)

		if err != nil {
			return nil, err
		}

		if failure != nil {
			work.refuse(id, failure.Code, failure.Message)

			if findings, ok := failure.Details["findings"].([]generated.SensitiveFinding); ok {
				outcome := work.outcomes[id]
				outcome.Findings = &findings
				work.outcomes[id] = outcome
			}

			continue
		}

		if groups[key] == nil {
			held.slot = key
			groups[key] = held
		}

		differing[key] = differing[key] || !groups[key].agrees(held)
		groups[key].files = append(groups[key].files, file)
	}

	parcels := make([]*parcel, 0, len(groups))

	for key, group := range groups {
		if differing[key] {
			for _, file := range group.files {
				work.refuse(file.id, "content_differs", differs)
			}

			continue
		}

		if group.asset == nil {
			group.prepare(work.body.Template)
		}

		parcels = append(parcels, group)
	}

	// Content must be stored in the order of its digests.
	slices.SortFunc(parcels, func(first *parcel, second *parcel) int {
		return cmp.Or(
			strings.Compare(first.digest, second.digest), strings.Compare(first.slot.path, second.slot.path),
			order(first.slot.scope, second.slot.scope),
			order(first.slot.environment, second.slot.environment),
		)
	})

	return parcels, nil
}

// examine returns why the caller cannot import the file now.
func (file *stored) examine() *fault.Error {
	switch {
	case !file.reads:
		return fault.Forbidden("You need the file.read and config.read permissions here.")
	case !file.edits:
		return fault.Forbidden("You need the config.write permission here.")
	case file.state == generated.DiscoveredManaged:
		return fault.Conflict("path_managed", "The active release already owns this path.")
	case file.state == generated.DiscoveredGone:
		return fault.Conflict("file_gone", "The file no longer exists on its instance.")
	case file.bulky():
		return nil
	case file.withheld == discovery.Credentials:
		return fault.Conflict(codeDetected, "The file holds credentials, so its content stayed on the machine.")
	default:
		return file.refusal
	}
}

// bulky reports whether only the kind or the size of the content kept it from being collected. The name is judged
// again, so that nothing else reaches a draft because an agent called it binary.
func (file *stored) bulky() bool {
	_, protected := sensitive.NewDetector(nil).Name(file.path)

	return (file.withheld == discovery.Binary || file.withheld == discovery.TooLarge) &&
		discovery.JudgeName(file.path) == "" && !protected
}

// direct returns where the file belongs.
func (work *intake) direct(file *stored) (slot, *fault.Error) {
	key := slot{scope: file.spot.application, path: file.path}

	if work.body.ScopeID != nil {
		key.scope = *work.body.ScopeID
	}

	if work.body.EnvironmentID != nil {
		key.environment = *work.body.EnvironmentID
	}

	if !slices.Contains(file.lineage, key.scope) {
		return key, fault.Conflict("scope_mismatch", "The file's application is not beneath the chosen scope.")
	}

	if key.environment != uuid.Nil && key.environment != file.spot.environment {
		return key, fault.Conflict("environment_mismatch", "The file belongs to an instance of another environment.")
	}

	return key, nil
}

// pack returns the content of one file, or why it cannot be imported.
func (handler *Handler) pack(
	ctx context.Context,
	source database.Source,
	file *stored,
	assets map[string]configuration.AssetPin,
) (*parcel, *fault.Error, error) {
	if file.bulky() {
		if file.digest != nil {
			if pin, exists := assets[*file.digest]; exists {
				return &parcel{asset: &pin}, nil, nil
			}
		}

		return nil, fault.Conflict(
			"needs_upload", "Asset storage does not have this file yet. Import it again once it has been uploaded.",
		), nil
	}

	held, err := handler.open(ctx, file)

	if err != nil {
		return nil, nil, err
	}

	// The credentials themselves are still on the machine, so the references would name variables that do not exist.
	if len(held.Findings) > 0 {
		return nil, fault.Conflict(
			codeDetected, "The file holds credentials. They must become secrets before it can be imported.",
		).Detailed(map[string]any{"findings": describeFindings(held.Findings)}), nil
	}

	// What was stored may date from an earlier version of these rules.
	if discovery.Judge(file.path, []byte(held.Content)) != "" {
		return nil, fault.Conflict(
			"content_withheld", "This file cannot be imported because of what it appears to hold.",
		), nil
	}

	detector, err := handler.detect(ctx, source, file.spot)

	if err != nil {
		return nil, nil, err
	}

	if len(detector.Inspect(file.path, []byte(held.Content)).Findings) > 0 {
		return nil, fault.Conflict(
			codeDetected, "The file holds credentials that were not recognised before. Search its instance again.",
		), nil
	}

	return &parcel{content: held.Content}, nil, nil
}

func (parcel *parcel) agrees(other *parcel) bool {
	if parcel.asset == nil || other.asset == nil {
		return parcel.asset == other.asset && parcel.content == other.content
	}

	return *parcel.asset == *other.asset
}

// prepare escapes text that a release would otherwise replace. A file without such text needs no template.
func (parcel *parcel) prepare(template bool) {
	parcel.template = template

	if !template {
		escaped := string(resolve.Escape([]byte(parcel.content)))

		parcel.template = escaped != parcel.content
		parcel.content = escaped
	}

	parcel.digest = release.HashContent([]byte(parcel.content))
}

func (work *intake) contribute(ctx context.Context, tx pgx.Tx, draft uuid.UUID, parcels []*parcel) error {
	const assign = "UPDATE discovery_files SET draft_id = $2 WHERE id = ANY ($1)"

	paths, err := work.published(ctx, tx, parcels)

	if err != nil {
		return err
	}

	others, err := work.count(ctx, tx, parcels)

	if err != nil {
		return err
	}

	var accepted []uuid.UUID
	var spots []place

	for index, parcel := range parcels {
		failure, err := work.submit(ctx, tx, draft, parcel, paths)

		if err != nil {
			return err
		}

		for _, file := range parcel.files {
			if failure != nil {
				work.refuse(file.id, failure.Code, failure.Message)

				continue
			}

			work.outcomes[file.id] = generated.FileOutcome{
				FileID: file.id, Accepted: true, OtherApplications: &others[index],
			}

			accepted = append(accepted, file.id)
			spots = append(spots, file.spot)
		}
	}

	if len(accepted) == 0 {
		return nil
	}

	if _, err := tx.Exec(ctx, assign, accepted, draft); err != nil {
		return fmt.Errorf("assign draft: %w", err)
	}

	details := map[string]any{"draftId": draft}

	if work.body.ScopeID != nil {
		details["scopeId"] = *work.body.ScopeID
	}

	if work.body.EnvironmentID != nil {
		details["environmentId"] = *work.body.EnvironmentID
	}

	return recordEach(ctx, tx, "discovered_file.imported", spots, details)
}

// published returns the paths that each instance's target already has.
func (work *intake) published(
	ctx context.Context,
	tx pgx.Tx,
	parcels []*parcel,
) (map[configuration.Destination]map[string]bool, error) {
	var destinations []configuration.Destination

	known := map[configuration.Destination]bool{}

	for _, parcel := range parcels {
		for _, file := range parcel.files {
			if destination := file.spot.target(); !known[destination] {
				known[destination] = true
				destinations = append(destinations, destination)
			}
		}
	}

	if len(destinations) == 0 {
		return nil, nil
	}

	return configuration.ListPaths(ctx, tx, work.workspace, destinations)
}

// count returns how many applications without a chosen file each parcel would reach.
func (work *intake) count(ctx context.Context, source database.Source, parcels []*parcel) ([]int, error) {
	contributions := make([]configuration.Contribution, len(parcels))
	origins := make([][]uuid.UUID, len(parcels))

	for index, parcel := range parcels {
		contributions[index] = parcel.contribution()

		for _, file := range parcel.files {
			origins[index] = append(origins[index], file.spot.application)
		}
	}

	return configuration.CountReached(ctx, source, work.workspace, contributions, origins)
}

func (parcel *parcel) contribution() configuration.Contribution {
	contribution := configuration.Contribution{
		Scope: parcel.slot.scope, Path: parcel.slot.path, Content: parcel.content, Template: parcel.template,
		Asset: parcel.asset,
	}

	if parcel.slot.environment != uuid.Nil {
		contribution.Environment = &parcel.slot.environment
	}

	return contribution
}

func (spot place) target() configuration.Destination {
	return configuration.Destination{Application: spot.application, Environment: spot.environment}
}

// submit returns why the draft refused the parcel. What a refused parcel had changed is undone.
func (work *intake) submit(
	ctx context.Context,
	tx pgx.Tx,
	draft uuid.UUID,
	parcel *parcel,
	paths map[configuration.Destination]map[string]bool,
) (*fault.Error, error) {
	for _, file := range parcel.files {
		if paths[file.spot.target()][parcel.slot.path] {
			return fault.Conflict("path_managed", "The published configuration already has this path."), nil
		}
	}

	err := pgx.BeginFunc(ctx, tx, func(step pgx.Tx) error {
		return configuration.Contribute(ctx, step, work.workspace, draft, parcel.contribution())
	})

	var failure *fault.Error

	// A failure of the server itself concerns the whole request.
	if errors.As(err, &failure) && failure.Status < http.StatusInternalServerError {
		return failure, nil
	}

	return nil, err
}
