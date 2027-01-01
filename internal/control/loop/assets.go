package loop

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/assets"
	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/database"
	inventories "github.com/vontask/runtime/internal/control/discovery"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/discovery"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

const (
	// holder marks the uploads that Loop asked for. Each refers to the change that needs the content.
	holder = "loop"

	// uploadPending is the reason of a binary whose bytes are not in asset storage yet.
	uploadPending = "upload_pending"

	uploadFailed = "upload_failed"
)

// Uploads brings files from machines into asset storage.
type Uploads interface {
	RequestContent(ctx context.Context, tx pgx.Tx, wish assets.Wish) (assets.Errand, error)

	WithdrawContent(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, holder string, reference uuid.UUID) error

	ListContent(
		ctx context.Context,
		source database.Source,
		workspace uuid.UUID,
		holder string,
		references []uuid.UUID,
	) (map[uuid.UUID]assets.Receipt, error)

	FitsArrival(size int64) bool
}

// binary reports whether a change brings content that only asset storage can hold.
func (change change) binary() bool {
	return change.Form == generated.LoopFormAsset || change.Successor != nil
}

// live returns the file on the machine that a change of an asset consists of.
func (change change) live() protocol.Successor {
	if change.Successor != nil {
		return *change.Successor
	}

	return protocol.Successor{
		Path: change.Path, Digest: change.Digest, Size: change.Size, Executable: change.Executable,
	}
}

// paths returns the live files that a change concerns.
func (change change) paths() []string {
	if change.Successor == nil {
		return []string{change.Path}
	}

	return []string{change.Path, change.Successor.Path}
}

// succeeds reports whether an agent's successor may replace a file of the release. Without it, the change only says that
// the file is missing.
func (report report) succeeds(file release.File, successor protocol.Successor) bool {
	_, managed := report.files[successor.Path]

	if managed || !file.Asset || report.detector == nil {
		return false
	}

	_, protected := report.detector.Name(successor.Path)

	return !protected && release.CheckPath(successor.Path) == nil && successor.Size > 0 &&
		digestPattern.MatchString(successor.Digest) && path.Dir(successor.Path) == path.Dir(file.Path) &&
		discovery.SucceedsName(file.Path, successor.Path) && discovery.JudgeName(successor.Path) == ""
}

// readUploads loads what became of the uploads that some changes need.
func (evaluator *evaluator) readUploads(ctx context.Context, handler *Handler, changes []change) error {
	receipts, err := handler.listUploads(ctx, evaluator.source, changes)

	evaluator.uploads = handler.uploads
	evaluator.receipts = receipts

	return err
}

// listUploads returns the newest request for each change of one workspace that needs an upload.
func (handler *Handler) listUploads(
	ctx context.Context,
	source database.Source,
	changes []change,
) (map[uuid.UUID]assets.Receipt, error) {
	wanted := []uuid.UUID{}

	for _, change := range changes {
		if change.binary() {
			wanted = append(wanted, change.ID)
		}
	}

	if handler.uploads == nil || len(wanted) == 0 {
		return nil, nil
	}

	return handler.uploads.ListContent(ctx, source, changes[0].Workspace, holder, wanted)
}

func presentUpload(receipt assets.Receipt) *generated.LoopUpload {
	shown := &generated.LoopUpload{State: generated.LoopUploadFailed, Code: optional(receipt.Code)}

	switch {
	case receipt.Held:
		shown.State = generated.LoopUploadHeld
	case receipt.Checking:
		shown.State = generated.LoopUploadChecking
	case receipt.Published != nil:
		shown.State = generated.LoopUploadStored
	case receipt.Open():
		shown.State = generated.LoopUploadWanted
	}

	if receipt.Published != nil {
		shown.AssetID = &receipt.Published.Asset
		shown.Version = &receipt.Published.Version
	}

	return shown
}

// inspectAsset compares a binary by its digest alone, because two versions cannot be merged. Its bytes must be in asset
// storage before anything may refer to them.
func (evaluator *evaluator) inspectAsset(
	ctx context.Context,
	found inspection,
	change change,
	file configuration.SourceFile,
	exists bool,
) (inspection, error) {
	found.item.result = change.Digest

	if !exists || !file.Asset || found.base == nil || !found.base.asset {
		return found.conflict([]string{""}, "The source no longer holds a file that this change could apply to."), nil
	}

	wanted := text{asset: true, digest: change.Digest, executable: file.Executable}

	if change.Executable != found.base.executable {
		wanted.executable = change.Executable
	}

	if file.Digest == wanted.digest && file.Executable == wanted.executable {
		return found.converge(file.Revision), nil
	}

	if file.Digest != found.base.digest && file.Digest != wanted.digest && !evaluator.forced {
		return found.conflict([]string{""}, "The source has another version of this file since the release."), nil
	}

	place, own, err := evaluator.locateAsset(ctx, &found, change.Path)

	if err != nil || found.settled {
		return found, err
	}

	pin, err := evaluator.chooseUpload(ctx, &found, place, own)

	if err != nil || pin == nil {
		return found, err
	}

	entry := layer{place: place, own: own}.describe()

	entry.Kind = generated.EntryKindAsset
	entry.Asset = &generated.AssetReference{ID: pin.Asset, Version: &pin.Version, Executable: &wanted.executable}

	found.item.expected = &wanted

	return evaluator.chooseEntries(ctx, found, [][]generated.ChangePut{{entry}})
}

// inspectSuccession handles an asset that somebody replaced with another version under a different name. The old path
// goes and the new one comes in the same item, because neither is right without the other.
func (evaluator *evaluator) inspectSuccession(
	ctx context.Context,
	found inspection,
	change change,
	file configuration.SourceFile,
	exists bool,
) (inspection, error) {
	successor := change.live()
	latter, occupied := evaluator.bench.ReadFile(successor.Path)

	found.item.result = successor.Digest
	found.item.successor = &successor

	// Without the old path, the new file is an unmanaged one like any other.
	if !exists {
		return found.converge(evaluator.bench.Revision()), nil
	}

	if occupied && (!latter.Asset || latter.Digest != successor.Digest) {
		return found.conflict([]string{""}, "The source has another file under the name of the new version."), nil
	}

	unchanged := found.base != nil && found.base.asset && file.Asset && found.base.digest == file.Digest

	if !unchanged && !evaluator.forced {
		return found.conflict([]string{""}, "The source changed since the release, and the live file was replaced."), nil
	}

	place, own, err := evaluator.locateAsset(ctx, &found, change.Path)

	if err != nil || found.settled {
		return found, err
	}

	pin, err := evaluator.chooseUpload(ctx, &found, place, own)

	if err != nil || pin == nil {
		return found, err
	}

	upper := place
	upper.Path = successor.Path

	former, err := evaluator.bench.ReadEntry(ctx, evaluator.source, upper.EnvironmentID, upper.Path)

	if err != nil {
		return found, err
	}

	if former != nil {
		found.item.owners = append(found.item.owners, former.Revision)
	}

	entry := layer{place: upper, own: own}.describe()

	entry.Kind = generated.EntryKindAsset
	entry.Asset = &generated.AssetReference{ID: pin.Asset, Version: &pin.Version, Executable: &successor.Executable}

	excluded := place
	excluded.Kind = generated.EntryKindExclusion

	alternatives := [][]generated.ChangePut{}

	// Removing the application's own entry is enough unless that brings an inherited version back.
	if own != nil {
		alternatives = append(alternatives, []generated.ChangePut{removal(place, own), entry})
	}

	return evaluator.chooseEntries(ctx, found, append(alternatives, []generated.ChangePut{excluded, entry}))
}

// locateAsset returns where the entry of an asset belongs, and the one that is there. An entry of the environment
// decides the whole file, so a version for every environment would have no effect beneath it.
func (evaluator *evaluator) locateAsset(
	ctx context.Context,
	found *inspection,
	path string,
) (generated.ChangePut, *configuration.OwnedEntry, error) {
	place := generated.ChangePut{ScopeID: evaluator.target.application, Path: path}
	own, err := evaluator.bench.ReadEntry(ctx, evaluator.source, &evaluator.target.environment, path)

	if err != nil {
		return place, nil, err
	}

	if own != nil || found.place.EnvironmentID != nil {
		place.EnvironmentID = &evaluator.target.environment
	} else if own, err = evaluator.bench.ReadEntry(ctx, evaluator.source, nil, path); err != nil {
		return place, nil, err
	}

	if own == nil {
		return place, nil, nil
	}

	found.item.owners = appendNew(found.item.owners, own.Revision)

	if own.Mandatory && !evaluator.forced {
		*found = found.hold("mandatory_configuration", "The destination is mandatory, so only a person can change it.")
	}

	return place, own, nil
}

// chooseUpload returns the version that holds the live content. Without one that can be published, it settles the
// inspection and notes what to request.
func (evaluator *evaluator) chooseUpload(
	ctx context.Context,
	found *inspection,
	place generated.ChangePut,
	own *configuration.OwnedEntry,
) (*assets.Published, error) {
	changes, holder := found.item.claimants(evaluator.target)
	missing := []change{}
	failure := ""
	waiting := false

	for _, change := range changes {
		receipt, asked := evaluator.receipts[change.ID]

		switch {
		case asked && receipt.Held:
			*found = found.hold(
				"credentials_detected", "The uploaded file holds credentials. Somebody has to allow them in the asset.",
			)

			return nil, nil
		case asked && (receipt.Checking || receipt.Open()):
			waiting = true
		case asked && receipt.Published != nil:
			return receipt.Published, nil
		case asked && receipt.Placement == change.Placement && evaluator.gaveUp(change):
			failure = receipt.Code
		default:
			missing = append(missing, change)
		}
	}

	live := changes[0].live()

	switch {
	case evaluator.uploads == nil:
		*found = found.hold(uploadPending, "Asset storage does not have the file, and this server cannot request it.")
	case live.Size <= 0:
		*found = found.hold(uploadFailed, "An empty file cannot become an asset.")
	case !evaluator.uploads.FitsArrival(live.Size):
		*found = found.hold("asset_too_large", "The file is larger than this installation allows for an asset.")
	case !waiting && len(missing) == 0:
		*found = found.hold(uploadFailed, describeFailure(failure))
	default:
		*found = found.hold(uploadPending, "The file is on its way to asset storage.")

		name, err := evaluator.nameUpload(ctx, place, own, live.Path)

		if err != nil {
			return nil, err
		}

		evaluator.demand(holder, changes, missing, name)
	}

	return nil, nil
}

// gaveUp reports whether a change already waited for the upload that failed. One that somebody wants to have looked at
// again, or that policy covers again, has another reason or none.
func (evaluator *evaluator) gaveUp(change change) bool {
	reason := deref(change.Reason)

	return !evaluator.forced && (reason == uploadPending || reason == uploadFailed)
}

func describeFailure(code string) string {
	switch code {
	case "":
		return "The file could not be uploaded."
	case "source_changed":
		return "The file changed on the machine before it was uploaded."
	}

	return "The file could not be uploaded: " + code + "."
}

// demand notes that changes wait for content, and which of them have no request for it yet.
func (evaluator *evaluator) demand(holder string, changes []change, missing []change, name string) {
	evaluator.awaited = append(evaluator.awaited, listIDs(changes)...)

	for _, change := range missing {
		live := change.live()

		evaluator.wishes = append(evaluator.wishes, assets.Wish{
			Workspace: change.Workspace, Holder: holder, Reference: change.ID, Instance: change.Instance,
			Placement: change.Placement, Path: live.Path, Digest: live.Digest, Size: live.Size,
			Scope: change.Application, Name: name,
		})
	}
}

// nameUpload continues the asset that the entry refers to, unless that is named after a file name that has gone. The
// application cannot add versions to an asset of a scope above it.
func (evaluator *evaluator) nameUpload(
	ctx context.Context,
	place generated.ChangePut,
	own *configuration.OwnedEntry,
	path string,
) (string, error) {
	const statement = "SELECT name FROM assets WHERE id = $1 AND scope_id = $2 AND archived_at IS NULL"

	derived := assets.DeriveName(path)

	if own == nil || own.Asset == nil {
		return derived, nil
	}

	var name string

	err := evaluator.source.QueryRow(ctx, statement, own.Asset, evaluator.target.application).Scan(&name)

	if errors.Is(err, pgx.ErrNoRows) || (err == nil && place.Path != path && name == assets.DeriveName(place.Path)) {
		return derived, nil
	}

	if err != nil {
		return "", fmt.Errorf("read name of asset: %w", err)
	}

	return name, nil
}

// requestUploads brings the open requests of a target in line with a plan. It must not hold the target, because whatever
// settles an upload locks that last. A request that cannot be made keeps nothing else from going on.
func (handler *Handler) requestUploads(ctx context.Context, target target, planned plan) error {
	const unwanted = `
		SELECT r.holder, r.reference FROM asset_requests r
		WHERE r.workspace_id = $1 AND r.state = 'wanted' AND r.author_kind = 'system'
			AND NOT r.reference = ANY (coalesce($4::uuid[], '{}')) AND (
				(r.holder = $5 AND EXISTS (
					SELECT 1 FROM loop_changes c
					WHERE c.id = r.reference AND c.application_id = $2 AND c.environment_id = $3
				)) OR (r.holder = $6 AND EXISTS (
					SELECT 1 FROM discovery_files f JOIN instances i ON i.id = f.instance_id
					WHERE f.id = r.reference AND i.application_id = $2 AND i.environment_id = $3
				))
			)
		ORDER BY r.reference`

	// A surplus request is one that nothing in the plan needs any more.
	type surplus struct {
		Holder string

		Reference uuid.UUID
	}

	if handler.uploads == nil {
		return nil
	}

	rows, err := handler.pool.Query(
		ctx, unwanted, target.workspace, target.application, target.environment, planned.awaited, holder,
		inventories.Holder,
	)

	if err != nil {
		return fmt.Errorf("read requested uploads: %w", err)
	}

	requests, err := pgx.CollectRows(rows, pgx.RowToStructByPos[surplus])

	if err != nil {
		return fmt.Errorf("read requested uploads: %w", err)
	}

	for _, request := range requests {
		err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
			return handler.uploads.WithdrawContent(ctx, tx, target.workspace, request.Holder, request.Reference)
		})

		if err != nil {
			return err
		}
	}

	for _, wish := range planned.wishes {
		_, err := handler.requestUpload(ctx, wish)

		var refused *fault.Error

		if errors.As(err, &refused) && refused.Status < http.StatusInternalServerError {
			handler.logger.WarnContext(
				ctx, "The upload of a live file could not be requested.", "path", wish.Path, "code", refused.Code,
			)

			continue
		}

		if err != nil {
			return err
		}
	}

	return nil
}

// requestUpload asks for one file, and reports whether asset storage already had its content.
func (handler *Handler) requestUpload(ctx context.Context, wish assets.Wish) (bool, error) {
	var errand assets.Errand

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		errand, err = handler.uploads.RequestContent(ctx, tx, wish)

		return err
	})

	return errand.Published != nil, err
}

// requestChosen asks for the files of a person's decision in that person's name. It returns whether asset storage
// already had any, in which case the decision can be prepared again.
func (handler *Handler) requestChosen(ctx context.Context, decided *decision, wishes []assets.Wish) (bool, error) {
	stored := false

	for _, wish := range wishes {
		present, err := handler.requestUpload(ctx, wish)

		var refused *fault.Error

		if errors.As(err, &refused) && refused.Status < http.StatusInternalServerError {
			decided.refuse(wish.Reference, refused.Code, refused.Message)

			continue
		}

		if err != nil {
			return false, err
		}

		stored = stored || present
	}

	return stored, nil
}

// contribute adds the instances of an item to every path that the item changes.
func (item item) contribute(contributors map[string][]uuid.UUID) {
	for _, change := range item.changes {
		for _, path := range change.paths() {
			contributors[path] = append(contributors[path], change.Instance)
		}
	}

	for _, offer := range item.offers {
		contributors[offer.Path] = append(contributors[offer.Path], offer.Instance)
	}
}

// spread returns everything that publishing an item concerns.
func (item item) spread() []reach {
	contributors := map[string][]uuid.UUID{}
	reached := []reach{}

	item.contribute(contributors)

	for _, path := range sortedKeys(contributors) {
		reached = append(reached, reach{
			path: path, instances: contributors[path], everywhere: item.everywhere(), adopts: len(item.offers) > 0,
		})
	}

	return reached
}
