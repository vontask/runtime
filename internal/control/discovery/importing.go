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

	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/discovery"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/resolve"
)

const defaultTitle = "Import discovered files"

// slot is where an imported file belongs. The environment is zero for a file of every environment.
type slot struct {
	application uuid.UUID

	environment uuid.UUID

	path string
}

// parcel is the content for one slot, and every chosen file that holds it.
type parcel struct {
	slot slot

	content string

	template bool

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
		result, err = handler.adopt(ctx, tx, workspace, body)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, result)
}

// adopt decides every file on its own. When none can be imported it fails, which also undoes a new draft.
func (handler *Handler) adopt(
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
	parcels, err := handler.sort(ctx, work, files)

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

// sort refuses the files that cannot be imported at all, and groups the others by where they belong.
func (handler *Handler) sort(ctx context.Context, work *intake, files map[uuid.UUID]*stored) ([]*parcel, error) {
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

		content, err := handler.open(ctx, file)

		if err != nil {
			return nil, err
		}

		// What was stored may date from an earlier version of these rules.
		if discovery.Judge(file.path, []byte(content)) != "" {
			work.refuse(id, "content_withheld", "This file cannot be imported because of what it appears to hold.")

			continue
		}

		key := slot{application: file.spot.application, path: file.path}

		if work.body.Destination == generated.DestinationEnvironment {
			key.environment = file.spot.environment
		}

		if groups[key] == nil {
			groups[key] = &parcel{slot: key, content: content}
		}

		differing[key] = differing[key] || groups[key].content != content
		groups[key].files = append(groups[key].files, file)
	}

	parcels := make([]*parcel, 0, len(groups))

	for key, group := range groups {
		if differing[key] {
			for _, file := range group.files {
				work.refuse(file.id, "content_differs", "The chosen files hold different content for this path. Choose one.")
			}

			continue
		}

		group.prepare(work.body.Template)

		parcels = append(parcels, group)
	}

	// Content must be stored in the order of its digests.
	slices.SortFunc(parcels, func(first *parcel, second *parcel) int {
		return cmp.Or(
			strings.Compare(first.digest, second.digest), strings.Compare(first.slot.path, second.slot.path),
			order(first.slot.application, second.slot.application),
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
	default:
		return file.refusal
	}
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

	var accepted []uuid.UUID
	var spots []place

	for _, parcel := range parcels {
		failure, err := work.submit(ctx, tx, draft, parcel, paths)

		if err != nil {
			return err
		}

		for _, file := range parcel.files {
			if failure != nil {
				work.refuse(file.id, failure.Code, failure.Message)

				continue
			}

			work.outcomes[file.id] = generated.FileOutcome{FileID: file.id, Accepted: true}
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

	details := map[string]any{"draftId": draft, "destination": work.body.Destination}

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

	contribution := configuration.Contribution{
		Scope: parcel.slot.application, Path: parcel.slot.path, Content: parcel.content, Template: parcel.template,
	}

	if parcel.slot.environment != uuid.Nil {
		contribution.Environment = &parcel.slot.environment
	}

	err := pgx.BeginFunc(ctx, tx, func(step pgx.Tx) error {
		return configuration.Contribute(ctx, step, work.workspace, draft, contribution)
	})

	var failure *fault.Error

	// A failure of the server itself concerns the whole request.
	if errors.As(err, &failure) && failure.Status < http.StatusInternalServerError {
		return failure, nil
	}

	return nil, err
}
