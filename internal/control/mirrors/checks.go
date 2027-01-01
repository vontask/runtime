package mirrors

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/delivery"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/mirrors/remote"
)

// testTimeout is how long a request waits for a repository.
const testTimeout = 45 * time.Second

func (handler *Handler) ScanMirrorHost(w http.ResponseWriter, r *http.Request, workspace generated.WorkspaceID) {
	ctx := r.Context()

	var body generated.MirrorHostScan

	if err := admit(ctx, handler.pool, workspace, access.WorkspaceManage); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	address, err := remote.ParseAddress(body.URL)

	if err != nil || !address.SSH() {
		httpapi.Fail(w, r, fault.Invalid("Only the host of an SSH address has keys to scan."))

		return
	}

	if !delivery.Permits(address.Host, handler.options.Networks) {
		httpapi.Fail(w, r, fault.Unprocessable(delivery.CodeAddress, messages[delivery.CodeAddress]))

		return
	}

	limited, cancel := context.WithTimeout(ctx, testTimeout)

	defer cancel()

	keys, err := handler.client.ScanHosts(limited, address)

	if err != nil {
		httpapi.Fail(w, r, translate(err))

		return
	}

	found := generated.MirrorHostKeyList{Items: []generated.MirrorHostKey{}}

	for _, key := range keys {
		found.Items = append(found.Items, presentKey(key))
	}

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		return audit.Write(ctx, tx, audit.Record{
			Workspace: workspace, Action: "mirror.host_scanned", Kind: "mirror",
			Details: map[string]any{"host": address.Host, "keys": len(found.Items)},
		})
	})

	respond(w, r, http.StatusOK, found, err)
}

func (handler *Handler) TestMirror(w http.ResponseWriter, r *http.Request, workspace generated.WorkspaceID) {
	ctx := r.Context()

	if err := admit(ctx, handler.pool, workspace, access.WorkspaceManage); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	found, err := load(ctx, handler.pool, workspace, "")

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limited, cancel := context.WithTimeout(ctx, testTimeout)

	defer cancel()

	report, err := handler.rehearse(limited, found)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		return audit.Write(ctx, tx, audit.Record{
			Workspace: workspace, Action: "mirror.tested", Kind: "mirror", Resource: found.id,
			Details: map[string]any{"passed": report.Passed},
		})
	})

	respond(w, r, http.StatusOK, report, err)
}

// rehearse goes through the steps of a pass without writing anything.
func (handler *Handler) rehearse(ctx context.Context, found *job) (generated.MirrorTest, error) {
	target, err := handler.reach(ctx, found)
	report := survey{shell: target.Address.SSH()}

	var head *tip

	if err == nil {
		head, err = handler.peek(ctx, target)
	}

	if err != nil {
		return report.fail(locate(err), err)
	}

	report.empty = new(head == nil)

	if err := handler.client.CheckWriting(ctx, target); err != nil {
		return report.fail(generated.MirrorStepWrite, err)
	}

	known := head == nil || found.expects(head.hash.String()) ||
		(found.pending != nil && found.pending.Commit == head.hash.String())

	if known {
		return report.list("", ""), nil
	}

	noticed, err := handler.inspect(ctx, found, target, head)

	if err != nil {
		return report.fail(generated.MirrorStepHistory, err)
	}

	return report.list(generated.MirrorStepHistory, string(noticed.Code)), nil
}

// locate finds the step to which a failure of reading belongs.
func locate(err error) generated.MirrorTestStepName {
	switch remote.Code(err) {
	case remote.CodeHost:
		return generated.MirrorStepHostKey
	case remote.CodeAccess, remote.CodeCredential, codeCredential:
		return generated.MirrorStepSignIn
	case remote.CodeRepository, remote.CodeProtocol, remote.CodeSize, remote.CodeCommit:
		return generated.MirrorStepRead
	default:
		return generated.MirrorStepConnect
	}
}

// survey is what a test has found out.
type survey struct {
	shell bool

	empty *bool
}

func (survey survey) fail(step generated.MirrorTestStepName, err error) (generated.MirrorTest, error) {
	code := remote.Code(err)

	if code == "" {
		return generated.MirrorTest{}, err
	}

	return survey.list(step, code), nil
}

// list marks the steps before the failed one as passed and those after it as skipped.
func (survey survey) list(failed generated.MirrorTestStepName, code string) generated.MirrorTest {
	report := generated.MirrorTest{Empty: survey.empty, Passed: failed == "", Steps: []generated.MirrorTestStep{}}
	outcome := generated.MirrorStepPassed

	// Without a credential nothing was tried at all.
	if code == codeCredential || code == remote.CodeCredential {
		outcome = generated.MirrorStepSkipped
	}

	for _, name := range []generated.MirrorTestStepName{
		generated.MirrorStepConnect, generated.MirrorStepHostKey, generated.MirrorStepSignIn, generated.MirrorStepRead,
		generated.MirrorStepWrite, generated.MirrorStepHistory,
	} {
		step := generated.MirrorTestStep{Name: name, Outcome: outcome}

		switch {
		case name == failed:
			step.Outcome, step.Code, step.Message = generated.MirrorStepFailed, &code, explain(&code)
			outcome = generated.MirrorStepSkipped
		case name == generated.MirrorStepHostKey && !survey.shell:
			step.Outcome = generated.MirrorStepSkipped
		}

		report.Steps = append(report.Steps, step)
	}

	return report
}

func (handler *Handler) SyncMirror(w http.ResponseWriter, r *http.Request, workspace generated.WorkspaceID) {
	const hasten = "UPDATE mirrors SET next_at = now() WHERE workspace_id = $1"

	ctx := r.Context()

	var changed generated.Mirror

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := admit(ctx, tx, workspace, access.WorkspaceManage); err != nil {
			return err
		}

		found, err := hold(ctx, tx, workspace)

		if err != nil {
			return err
		}

		if !found.Enabled {
			return fault.Conflict("mirror_disabled", "Enable the mirror before you ask for another attempt.")
		}

		if found.Credential == nil {
			return fault.Conflict(codeCredential, messages[codeCredential])
		}

		if _, err := tx.Exec(ctx, hasten, workspace); err != nil {
			return fmt.Errorf("hasten mirror: %w", err)
		}

		if changed, err = find(ctx, tx, workspace); err != nil {
			return err
		}

		return record(ctx, tx, workspace, changed, "mirror.sync_requested", map[string]any{})
	})

	respond(w, r, http.StatusOK, changed, err)
}

func (handler *Handler) ListMirrorOmissions(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.ListMirrorOmissionsParams,
) {
	const statement = `
		SELECT o.item, o.position FROM mirrors m,
			jsonb_array_elements(m.omissions) WITH ORDINALITY AS o (item, position)
		WHERE m.workspace_id = $1 AND o.position > $2 ORDER BY o.position LIMIT $3`

	type entry struct {
		generated.MirrorOmission

		position int64
	}

	ctx := r.Context()

	if err := admit(ctx, handler.pool, workspace, access.ConfigRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if _, err := find(ctx, handler.pool, workspace); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	after, err := httpapi.Position[int64](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if after == nil {
		after = new(int64)
	}

	limit := httpapi.Limit(params.Limit)

	entries, err := collect(ctx, handler.pool, func(row pgx.CollectableRow) (found entry, err error) {
		err = row.Scan(&found.MirrorOmission, &found.position)

		return found, err
	}, statement, workspace, *after, limit+1)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	entries, next, err := httpapi.Paginate(entries, limit, func(entry entry) int64 {
		return entry.position
	})

	page := generated.MirrorOmissionPage{Items: []generated.MirrorOmission{}, NextCursor: next}

	for _, entry := range entries {
		page.Items = append(page.Items, entry.MirrorOmission)
	}

	respond(w, r, http.StatusOK, page, err)
}
