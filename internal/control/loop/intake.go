package loop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/governance"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/releases"
	"github.com/vontask/runtime/internal/patch"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/resolve"
	"github.com/vontask/runtime/internal/sensitive"
)

// Limits of one request. An agent with more to report sends another one.
const (
	observationLimit = 200

	changeLimit = 1000

	settledLimit = 10_000

	diagnosticLimit = 100

	contentLimit = 256 << 10

	textLimit = 1000
)

// secretLimit is the length from which a secret value is searched for. Shorter values occur by chance.
const secretLimit = 4

var digestPattern = regexp.MustCompile("^[0-9a-f]{64}$")

// ServeObservations stores what an agent found and acknowledges exactly that. Each observation is stored completely or
// not at all, and one about an instance or placement that is not the agent's own is left out of the receipt.
func (handler *Handler) ServeObservations(
	w http.ResponseWriter,
	r *http.Request,
	agent uuid.UUID,
	workspace uuid.UUID,
) error {
	var batch protocol.ObservationBatch

	if err := httpapi.Decode(r, &batch); err != nil {
		return err
	}

	if err := checkBatch(batch); err != nil {
		return err
	}

	receipt := protocol.ObservationReceipt{Accepted: []protocol.AcceptedChange{}}

	for _, observation := range batch.Observations {
		accepted, err := handler.acceptObservation(r.Context(), workspace, agent, batch.PolicyVersion, observation)

		if err != nil {
			return err
		}

		receipt.Accepted = append(receipt.Accepted, accepted...)
	}

	handler.wakeUp()
	httpapi.Respond(w, r, http.StatusOK, receipt)

	return nil
}

func checkBatch(batch protocol.ObservationBatch) error {
	changes, settled := 0, 0

	for _, observation := range batch.Observations {
		changes += len(observation.Changes)
		settled += len(observation.Settled)

		if observation.Managed < 0 || observation.Missing < 0 || observation.Missing > observation.Managed {
			return fault.Unprocessable("invalid_observation", "The numbers of files in an observation are not valid.")
		}

		if len(observation.Diagnostics) > diagnosticLimit {
			return oversizedBatch()
		}
	}

	if len(batch.Observations) > observationLimit || changes > changeLimit || settled > settledLimit {
		return oversizedBatch()
	}

	return nil
}

func oversizedBatch() error {
	return fault.New(
		http.StatusRequestEntityTooLarge, "observation_too_large", "Send these observations in several requests.",
	)
}

// report is one observation with everything that decides how to store it.
type report struct {
	protocol.Observation

	target target

	agent uuid.UUID

	instance uuid.UUID

	placement int64

	release uuid.UUID

	policyVersion int64

	files map[string]release.File

	policy governance.LoopPolicy

	// secrets holds the secret values of the release, to refuse content that contains one.
	secrets []string

	// detector recognises credentials that nobody marked as secret.
	detector *sensitive.Detector

	now time.Time
}

func (handler *Handler) acceptObservation(
	ctx context.Context,
	workspace uuid.UUID,
	agent uuid.UUID,
	version int64,
	observation protocol.Observation,
) ([]protocol.AcceptedChange, error) {
	const find = `
		SELECT i.application_id, i.environment_id, i.placement, now() FROM instances i
		WHERE i.workspace_id = $1 AND i.id = $2 AND i.agent_id = $3 AND i.removed_at IS NULL FOR KEY SHARE`

	if uuid.Validate(observation.InstanceID) != nil || uuid.Validate(observation.ReleaseID) != nil {
		return nil, nil //nolint:nilerr // What names nothing is not acknowledged.
	}

	report := report{
		Observation: observation, agent: agent, instance: uuid.MustParse(observation.InstanceID),
		release: uuid.MustParse(observation.ReleaseID), policyVersion: version,
	}

	var accepted []protocol.AcceptedChange

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		report.target.workspace = workspace

		err := tx.QueryRow(ctx, find, workspace, report.instance, agent).
			Scan(&report.target.application, &report.target.environment, &report.placement, &report.now)

		if errors.Is(err, pgx.ErrNoRows) || (err == nil && report.placement != observation.Placement) {
			return nil
		}

		if err != nil {
			return fmt.Errorf("read observed instance: %w", err)
		}

		known, err := handler.prepareReport(ctx, tx, &report)

		if err != nil || !known {
			return err
		}

		accepted, err = handler.storeReport(ctx, tx, report)

		return err
	})

	return accepted, err
}

// prepareReport reads the release and policy that the observation is about. It returns false for a release that is not
// one of the instance's application.
func (handler *Handler) prepareReport(ctx context.Context, tx pgx.Tx, report *report) (bool, error) {
	stored, err := releases.LoadManifest(ctx, tx, report.target.workspace, report.release)

	var refused *fault.Error

	if errors.As(err, &refused) && refused.Status == http.StatusNotFound {
		return false, nil
	}

	if err != nil {
		return false, err
	}

	if stored.Application != report.target.application || stored.Environment != report.target.environment {
		return false, nil
	}

	report.files = make(map[string]release.File, len(stored.Manifest.Files))

	for _, file := range stored.Manifest.Files {
		report.files[file.Path] = file
	}

	place := report.target.place(report.instance)
	policies, err := handler.resolve(ctx, tx, report.target.workspace, []governance.LoopPlace{place})

	if err != nil {
		return false, err
	}

	report.policy = policies[place]

	carries := slices.ContainsFunc(report.Changes, func(found protocol.Change) bool {
		return len(found.Content) > 0 || len(found.Patch) > 0 || found.Form == protocol.FormAsset ||
			found.Successor != nil
	})

	if !carries {
		return true, nil
	}

	detections, err := governance.ResolveDetection(ctx, tx, report.target.workspace, []governance.LoopPlace{place})

	if err != nil {
		return false, err
	}

	report.detector = sensitive.NewDetector(detections[place].Rules)

	if handler.vault == nil {
		return true, nil
	}

	values, err := handler.vault.Open(ctx, tx, report.target.workspace, stored.References())

	if err != nil {
		return false, err
	}

	for _, value := range values {
		if len(value) >= secretLimit {
			report.secrets = append(report.secrets, value)
		}
	}

	return true, nil
}

func (handler *Handler) storeReport(
	ctx context.Context,
	tx pgx.Tx,
	report report,
) ([]protocol.AcceptedChange, error) {
	accepted := []protocol.AcceptedChange{}

	if err := lockTarget(ctx, tx, report.target); err != nil {
		return nil, err
	}

	delay := time.Duration(-1)

	schedule := func(wanted time.Duration) {
		if delay < 0 || wanted < delay {
			delay = wanted
		}
	}

	for _, found := range report.Changes {
		file, managed := report.files[found.Path]

		if !managed || !validChange(found) {
			continue
		}

		relevant, err := handler.storeChange(ctx, tx, report, file, found)

		if err != nil {
			return nil, err
		}

		if relevant {
			schedule(time.Duration(chooseRule(report.policy, found.Path).settle) * time.Second)
		}

		accepted = append(accepted, protocol.AcceptedChange{
			InstanceID: report.InstanceID, Path: found.Path, Digest: found.Digest, Form: found.Form,
		})
	}

	for _, path := range report.Settled {
		if len(path) > 1024 || !utf8.ValidString(path) || strings.ContainsRune(path, 0) {
			continue
		}

		relevant, err := handler.settlePath(ctx, tx, report, path)

		if err != nil {
			return nil, err
		}

		if relevant {
			schedule(0)
		}

		accepted = append(accepted, protocol.AcceptedChange{InstanceID: report.InstanceID, Path: path})
	}

	if err := handler.recordHealth(ctx, tx, report); err != nil {
		return nil, err
	}

	if delay < 0 {
		return accepted, nil
	}

	return accepted, touchTarget(ctx, tx, report.target, delay)
}

func validChange(found protocol.Change) bool {
	forms := []protocol.ChangeForm{
		protocol.FormPatch, protocol.FormContent, protocol.FormAsset, protocol.FormMissing, protocol.FormWithheld,
	}

	missing := found.Form == protocol.FormMissing

	return slices.Contains(forms, found.Form) && missing == (found.Digest == "") &&
		(missing || digestPattern.MatchString(found.Digest)) &&
		(found.Baseline == "" || digestPattern.MatchString(found.Baseline)) &&
		found.Size >= 0 && len(found.Withheld) <= changeLimit && len(found.Findings) <= changeLimit
}

// storeChange stores one change and returns whether it needs to be reconciled. Repeating a stored one only updates its
// times, its count, and what the agent did.
func (handler *Handler) storeChange(
	ctx context.Context,
	tx pgx.Tx,
	report report,
	file release.File,
	found protocol.Change,
) (bool, error) {
	row := describeChange(report, file, found)

	if err := handler.screenChange(ctx, tx, report, file, &row); err != nil {
		return false, err
	}

	row.Payload = row.identify()

	statement := selectChanges(true) + " WHERE c.instance_id = $1 AND c.path = $2 AND c.current"
	existing, err := readChanges(ctx, tx, statement, report.instance, found.Path)

	if err != nil {
		return false, err
	}

	rule := weighRule(report.policy, row)

	row.Policy = rule.policy
	row.PolicyVersion = rule.version
	row.Mode = rule.mode
	row.Drift = rule.drift

	if len(existing) > 0 {
		former := existing[0]

		// A request that was delayed must not replace what a later one said.
		if row.Digest != former.Digest && row.Latest.Before(former.Latest) {
			return false, nil
		}

		same := row.Digest == former.Digest && equalPointers(row.Successor, former.Successor)

		if same && (row.Form == former.Form || former.Purged != nil) {
			return handler.repeatChange(ctx, tx, former, row, rule)
		}

		replaced := verdict{
			state: former.State, reason: deref(former.Reason), message: deref(former.Message), draft: former.Draft,
			proposal: former.Proposal, revision: former.Revision, closed: true,
		}

		if former.open() {
			replaced.state = generated.LoopSuperseded
			replaced.reason = "newer_content"
			replaced.message = ""
			replaced.proposal = nil
		}

		if err := handler.moveAll(access.Attach(ctx, principal), tx, []move{{former, replaced}}); err != nil {
			return false, err
		}

		row.Ancestor = &former.ID

		// Two writers that fight over a path do not stop doing so with the next change. A person's edit is not one.
		if former.State == generated.LoopSuppressed && row.Form != generated.LoopFormWithheld && row.Session == nil {
			row.State = generated.LoopSuppressed
			row.Reason = former.Reason
			row.Message = former.Message
		}
	}

	if row.State == "" {
		row.State, row.Reason = initialState(row, rule)
	}

	if err := handler.identifyAuthor(ctx, tx, &row); err != nil {
		return false, err
	}

	if err := insertChange(ctx, tx, row); err != nil {
		return false, err
	}

	first := verdict{state: row.State, reason: deref(row.Reason), message: deref(row.Message)}

	// The person behind a session is the actor. Otherwise nobody is, and the agent only reported it.
	err = recordTransition(access.Attach(ctx, row.author()), tx, row, first, report.agent)

	return row.open() && (row.State != generated.LoopWithheld || rule.adopts()), err
}

// initialState says what an observation leads to before anything was compared.
func initialState(row change, rule rule) (generated.LoopState, *string) {
	if row.Form == generated.LoopFormWithheld {
		return generated.LoopWithheld, &row.Withheld[0].Reason
	}

	if rule.accepts(row) {
		return generated.LoopPending, nil
	}

	if deref(row.Action) == generated.DriftRestore {
		return generated.LoopRestored, nil
	}

	return generated.LoopObserved, nil
}

// describeChange checks what the agent sent. Content that cannot be used is dropped and the reason is kept.
func describeChange(report report, file release.File, found protocol.Change) change {
	row := change{
		Workspace:   report.target.workspace,
		Application: report.target.application,
		Environment: report.target.environment,
		Instance:    report.instance,
		Placement:   report.placement,
		Release:     report.release,
		Path:        found.Path,
		Form:        generated.LoopForm(found.Form),
		Digest:      found.Digest,
		Baseline:    found.Baseline,
		Size:        found.Size,
		Executable:  found.Executable,
		Template:    found.Template,
		Withheld:    []protocol.Withholding{},
		Findings:    []protocol.Finding{},
		First:       clampTime(found.First, report.now),
		Latest:      clampTime(found.Latest, report.now),
		Count:       max(1, found.Count),
		Received:    report.now,
		OriginKind:  generated.LoopOriginUnknown,
		ActorKind:   access.Unknown.Kind,
		ActorName:   access.Unknown.Name,
		Due:         found.Due,
		Current:     true,
	}

	if row.First.After(row.Latest) {
		row.First = row.Latest
	}

	for _, part := range found.Withheld {
		if len(part.Reason) <= 100 && validKey(part.Key) {
			row.Withheld = append(row.Withheld, part)
		}
	}

	if found.Form == protocol.FormMissing && found.Successor != nil && report.succeeds(file, *found.Successor) {
		row.Successor = found.Successor
	}

	for _, finding := range found.Findings {
		if validFinding(finding) {
			row.Findings = append(row.Findings, finding)
		}
	}

	switch action := generated.LoopDrift(found.Action); action {
	case generated.DriftTolerate, generated.DriftRestore, generated.DriftEscalate:
		row.Action = &action
	}

	if session, err := uuid.Parse(found.Origin.SessionID); err == nil && found.Origin.Kind == "session" {
		row.Session = &session
	}

	reason := ""

	switch row.Form {
	case generated.LoopFormPatch:
		row.Patch, reason = checkPatch(found, report.secrets)
	case generated.LoopFormContent:
		row.Content, reason = checkContent(found, report.secrets)
	case generated.LoopFormWithheld:
		if len(row.Withheld) == 0 {
			reason = "malformed"
		}
	}

	// Text cannot replace a binary, or the other way round. Their own forms say which one the agent compared.
	carries := row.Form == generated.LoopFormPatch || row.Form == generated.LoopFormContent

	if (file.Asset && carries) || (!file.Asset && row.Form == generated.LoopFormAsset) {
		reason = "asset"
	}

	if row.Form == generated.LoopFormAsset && reason == "" {
		if _, protected := report.detector.Name(row.Path); protected {
			reason = "credential"
		}
	}

	if reason != "" {
		row.withhold(reason)
	}

	return row
}

// withhold drops everything that the agent sent about the content but its digest.
func (change *change) withhold(reason string) {
	change.Form = generated.LoopFormWithheld
	change.Patch = nil
	change.Content = nil
	change.Withheld = []protocol.Withholding{{Reason: reason}}
}

// identify returns what changes with the same effect have in common. Content that is not here is known by its digest
// alone.
func (change *change) identify() string {
	if change.Form == generated.LoopFormWithheld || change.Form == generated.LoopFormAsset {
		return change.Digest
	}

	identity := slices.Concat(
		[]byte(string(change.Form)+"\n"), change.Patch, change.Content, fmt.Appendf(nil, "\n%t", change.Executable),
	)

	if change.Successor != nil {
		identity = append(identity, encode(change.Successor)...)
	}

	return release.HashContent(identity)
}

// validFinding accepts only what a description may contain, so that a value never arrives in place of one.
func validFinding(finding protocol.Finding) bool {
	kinds := []string{"name", "section", "address", "format", "file", "random", "rule"}
	confidences := []string{"certain", "likely", "possible"}

	return slices.Contains(kinds, finding.Kind) && slices.Contains(confidences, finding.Confidence) &&
		validKey(finding.Key) && finding.Line >= 0 &&
		(finding.Reference == "" || resolve.ValidVariableName(finding.Reference))
}

func validKey(key []string) bool {
	return len(key) <= 100 && !slices.ContainsFunc(key, func(part string) bool {
		return len(part) > textLimit || strings.ContainsRune(part, 0)
	})
}

// clampTime keeps a machine whose clock is fast from making its changes look newer than everything after them.
func clampTime(at time.Time, now time.Time) time.Time {
	if at.IsZero() || at.After(now) {
		return now
	}

	return at
}

// checkPatch returns the canonical form of a patch without the values it replaced, or a reason to withhold it.
func checkPatch(found protocol.Change, secrets []string) ([]byte, string) {
	if len(found.Patch) > contentLimit {
		return nil, "too_large"
	}

	if _, err := patch.DetectFormat(found.Path); err != nil {
		return nil, "malformed"
	}

	parsed, err := patch.ParsePatch(found.Patch)

	if err != nil || len(parsed.Operations) == 0 {
		return nil, "malformed"
	}

	encoded := encode(relax(parsed))

	var values any

	decoder := json.NewDecoder(bytes.NewReader(encoded))

	decoder.UseNumber()

	if err := decoder.Decode(&values); err != nil {
		return nil, "malformed"
	}

	if holdsSecret(values, secrets) {
		return nil, "secret_present"
	}

	return encoded, ""
}

// holdsSecret looks at decoded text, because JSON may write a value with escapes.
func holdsSecret(value any, secrets []string) bool {
	switch value := value.(type) {
	case string:
		return containsSecret(value, secrets)
	case json.Number:
		return containsSecret(value.String(), secrets)
	case []any:
		return slices.ContainsFunc(value, func(item any) bool { return holdsSecret(item, secrets) })
	case map[string]any:
		for key, item := range value {
			if containsSecret(key, secrets) || holdsSecret(item, secrets) {
				return true
			}
		}
	}

	return false
}

func containsSecret(content string, secrets []string) bool {
	return slices.ContainsFunc(secrets, func(secret string) bool { return strings.Contains(content, secret) })
}

func checkContent(found protocol.Change, secrets []string) ([]byte, string) {
	if len(found.Content) > contentLimit {
		return nil, "too_large"
	}

	if !utf8.Valid(found.Content) || bytes.IndexByte(found.Content, 0) >= 0 {
		return nil, "binary"
	}

	if containsSecret(string(found.Content), secrets) {
		return nil, "secret_present"
	}

	if found.Content == nil {
		return []byte{}, ""
	}

	return found.Content, ""
}

func insertChange(ctx context.Context, tx pgx.Tx, row change) error {
	const statement = `
		INSERT INTO loop_changes (id, workspace_id, application_id, environment_id, instance_id, placement, release_id,
			path, form, digest, baseline, size, executable, template, payload, patch, content, withheld, first_at,
			latest_at, count, received_at, origin_kind, session_id, actor_kind, actor_id, actor_name, policy_id,
			policy_version, mode, drift, action, due_at, state, reason, message, findings, ancestor_id, successor,
			updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22,
			$23, $24, $25, $26, $27, $28, $29, $30, $31, $32, $33, $34, $35, $36, $37, $38, $39, $22)`

	var patch *json.RawMessage

	if row.Patch != nil {
		patch = new(json.RawMessage(row.Patch))
	}

	_, err := tx.Exec(
		ctx, statement, row.ID, row.Workspace, row.Application, row.Environment, row.Instance, row.Placement,
		row.Release, row.Path, row.Form, row.Digest, row.Baseline, row.Size, row.Executable, row.Template, row.Payload,
		patch, row.Content, row.Withheld, row.First, row.Latest, row.Count, row.Received, row.OriginKind, row.Session,
		row.ActorKind, row.ActorID, row.ActorName, row.Policy, row.PolicyVersion, row.Mode, row.Drift, row.Action,
		row.Due, row.State, row.Reason, row.Message, row.Findings, row.Ancestor,
		row.Successor,
	)

	if err != nil {
		return fmt.Errorf("store live change: %w", err)
	}

	return nil
}

// identifyAuthor finds the person behind a session in the audit log. A session that did not change a file of this
// instance proves nothing, so its change has no known author.
func (handler *Handler) identifyAuthor(ctx context.Context, tx pgx.Tx, row *change) error {
	const statement = `
		SELECT actor_kind, actor_id, actor_name FROM audits
		WHERE workspace_id = $1 AND resource_id = $2 AND action = 'file.change_requested'
			AND details->>'sessionId' = $3 AND actor_id IS NOT NULL
		ORDER BY id DESC LIMIT 1`

	id, err := uuid.NewV7()

	if err != nil {
		return fmt.Errorf("create live change ID: %w", err)
	}

	row.ID = id

	if row.Session == nil {
		return nil
	}

	err = tx.QueryRow(ctx, statement, row.Workspace, row.Instance, row.Session.String()).
		Scan(&row.ActorKind, &row.ActorID, &row.ActorName)

	if errors.Is(err, pgx.ErrNoRows) {
		row.Session = nil

		return nil
	}

	if err != nil {
		return fmt.Errorf("read author of live change: %w", err)
	}

	row.OriginKind = generated.LoopOriginSession

	return nil
}

func (handler *Handler) repeatChange(
	ctx context.Context,
	tx pgx.Tx,
	former change,
	row change,
	rule rule,
) (bool, error) {
	const repeat = `
		UPDATE loop_changes SET latest_at = greatest(latest_at, $2), count = greatest(count, $3), action = $4, due_at = $5,
			placement = $6, policy_id = $7, policy_version = $8, mode = $9, drift = $10
		WHERE id = $1`

	const rebase = `
		UPDATE loop_changes SET release_id = $2, baseline = $3, payload = $4, patch = $5, content = $6, form = $7,
			withheld = $8, template = $9, executable = $10, findings = $11, purged_at = NULL
		WHERE id = $1`

	_, err := tx.Exec(
		ctx, repeat, former.ID, row.Latest, row.Count, row.Action, row.Due, row.Placement, row.Policy,
		row.PolicyVersion, row.Mode, row.Drift,
	)

	if err != nil {
		return false, fmt.Errorf("repeat live change: %w", err)
	}

	relevant := false
	rebased := former.Release != row.Release || former.Purged != nil || former.Payload != row.Payload ||
		len(former.Findings) != len(row.Findings) || len(former.Withheld) != len(row.Withheld)

	// The same content was compared with another release or under other rules, so the change is described differently.
	if rebased {
		var patch *json.RawMessage

		if row.Patch != nil {
			patch = new(json.RawMessage(row.Patch))
		}

		_, err := tx.Exec(
			ctx, rebase, former.ID, row.Release, row.Baseline, row.Payload, patch, row.Content, row.Form, row.Withheld,
			row.Template, row.Executable, row.Findings,
		)

		if err != nil {
			return false, fmt.Errorf("rebase live change: %w", err)
		}

		relevant = former.open()
	}

	restored := deref(row.Action) == generated.DriftRestore
	ctx = access.Attach(ctx, principal)

	switch {
	case restored && (deref(former.Ruling) == restore || (former.open() && !rule.eligible())):
		err = handler.moveAll(ctx, tx, []move{{former, verdict{state: generated.LoopRestored}}})
	case former.State == generated.LoopRestored && !restored:
		// Restoring did not last, or the file was changed to the same content again.
		state, reason := initialState(row, rule)

		err = handler.moveAll(ctx, tx, []move{{former, verdict{state: state, reason: deref(reason)}}})
		relevant = true
	case former.State == generated.LoopPublished && former.Release != row.Release:
		// A later release does not hold what was published, or not in this file.
		state, reason := initialState(row, rule)

		err = handler.moveAll(ctx, tx, []move{{former, verdict{state: state, reason: deref(reason)}}})
		relevant = true
	}

	return relevant, err
}

// settlePath ends a change whose file somebody returned to the published content. An agent leaves out a file that Runtime
// itself replaced, so that an undecided change survives a deployment. It returns whether that alters what Loop prepares.
func (handler *Handler) settlePath(ctx context.Context, tx pgx.Tx, report report, path string) (bool, error) {
	statement := selectChanges(false) + " WHERE c.instance_id = $1 AND c.path = $2 AND c.current"
	existing, err := readChanges(ctx, tx, statement, report.instance, path)

	if err != nil || len(existing) == 0 {
		return false, err
	}

	former := existing[0]
	restored := deref(former.Action) == generated.DriftRestore || deref(former.Ruling) == restore

	settled := verdict{
		state: former.State, reason: deref(former.Reason), message: deref(former.Message), draft: former.Draft,
		proposal: former.Proposal, revision: former.Revision, closed: true,
	}

	switch {
	case restored && former.State != generated.LoopPublished:
		settled = verdict{state: generated.LoopRestored, closed: true}
	case former.open():
		// The draft stays named, because it may have been published a moment ago.
		settled = verdict{state: generated.LoopSuperseded, reason: "settled", draft: former.Draft, closed: true}
	}

	err = handler.moveAll(access.Attach(ctx, principal), tx, []move{{former, settled}})

	return former.open(), err
}
