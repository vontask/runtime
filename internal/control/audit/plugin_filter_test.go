package audit

import (
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/databasetest"
)

func TestPluginAuditFilterBuildsValidSQL(t *testing.T) {
	pool := databasetest.Open(t)
	workspace := uuid.New()
	activation := uuid.New()
	caller := access.Principal{Kind: access.KindUser, ID: uuid.New(), Name: "Ada"}
	principals := []access.Principal{
		access.NewPluginPrincipal(activation, "acme/status", "1.0.0", workspace, access.Principal{}),
		access.NewPluginPrincipal(activation, "acme/status", "1.0.0", workspace, caller),
	}

	for _, principal := range principals {
		ctx := access.Attach(t.Context(), principal)
		filters := filter{}
		statement := "SELECT count(*) FROM audits a LEFT JOIN scopes s ON s.id = a.scope_id WHERE " +
			matching + accessPermitted(ctx)
		arguments := filters.arguments(ctx, workspace)

		var count int

		if err := pool.QueryRow(ctx, statement, arguments...).Scan(&count); err != nil {
			t.Fatalf("plugin audit filter: %v", err)
		}
	}
}
