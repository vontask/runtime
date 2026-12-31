package protocol

import (
	"encoding/json"
	"fmt"

	"github.com/vontask/runtime/internal/release"
)

const (
	PhaseAnnounced = "announced"

	PhaseEnded = "ended"

	PhaseObserved = "observed"
)

const (
	// ActionOperation prefixes the kind of an operation, as in operation.deploy.
	ActionOperation = "operation."

	// ActionHook prefixes the phase of a lifecycle hook, as in hook.drain.
	ActionHook = "hook."

	ActionPromote = "release.promoted"

	ActionRollback = "release.rolled_back"

	ActionRecover = "instance.recovered"

	// ActionResume starts an active release again without an operation.
	ActionResume = "instance.resumed"

	ActionDrift = "instance.drifted"

	ActionLost = "contact.lost"

	ActionRegained = "contact.regained"

	// ActionFence stops an instance that was placed again without this agent.
	ActionFence = "instance.fenced"

	// ActionAdopt reports that an operator on the machine gave the agent an object that it did not create.
	ActionAdopt = "instance.adopted"

	// ActionErase deletes the retained files of a removed instance.
	ActionErase = "instance.erased"

	// ActionExpire deletes rendered content that no longer belongs to an active release.
	ActionExpire = "release.erased"

	// ActionRebuild reports a damaged local record that was set aside and replaced from observed state.
	ActionRebuild = "record.rebuilt"

	// ActionPressure reports a journal that is three quarters full.
	ActionPressure = "journal.pressure"

	// ActionAltered reports stored evidence that no longer matches what was written.
	ActionAltered = "journal.altered"
)

// HashRecord returns the digest that Record.Hash must hold. Both sides calculate it from the decoded record, so
// formatting in transit does not matter.
func HashRecord(record Record) (string, error) {
	record.Hash = ""
	record.At = record.At.UTC()

	content, err := json.Marshal(record)

	if err != nil {
		return "", fmt.Errorf("encode record: %w", err)
	}

	return release.HashContent(content), nil
}
