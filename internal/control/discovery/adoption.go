package discovery

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/events"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/discovery"
)

// CodeMany is the code of a file that one search found together with too many others. It stays even when the content
// changes, because only a person can tell what so many new files mean.
const CodeMany = "too_many_files"

// Adopter turns files into configuration without a person where policy asks for it.
type Adopter interface {
	// ExpectFiles makes sure that the adopter looks at the files of an instance once the transaction commits. Call it
	// before anything locks a file.
	ExpectFiles(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, instance uuid.UUID) error
}

// Offer is a file that an agent found, as far as an adopter has to know it.
type Offer struct {
	ID uuid.UUID

	Instance uuid.UUID

	Placement int64

	Path string

	// Digest is empty when the agent did not read the whole file, or may not tell what it read.
	Digest string

	Size int64

	Modified time.Time

	First time.Time

	Latest time.Time

	Withheld discovery.Reason

	State generated.DiscoveredState

	// Claimed is true while a person's draft holds the file.
	Claimed bool

	Adoption Adoption
}

// Adoption says what became of a file that policy asks to adopt. The state is empty when none does.
type Adoption struct {
	State generated.DiscoveredAdoptionState

	Code string

	Message string

	// Draft is the one that Loop put the file into.
	Draft uuid.UUID
}

// Ruling gives an offer another adoption.
type Ruling struct {
	Offer Offer

	Adoption Adoption
}

// Sample is the content of an offer as a draft would store it. The text is empty for a file that has to become an asset.
type Sample struct {
	Content string

	Template bool

	Bulky bool

	// Refusal is why nobody may import the content as it is.
	Refusal *fault.Error
}

// Notify names what adopts files. Call it before the handler serves anything.
func (handler *Handler) Notify(adopter Adopter) {
	handler.adopter = adopter
}

// ListOffers returns every file that the latest searches of a target know, including those that are managed or gone.
// It leaves out what was found before an instance moved to another machine.
func ListOffers(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	target configuration.Destination,
) ([]Offer, error) {
	const statement = `
		SELECT f.id, f.instance_id, i.placement, f.path, coalesce(f.digest, ''), f.size, f.modified_at, f.first_at,
			f.latest_at, coalesce(f.withheld, ''), f.state,
			coalesce(d.loop_application_id IS NULL AND d.state IN ('open', 'submitted'), false),
			coalesce(f.adoption, ''), coalesce(f.adoption_code, ''), coalesce(f.adoption_message, ''),
			coalesce(f.adoption_draft_id, '00000000-0000-0000-0000-000000000000')
		FROM instances i JOIN discovery_inventories v ON v.instance_id = i.id AND v.placement = i.placement
		JOIN discovery_files f ON f.instance_id = i.id LEFT JOIN drafts d ON d.id = f.draft_id
		WHERE i.workspace_id = $1 AND i.application_id = $2 AND i.environment_id = $3 AND i.removed_at IS NULL
		ORDER BY f.path, f.instance_id`

	return collect(ctx, source, func(row pgx.CollectableRow) (offer Offer, err error) {
		adoption := &offer.Adoption

		err = row.Scan(
			&offer.ID, &offer.Instance, &offer.Placement, &offer.Path, &offer.Digest, &offer.Size, &offer.Modified,
			&offer.First, &offer.Latest, &offer.Withheld, &offer.State, &offer.Claimed, &adoption.State, &adoption.Code,
			&adoption.Message, &adoption.Draft,
		)

		return offer, err
	}, statement, workspace, target.Application, target.Environment)
}

// Unpack opens the content of files and judges it again, as an import does. Files that no longer exist are absent. The
// context must come from configuration.Entrust.
func (handler *Handler) Unpack(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	ids []uuid.UUID,
) (map[uuid.UUID]Sample, error) {
	files, err := findFiles(ctx, source, workspace, ids, "")

	if err != nil {
		return nil, err
	}

	if err := assignDetectors(ctx, source, workspace, files); err != nil {
		return nil, err
	}

	samples := make(map[uuid.UUID]Sample, len(files))

	for id, file := range files {
		if failure := file.examine(); failure != nil {
			samples[id] = Sample{Refusal: failure}

			continue
		}

		if file.bulky() {
			samples[id] = Sample{Bulky: true}

			continue
		}

		held, failure, err := handler.unwrap(ctx, file)

		if err != nil {
			return nil, err
		}

		if failure != nil {
			samples[id] = Sample{Refusal: failure}

			continue
		}

		held.prepare(false)

		samples[id] = Sample{Content: held.content, Template: held.template}
	}

	return samples, nil
}

// RecordAdoptions stores what became of offers. It leaves out files whose content changed meanwhile, and ones that
// somebody dismissed.
func RecordAdoptions(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	target configuration.Destination,
	rulings []Ruling,
) error {
	const statement = `
		WITH given AS (
			SELECT n.id, n.digest, nullif(n.state, '') AS state, nullif(n.code, '') AS code,
				nullif(n.message, '') AS message, nullif(n.draft, '00000000-0000-0000-0000-000000000000') AS draft
			FROM unnest($1::uuid[], $2::text[], $3::text[], $4::text[], $5::text[], $6::uuid[])
				AS n (id, digest, state, code, message, draft)
		), seen AS (
			SELECT g.* FROM given g JOIN discovery_files f ON f.id = g.id
			WHERE coalesce(f.digest, '') = g.digest AND NOT f.managed AND NOT f.gone
				AND (NOT f.dismissed OR g.state IS NULL)
			ORDER BY f.id FOR UPDATE OF f
		), altered AS (
			UPDATE discovery_files f SET adoption = s.state, adoption_code = s.code, adoption_message = s.message,
				adoption_draft_id = s.draft
			FROM seen s WHERE f.id = s.id AND (f.adoption, f.adoption_code, f.adoption_message, f.adoption_draft_id)
				IS DISTINCT FROM (s.state, s.code, s.message, s.draft)
			RETURNING f.instance_id
		)
		SELECT DISTINCT instance_id FROM altered ORDER BY instance_id`

	rulings = slices.DeleteFunc(slices.Clone(rulings), func(ruling Ruling) bool {
		return ruling.Offer.Adoption == ruling.Adoption
	})

	count := len(rulings)

	if count == 0 {
		return nil
	}

	ids, drafts := make([]uuid.UUID, count), make([]uuid.UUID, count)
	digests, states := make([]string, count), make([]string, count)
	codes, messages := make([]string, count), make([]string, count)

	for index, ruling := range rulings {
		ids[index] = ruling.Offer.ID
		drafts[index] = ruling.Adoption.Draft
		digests[index] = ruling.Offer.Digest
		states[index] = string(ruling.Adoption.State)
		codes[index] = ruling.Adoption.Code
		messages[index] = ruling.Adoption.Message
	}

	return adjust(ctx, tx, workspace, target, statement, ids, digests, states, codes, messages, drafts)
}

// adjust runs a statement that returns the instances whose files it altered, and tells listeners about them.
func adjust(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	target configuration.Destination,
	statement string,
	arguments ...any,
) error {
	instances, err := collect(ctx, tx, pgx.RowTo[uuid.UUID], statement, arguments...)

	if err != nil {
		return err
	}

	for _, instance := range instances {
		err := events.Append(ctx, tx, events.Event{
			Workspace: workspace, Type: "inventory.updated", Resource: instance, Scope: target.Application,
			Environment: &target.Environment,
		})

		if err != nil {
			return err
		}
	}

	return nil
}

// AssignOffers records that Loop's draft holds the files. It returns false when one of them is no longer what the draft
// was made from, and the transaction must then be rolled back. The draft must be locked.
func AssignOffers(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	target configuration.Destination,
	draft uuid.UUID,
	offers []Offer,
) (bool, error) {
	const lock = `
		SELECT f.id FROM discovery_files f JOIN unnest($1::uuid[], $2::text[]) AS n (id, digest) ON f.id = n.id
		WHERE coalesce(f.digest, '') = n.digest AND NOT f.managed AND NOT f.gone AND NOT f.dismissed AND NOT EXISTS (
			SELECT 1 FROM drafts d
			WHERE d.id = f.draft_id AND d.loop_application_id IS NULL AND d.state IN ('open', 'submitted')
		) AND (f.adoption IS DISTINCT FROM 'proposed' OR EXISTS (
			SELECT 1 FROM proposals p WHERE p.draft_id = f.adoption_draft_id AND p.state = 'open'
		)) ORDER BY f.id FOR UPDATE OF f`

	const assign = `
		UPDATE discovery_files SET draft_id = $2, adoption_draft_id = $2, adoption_code = NULL, adoption_message = NULL,
			adoption = CASE WHEN adoption = 'proposed' THEN adoption ELSE 'waiting' END
		WHERE id = ANY ($1)`

	if len(offers) == 0 {
		return true, nil
	}

	ids, digests := make([]uuid.UUID, len(offers)), make([]string, len(offers))

	var spots []place

	for index, offer := range offers {
		ids[index] = offer.ID
		digests[index] = offer.Digest

		// A draft that is only written again does not import the file another time.
		if offer.Adoption.Draft != draft {
			spots = append(spots, place{
				workspace: workspace, instance: offer.Instance, application: target.Application,
				environment: target.Environment,
			})
		}
	}

	present, err := collect(ctx, tx, pgx.RowTo[uuid.UUID], lock, ids, digests)

	if err != nil || len(present) < len(offers) {
		return false, err
	}

	if _, err := tx.Exec(ctx, assign, ids, draft); err != nil {
		return false, fmt.Errorf("assign draft: %w", err)
	}

	return true, recordEach(ctx, tx, "discovered_file.imported", spots, map[string]any{"draftId": draft})
}

// ReturnOffers moves proposed files of a target from an open draft of Loop that has no proposal back to the draft of their
// own. Loop makes no other proposal before it has returned them, so theirs is its latest. The target must be locked.
func ReturnOffers(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, target configuration.Destination) error {
	const latest = `coalesce((
		SELECT p.draft_id FROM proposals p JOIN drafts l ON l.id = p.draft_id
		WHERE l.loop_application_id = $2 AND l.loop_environment_id = $3 ORDER BY p.id DESC LIMIT 1
	), d.id)`

	const statement = `
		UPDATE discovery_files f SET draft_id = ` + latest + `, adoption_draft_id = ` + latest + `
		FROM instances i, drafts d
		WHERE i.id = f.instance_id AND i.workspace_id = $1 AND i.application_id = $2 AND i.environment_id = $3
			AND f.adoption = 'proposed' AND d.id = f.adoption_draft_id AND d.loop_application_id IS NOT NULL
			AND d.state <> 'published' AND NOT EXISTS (SELECT 1 FROM proposals o WHERE o.draft_id = d.id)`

	if _, err := tx.Exec(ctx, statement, workspace, target.Application, target.Environment); err != nil {
		return fmt.Errorf("return files to their proposal: %w", err)
	}

	return nil
}

// ReleaseOffers takes every file but the given ones out of a draft that is about to hold only these. Proposed files stay
// with their proposal. The target must be locked.
func ReleaseOffers(ctx context.Context, tx pgx.Tx, draft uuid.UUID, kept []Offer) error {
	const statement = `
		UPDATE discovery_files SET adoption_draft_id = NULL
		WHERE adoption_draft_id = $1 AND adoption <> 'proposed' AND id <> ALL ($2)`

	ids := make([]uuid.UUID, len(kept))

	for index, offer := range kept {
		ids[index] = offer.ID
	}

	if _, err := tx.Exec(ctx, statement, draft, ids); err != nil {
		return fmt.Errorf("release files from draft: %w", err)
	}

	return nil
}

// AbsorbDrafts carries the result of Loop's drafts over to the files in them. The target must be locked.
func AbsorbDrafts(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, target configuration.Destination) error {
	const statement = `
		WITH ended AS (
			SELECT f.id, d.id AS draft, CASE
				WHEN d.state = 'published' THEN 'published' WHEN p.state = 'open' THEN 'proposed'
				WHEN p.state = 'rejected' THEN 'rejected' ELSE 'waiting'
			END AS state
			FROM instances i JOIN discovery_files f ON f.instance_id = i.id JOIN drafts d ON d.id = f.adoption_draft_id
			LEFT JOIN LATERAL (
				SELECT p.state FROM proposals p WHERE p.draft_id = d.id ORDER BY p.id DESC LIMIT 1
			) p ON true
			WHERE i.workspace_id = $1 AND i.application_id = $2 AND i.environment_id = $3
				AND f.adoption IN ('waiting', 'held', 'proposed')
			ORDER BY f.id FOR UPDATE OF f
		), altered AS (
			UPDATE discovery_files f SET adoption = e.state,
				adoption_code = CASE WHEN e.state = 'rejected' THEN 'proposal_rejected' END,
				adoption_message = CASE WHEN e.state = 'rejected' THEN 'The change request with this file was rejected.' END,
				adoption_draft_id = CASE WHEN e.state <> 'waiting' THEN e.draft END
			FROM ended e WHERE f.id = e.id AND (f.adoption <> e.state OR e.state = 'waiting')
			RETURNING f.instance_id
		)
		SELECT DISTINCT instance_id FROM altered ORDER BY instance_id`

	return adjust(ctx, tx, workspace, target, statement, workspace, target.Application, target.Environment)
}

// SuspendAdoptions holds every file of a target that Loop has not finished with. The target must be locked.
func SuspendAdoptions(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, target configuration.Destination) error {
	const statement = `
		WITH chosen AS (
			SELECT f.id FROM instances i JOIN discovery_files f ON f.instance_id = i.id
			WHERE i.workspace_id = $1 AND i.application_id = $2 AND i.environment_id = $3
				AND f.adoption IN ('waiting', 'proposed') ORDER BY f.id FOR UPDATE OF f
		), altered AS (
			UPDATE discovery_files SET adoption = 'held', adoption_code = 'suspended', adoption_draft_id = NULL,
				adoption_message = 'Live changes are suspended for this application and environment.'
			WHERE id IN (SELECT id FROM chosen) RETURNING instance_id
		)
		SELECT DISTINCT instance_id FROM altered ORDER BY instance_id`

	return adjust(ctx, tx, workspace, target, statement, workspace, target.Application, target.Environment)
}
