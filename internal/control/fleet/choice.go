package fleet

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

// deploymentChoice is what a person decides about one deployment besides its release.
type deploymentChoice struct {
	live bool

	hooks *generated.ChangeHookMode
}

// describe identifies the request for its idempotency key.
func (choice deploymentChoice) describe(release uuid.UUID) map[string]any {
	body := map[string]any{"release": release}

	if choice.live {
		body["live"] = true
	}

	if choice.hooks != nil {
		body["changeHooks"] = *choice.hooks
	}

	return body
}

// checkLive refuses a live deployment that could only be carried out with a restart. The caller holds the target.
func (handler *Handler) checkLive(ctx context.Context, tx pgx.Tx, owner *target, id uuid.UUID) error {
	const incapable = `
		SELECT i.name FROM instances i JOIN agents a ON a.id = i.agent_id
		WHERE i.application_id = $1 AND i.environment_id = $2 AND i.removed_at IS NULL AND NOT i.desired_removed
			AND a.revoked_at IS NULL AND a.protocol IS NOT NULL AND NOT $3 = ANY (a.capabilities)
		ORDER BY i.ordinal LIMIT 1`

	if owner.active == nil {
		return fault.Conflict("not_deployed", "Nothing is deployed yet, so there is nothing to keep running.")
	}

	outdated, err := collectRows(
		ctx, tx, pgx.RowTo[string], "find agents without live deployment", incapable,
		owner.application, owner.environment, protocol.CapabilityLive,
	)

	if err != nil {
		return err
	}

	if len(outdated) != 0 {
		return fault.Unprocessable(
			"agent_unsupported", "The agent of "+outdated[0]+" would restart the application. Update it first.",
		)
	}

	before, _, err := handler.loader(ctx, tx, owner.workspace, *owner.active)

	if err != nil {
		return fmt.Errorf("load release %s: %w", *owner.active, err)
	}

	after, _, err := handler.loader(ctx, tx, owner.workspace, id)

	if err != nil {
		return fmt.Errorf("load release %s: %w", id, err)
	}

	content, err := handler.readChanged(ctx, tx, owner.workspace, before, after)

	if err != nil {
		return err
	}

	view := &review{handler: handler, tx: tx, target: owner}
	change, err := view.contrast(ctx, before, after, content)

	if err != nil {
		return err
	}

	if change.binary != "" {
		return fault.Conflict(
			"restart_required", "A running application may hold "+change.binary+" open, so deploy without live.",
		)
	}

	if change.restarts {
		return fault.Conflict("restart_required", "The release changes more than files, so deploy without live.")
	}

	return nil
}

// readChanged returns the content of the files that differ, which decides whether one is binary.
func (handler *Handler) readChanged(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	before release.Manifest,
	after release.Manifest,
) (map[string][]byte, error) {
	former := make(map[string]release.File, len(before.Files))

	for _, file := range before.Files {
		former[file.Path] = file
	}

	content := map[string][]byte{}

	for _, file := range after.Files {
		if file.Asset || former[file.Path] == file {
			continue
		}

		bytes, err := handler.reader(ctx, tx, workspace, file.Digest)

		if err != nil {
			return nil, fmt.Errorf("read file %s: %w", file.Path, err)
		}

		content[file.Digest] = bytes
	}

	return content, nil
}
