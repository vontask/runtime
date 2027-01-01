package loop

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/patch"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/resolve"
	"github.com/vontask/runtime/internal/sensitive"
)

const (
	// answerPeriod is how long a change waits for the agent. After it, the change goes on without its credentials.
	answerPeriod = time.Minute

	credentialRequested = "credential_requested"

	secretShared = "secret_shared"
)

// credential is one value that the agent left out of a change, and what the vault holds for it.
type credential struct {
	// reference stands in the change in place of the value. It is empty for the whole of a dedicated file.
	reference string

	// key is known when the released file already had a secret there, whose changes agents report without a finding.
	key []string

	value string

	// stage holds the value of the first instance. The others hold the same.
	stage uuid.UUID

	// wish is what a person chose for it, or nil when policy decides.
	wish *wish
}

// stage is a request for one credential.
type stage struct {
	id uuid.UUID

	created time.Time

	answered bool
}

// adoption turns a staged value into the next version of a secret when the item is published.
type adoption struct {
	stage uuid.UUID

	secret uuid.UUID

	// fresh is true when the secret does not exist yet.
	fresh bool

	// mapped is true when a person chose an existing secret, which has no stage.
	mapped bool

	name string

	// place is where a fresh secret belongs.
	place generated.LoopPlace

	entry generated.ChangePut
}

// listCredentials returns what an agent can be asked for. Uncertain findings and those that share a name are left to a
// person.
func listCredentials(change change) []credential {
	found := []credential{}
	hidden := change.Form == generated.LoopFormWithheld

	if hidden {
		_, named := sensitive.NewDetector(nil).Name(change.Path)

		other := slices.ContainsFunc(change.Withheld, func(part protocol.Withholding) bool {
			return part.Reason != "credential"
		})

		if named && !other {
			return append(found, credential{})
		}
	}

	if !hasKeys(change.Path) {
		return found
	}

	uses := map[string]int{}

	for _, finding := range change.Findings {
		uses[finding.Reference]++
	}

	for _, finding := range change.Findings {
		confident := finding.Confidence == "likely" || finding.Confidence == "certain"

		if confident && finding.Reference != "" && uses[finding.Reference] == 1 && !hidden {
			found = append(found, credential{reference: finding.Reference})
		}
	}

	for _, part := range change.Withheld {
		if part.Reason != "secret_changed" || len(part.Key) == 0 {
			continue
		}

		if name := sensitive.VariableName(change.Path, part.Key); uses[name] == 0 {
			uses[name]++

			found = append(found, credential{reference: name, key: part.Key})
		}
	}

	return found
}

// matches reports whether two instances leave out the same credential.
func (credential credential) matches(other credential) bool {
	return credential.reference == other.reference && slices.Equal(credential.key, other.key)
}

// describe names the place of a credential without its value.
func (credential credential) describe(change change) string {
	key := credential.key

	for _, finding := range change.Findings {
		if finding.Reference == credential.reference && len(finding.Key) > 0 {
			key = finding.Key
		}
	}

	return patch.Conflict{Path: key}.String()
}

// readStages loads the requests about some changes.
func (evaluator *evaluator) readStages(ctx context.Context, changes []change) error {
	const statement = `
		SELECT change_id, reference, id, created_at, answered_at IS NOT NULL FROM secret_stages
		WHERE change_id = ANY ($1)`

	evaluator.stages = map[uuid.UUID]map[string]stage{}

	rows, err := evaluator.source.Query(ctx, statement, listIDs(changes))

	if err != nil {
		return fmt.Errorf("read requests for credentials: %w", err)
	}

	var change uuid.UUID
	var reference string
	var found stage

	scanned := []any{&change, &reference, &found.id, &found.created, &found.answered}

	_, err = pgx.ForEachRow(rows, scanned, func() error {
		if evaluator.stages[change] == nil {
			evaluator.stages[change] = map[string]stage{}
		}

		evaluator.stages[change][reference] = found

		return nil
	})

	if err != nil {
		return fmt.Errorf("read requests for credentials: %w", err)
	}

	return nil
}

// gatherCredentials finds the values that the agents delivered for the changes of one path. It asks for missing ones and
// returns false while an answer can still arrive. Values that differ between instances are returned by name only.
func (evaluator *evaluator) gatherCredentials(
	ctx context.Context,
	planned *plan,
	changes []change,
	now time.Time,
) ([]string, bool, error) {
	wanted := listCredentials(changes[0])
	stages := make([][]uuid.UUID, len(wanted))
	complete := true

	var ids []uuid.UUID

	for index, credential := range wanted {
		for _, change := range changes {
			found, asked := evaluator.stages[change.ID][credential.reference]

			switch {
			case !asked:
				planned.requests = append(planned.requests, request{change: change, reference: credential.reference})
				planned.wait(now.Add(answerPeriod))

				complete = false
			case found.answered:
				stages[index] = append(stages[index], found.id)
				ids = append(ids, found.id)
			case now.Before(found.created.Add(answerPeriod)):
				planned.wait(found.created.Add(answerPeriod))

				complete = false
			}
		}
	}

	if !complete || len(ids) == 0 {
		return nil, complete, nil
	}

	values, err := evaluator.vault.OpenStages(ctx, evaluator.source, evaluator.target.workspace, ids)

	if err != nil {
		return nil, false, err
	}

	known, divergent := []credential{}, []string{}

	for index, credential := range wanted {
		// What one instance could not deliver cannot be compared.
		if len(stages[index]) < len(changes) {
			continue
		}

		credential.stage = stages[index][0]
		credential.value = values[credential.stage]

		differs := slices.ContainsFunc(stages[index], func(id uuid.UUID) bool { return values[id] != credential.value })

		if differs {
			divergent = append(divergent, credential.describe(changes[0]))
		} else {
			known = append(known, credential)
		}
	}

	evaluator.known[changes[0].Path] = known

	return divergent, true, nil
}

// comparison is one file in the versions that adoption looks at.
type comparison struct {
	// original still has the agent's references in place of credentials.
	original text

	base text

	present text

	merged text
}

// adoptKeys puts references to secrets into the merged file for the credentials that the vault holds. It returns the
// keys that stay withheld.
func (evaluator *evaluator) adoptKeys(
	ctx context.Context,
	item *item,
	place generated.ChangePut,
	versions comparison,
	protected []string,
) (text, []string, error) {
	merged := versions.merged
	format, err := patch.DetectFormat(item.path)

	if err != nil {
		return merged, protected, err
	}

	indexed := make([]map[string]patch.Scalar, 3)

	for index, version := range []text{versions.original, versions.base, versions.present} {
		indexed[index], err = indexScalars(format, version.content)

		if err != nil {
			return merged, protected, err
		}
	}

	for _, credential := range evaluator.known[item.path] {
		key, written := locateReference(indexed[0], credential)

		if key == nil {
			credential.wish.reject(verdict{reason: inseparable.code, message: inseparable.message})

			continue
		}

		joined, named := strings.Join(key, "\x00"), patch.Conflict{Path: key}.String()
		former, existed := indexed[1][joined]
		current, exists := indexed[2][joined]
		variable := referredVariable(current.Text, written, credential.reference)

		var adopted *adoption

		next := merged

		switch {
		case credential.wish != nil:
			unchanged := slices.Contains(protected, named) && exists == existed && current.Text == former.Text

			adopted, written, err = evaluator.grantWish(ctx, item.path, place, located{
				key: key, written: written, current: current.Text, variable: variable, unchanged: unchanged,
			}, credential)

			if adopted != nil && written != current.Text {
				next.content, err = setText(format, merged.content, key, written)
			}
		case variable != "" && evaluator.refersSecret(variable):
			written = current.Text
			adopted, err = evaluator.rotateSecret(ctx, item.path, place, variable, credential)
		case credential.key == nil && slices.Contains(protected, named) && exists == existed &&
			current.Text == former.Text:
			adopted, err = evaluator.createSecret(ctx, item.path, place, key, credential)

			if adopted != nil {
				written = strings.Replace(written, "${"+credential.reference+"}", "${"+adopted.name+"}", 1)
				next.content, err = setText(format, merged.content, key, written)
			}
		}

		if err != nil {
			return merged, protected, err
		}

		if adopted != nil && adopted.stage != uuid.Nil &&
			!rendersExactly(format, next.content, key, written, adopted.name, credential.value) {
			evaluator.refuse(item.path, "credential_unsupported", "The value at "+named+
				" cannot be replaced by a reference without a risk to its meaning.")

			adopted = nil
		}

		if adopted == nil {
			credential.wish.reject(evaluator.refusals[item.path])

			protected = appendNew(protected, named)

			continue
		}

		merged = next
		protected = slices.DeleteFunc(slices.Clone(protected), func(name string) bool { return name == named })

		// The current version of the secret already has the value.
		if adopted.stage == uuid.Nil && !adopted.mapped {
			continue
		}

		evaluator.taken[adopted.name] = true
		item.adoptions = append(item.adoptions, *adopted)
	}

	return merged, protected, nil
}

// indexScalars returns the values of a document by their keys.
func indexScalars(format patch.Format, content []byte) (map[string]patch.Scalar, error) {
	scalars, err := patch.ListScalars(format, content)

	if err != nil {
		return nil, err
	}

	indexed := make(map[string]patch.Scalar, len(scalars))

	for _, scalar := range scalars {
		indexed[strings.Join(scalar.Path, "\x00")] = scalar
	}

	return indexed, nil
}

// locateReference returns the key that holds a credential, and the text there. It returns no key unless there is one
// exactly.
func locateReference(scalars map[string]patch.Scalar, wanted credential) ([]string, string) {
	if wanted.key != nil {
		return wanted.key, "${" + wanted.reference + "}"
	}

	var located []string
	var written string

	for _, scalar := range scalars {
		count := strings.Count(scalar.Text, "${"+wanted.reference+"}")

		if count == 0 {
			continue
		}

		if count > 1 || located != nil {
			return nil, ""
		}

		located, written = scalar.Path, scalar.Text
	}

	return located, written
}

// referredVariable returns the variable that the source has where the edit has a credential, if everything around it is
// the same.
func referredVariable(current string, written string, reference string) string {
	before, after, _ := strings.Cut(written, "${"+reference+"}")

	if len(current) < len(before)+len(after) || !strings.HasPrefix(current, before) ||
		!strings.HasSuffix(current, after) {
		return ""
	}

	middle := current[len(before) : len(current)-len(after)]
	found := resolve.Scan([]byte(middle))

	if len(found) != 1 || found[0].Start != 0 || found[0].End != len(middle) {
		return ""
	}

	return found[0].Name
}

func (evaluator *evaluator) refersSecret(variable string) bool {
	found := evaluator.bench.ReadVariable(variable)

	return found != nil && found.Secret != nil
}

func setText(format patch.Format, content []byte, key []string, written string) ([]byte, error) {
	segments := make([]patch.Segment, len(key))

	for index, name := range key {
		segments[index].Key = name
	}

	return patch.ApplyPatch(format, content, patch.Patch{Operations: []patch.Operation{
		{Action: patch.ActionSet, Path: segments, Value: encode(written)},
	}})
}

// rendersExactly reports whether the agent will write the same value that it found. References are replaced as text, so
// a value with an escape could mean something else within other quotation marks.
func rendersExactly(
	format patch.Format,
	content []byte,
	key []string,
	written string,
	name string,
	value string,
) bool {
	escaped := strings.Contains(value, `\`) || strings.Contains(value, "''")

	if escaped && format != patch.FormatJSON {
		return false
	}

	values := map[string]string{}

	for _, reference := range resolve.Scan(content) {
		values[reference.Name] = "0"
	}

	values[name] = value

	rendered, err := resolve.Substitute(content, values)

	if err != nil {
		return false
	}

	expected, err := resolve.Substitute([]byte(written), values)

	if err != nil {
		return false
	}

	scalars, err := indexScalars(format, rendered)
	found, exists := scalars[strings.Join(key, "\x00")]

	return err == nil && exists && (escaped || found.Text == string(expected))
}

// rotateSecret prepares a new version of the secret that a key refers to. Its stage is zero when the newest version has
// the value already.
func (evaluator *evaluator) rotateSecret(
	ctx context.Context,
	path string,
	place generated.ChangePut,
	variable string,
	credential credential,
) (*adoption, error) {
	const statement = `
		SELECT s.scope_id = $3 AND s.environment_id IS NOT DISTINCT FROM $4 AND NOT EXISTS (
			SELECT 1 FROM entries e JOIN entry_versions v ON v.entry_id = e.id AND v.revision = e.revision
			WHERE v.secret_id = s.id AND NOT v.deleted AND e.id <> $5
		)
		FROM secrets s WHERE s.workspace_id = $1 AND s.id = $2`

	owned := evaluator.bench.ReadVariable(variable)

	if owned.Pinned {
		evaluator.refuse(path, "secret_pinned", "The variable "+variable+" is fixed to one version of its secret.")

		return nil, nil
	}

	workspace := evaluator.target.workspace
	reference := release.Secret{ID: owned.Secret.String(), Version: owned.Latest}
	values, err := evaluator.vault.Open(ctx, evaluator.source, workspace, []release.Secret{reference})

	if err != nil {
		return nil, err
	}

	if values[reference] == credential.value {
		return &adoption{name: variable}, nil
	}

	var alone bool

	row := evaluator.source.QueryRow(
		ctx, statement, workspace, owned.Secret, place.ScopeID, place.EnvironmentID, owned.Entry,
	)

	if err := row.Scan(&alone); err != nil {
		return nil, fmt.Errorf("read uses of secret: %w", err)
	}

	alone = alone && owned.Scope == place.ScopeID && equalPointers(owned.Environment, place.EnvironmentID) &&
		evaluator.bench.CountReferences(variable) == 1

	if !alone {
		evaluator.refuse(path, secretShared, "The secret behind "+variable+
			" is also used elsewhere or held at another place. A person has to decide.")

		return nil, nil
	}

	entry := defineVariable(place, variable, *owned.Secret)

	entry.Mandatory = &owned.Mandatory

	if len(owned.Include) > 0 {
		entry.Include = &owned.Include
	}

	if len(owned.Exclude) > 0 {
		entry.Exclude = &owned.Exclude
	}

	return &adoption{stage: credential.stage, secret: *owned.Secret, name: variable, entry: entry}, nil
}

// createSecret prepares a secret and a variable at the destination of the change.
func (evaluator *evaluator) createSecret(
	ctx context.Context,
	path string,
	place generated.ChangePut,
	key []string,
	credential credential,
) (*adoption, error) {
	const statement = `
		SELECT EXISTS (
			SELECT 1 FROM secrets WHERE scope_id = $1 AND environment_id IS NOT DISTINCT FROM $2 AND name = $3
		) OR EXISTS (
			SELECT 1 FROM entries e JOIN entry_versions v ON v.entry_id = e.id AND v.revision = e.revision
			WHERE e.scope_id = $4 AND e.family = 'variable' AND e.path = $3 AND NOT v.deleted
		)`

	held := credential.wish.place(generated.LoopPlace{ScopeID: place.ScopeID, EnvironmentID: place.EnvironmentID})

	for _, name := range proposeNames(path, key, credential) {
		taken := evaluator.taken[name] || evaluator.bench.ReadVariable(name) != nil

		if !taken {
			row := evaluator.source.QueryRow(ctx, statement, held.ScopeID, held.EnvironmentID, name, place.ScopeID)

			if err := row.Scan(&taken); err != nil {
				return nil, fmt.Errorf("read names of secrets: %w", err)
			}
		}

		// Until its publication, the secret has the ID of its value.
		if !taken {
			return &adoption{
				stage: credential.stage, secret: credential.stage, fresh: true, name: name, place: held,
				entry: defineVariable(place, name, credential.stage),
			}, nil
		}
	}

	evaluator.refuse(path, "secret_name_taken", "Other definitions already have the names for this credential.")

	return nil, nil
}

// proposeNames returns the names for a variable in the order of preference. A person's choice is the only one.
func proposeNames(path string, key []string, credential credential) []string {
	if credential.wish != nil && credential.wish.Name != nil {
		return []string{*credential.wish.Name}
	}

	plain := credential.reference

	if plain == "" {
		plain = sensitive.VariableName(path, nil)
	}

	sum := sha256.Sum256([]byte(path + "\x00" + strings.Join(key, "\x00")))

	return []string{plain, plain + "-" + hex.EncodeToString(sum[:4])}
}

func defineVariable(place generated.ChangePut, name string, secret uuid.UUID) generated.ChangePut {
	return generated.ChangePut{
		ScopeID: place.ScopeID, EnvironmentID: place.EnvironmentID, Kind: generated.EntryKindVariable, Path: name,
		Variable: &generated.VariableSource{Secret: &generated.SecretReference{ID: secret}},
	}
}

// inspectDedicated handles a file that is one credential as a whole. The source becomes a single reference.
func (evaluator *evaluator) inspectDedicated(
	ctx context.Context,
	found inspection,
	place generated.ChangePut,
	own *configuration.OwnedEntry,
	present text,
) (inspection, error) {
	path := found.item.path
	credential := evaluator.known[path][0]
	variable := referredVariable(string(present.content), "${}", "")

	var adopted *adoption
	var err error

	written := ""

	switch {
	case credential.wish != nil:
		if !present.template || !evaluator.refersSecret(variable) {
			variable = ""
		}

		adopted, written, err = evaluator.grantWish(ctx, path, place, located{
			written: "${}", current: string(present.content), variable: variable,
			unchanged: sameText(path, present, *found.base),
		}, credential)
	case present.template && variable != "" && evaluator.refersSecret(variable):
		adopted, err = evaluator.rotateSecret(ctx, path, place, variable, credential)
	case evaluator.forced || sameText(path, present, *found.base):
		adopted, err = evaluator.createSecret(ctx, path, place, nil, credential)
	default:
		return found.conflict([]string{""}, "The source changed since the release."), nil
	}

	if err != nil {
		return found, err
	}

	if adopted == nil {
		credential.wish.reject(evaluator.refusals[path])

		return evaluator.protect(found, []string{""}), nil
	}

	if adopted.stage == uuid.Nil && !adopted.mapped {
		return found.converge(evaluator.bench.Revision()), nil
	}

	if own != nil && own.Mandatory && !evaluator.forced && !evaluator.personal {
		return found.hold(
			"mandatory_configuration", "The destination is mandatory, so only a person can change it.",
		), nil
	}

	if written == "" {
		written = "${" + adopted.name + "}"
	}

	merged := text{content: []byte(written), executable: present.executable, template: true}

	found.merged = &merged
	found.item.expected = &merged
	found.item.result = digestText(merged)
	found.item.adoptions = []adoption{*adopted}

	entries := []generated.ChangePut{}

	if adopted.entry.Path != "" {
		entries = append(entries, adopted.entry)
	}

	if adopted.fresh || adopted.mapped {
		entries = append(entries, *fileEntry(layer{place: place, own: own}.describe(), merged))
	}

	evaluator.taken[adopted.name] = true

	return evaluator.chooseEntries(ctx, found, [][]generated.ChangePut{entries})
}

// refuse keeps the reason why a credential of a path was not adopted, for the case that nothing else is left to do.
func (evaluator *evaluator) refuse(path string, reason string, message string) {
	evaluator.refusals[path] = verdict{state: generated.LoopHeld, reason: reason, message: truncate(message, textLimit)}
}

func (evaluator *evaluator) protect(found inspection, places []string) inspection {
	if refusal, refused := evaluator.refusals[found.item.path]; refused {
		return found.settle(refusal)
	}

	return found.protect(places)
}

// request asks the agent of a change for one credential.
type request struct {
	change change

	reference string
}

// requestSecrets records what the next policy bundles of the agents ask for.
func (handler *Handler) requestSecrets(ctx context.Context, tx pgx.Tx, requests []request) error {
	const statement = `
		INSERT INTO secret_stages (id, workspace_id, change_id, reference)
		SELECT $1, c.workspace_id, c.id, $3 FROM loop_changes c WHERE c.id = $2 AND c.current
		ON CONFLICT DO NOTHING`

	if len(requests) == 0 {
		return nil
	}

	instances := map[uuid.UUID]bool{}

	for _, request := range requests {
		id, err := uuid.NewV7()

		if err != nil {
			return fmt.Errorf("create request ID: %w", err)
		}

		if _, err := tx.Exec(ctx, statement, id, request.change.ID, request.reference); err != nil {
			return fmt.Errorf("request credential: %w", err)
		}

		instances[request.change.Instance] = true
	}

	return handler.informAgents(ctx, tx, requests[0].change.Workspace, slices.Collect(maps.Keys(instances)))
}

// reserveSecrets gives every staged value the secret that it belongs to. A new one stays hidden and leaves its name free
// until the draft is published.
func reserveSecrets(ctx context.Context, tx pgx.Tx, target target, items []item) ([]uuid.UUID, error) {
	const create = `
		INSERT INTO secrets AS s (id, workspace_id, scope_id, environment_id, name)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (id) DO UPDATE SET scope_id = excluded.scope_id, environment_id = excluded.environment_id
		WHERE s.latest_version = 0`

	const assign = "UPDATE secret_stages SET secret_id = $2, name = $3 WHERE id = $1 AND answered_at IS NOT NULL"

	stages := []uuid.UUID{}

	for _, item := range items {
		for _, adopted := range item.adoptions {
			if adopted.mapped {
				continue
			}

			if adopted.fresh {
				_, err := tx.Exec(
					ctx, create, adopted.secret, target.workspace, adopted.place.ScopeID, adopted.place.EnvironmentID,
					"staged-"+adopted.secret.String(),
				)

				if err != nil {
					return nil, fmt.Errorf("reserve secret: %w", err)
				}
			}

			assigned, err := tx.Exec(ctx, assign, adopted.stage, adopted.secret, adopted.name)

			if err != nil {
				return nil, fmt.Errorf("assign staged secret: %w", err)
			}

			if assigned.RowsAffected() == 0 {
				return nil, fault.Conflict("change_closed", "The credential was erased, because the file changed again.")
			}

			stages = append(stages, adopted.stage)
		}
	}

	return stages, nil
}
