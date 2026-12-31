package bundles

import (
	"context"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/protocol"
)

// Uploads lists the files that asset storage still wants from the instances of an agent.
type Uploads interface {
	ListWanted(
		ctx context.Context,
		source database.Source,
		agent uuid.UUID,
	) (map[uuid.UUID][]protocol.WantedFile, error)
}

type uploadDecisions struct {
	uploads Uploads
}

// DecideUploads makes the wanted files part of the mandates. Asset storage cannot do so itself, because this package
// depends on it.
func DecideUploads(uploads Uploads) Decisions {
	return uploadDecisions{uploads: uploads}
}

func (source uploadDecisions) ListDecisions(
	ctx context.Context,
	tx database.Source,
	agent uuid.UUID,
) (map[uuid.UUID]Decision, error) {
	wanted, err := source.uploads.ListWanted(ctx, tx, agent)

	if err != nil {
		return nil, err
	}

	decisions := make(map[uuid.UUID]Decision, len(wanted))

	for instance, files := range wanted {
		decisions[instance] = Decision{Uploads: files}
	}

	return decisions, nil
}
