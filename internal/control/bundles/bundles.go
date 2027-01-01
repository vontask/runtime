// Package bundles gives each agent the signed policy that it may act on without the control plane.
package bundles

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/keyring"
	"github.com/vontask/runtime/internal/ledger"
	"github.com/vontask/runtime/internal/protocol"
)

// Decision is what other domains have decided about one instance.
type Decision struct {
	Rulings []protocol.Ruling

	Uploads []protocol.WantedFile

	Secrets []protocol.WantedSecret

	// Suspended stops every restoration.
	Suspended bool

	// Missing and Managed count the files of the latest report.
	Missing int

	Managed int

	// Request changes when somebody asks for another search.
	Request int64
}

// Decisions supplies the decisions about the instances of an agent, by instance ID. The source is the transaction that
// writes the bundle.
type Decisions interface {
	ListDecisions(ctx context.Context, source database.Source, agent uuid.UUID) (map[uuid.UUID]Decision, error)
}

// Handler builds, stores, and signs policy bundles.
type Handler struct {
	pool *pgxpool.Pool

	ring *keyring.Ring

	decisions []Decisions
}

func NewHandler(pool *pgxpool.Pool, ring *keyring.Ring) *Handler {
	return &Handler{pool: pool, ring: ring}
}

// Register adds sources of decisions, whose results are combined. Call it before the server starts.
func (handler *Handler) Register(decisions ...Decisions) {
	handler.decisions = append(handler.decisions, decisions...)
}

// Refresh brings the bundles of the agents up to date. Call it in the transaction that changes a decision, so that the
// next report of each agent announces it.
func (handler *Handler) Refresh(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, agents []uuid.UUID) error {
	const count = "SELECT EXISTS (SELECT 1 FROM policies WHERE workspace_id = $1 AND kind IN ('loop', 'detection'))"

	var governed bool

	if err := tx.QueryRow(ctx, count, workspace).Scan(&governed); err != nil {
		return fmt.Errorf("find loop policies: %w", err)
	}

	if !governed {
		return nil
	}

	ordered := slices.Clone(agents)

	// Every transaction locks bundles in the same order.
	slices.SortFunc(ordered, func(left uuid.UUID, right uuid.UUID) int {
		return slices.Compare(left[:], right[:])
	})

	for _, agent := range slices.Compact(ordered) {
		if _, err := handler.rebuild(ctx, tx, workspace, agent); err != nil {
			return err
		}
	}

	return nil
}

// CurrentVersion returns the version that the agent should hold, or zero while no loop policy has covered any of its
// instances. It compares what the bundle was built from, so no cause of a change has to announce itself. Usually that
// takes one query.
func (handler *Handler) CurrentVersion(ctx context.Context, workspace uuid.UUID, agent uuid.UUID) (int64, error) {
	const find = `
		SELECT coalesce(b.version, 0), ` + fingerprint + `,
			b.fingerprint, coalesce(b.renew_at > now() AND b.checked_at > now() - $3::interval, false),
			EXISTS (SELECT 1 FROM policies WHERE workspace_id = $1 AND kind IN ('loop', 'detection'))
		FROM (SELECT 1) one LEFT JOIN policy_bundles b ON b.agent_id = $2`

	var version int64
	var current string
	var stored *string
	var recent, governed bool

	err := handler.pool.QueryRow(ctx, find, workspace, agent, checkInterval).
		Scan(&version, &current, &stored, &recent, &governed)

	if err != nil {
		return 0, fmt.Errorf("read policy bundle: %w", err)
	}

	if stored == nil && !governed {
		return 0, nil
	}

	if stored != nil && *stored == current && recent {
		return version, nil
	}

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		version, err = handler.rebuild(ctx, tx, workspace, agent)

		return err
	})

	return version, err
}

// ReadBundle returns the stored bundle, signed with the key that is active now. A change of the master key therefore
// needs no new version.
func (handler *Handler) ReadBundle(ctx context.Context, agent uuid.UUID) (protocol.SignedBundle, error) {
	const find = "SELECT version, payload, issued_at FROM policy_bundles WHERE agent_id = $1 AND version > 0"

	var signed protocol.SignedBundle

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		var version int64
		var issued time.Time

		err := tx.QueryRow(ctx, find, agent).Scan(&version, &signed.Payload, &issued)

		if errors.Is(err, pgx.ErrNoRows) {
			return fault.Missing("policy bundle")
		}

		if err != nil {
			return fmt.Errorf("read policy bundle: %w", err)
		}

		writer, err := handler.ring.Writer(ctx, tx)

		if err != nil {
			return err
		}

		link := ledger.Link{Sequence: version, Hash: sha256.Sum256(signed.Payload)}

		signed.Statement = writer.Signer.Sign(ledger.PurposePolicy, agent.String(), link, issued)
		signed.Key = encodeKey(writer)

		statements, err := keyring.ReadStatements(ctx, tx)

		if err != nil {
			return err
		}

		// Endorsements lead back to earlier keys, which an agent must not accept.
		signed.Keys = slices.DeleteFunc(statements, func(statement ledger.Checkpoint) bool {
			return statement.Purpose != ledger.PurposeSucceed
		})

		return nil
	})

	return signed, err
}

// PinKey returns the public key that an agent pins when it enrols.
func (handler *Handler) PinKey(ctx context.Context, tx pgx.Tx) (string, error) {
	writer, err := handler.ring.Writer(ctx, tx)

	if err != nil {
		return "", err
	}

	return encodeKey(writer), nil
}

func encodeKey(key keyring.Key) string {
	return base64.StdEncoding.EncodeToString(key.Signer.Key().Bytes())
}
