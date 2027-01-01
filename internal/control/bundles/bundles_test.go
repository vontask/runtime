package bundles_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/vontask/runtime/internal/control/bundles"
	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/credential"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/keyring"
	"github.com/vontask/runtime/internal/control/settings"
	"github.com/vontask/runtime/internal/ledger"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

type object = map[string]any

func load() ([][]byte, error) {
	return [][]byte{bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)}, nil
}

type fixture struct {
	*controltest.Control

	root *controltest.Caller

	tenant *tenant
}

// tenant is a workspace with one application in one environment.
type tenant struct {
	root *controltest.Caller

	workspace generated.Workspace

	prefix string

	application, environment uuid.UUID
}

type machine struct {
	control *controltest.Control

	id uuid.UUID

	credential string

	pinned string

	sequence int64
}

func start(t *testing.T) *fixture {
	t.Helper()

	control := controltest.Start(t, func(configured *settings.Settings) {
		configured.Masters = load
	})
	root := control.Setup(t)

	return &fixture{control, root, found(t, root, "main")}
}

func found(t *testing.T, root *controltest.Caller, slug string) *tenant {
	t.Helper()

	workspace, prefix := controltest.Tenant(t, root, slug)

	return &tenant{
		root: root, workspace: workspace, prefix: prefix,
		application: add(t, root, prefix, "app", workspace.RootScopeID, "application"),
		environment: controltest.Expect[generated.Environment](t, root, 201, "POST", prefix+"/environments",
			object{"slug": "live", "name": "Live"}).ID,
	}
}

func add(t *testing.T, root *controltest.Caller, prefix string, slug string, parent uuid.UUID, kind string) uuid.UUID {
	t.Helper()

	return controltest.Expect[generated.Scope](t, root, 201, "POST", prefix+"/scopes",
		object{"parentId": parent, "kind": kind, "slug": slug, "name": slug}).ID
}

func (tenant *tenant) policy(t *testing.T, kind string, scope uuid.UUID, settings object) generated.Policy {
	t.Helper()

	return controltest.Expect[generated.Policy](t, tenant.root, 201, "POST", tenant.prefix+"/policies",
		object{"kind": kind, "scopeId": scope, "settings": written(kind, settings)})
}

func written(kind string, settings object) object {
	return object{
		"mandatory": false, "approvals": 0, "separateAuthors": false, "separatePublisher": false, kind: settings,
	}
}

// place gives an agent an instance as the scheduler would.
func (tenant *tenant) place(t *testing.T, f *fixture, agent uuid.UUID, ordinal int) uuid.UUID {
	t.Helper()

	return tenant.fill(t, f, agent, ordinal, 1)[0]
}

// fill places several instances. The target asks for exactly as many as exist, so the scheduler leaves them alone.
func (tenant *tenant) fill(t *testing.T, f *fixture, agent uuid.UUID, ordinal int, count int) []uuid.UUID {
	t.Helper()

	const statement = `
		WITH target AS (
			INSERT INTO targets (id, workspace_id, application_id, environment_id, replicas, provider)
			VALUES (gen_random_uuid(), $1, $2, $3, $6, 'docker')
			ON CONFLICT (workspace_id, application_id, environment_id)
				DO UPDATE SET replicas = targets.replicas + excluded.replicas
		)
		INSERT INTO instances (id, workspace_id, application_id, environment_id, ordinal, name, provider, agent_id,
			placement)
		SELECT gen_random_uuid(), $1, $2, $3, number, 'app-' || number, 'docker', $4, 1
		FROM generate_series($5::integer, $5 + $6::integer - 1) number RETURNING id`

	rows, err := f.Pool.Query(
		t.Context(), statement, tenant.workspace.ID, tenant.application, tenant.environment, agent, ordinal, count,
	)

	if err != nil {
		t.Fatal(err)
	}

	placed, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])

	if err != nil {
		t.Fatal(err)
	}

	return placed
}

func (f *fixture) enrol(t *testing.T, tenant *tenant, name string) *machine {
	t.Helper()

	created := controltest.Expect[generated.EnrolmentCreated](
		t, tenant.root, 201, "POST", tenant.prefix+"/enrolments", object{"name": name},
	)
	value, digest := credential.Generate(credential.PrefixAgent)
	made := &machine{control: f.Control, credential: value}

	var identity protocol.Identity

	body := protocol.Enrolment{Token: created.Token, Name: name, Credential: hex.EncodeToString(digest)}

	if status := made.send(t, "POST", protocol.PathEnrol, body, &identity); status != 201 {
		t.Fatalf("enrol: %d", status)
	}

	made.id, made.pinned = uuid.MustParse(identity.AgentID), identity.Key

	return made
}

func (machine *machine) send(t *testing.T, method string, path string, body any, answer any) int {
	t.Helper()

	encoded, err := json.Marshal(body)

	if err != nil {
		t.Fatal(err)
	}

	request, err := http.NewRequestWithContext(t.Context(), method, machine.control.URL+path, bytes.NewReader(encoded))

	if err != nil {
		t.Fatal(err)
	}

	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+machine.credential)
	request.Header.Set(protocol.HeaderVersion, strconv.Itoa(protocol.Version))

	response, err := http.DefaultClient.Do(request)

	if err != nil {
		t.Fatal(err)
	}

	defer response.Body.Close()

	content, err := io.ReadAll(response.Body)

	if err != nil {
		t.Fatal(err)
	}

	if response.StatusCode < 300 {
		if err := json.Unmarshal(content, answer); err != nil {
			t.Fatal(err)
		}
	}

	return response.StatusCode
}

func (machine *machine) report(t *testing.T) int64 {
	t.Helper()

	machine.sequence++

	var verdict protocol.Verdict

	body := protocol.Report{Sequence: machine.sequence, Build: "test", Capacity: release.Resources{MemoryBytes: 1}}

	if status := machine.send(t, "POST", protocol.PathReports, body, &verdict); status != 200 {
		t.Fatalf("report: %d", status)
	}

	return verdict.Policy
}

func (machine *machine) read(t *testing.T) (protocol.SignedBundle, protocol.PolicyBundle) {
	t.Helper()

	var signed protocol.SignedBundle

	if status := machine.send(t, "GET", protocol.PathPolicies, nil, &signed); status != 200 {
		t.Fatalf("read bundle: %d", status)
	}

	bundle, err := verify(signed, machine.pinned, machine.id)

	if err != nil {
		t.Fatal(err)
	}

	return signed, bundle
}

// verify does what an agent has to do before it uses a bundle.
func verify(signed protocol.SignedBundle, pinned string, agent uuid.UUID) (protocol.PolicyBundle, error) {
	var bundle protocol.PolicyBundle

	first, err := ledger.Parse(pinned)

	if err != nil {
		return bundle, err
	}

	signer, err := ledger.Parse(signed.Key)

	if err != nil {
		return bundle, err
	}

	trusted := slices.ContainsFunc(ledger.Keys{first}.Extend(signed.Keys, ledger.PurposeSucceed),
		func(key ledger.Key) bool { return bytes.Equal(key.Bytes(), signer.Bytes()) })

	if !trusted {
		return bundle, errors.New("the key does not follow from the pinned one")
	}

	if !signer.Accepts(signed.Statement, ledger.PurposePolicy, agent.String()) {
		return bundle, errors.New("the signature is not valid")
	}

	if signed.Statement.Hash != sha256.Sum256(signed.Payload) {
		return bundle, errors.New("the payload is not what was signed")
	}

	if err := json.Unmarshal(signed.Payload, &bundle); err != nil {
		return bundle, err
	}

	if bundle.AgentID != agent.String() || bundle.Version != signed.Statement.Sequence {
		return bundle, errors.New("the payload belongs to another statement")
	}

	return bundle, nil
}

func TestAgentReceivesTheMandatesOfItsInstances(t *testing.T) {
	f := start(t)
	agent, neighbour := f.enrol(t, f.tenant, "one"), f.enrol(t, f.tenant, "two")
	mine, theirs := f.tenant.place(t, f, agent.id, 0), f.tenant.place(t, f, neighbour.id, 1)

	if version := agent.report(t); version != 0 {
		t.Fatalf("version %d without a policy", version)
	}

	if status := agent.send(t, "GET", protocol.PathPolicies, nil, nil); status != 404 {
		t.Fatalf("read without a bundle: %d", status)
	}

	policy := f.tenant.policy(t, "loop", f.tenant.workspace.RootScopeID, object{
		"mode": "proposal", "toleranceMinutes": 5, "followUp": "restore", "freshnessHours": 2, "assets": true,
		"representation": "file", "noncompliance": object{"action": "escalate", "afterMinutes": 3},
		"volatile":  []object{{"path": "a.yml", "key": []string{"seen"}, "reason": "A counter"}},
		"discovery": object{"rules": []object{{"pattern": "plugins/**", "content": true}}},
	})

	f.tenant.policy(t, "detection", f.tenant.application, object{
		"rules": []object{{"pattern": "a.yml", "key": []string{"pin"}, "treatment": "secret", "reason": "A code"}},
	})

	version := agent.report(t)
	signed, bundle := agent.read(t)

	if version == 0 || bundle.Version != version || bundle.WorkspaceID != f.tenant.workspace.ID.String() {
		t.Fatalf("announced %d, bundle %+v", version, bundle)
	}

	want := protocol.Mandate{
		InstanceID: mine.String(), Placement: 1, FreshSeconds: 7200,
		Noncompliance: protocol.Noncompliance{AfterSeconds: 180, Action: protocol.ResponseEscalate},
		Rules: []protocol.LoopRule{{
			PolicyID: policy.ID.String(), PolicyVersion: 1, Mode: protocol.LoopProposal, Drift: protocol.DriftTolerate,
			ToleranceSeconds: 300, FollowUp: protocol.DriftRestore, SettleSeconds: 3, Assets: true, Replace: true,
			Volatile: []protocol.Volatile{{Pattern: "a.yml", Key: []string{"seen"}}},
		}},
		Detection: []protocol.DetectionRule{{Pattern: "a.yml", Key: []string{"pin"}}},
		Loss:      &protocol.LossLimit{Files: 5, Percent: 50},
		Discovery: &protocol.Discovery{Rules: []protocol.DiscoveryRule{{Pattern: "plugins/**", Content: true}}},
	}

	got, _ := json.Marshal(bundle.Mandates)
	expected, _ := json.Marshal([]protocol.Mandate{want})

	if !bytes.Equal(got, expected) {
		t.Fatalf("mandates\n%s\nwant\n%s", got, expected)
	}

	neighbour.report(t)

	if _, other := neighbour.read(t); len(other.Mandates) != 1 || other.Mandates[0].InstanceID != theirs.String() {
		t.Fatalf("the neighbour holds %+v", other.Mandates)
	}

	// A policy elsewhere reaches nobody here.
	outside := found(t, f.root, "other")
	stranger := f.enrol(t, outside, "three")

	outside.place(t, f, stranger.id, 0)

	if version := stranger.report(t); version != 0 {
		t.Errorf("an agent of another workspace is offered version %d", version)
	}

	if _, err := verify(signed, agent.pinned, neighbour.id); err == nil {
		t.Error("another agent accepts the bundle")
	}

	altered := signed
	altered.Payload = bytes.Replace(signed.Payload, []byte("proposal"), []byte("disabled"), 1)

	if _, err := verify(altered, agent.pinned, agent.id); err == nil {
		t.Error("an altered payload is accepted")
	}

	raised := signed
	raised.Statement.Sequence++

	if _, err := verify(raised, agent.pinned, agent.id); err == nil {
		t.Error("an altered version is accepted")
	}
}

func TestEveryCauseLeadsToOneNewVersion(t *testing.T) {
	f := start(t)
	agent, other := f.enrol(t, f.tenant, "one"), f.enrol(t, f.tenant, "two")
	first := f.tenant.place(t, f, agent.id, 0)
	group := add(t, f.root, f.tenant.prefix, "group", f.tenant.workspace.RootScopeID, "group")
	policy := f.tenant.policy(t, "loop", f.tenant.workspace.RootScopeID, object{"mode": "observe", "freshnessHours": 4})
	path := f.tenant.prefix + "/policies/" + policy.ID.String()
	last := agent.report(t)

	same := func(cause string) {
		t.Helper()

		if version := agent.report(t); version != last {
			t.Fatalf("%s: version %d became %d", cause, last, version)
		}
	}
	newer := func(cause string) protocol.PolicyBundle {
		t.Helper()

		version := agent.report(t)

		if version <= last {
			t.Fatalf("%s: version %d after %d", cause, version, last)
		}

		last = version

		same(cause + ", repeated")

		_, bundle := agent.read(t)

		return bundle
	}
	execute := func(statement string, arguments ...any) {
		t.Helper()

		if _, err := f.Pool.Exec(t.Context(), statement, arguments...); err != nil {
			t.Fatal(err)
		}
	}

	same("nothing")

	controltest.Expect[any](t, f.root, 200, "PUT", path, object{
		"version": 1, "settings": written("loop", object{"mode": "proposal", "freshnessHours": 4}),
	})

	if bundle := newer("policy change"); bundle.Mandates[0].Rules[0].Mode != protocol.LoopProposal {
		t.Errorf("mandate = %+v", bundle.Mandates[0])
	}

	second := f.tenant.place(t, f, agent.id, 1)

	if bundle := newer("placement"); len(bundle.Mandates) != 2 {
		t.Errorf("%d mandates", len(bundle.Mandates))
	}

	execute("UPDATE instances SET agent_id = $2, placement = 2 WHERE id = $1", second, other.id)

	if bundle := newer("move away"); len(bundle.Mandates) != 1 || bundle.Mandates[0].InstanceID != first.String() {
		t.Errorf("mandates = %+v", bundle.Mandates)
	}

	f.tenant.policy(t, "loop", group, object{"mode": "direct"})
	same("a policy that covers no instance")

	controltest.Expect[any](t, f.root, 200, "PATCH", f.tenant.prefix+"/scopes/"+f.tenant.application.String(),
		object{"parentId": group})

	if bundle := newer("move into a group"); bundle.Mandates[0].Rules[0].Mode != protocol.LoopDirect {
		t.Errorf("mandate = %+v", bundle.Mandates[0])
	}

	execute("UPDATE policy_bundles SET checked_at = now() - interval '1 hour' WHERE agent_id = $1", agent.id)
	same("a comparison without a difference")

	execute("UPDATE policy_bundles SET renew_at = now() WHERE agent_id = $1", agent.id)
	newer("renewal")

	var hours float64

	// The group's policy has the default freshness of 24 hours.
	const lifetime = `
		SELECT extract(epoch FROM renew_at - issued_at)::float8 / 3600 FROM policy_bundles WHERE agent_id = $1`

	if err := f.Pool.QueryRow(t.Context(), lifetime, agent.id).Scan(&hours); err != nil || hours != 6 {
		t.Errorf("renews after %v hours: %v", hours, err)
	}

	execute(`
		WITH fewer AS (UPDATE targets SET replicas = replicas - 1 WHERE application_id = $2)
		UPDATE instances SET removed_at = now() WHERE id = $1`, first, f.tenant.application)

	if bundle := newer("removal"); len(bundle.Mandates) != 0 {
		t.Errorf("mandates = %+v", bundle.Mandates)
	}
}

func TestBundleFollowsAChangedMasterKey(t *testing.T) {
	f := start(t)
	agent := f.enrol(t, f.tenant, "one")

	f.tenant.place(t, f, agent.id, 0)
	f.tenant.policy(t, "loop", f.tenant.application, object{})

	version := agent.report(t)
	before, _ := agent.read(t)

	if before.Key != agent.pinned || len(before.Keys) != 0 {
		t.Fatalf("signed with %s, pinned %s", before.Key, agent.pinned)
	}

	next, err := ledger.NewSigner(bytes.Repeat([]byte{2}, 32))

	if err != nil {
		t.Fatal(err)
	}

	controltest.Expect[any](t, f.root, 200, "POST", "/master-keys/"+next.Key().ID+"/activation",
		object{"reason": "Yearly"})

	if later := agent.report(t); later != version {
		t.Errorf("version %d became %d", version, later)
	}

	after, _ := agent.read(t)

	if after.Key == agent.pinned || !bytes.Equal(after.Payload, before.Payload) {
		t.Error("the bundle is not signed anew with the new key")
	}

	missing := after
	missing.Keys = nil

	if _, err := verify(missing, agent.pinned, agent.id); err == nil {
		t.Error("a key without a succession is accepted")
	}

	// A new agent pins the new key, and a retired one must not lead back to it.
	latest := f.enrol(t, f.tenant, "two")

	if latest.pinned != after.Key {
		t.Errorf("pinned %s, want %s", latest.pinned, after.Key)
	}

	if _, err := verify(before, latest.pinned, agent.id); err == nil {
		t.Error("the replaced key is accepted")
	}
}

// decided is a domain that decides about instances.
type decided map[uuid.UUID]bundles.Decision

func (decisions decided) ListDecisions(
	context.Context,
	database.Source,
	uuid.UUID,
) (map[uuid.UUID]bundles.Decision, error) {
	return decisions, nil
}

func builder(t *testing.T, f *fixture) *bundles.Handler {
	t.Helper()

	ring, err := keyring.New(f.Pool, load, slog.New(slog.DiscardHandler))

	if err != nil {
		t.Fatal(err)
	}

	return bundles.NewHandler(f.Pool, ring)
}

func TestDecisionsReachTheBundle(t *testing.T) {
	f := start(t)
	agent := f.enrol(t, f.tenant, "one")
	instance := f.tenant.place(t, f, agent.id, 0)
	handler := builder(t, f)

	refresh := func() {
		t.Helper()

		err := database.Transact(t.Context(), f.Pool, func(tx pgx.Tx) error {
			return handler.Refresh(t.Context(), tx, f.tenant.workspace.ID, []uuid.UUID{agent.id, agent.id})
		})

		if err != nil {
			t.Fatal(err)
		}
	}

	refresh()

	var refused *fault.Error

	if _, err := handler.ReadBundle(t.Context(), agent.id); !errors.As(err, &refused) || refused.Code != "not_found" {
		t.Fatalf("a workspace without policies has a bundle: %v", err)
	}

	f.tenant.policy(t, "loop", f.tenant.application, object{
		"discovery": object{"rules": []object{{"pattern": "**"}}},
	})

	rulings := []protocol.Ruling{
		{ChangeID: "2", Path: "b.yml", Action: protocol.DriftTolerate},
		{ChangeID: "1", Path: "a.yml", Action: protocol.DriftRestore},
	}
	loop, discovery := decided{instance: {Rulings: rulings}}, decided{instance: {Request: 7}}

	handler.Register(loop, discovery)
	refresh()

	version := func() int64 {
		t.Helper()

		current, err := handler.CurrentVersion(t.Context(), f.tenant.workspace.ID, agent.id)

		if err != nil {
			t.Fatal(err)
		}

		return current
	}

	first := version()

	// The order in which a domain lists its rulings is no change.
	slices.Reverse(rulings)
	refresh()

	if later := version(); later != first {
		t.Errorf("version %d became %d", first, later)
	}

	loop[instance] = bundles.Decision{
		Rulings: rulings, Suspended: true, Uploads: []protocol.WantedFile{{Path: "a.jar", Digest: "d", Size: 1}},
		Secrets: []protocol.WantedSecret{{Request: "r", Path: "a.yml", Digest: "d"}},
	}

	refresh()

	if later := version(); later <= first {
		t.Errorf("version %d after %d", later, first)
	}

	signed, err := handler.ReadBundle(t.Context(), agent.id)

	if err != nil {
		t.Fatal(err)
	}

	bundle, err := verify(signed, agent.pinned, agent.id)

	if err != nil {
		t.Fatal(err)
	}

	mandate := bundle.Mandates[0]

	if !mandate.Suspended || mandate.Discovery.Request != 7 || len(mandate.Uploads) != 1 || len(mandate.Secrets) != 1 ||
		len(mandate.Rulings) != 2 || mandate.Rulings[0].Path != "a.yml" {
		t.Errorf("mandate = %+v", mandate)
	}

	// The agent stops at a large loss by itself, unless the server knows of it and did not suspend the instance.
	for _, known := range []struct {
		decision bundles.Decision
		guarded  bool
	}{
		{bundles.Decision{Missing: 4, Managed: 8}, true},
		{bundles.Decision{Missing: 5, Managed: 11}, true},
		{bundles.Decision{Missing: 7, Managed: 8}, false},
		{bundles.Decision{Missing: 7, Managed: 8, Suspended: true}, true},
	} {
		loop[instance] = known.decision

		refresh()

		signed, err := handler.ReadBundle(t.Context(), agent.id)

		if err != nil {
			t.Fatal(err)
		}

		bundle, err := verify(signed, agent.pinned, agent.id)

		if err != nil {
			t.Fatal(err)
		}

		if limit := bundle.Mandates[0].Loss; (limit != nil) != known.guarded {
			t.Errorf("the limit is %+v with %+v", limit, known.decision)
		}
	}
}

// counter counts the statements of one transaction.
type counter struct {
	pgx.Tx

	statements int
}

func (counter *counter) Query(ctx context.Context, statement string, arguments ...any) (pgx.Rows, error) {
	counter.statements++

	return counter.Tx.Query(ctx, statement, arguments...)
}

func (counter *counter) QueryRow(ctx context.Context, statement string, arguments ...any) pgx.Row {
	counter.statements++

	return counter.Tx.QueryRow(ctx, statement, arguments...)
}

func (counter *counter) Exec(ctx context.Context, statement string, arguments ...any) (pgconn.CommandTag, error) {
	counter.statements++

	return counter.Tx.Exec(ctx, statement, arguments...)
}

func TestBuildingTakesTheSameQueriesForEveryInstance(t *testing.T) {
	f := start(t)
	small, large := f.enrol(t, f.tenant, "small"), f.enrol(t, f.tenant, "large")
	handler := builder(t, f)

	f.tenant.policy(t, "loop", f.tenant.application, object{})
	f.tenant.place(t, f, small.id, 0)

	f.tenant.fill(t, f, large.id, 1, 2000)

	count := func(agent *machine) int {
		t.Helper()

		var statements int

		err := database.Transact(t.Context(), f.Pool, func(tx pgx.Tx) error {
			counted := &counter{Tx: tx}
			err := handler.Refresh(t.Context(), counted, f.tenant.workspace.ID, []uuid.UUID{agent.id})
			statements = counted.statements

			return err
		})

		if err != nil {
			t.Fatal(err)
		}

		return statements
	}

	started := time.Now()

	if one, thousands := count(small), count(large); one != thousands {
		t.Errorf("%d queries for one instance, %d for 2000", one, thousands)
	}

	t.Logf("built both bundles in %s", time.Since(started))
}
