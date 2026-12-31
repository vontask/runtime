package governance

import (
	"context"
	"slices"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// AdmitEdit judges a change that a person wants to make directly to files that a release owns. Such a change reaches
// the application without a draft or a deployment, so it is refused wherever either would need an approval. Without
// names, it may change any file.
func (gate Gate) AdmitEdit(
	ctx context.Context,
	reader database.Source,
	workspace uuid.UUID,
	place access.Place,
	names []string,
) ([]map[string]any, error) {
	kinds := []generated.PolicyKind{generated.PolicyDeployment, generated.PolicyPublication}
	book, err := loadRules(ctx, reader, workspace, []uuid.UUID{place.Scope}, kinds...)

	if err != nil {
		return nil, protectReading(err)
	}

	if len(book.policies) == 0 {
		return nil, nil
	}

	found := collection{}

	found.addPlace(book, generated.PolicyDeployment, place, "")

	for _, name := range names {
		found.addPlace(book, generated.PolicyPublication, place, name)
	}

	if len(names) == 0 {
		found.addPlace(book, generated.PolicyPublication, place, "")

		// Nobody knows yet which files the change touches, so every pattern may match one.
		for _, policy := range book.policies {
			elsewhere := policy.environment != nil && (place.Environment == nil || *policy.environment != *place.Environment)

			if policy.path != "" && !elsewhere && slices.Contains(book.lineages[place.Scope], policy.scope) {
				found[policy.id] = policy
			}
		}
	}

	policies := found.listPolicies()

	return describePolicies(policies), refuseDirect(policies)
}
