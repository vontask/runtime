package contract

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// header explains the file of acknowledged changes to whoever opens it.
const header = `# Changes to api/openapi.yaml that break clients of the last published contract, each with its reason.
# "task contract:check" names the changes. +docs/api-compatibility.md explains when one is acceptable.
`

// Acknowledgement accepts one breaking change by the name that Compare gives it.
type Acknowledgement struct {
	Change string `yaml:"change"`

	Reason string `yaml:"reason"`
}

// Blank returns the file for a contract without breaking changes.
func Blank() []byte {
	return []byte(header + "changes: []\n")
}

// Verify compares the contract with the baseline. It fails when a breaking change has no acknowledgement, and when an
// acknowledgement matches no change, so that the file always lists exactly what the next version breaks.
func Verify(baseline, current, acknowledged []byte) error {
	before, err := Load(baseline)

	if err != nil {
		return fmt.Errorf("read the baseline: %w", err)
	}

	after, err := Load(current)

	if err != nil {
		return err
	}

	accepted, err := parse(acknowledged)

	if err != nil {
		return err
	}

	changes := Compare(before, after)

	var report strings.Builder

	for _, change := range changes {
		if !slices.Contains(accepted, change) {
			fmt.Fprintf(&report, "\n  not acknowledged: %s", change)
		}
	}

	for _, change := range accepted {
		if !slices.Contains(changes, change) {
			fmt.Fprintf(&report, "\n  acknowledged but not found: %s", change)
		}
	}

	if report.Len() > 0 {
		return errors.New("the contract and api/breaking.yaml disagree about breaking changes:" + report.String())
	}

	return nil
}

func parse(content []byte) ([]string, error) {
	var file struct {
		Changes []Acknowledgement `yaml:"changes"`
	}

	decoder := yaml.NewDecoder(bytes.NewReader(content))

	decoder.KnownFields(true)

	if err := decoder.Decode(&file); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("read the acknowledged changes: %w", err)
	}

	names := make([]string, len(file.Changes))

	for index, entry := range file.Changes {
		if strings.TrimSpace(entry.Change) == "" || strings.TrimSpace(entry.Reason) == "" {
			return nil, fmt.Errorf("acknowledged change %d needs both a change and a reason", index+1)
		}

		if slices.Contains(names, entry.Change) {
			return nil, fmt.Errorf("%q is acknowledged twice", entry.Change)
		}

		names[index] = entry.Change
	}

	return names, nil
}
