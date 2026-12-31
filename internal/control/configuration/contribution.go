package configuration

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/release"
)

// Contribution is one file that another part of the control plane puts into a draft on behalf of the caller.
type Contribution struct {
	Scope uuid.UUID

	// Environment is nil for a file that applies to every environment.
	Environment *uuid.UUID

	Path string

	Content string

	Template bool
}

// Destination is one application in one environment.
type Destination struct {
	Application uuid.UUID

	Environment uuid.UUID
}

// OpenDraft locks a draft that the caller may edit, or starts one with the title when there is no ID.
func OpenDraft(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id *uuid.UUID,
	title string,
) (uuid.UUID, error) {
	if id == nil {
		if err := checkText("title", title); err != nil {
			return uuid.Nil, err
		}

		draft, err := startDraft(ctx, tx, workspace, title)

		return draft.ID, err
	}

	draft, err := lockDraft(ctx, tx, workspace, *id)

	if err != nil {
		return uuid.Nil, err
	}

	if !ownsDraft(ctx, draft) {
		return uuid.Nil, fault.Forbidden("Only the draft's author can edit it.")
	}

	if draft.State != generated.Open {
		return uuid.Nil, closedDraft()
	}

	return draft.ID, nil
}

// Contribute adds a file to a draft with every check that applies to a change made by hand. It never replaces another
// change of the draft. A transaction that contributes several files must do so in the order of their digests.
func Contribute(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	draft uuid.UUID,
	contribution Contribution,
) error {
	const existing = `
		SELECT kind = 'file' AND NOT deleted AND digest = $5 AND template = $6 FROM draft_changes
		WHERE draft_id = $1 AND scope_id = $2 AND environment_id IS NOT DISTINCT FROM $3 AND family = 'content'
			AND path = $4`

	var same bool

	digest := release.HashContent([]byte(contribution.Content))

	err := tx.QueryRow(
		ctx, existing, draft, contribution.Scope, contribution.Environment, contribution.Path, digest,
		contribution.Template,
	).Scan(&same)

	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("read existing change: %w", err)
	}

	if err == nil && !same {
		return fault.Conflict("draft_conflict", "The draft already changes this path in another way.")
	}

	_, err = putChange(ctx, tx, workspace, draft, generated.ChangePut{
		ScopeID:       contribution.Scope,
		EnvironmentID: contribution.Environment,
		Kind:          generated.EntryKindFile,
		Path:          contribution.Path,
		File:          &generated.FileInput{Text: &contribution.Content, Template: &contribution.Template},
	})

	return err
}

// ListPaths returns the live paths that the latest revision gives to each destination. It authorises nothing.
func ListPaths(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	destinations []Destination,
) (map[Destination]map[string]bool, error) {
	revision, err := chooseRevision(ctx, source, workspace, nil)

	if err != nil {
		return nil, err
	}

	paths := make(map[Destination]map[string]bool, len(destinations))
	targets := make([]target, len(destinations))
	places := make([]uuid.UUID, len(destinations))
	environments := make([]uuid.UUID, len(destinations))

	for index, destination := range destinations {
		targets[index] = target{scope: destination.Application, environment: destination.Environment}
		places[index] = destination.Application
		environments[index] = destination.Environment
	}

	tree, err := loadTree(ctx, source, workspace, revision, region{places: places})

	if err != nil {
		return nil, err
	}

	loaded, err := loadSnapshot(ctx, source, workspace, revision, tree, environments)

	if err != nil {
		return nil, err
	}

	found := make([]map[string]bool, len(destinations))

	err = loaded.resolveTargets(ctx, source, targets, func(index int, published resolution, _ resolution) {
		files := published.result.Manifest.Files
		found[index] = make(map[string]bool, len(files))

		for _, file := range files {
			found[index][file.Path] = true
		}
	})

	for index, destination := range destinations {
		paths[destination] = found[index]
	}

	return paths, err
}
