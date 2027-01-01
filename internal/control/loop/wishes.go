package loop

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// wish is a decision on its way into configuration. Refusal says why it could not be used.
type wish struct {
	choice

	refusal *verdict
}

func (wish *wish) reject(refusal verdict) {
	if wish != nil {
		wish.refusal = &refusal
	}
}

// place returns where the person wants the secret.
func (wish *wish) place(fallback generated.LoopPlace) generated.LoopPlace {
	if wish == nil || wish.Scope == nil {
		return fallback
	}

	return generated.LoopPlace{ScopeID: *wish.Scope, EnvironmentID: wish.Environment}
}

// located is the place of a credential in the source.
type located struct {
	key []string

	// written is the text with the agent's reference, and current is what the source has.
	written string

	current string

	// variable holds the secret that the source refers to here already. It is empty if there is none.
	variable string

	unchanged bool
}

// grantWish prepares what a person chose for one credential, and returns the text that the source gets there.
func (evaluator *evaluator) grantWish(
	ctx context.Context,
	path string,
	place generated.ChangePut,
	found located,
	credential credential,
) (*adoption, string, error) {
	if !evaluator.refersSecret(found.variable) {
		found.variable = ""
	}

	decision, secured := credential.wish.Decision, found.variable != ""

	if (decision == generated.CredentialAdopt && secured) || (decision == generated.CredentialRotate && !secured) ||
		(!secured && !found.unchanged) {
		evaluator.refuse(path, sourceMoved.code, sourceMoved.message)

		return nil, found.current, nil
	}

	var adopted *adoption
	var err error

	switch decision {
	case generated.CredentialRotate:
		adopted, err = evaluator.renewSecret(ctx, path, found.variable, credential)

		return adopted, found.current, err
	case generated.CredentialMap:
		adopted, err = evaluator.mapSecret(ctx, path, place, found, credential)
	default:
		adopted, err = evaluator.createSecret(ctx, path, place, found.key, credential)
	}

	if adopted == nil || err != nil {
		return nil, found.current, err
	}

	former, source := "${"+credential.reference+"}", found.written

	if secured {
		former, source = "${"+found.variable+"}", found.current
	}

	return adopted, strings.Replace(source, former, "${"+adopted.name+"}", 1), nil
}

// renewSecret prepares a new version of the secret in use, wherever it belongs. It never compares the values, so the
// result does not say whether the machine had the same one.
func (evaluator *evaluator) renewSecret(
	ctx context.Context,
	path string,
	variable string,
	credential credential,
) (*adoption, error) {
	owned := evaluator.bench.ReadVariable(variable)

	if owned.Pinned {
		evaluator.refuse(path, "secret_pinned", "The variable "+variable+" is fixed to one version of its secret.")

		return nil, nil
	}

	uses, err := evaluator.readUses(ctx, variable, owned)

	if err != nil {
		return nil, err
	}

	err = admitRotation(ctx, evaluator.source, evaluator.target, credential.wish.choice, finding{
		variable: variable, owned: owned, uses: uses,
	})

	var refused *fault.Error

	if errors.As(err, &refused) && refused.Status < http.StatusInternalServerError {
		evaluator.refuse(path, refused.Code, refused.Message)

		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	return &adoption{
		stage: credential.stage, secret: *owned.Secret, name: variable, entry: repeatVariable(variable, owned),
	}, nil
}

// repeatVariable returns the definition of a variable unchanged, which carries a new version of its secret into a draft.
func repeatVariable(name string, owned *configuration.OwnedVariable) generated.ChangePut {
	entry := defineVariable(
		generated.ChangePut{ScopeID: owned.Scope, EnvironmentID: owned.Environment}, name, *owned.Secret,
	)

	entry.Mandatory = &owned.Mandatory

	if len(owned.Include) > 0 {
		entry.Include = &owned.Include
	}

	if len(owned.Exclude) > 0 {
		entry.Exclude = &owned.Exclude
	}

	return entry
}

// mapSecret finds or prepares a variable for an existing secret. Nothing here opens either value.
func (evaluator *evaluator) mapSecret(
	ctx context.Context,
	path string,
	place generated.ChangePut,
	found located,
	credential credential,
) (*adoption, error) {
	const statement = `
		SELECT EXISTS (
			SELECT 1 FROM entries e JOIN entry_versions v ON v.entry_id = e.id AND v.revision = e.revision
			WHERE e.scope_id = $1 AND e.family = 'variable' AND e.path = $2 AND NOT v.deleted
		)`

	secret := *credential.wish.Secret

	if found.variable != "" && *evaluator.bench.ReadVariable(found.variable).Secret == secret {
		evaluator.refuse(path, "already_mapped", "The configuration refers to this secret already. Restore the file, or "+
			"make its value the next version of the secret.")

		return nil, nil
	}

	for _, name := range proposeNames(path, found.key, credential) {
		owned := evaluator.bench.ReadVariable(name)
		existing := owned != nil && owned.Secret != nil && *owned.Secret == secret && !owned.Pinned

		if existing || evaluator.mapped[name] == secret {
			return &adoption{secret: secret, mapped: true, name: name}, nil
		}

		if owned != nil || evaluator.taken[name] {
			continue
		}

		var taken bool

		if err := evaluator.source.QueryRow(ctx, statement, place.ScopeID, name).Scan(&taken); err != nil {
			return nil, fmt.Errorf("read names of variables: %w", err)
		}

		if !taken {
			evaluator.mapped[name] = secret

			return &adoption{
				secret: secret, mapped: true, name: name, entry: defineVariable(place, name, secret),
			}, nil
		}
	}

	evaluator.refuse(path, "variable_name_taken", "Other definitions already have the name for this variable.")

	return nil, nil
}

// readWishes returns the decided credentials of one change with the values that the agents delivered. They replace what
// policy would look for.
func (evaluator *evaluator) readWishes(
	ctx context.Context,
	changes []change,
	wishes []*wish,
) ([]string, error) {
	stages := []uuid.UUID{}

	for _, wish := range wishes {
		if !wish.fetches() {
			continue
		}

		for _, change := range changes {
			stages = append(stages, evaluator.stages[change.ID][wish.Reference].id)
		}
	}

	values := map[uuid.UUID]string{}

	if len(stages) > 0 {
		var err error

		values, err = evaluator.vault.OpenStages(ctx, evaluator.source, evaluator.target.workspace, stages)

		if err != nil {
			return nil, err
		}
	}

	known, divergent := []credential{}, []string{}

	for _, wish := range wishes {
		wanted := credential{reference: wish.Reference, wish: wish}

		for _, listed := range listFindings(changes[0]) {
			if joinKey(listed.key) == joinKey(wish.Key) {
				wanted.key = listed.credential.key
			}
		}

		if wish.fetches() {
			wanted.stage = evaluator.stages[changes[0].ID][wish.Reference].id
			wanted.value = values[wanted.stage]

			for _, change := range changes[1:] {
				if values[evaluator.stages[change.ID][wish.Reference].id] != wanted.value {
					divergent = appendNew(divergent, wanted.describe(change))
				}
			}
		}

		known = append(known, wanted)
	}

	evaluator.known[changes[0].Path] = known

	return divergent, nil
}
