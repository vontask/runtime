package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/extensions"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func environmentDisabled() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("RUNTIME_EXTENSIONS")), "off")
}

func printExtensionState(state generated.ExtensionState) {
	effective := state.Enabled && !environmentDisabled()

	fmt.Printf("enabled: %t\n", state.Enabled)
	fmt.Printf("effective: %t\n", effective)
	fmt.Printf("environmentDisabled: %t\n", environmentDisabled())
	fmt.Printf("signaturesRequired: %t\n", state.SignaturesRequired)
	fmt.Printf("revision: %d\n", state.Revision)

	if state.ActiveThemeVersionID != nil {
		fmt.Printf("activeThemeVersionId: %s\n", state.ActiveThemeVersionID.String())
	}
}

// extensionsCommand changes the installation setting directly in PostgreSQL through the system principal. It needs no
// running server.
func extensionsCommand(ctx context.Context, arguments []string) error {
	if len(arguments) != 1 {
		return errors.New("usage: runtime-server extensions <disable|enable|status>")
	}

	action := arguments[0]

	if action != "disable" && action != "enable" && action != "status" {
		return errors.New("usage: runtime-server extensions <disable|enable|status>")
	}

	address := os.Getenv("RUNTIME_DATABASE_URL")

	if address == "" {
		return errors.New("RUNTIME_DATABASE_URL is required")
	}

	pool, err := database.Open(ctx, address)

	if err != nil {
		return err
	}

	defer pool.Close()

	var state generated.ExtensionState

	switch action {
	case "disable":
		state, err = extensions.SetEnabledDirect(ctx, pool, false)
	case "enable":
		state, err = extensions.SetEnabledDirect(ctx, pool, true)
	default:
		state, err = extensions.ReadState(ctx, pool)
	}

	if err != nil {
		return err
	}

	printExtensionState(state)

	return nil
}
