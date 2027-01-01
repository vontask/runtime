package access

import (
	"context"
	"fmt"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
)

// Usable refuses a token that has been revoked or has expired since it began something. Other authors only lose grants.
func Usable(ctx context.Context, source database.Source, author Principal) error {
	const statement = `
		SELECT EXISTS (
			SELECT 1 FROM tokens WHERE id = $1 AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > now()))`

	if author.Kind != KindToken {
		return nil
	}

	var usable bool

	if err := source.QueryRow(ctx, statement, author.ID).Scan(&usable); err != nil {
		return fmt.Errorf("read token: %w", err)
	}

	if !usable {
		return fault.Forbidden("The token that began this has been revoked or has expired.")
	}

	return nil
}
