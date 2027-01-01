package main

import (
	"context"
	"testing"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/databasetest"
)

func TestExtensionsCommandChangesStateWithSystemAudit(t *testing.T) {
	address := databasetest.Address(t)
	t.Setenv("RUNTIME_DATABASE_URL", address)

	pool, err := database.Open(t.Context(), address)

	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(pool.Close)

	for _, step := range []struct {
		action  string
		enabled bool
	}{{"disable", false}, {"status", false}, {"enable", true}, {"status", true}} {
		if err := extensionsCommand(context.Background(), []string{step.action}); err != nil {
			t.Fatalf("%s: %v", step.action, err)
		}

		var enabled bool

		if err := pool.QueryRow(t.Context(), "SELECT enabled FROM extension_settings").Scan(&enabled); err != nil {
			t.Fatal(err)
		}

		if enabled != step.enabled {
			t.Fatalf("%s: enabled = %v, want %v", step.action, enabled, step.enabled)
		}
	}

	var records int

	if err := pool.QueryRow(t.Context(),
		`SELECT count(*) FROM audits WHERE workspace_id IS NULL AND action = 'extension.state.updated' AND actor_kind = 'system'`,
	).Scan(&records); err != nil {
		t.Fatal(err)
	}

	if records != 2 {
		t.Fatalf("system audit records = %d, want 2", records)
	}
}
