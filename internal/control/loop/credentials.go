package loop

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/patch"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/resolve"
)

const (
	recognised = "credential"

	changedSecret = "secret_changed"
)

// obstacle says why something cannot be decided. An empty code means that it can.
type obstacle struct {
	code string

	message string
}

var (
	inseparable = obstacle{
		"credential_inseparable",
		"The value cannot be told apart from the rest of the file, so it can neither be stored nor replaced by itself.",
	}

	sourceMoved = obstacle{"source_changed", "The configuration changed in the same place since the release."}
)

// finding is one credential of a change, as a person decides about it.
type finding struct {
	credential credential

	// key is empty for a whole file, and for a value in text without structure.
	key []string

	reason string

	confidence string

	line int

	obstacle obstacle

	// exact is true when a detection rule can name this place and no other.
	exact bool

	// variable is what the configuration refers to here, if that holds a secret.
	variable string

	owned *configuration.OwnedVariable

	uses []use
}

// use is a variable that a new version of a secret reaches.
type use struct {
	entry uuid.UUID

	scope uuid.UUID

	environment *uuid.UUID

	variable string

	readable bool
}

// listFindings returns every credential of a change. Those that policy could adopt are the ones an agent can answer for.
func listFindings(change change) []finding {
	hidden := change.Form == generated.LoopFormWithheld
	answerable := listCredentials(change)

	if hidden && len(answerable) == 1 && answerable[0].key == nil {
		whole := finding{credential: answerable[0], reason: recognised, exact: namesExactly(change.Path, nil)}

		if len(change.Findings) > 0 {
			whole.confidence = change.Findings[0].Confidence
		}

		return []finding{whole}
	}

	found := []finding{}
	known := map[string]int{}

	for _, item := range change.Findings {
		known[item.Reference]++
	}

	for _, item := range change.Findings {
		listed := finding{
			credential: credential{reference: item.Reference}, key: item.Key, reason: recognised,
			confidence: item.Confidence, line: item.Line,
			exact: (len(item.Key) > 0 || item.Line == 0) && namesExactly(change.Path, item.Key),
		}

		if hidden || !hasKeys(change.Path) || item.Reference == "" || known[item.Reference] > 1 {
			listed.obstacle = inseparable
		}

		found = append(found, listed)
	}

	for _, part := range change.Withheld {
		repeated := slices.ContainsFunc(found, func(other finding) bool { return slices.Equal(other.key, part.Key) })

		if (part.Reason != recognised && part.Reason != changedSecret) || repeated {
			continue
		}

		listed := finding{key: part.Key, reason: part.Reason, obstacle: inseparable}

		if part.Reason == recognised {
			listed.exact = len(part.Key) > 0 && namesExactly(change.Path, part.Key)
		}

		for _, other := range answerable {
			if part.Reason == changedSecret && other.key != nil && slices.Equal(other.key, part.Key) {
				listed.credential = other
				listed.obstacle = obstacle{}
			}
		}

		found = append(found, listed)
	}

	return found
}

// namesExactly reports whether a detection rule for the place would cover nothing else. Rules have no way to write a
// literal wildcard.
func namesExactly(path string, key []string) bool {
	broken := slices.ContainsFunc(key, func(part string) bool { return part == "" || len([]rune(part)) > 256 })

	return !broken && len(key) <= 20 && !strings.ContainsAny(path+strings.Join(key, ""), "*?[\\")
}

// decisions returns what a person can choose for the finding.
func (finding finding) decisions() []generated.LoopCredentialChoice {
	possible := []generated.LoopCredentialChoice{}

	if finding.obstacle.code == "" {
		if finding.variable == "" {
			possible = append(possible, generated.CredentialAdopt)
		} else if !finding.owned.Pinned {
			possible = append(possible, generated.CredentialRotate)
		}

		possible = append(possible, generated.CredentialMap)
	}

	// An exception cannot release the value of a secret.
	if finding.exact && finding.variable == "" && finding.reason == recognised {
		possible = append(possible, generated.CredentialExcept)
	}

	return possible
}

// confirmation returns what a rotation must repeat while the secret is used elsewhere, and nothing when it is not.
func (finding finding) confirmation() string {
	if len(finding.uses) == 0 {
		return ""
	}

	parts := []string{finding.owned.Secret.String()}

	for _, use := range finding.uses {
		parts = append(parts, use.entry.String(), use.scope.String(), fmt.Sprint(use.environment), use.variable)
	}

	return release.HashContent([]byte(strings.Join(parts, "\n")))
}

// examineFindings completes the findings of a change with what current configuration holds in their places.
func (evaluator *evaluator) examineFindings(ctx context.Context, change change) ([]finding, error) {
	found := listFindings(change)
	released, err := evaluator.readReleased(ctx, change.Release, change.Path)

	if err != nil {
		return nil, err
	}

	file, exists := evaluator.bench.ReadFile(change.Path)
	gone := !exists || file.Asset || released == nil || released.asset

	for index := range found {
		item := &found[index]

		if item.obstacle.code != "" {
			continue
		}

		if gone {
			item.obstacle = sourceMoved

			continue
		}

		present := text{content: file.Content, executable: file.Executable, template: file.Template}

		if item.credential.reference == "" {
			item.variable = evaluator.readDedicated(present)

			if item.variable == "" && !sameText(change.Path, present, *released) {
				item.obstacle = sourceMoved
			}
		} else if err := evaluator.readKey(change, item, *released, present); err != nil {
			item.obstacle = inseparable
		}

		if item.variable == "" {
			continue
		}

		item.owned = evaluator.bench.ReadVariable(item.variable)
		item.uses, err = evaluator.readUses(ctx, item.variable, item.owned)

		if err != nil {
			return nil, err
		}
	}

	return found, nil
}

// readDedicated returns the variable that a file consists of, if it holds a secret.
func (evaluator *evaluator) readDedicated(present text) string {
	variable := referredVariable(string(present.content), "${}", "")

	if !present.template || !evaluator.refersSecret(variable) {
		return ""
	}

	return variable
}

// readKey finds the variable that the source has at the key of a finding.
func (evaluator *evaluator) readKey(change change, item *finding, released text, present text) error {
	if change.Template || present.template {
		released, present = released.lift(), present.lift()
	}

	original, err := applyChange(change, released)

	if err != nil {
		return err
	}

	format, err := patch.DetectFormat(change.Path)

	if err != nil {
		return err
	}

	indexed := make([]map[string]patch.Scalar, 3)

	for index, version := range []text{original, released, present} {
		indexed[index], err = indexScalars(format, version.content)

		if err != nil {
			return err
		}
	}

	key, written := locateReference(indexed[0], item.credential)

	if key == nil {
		item.obstacle = inseparable

		return nil
	}

	joined := strings.Join(key, "\x00")
	former, existed := indexed[1][joined]
	current, exists := indexed[2][joined]
	variable := referredVariable(current.Text, written, item.credential.reference)

	switch {
	case variable != "" && evaluator.refersSecret(variable):
		item.variable = variable
	case item.reason == changedSecret:
		item.obstacle = obstacle{
			"credential_unsupported", "The configuration does not hold exactly one secret in this place.",
		}
	case exists != existed || current.Text != former.Text:
		item.obstacle = sourceMoved
	}

	return nil
}

// readUses returns everything that a new version of the secret behind a variable would reach, apart from the one place
// that the live change is about. A pinned variable keeps its version.
func (evaluator *evaluator) readUses(
	ctx context.Context,
	variable string,
	owned *configuration.OwnedVariable,
) ([]use, error) {
	statement := `
		SELECT e.id, e.scope_id, e.environment_id, e.path, ` + access.ScopedClause(ctx, "e.scope_id", "e.environment_id", 3) + `
		FROM entries e JOIN entry_versions v ON v.entry_id = e.id AND v.revision = e.revision
		WHERE e.workspace_id = $1 AND v.secret_id = $2 AND v.secret_version IS NULL AND NOT v.deleted ORDER BY e.id`

	rows, err := evaluator.source.Query(
		ctx, statement, evaluator.target.workspace, *owned.Secret, access.Subject(ctx),
		access.Allowed(ctx, access.ConfigRead),
	)

	if err != nil {
		return nil, fmt.Errorf("read uses of secret: %w", err)
	}

	uses, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (found use, err error) {
		err = row.Scan(&found.entry, &found.scope, &found.environment, &found.variable, &found.readable)

		return found, err
	})

	if err != nil {
		return nil, fmt.Errorf("read uses of secret: %w", err)
	}

	confined := owned.Scope == evaluator.target.application && owned.Environment != nil &&
		*owned.Environment == evaluator.target.environment && evaluator.bench.CountReferences(variable) == 1

	return slices.DeleteFunc(uses, func(found use) bool { return confined && found.entry == owned.Entry }), nil
}

func (handler *Handler) ListLoopCredentials(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id uuid.UUID,
) {
	ctx := r.Context()
	statement := selectChanges(true) + `
		WHERE c.workspace_id = $1 AND c.id = $2 AND ` + access.ScopedClause(ctx, "c.application_id", "c.environment_id", 3)

	var list generated.LoopCredentialList

	err := handler.readStage(ctx, func(tx pgx.Tx) error {
		if err := access.Anywhere(ctx, tx, workspace, access.ConfigRead); err != nil {
			return err
		}

		subject := access.Subject(ctx)
		changes, err := readChanges(ctx, tx, statement, workspace, id, subject, access.Allowed(ctx, access.ConfigRead))

		if err != nil {
			return err
		}

		if len(changes) == 0 {
			return fault.Missing("live change")
		}

		list, err = handler.describeCredentials(ctx, tx, changes)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, list)
}

func (handler *Handler) describeCredentials(
	ctx context.Context,
	source database.Source,
	changes []change,
) (generated.LoopCredentialList, error) {
	change := changes[0]
	list := generated.LoopCredentialList{
		ChangeID: change.ID, Digest: change.Digest, Items: []generated.LoopCredential{},
	}

	hidden, err := hidesPath(ctx, source, change)

	if err != nil || hidden {
		return list, err
	}

	rules, err := handler.readRules(ctx, source, change.target(), changes)

	if err != nil {
		return list, err
	}

	evaluator, err := openEvaluator(ctx, source, change.target(), false)

	if err != nil {
		return list, err
	}

	findings, err := evaluator.examineFindings(ctx, change)

	if err != nil {
		return list, err
	}

	latest, err := readLatest(ctx, source, []uuid.UUID{change.ID})

	if err != nil {
		return list, err
	}

	place := rules[change.ID].route().place(change.target())
	barrier := checkChoice(change)

	for _, finding := range findings {
		item, err := describeFinding(ctx, source, change, finding)

		if err != nil {
			return list, err
		}

		item.Place = &place

		if barrier.code != "" {
			item.Decisions = []generated.LoopCredentialChoice{}
			item.Code, item.Message = &barrier.code, &barrier.message
		}

		if former, decided := latest[change.ID][joinKey(finding.key)]; decided {
			item.Latest = former.describe()
		}

		list.Items = append(list.Items, item)
	}

	return list, nil
}

func describeFinding(
	ctx context.Context,
	source database.Source,
	change change,
	finding finding,
) (generated.LoopCredential, error) {
	item := generated.LoopCredential{
		Key: append([]string{}, finding.key...), Reason: finding.reason, Decisions: finding.decisions(),
		Code: optional(finding.obstacle.code), Message: optional(finding.obstacle.message),
	}

	if finding.confidence != "" {
		item.Confidence = new(generated.LoopCredentialConfidence(finding.confidence))
	}

	if finding.line > 0 {
		item.Line = &finding.line
	}

	if slices.Contains(item.Decisions, generated.CredentialAdopt) {
		item.Name = &proposeNames(change.Path, finding.key, finding.credential)[0]
	}

	if finding.variable == "" {
		return item, nil
	}

	uses := []generated.LoopCredentialUse{}

	for _, use := range finding.uses {
		if !use.readable {
			item.HiddenUses++

			continue
		}

		uses = append(uses, generated.LoopCredentialUse{
			ScopeID: use.scope, EnvironmentID: use.environment, Variable: use.variable,
		})
	}

	item.Uses = &uses
	item.Confirmation = optional(finding.confirmation())

	var err error

	item.Secret, err = nameSecret(ctx, source, change.Workspace, finding)

	return item, err
}

// nameSecret describes the secret in use. Who may not read its metadata learns only the variable.
func nameSecret(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	finding finding,
) (*generated.LoopCredentialSecret, error) {
	statement := `
		SELECT s.id, s.name, s.scope_id, s.environment_id FROM secrets s
		WHERE s.workspace_id = $1 AND s.id = $2 AND ` + access.ScopedClause(ctx, "s.scope_id", "s.environment_id", 3)

	found := &generated.LoopCredentialSecret{Variable: finding.variable}

	rows, err := source.Query(
		ctx, statement, workspace, *finding.owned.Secret, access.Subject(ctx), access.Allowed(ctx, access.SecretRead),
	)

	if err != nil {
		return nil, fmt.Errorf("read secret: %w", err)
	}

	scanned := []any{&found.SecretID, &found.Name, &found.ScopeID, &found.EnvironmentID}

	if _, err := pgx.ForEachRow(rows, scanned, func() error { return nil }); err != nil {
		return nil, fmt.Errorf("read secret: %w", err)
	}

	return found, nil
}

// checkChoice returns why nothing about the credentials of a change can be decided any more.
func checkChoice(change change) obstacle {
	switch {
	case !change.Current || change.State == generated.LoopPublished || change.State == generated.LoopRestored ||
		change.State == generated.LoopSuperseded:
		return obstacle{"change_closed", "This change is already settled, or the file has newer content."}
	case change.State == generated.LoopProposed:
		return obstacle{"in_proposal", "This change is part of an open change request. Decide about the change request first."}
	case change.Purged != nil:
		return obstacle{"content_expired", "The content of this change is no longer stored."}
	case change.State == generated.LoopConflict && deref(change.Reason) == "source_changed":
		return obstacle{"source_changed", "Settle the conflict of the other keys first."}
	}

	return obstacle{}
}

// place returns where configuration records a change of a target.
func (route route) place(target target) generated.LoopPlace {
	place := generated.LoopPlace{ScopeID: target.application}

	if route.destination == generated.DestinationEnvironment {
		place.EnvironmentID = &target.environment
	}

	return place
}

func joinKey(key []string) string {
	return strings.Join(key, "\x00")
}

// holdsSecret reports whether text refers to a variable with a secret.
func (evaluator *evaluator) holdsSecret(content string) bool {
	return slices.ContainsFunc(resolve.Scan([]byte(content)), func(reference resolve.Reference) bool {
		return evaluator.refersSecret(reference.Name)
	})
}

// dropSettled leaves out keys whose credentials a person decided about already, as long as the source refers to a secret
// there.
func (evaluator *evaluator) dropSettled(
	ctx context.Context,
	change change,
	present text,
	protected []string,
) ([]string, error) {
	const statement = `
		SELECT key FROM credential_decisions WHERE change_id = $1 AND state = 'done' AND decision <> 'except'`

	if len(protected) == 0 || !hasKeys(change.Path) {
		return protected, nil
	}

	rows, err := evaluator.source.Query(ctx, statement, change.ID)

	if err != nil {
		return nil, fmt.Errorf("read decisions about credentials: %w", err)
	}

	settled, err := pgx.CollectRows(rows, pgx.RowTo[[]string])

	if err != nil {
		return nil, fmt.Errorf("read decisions about credentials: %w", err)
	}

	if len(settled) == 0 {
		return protected, nil
	}

	format, err := patch.DetectFormat(change.Path)

	if err != nil {
		return nil, err
	}

	scalars, err := indexScalars(format, present.content)

	if err != nil {
		return nil, err
	}

	for _, key := range settled {
		if !evaluator.holdsSecret(scalars[joinKey(key)].Text) {
			continue
		}

		named := patch.Conflict{Path: key}.String()
		protected = slices.DeleteFunc(slices.Clone(protected), func(name string) bool { return name == named })
	}

	return protected, nil
}
