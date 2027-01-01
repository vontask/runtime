package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/vontask/runtime/api"
	"github.com/vontask/runtime/internal/contract"
)

const (
	baselineFile = "api/baseline.json"
	breakingFile = "api/breaking.yaml"
)

// review checks the contract against the last published one, or with accept, records it as the published one. It reads
// only files of the checkout, so a shallow clone without network access gives the same answer.
func review(arguments []string) error {
	if len(arguments) != 1 {
		return errors.New("expected contract check or contract accept")
	}

	switch arguments[0] {
	case "check":
		baseline, err := os.ReadFile(baselineFile)

		if err != nil {
			return err
		}

		acknowledged, err := os.ReadFile(breakingFile)

		if err != nil {
			return err
		}

		return contract.Verify(baseline, api.Document, acknowledged)
	case "accept":
		baseline, err := contract.Compact(api.Document)

		if err != nil {
			return err
		}

		if err := os.WriteFile(baselineFile, baseline, 0o644); err != nil {
			return err
		}

		return os.WriteFile(breakingFile, contract.Blank(), 0o644)
	}

	return fmt.Errorf("unknown contract command %q", arguments[0])
}
