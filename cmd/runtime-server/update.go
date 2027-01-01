package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"

	"github.com/vontask/runtime/internal/control/database"
)

const updateUsage = "usage: runtime-server update <inspect | migrate | copy <name> | restore <name> | discard <name>>"

// prepare does the work on the database that an updater asks for. The updater itself never learns the password.
func prepare(ctx context.Context, arguments []string) error {
	address := os.Getenv("RUNTIME_DATABASE_URL")

	if address == "" {
		return errors.New("RUNTIME_DATABASE_URL is required")
	}

	if len(arguments) == 2 {
		recovery, err := database.NewRecovery(address)

		if err != nil {
			return err
		}

		switch arguments[0] {
		case "copy":
			return recovery.Copy(ctx, arguments[1])
		case "restore":
			return recovery.Restore(ctx, arguments[1])
		case "discard":
			return recovery.Discard(ctx, arguments[1])
		}
	}

	if len(arguments) != 1 {
		return errors.New(updateUsage)
	}

	pool, err := database.Open(ctx, address)

	if err != nil {
		return err
	}

	defer pool.Close()

	switch arguments[0] {
	case "inspect":
		inspection, err := database.Inspect(ctx, pool)

		if err != nil {
			return err
		}

		return json.NewEncoder(os.Stdout).Encode(inspection)
	case "migrate":
		return database.Migrate(ctx, pool)
	default:
		return errors.New(updateUsage)
	}
}
