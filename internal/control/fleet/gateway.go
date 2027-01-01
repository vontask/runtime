package fleet

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/credential"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/protocol"
)

const (
	// waitLimit caps a long poll below the idle timeouts of ordinary proxies.
	waitLimit = 30 * time.Second

	claimInterval = 5 * time.Second

	// blobTimeout allows for a slow connection to the managed machine.
	blobTimeout = 10 * time.Minute
)

// agentIdentity is an authenticated agent.
type agentIdentity struct {
	id uuid.UUID

	workspace uuid.UUID

	name string

	version int
}

// Gateway serves the agent protocol. Every path begins with /agent/v1.
func (handler *Handler) Gateway() http.Handler {
	router := http.NewServeMux()

	router.HandleFunc("POST "+protocol.PathEnrol, handler.serveEnrolment)
	router.HandleFunc("POST "+protocol.PathReports, handler.authenticated(handler.serveReport))
	router.HandleFunc("POST "+protocol.PathClaims, handler.authenticated(handler.serveClaim))
	router.HandleFunc("POST "+protocol.PathOperations+"/{id}/renewals", handler.authenticated(handler.serveRenewal))
	router.HandleFunc("POST "+protocol.PathOperations+"/{id}/results", handler.authenticated(handler.serveResult))
	router.HandleFunc("POST "+protocol.PathEvidence, handler.authenticated(handler.serveEvidence))
	router.HandleFunc("POST "+protocol.PathInventories, handler.authenticated(handler.serveInventory))
	router.HandleFunc("POST "+protocol.PathObservations, handler.authenticated(handler.serveObservations))
	router.HandleFunc("POST "+protocol.PathUpdates, handler.recognised(handler.serveUpdates))
	router.HandleFunc("POST "+protocol.PathSecrets, handler.authenticated(handler.serveSecrets))
	router.HandleFunc("GET "+protocol.PathPolicies, handler.authenticated(handler.servePolicies))
	router.HandleFunc("GET "+protocol.PathSessions, handler.authenticated(handler.serveSessions))
	router.HandleFunc("GET "+protocol.PathBlobs+"/{digest}", handler.authenticated(handler.serveBlob))
	router.HandleFunc("GET "+protocol.PathAssets+"/{digest}", handler.authenticated(handler.serveLocation))
	router.HandleFunc("GET "+protocol.PathAssets+"/{digest}/content", handler.authenticated(handler.serveAsset))
	router.HandleFunc("POST "+protocol.PathUploads, handler.authenticated(handler.serveUpload))
	router.HandleFunc(protocol.PathTransfers+"/", handler.authenticated(handler.serveTransfers))
	router.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		httpapi.Fail(w, r, fault.Missing("endpoint"))
	})

	return router
}

// authenticated serves agents whose protocol this server understands.
func (handler *Handler) authenticated(
	next func(http.ResponseWriter, *http.Request, agentIdentity) error,
) http.HandlerFunc {
	return handler.recognised(func(w http.ResponseWriter, r *http.Request, caller agentIdentity) error {
		if err := checkVersion(caller.version); err != nil {
			return err
		}

		return next(w, r, caller)
	})
}

// recognised serves agents of every protocol version.
func (handler *Handler) recognised(
	next func(http.ResponseWriter, *http.Request, agentIdentity) error,
) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		caller, err := handler.identifyAgent(r)

		if err != nil {
			httpapi.Fail(w, r, err)

			return
		}

		principal := access.Principal{Kind: access.KindAgent, ID: caller.id, Name: caller.name}

		if err := next(w, r.WithContext(access.Attach(r.Context(), principal)), caller); err != nil {
			httpapi.Fail(w, r, err)
		}
	}
}

// identifyAgent does not decide whether the protocol of the agent is supported.
func (handler *Handler) identifyAgent(r *http.Request) (agentIdentity, error) {
	const find = `
		SELECT id, workspace_id, name, protocol, revoked_at IS NOT NULL FROM agents WHERE digest = $1`

	const record = "UPDATE agents SET protocol = $2 WHERE id = $1"

	ctx := r.Context()
	scheme, value, _ := strings.Cut(r.Header.Get("Authorization"), " ")

	if !strings.EqualFold(scheme, "Bearer") || value == "" {
		return agentIdentity{}, refusedCredential()
	}

	var caller agentIdentity
	var known *int
	var revoked bool

	err := handler.pool.QueryRow(ctx, find, credential.Digest(value)).
		Scan(&caller.id, &caller.workspace, &caller.name, &known, &revoked)

	if errors.Is(err, pgx.ErrNoRows) {
		handler.reportRefusal(access.Attach(ctx, access.Unknown), audit.Record{
			Action: "credential.rejected", Kind: "credential", Code: "unauthenticated", Source: readAddress(r),
		})

		return agentIdentity{}, refusedCredential()
	}

	if err != nil {
		return agentIdentity{}, fmt.Errorf("read agent credential: %w", err)
	}

	if revoked {
		principal := access.Principal{Kind: access.KindAgent, ID: caller.id, Name: caller.name}

		handler.reportRefusal(access.Attach(ctx, principal), audit.Record{
			Workspace: caller.workspace,
			Action:    "credential.rejected",
			Kind:      "agent",
			Resource:  caller.id,
			Code:      "agent_revoked",
			Source:    readAddress(r),
		})

		return agentIdentity{}, refusedCredential()
	}

	caller.version, err = readVersion(r)

	if err != nil {
		return agentIdentity{}, err
	}

	// Recording a refused version is what lets people see why the agent stopped reporting.
	if known == nil || *known != caller.version {
		if err := runStatement(ctx, handler.pool, "record protocol", record, caller.id, caller.version); err != nil {
			return agentIdentity{}, err
		}
	}

	return caller, nil
}

func (handler *Handler) reportRefusal(ctx context.Context, record audit.Record) {
	if handler.refuse != nil {
		handler.refuse(ctx, record)
	}
}

func readAddress(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)

	if err != nil {
		return r.RemoteAddr
	}

	return host
}

func refusedCredential() error {
	return fault.New(http.StatusUnauthorized, "unauthenticated", "The agent's credential is not valid.")
}

func readVersion(r *http.Request) (int, error) {
	version, err := strconv.ParseInt(r.Header.Get(protocol.HeaderVersion), 10, 32)

	if err != nil || version < 0 {
		return 0, fault.Invalid("The " + protocol.HeaderVersion + " header must be a whole number.")
	}

	return int(version), nil
}

func checkVersion(version int) error {
	if protocol.Accepts(version) {
		return nil
	}

	message := fmt.Sprintf(
		"This server supports agent protocols %d to %d and the agent uses %d.", protocol.Minimum, protocol.Version, version,
	)

	return fault.New(http.StatusBadRequest, "protocol_unsupported", message)
}

// decodeMessage accepts unknown properties, because a newer agent may add them without changing the protocol version.
func decodeMessage(r *http.Request, target any) error {
	content, err := io.ReadAll(r.Body)

	if err != nil {
		var limit *http.MaxBytesError

		if errors.As(err, &limit) {
			return fault.New(http.StatusRequestEntityTooLarge, "body_too_large", "The request body is too large.")
		}

		return fault.Invalid("The request body could not be read.")
	}

	if err := json.Unmarshal(content, target); err != nil {
		return fault.Invalid("The request body is not valid JSON for this endpoint.")
	}

	return nil
}

func parseOperation(r *http.Request) (uuid.UUID, error) {
	id, err := uuid.Parse(r.PathValue("id"))

	if err != nil {
		return uuid.Nil, fault.Missing("operation")
	}

	return id, nil
}

func (handler *Handler) serveEnrolment(w http.ResponseWriter, r *http.Request) {
	var body protocol.Enrolment

	// The token would otherwise be spent by an agent that can do nothing with its credential.
	if r.Header.Get(protocol.HeaderVersion) != "" {
		version, err := readVersion(r)

		if err == nil {
			err = checkVersion(version)
		}

		if err != nil {
			httpapi.Fail(w, r, err)

			return
		}
	}

	if err := decodeMessage(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	identity, err := handler.enrolAgent(r.Context(), body)

	if err != nil {
		var failure *fault.Error

		if errors.As(err, &failure) && failure.Status == http.StatusUnauthorized {
			handler.reportRefusal(access.Attach(r.Context(), access.Unknown), audit.Record{
				Action: "agent.enrolled", Kind: "enrolment", Code: failure.Code, Source: readAddress(r),
			})
		}

		httpapi.Fail(w, r, err)

		return
	}

	w.Header().Set("Cache-Control", "no-store")

	httpapi.Respond(w, r, http.StatusCreated, identity)
}

// enrolAgent spends a token once. An agent that lost the response repeats its request and gets the same identity, which
// it proves with the digest of the credential it created before the first request.
func (handler *Handler) enrolAgent(ctx context.Context, body protocol.Enrolment) (protocol.Identity, error) {
	// The lock comes before any other condition, so a repeat that overlaps the first request sees its outcome.
	const find = `
		SELECT id, workspace_id, name, used_at IS NULL AND expires_at > $2, agent_id FROM enrolments
		WHERE digest = $1 AND revoked_at IS NULL FOR UPDATE`

	const repeat = "SELECT name FROM agents WHERE id = $1 AND digest = $2 AND revoked_at IS NULL"

	const insert = `
		INSERT INTO agents (id, workspace_id, name, digest, build, platform, labels, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8) ON CONFLICT (digest) DO NOTHING`

	const use = "UPDATE enrolments SET used_at = $2, agent_id = $3 WHERE id = $1"

	if err := CheckLabels(body.Labels); err != nil {
		return protocol.Identity{}, err
	}

	if !digestPattern.MatchString(body.Credential) {
		return protocol.Identity{}, fault.Invalid("The credential must be a SHA-256 digest in lowercase hexadecimal.")
	}

	digest, err := hex.DecodeString(body.Credential)

	if err != nil {
		return protocol.Identity{}, fmt.Errorf("decode credential digest: %w", err)
	}

	if body.Labels == nil {
		body.Labels = map[string]string{}
	}

	id, err := uuid.NewV7()

	if err != nil {
		return protocol.Identity{}, fmt.Errorf("create agent ID: %w", err)
	}

	identity := protocol.Identity{AgentID: id.String()}

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		now, err := handler.clock(ctx, tx)

		if err != nil {
			return err
		}

		if handler.policies != nil {
			identity.Key, err = handler.policies.PinKey(ctx, tx)

			if err != nil {
				return err
			}
		}

		var enrolment, workspace uuid.UUID
		var name *string
		var usable bool
		var agent *uuid.UUID

		err = tx.QueryRow(ctx, find, credential.Digest(body.Token), now).
			Scan(&enrolment, &workspace, &name, &usable, &agent)

		if err == nil && agent != nil {
			err = tx.QueryRow(ctx, repeat, *agent, digest).Scan(&identity.Name)

			if err == nil {
				identity.AgentID = agent.String()

				return nil
			}
		}

		if errors.Is(err, pgx.ErrNoRows) || (err == nil && !usable) {
			return fault.New(
				http.StatusUnauthorized, "enrolment_invalid",
				"The enrolment token is unknown, used, revoked, or expired.",
			)
		}

		if err != nil {
			return fmt.Errorf("read enrolment: %w", err)
		}

		chosen := cleanText(strings.TrimSpace(body.Name), 97)

		if name != nil {
			chosen = *name
		}

		if chosen == "" {
			chosen = "agent"
		}

		identity.Name = chosen

		tag, err := tx.Exec(
			ctx, insert, id, workspace, chosen, digest, cleanText(body.Build, 100), cleanText(body.Platform, 100),
			body.Labels, now,
		)

		if err != nil {
			return fmt.Errorf("create agent: %w", err)
		}

		if tag.RowsAffected() == 0 {
			return fault.Conflict("credential_used", "The credential belongs to an agent that has already enrolled.")
		}

		if err := runStatement(ctx, tx, "use enrolment", use, enrolment, now, id); err != nil {
			return err
		}

		principal := access.Principal{Kind: access.KindAgent, ID: id, Name: chosen}

		return audit.Write(access.Attach(ctx, principal), tx, audit.Record{
			Workspace: workspace,
			Action:    "agent.enrolled",
			Kind:      "agent",
			Resource:  id,
			Details:   map[string]any{"name": chosen, "enrolmentId": enrolment},
		})
	})

	if err != nil {
		return protocol.Identity{}, err
	}

	return identity, nil
}

func (handler *Handler) serveReport(w http.ResponseWriter, r *http.Request, caller agentIdentity) error {
	var report protocol.Report

	if err := decodeMessage(r, &report); err != nil {
		return err
	}

	ctx := r.Context()
	verdict, err := handler.acceptReport(ctx, caller, report)

	if err != nil {
		return err
	}

	if handler.policies != nil {
		verdict.Policy, err = handler.policies.CurrentVersion(ctx, caller.workspace, caller.id)

		// The report itself is stored. The agent keeps its bundle, whose freshness nothing has confirmed.
		if err != nil {
			slog.ErrorContext(ctx, "A policy bundle could not be checked.", "agent", caller.id, "error", err)

			verdict.Policy = 0
		}
	}

	httpapi.Respond(w, r, http.StatusOK, verdict)

	return nil
}

func (handler *Handler) servePolicies(w http.ResponseWriter, r *http.Request, caller agentIdentity) error {
	if handler.policies == nil {
		return fault.Missing("policy bundle")
	}

	bundle, err := handler.policies.ReadBundle(r.Context(), caller.id)

	if err != nil {
		return err
	}

	w.Header().Set("Cache-Control", "no-store")

	httpapi.Respond(w, r, http.StatusOK, bundle)

	return nil
}

// serveClaim holds no database connection while it waits.
func (handler *Handler) serveClaim(w http.ResponseWriter, r *http.Request, caller agentIdentity) error {
	var claim protocol.Claim

	if err := decodeMessage(r, &claim); err != nil {
		return err
	}

	ctx := r.Context()
	seconds := min(max(claim.WaitSeconds, 0), int(waitLimit/time.Second))

	// Joining first means that work added after the first look still wakes this request.
	signal, leave := handler.signals.join(caller.id)

	defer leave()

	ticker := time.NewTicker(claimInterval)

	defer ticker.Stop()

	deadline := time.NewTimer(time.Duration(seconds) * time.Second)

	defer deadline.Stop()

	for {
		held, err := handler.claimOperation(ctx, caller)

		if err != nil {
			return err
		}

		if held != nil {
			if err := handler.buildPayload(ctx, caller, held); err != nil {
				// The lease expires and the attempt counts, so a release that can never be read ends as a failure
				// without holding back the agent's other work.
				slog.ErrorContext(ctx, "An operation could not be sent.", "operation", held.message.ID, "error", err)

				continue
			}

			w.Header().Set("Cache-Control", "no-store")

			httpapi.Respond(w, r, http.StatusOK, held.message)

			return nil
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-handler.closing:
			w.WriteHeader(http.StatusNoContent)

			return nil
		case <-deadline.C:
			w.WriteHeader(http.StatusNoContent)

			return nil
		case <-signal:
		case <-ticker.C:
		}
	}
}

func (handler *Handler) serveRenewal(w http.ResponseWriter, r *http.Request, caller agentIdentity) error {
	operation, err := parseOperation(r)

	if err != nil {
		return err
	}

	var renewal protocol.Renewal

	if err := decodeMessage(r, &renewal); err != nil {
		return err
	}

	directive, err := handler.renewLease(r.Context(), caller, operation, renewal)

	if err != nil {
		return err
	}

	httpapi.Respond(w, r, http.StatusOK, directive)

	return nil
}

func (handler *Handler) serveResult(w http.ResponseWriter, r *http.Request, caller agentIdentity) error {
	operation, err := parseOperation(r)

	if err != nil {
		return err
	}

	var result protocol.Result

	if err := decodeMessage(r, &result); err != nil {
		return err
	}

	if err := checkStatus(result.Status); err != nil {
		return err
	}

	if result.Instance != nil {
		if err := checkInstance(*result.Instance); err != nil {
			return err
		}
	}

	if err := handler.finishOperation(r.Context(), caller, operation, result); err != nil {
		return err
	}

	w.WriteHeader(http.StatusNoContent)

	return nil
}

func checkStatus(status protocol.Status) error {
	switch status {
	case protocol.StatusSucceeded, protocol.StatusFailed, protocol.StatusCancelled:
		return nil
	default:
		return fault.Invalid("The result has an unknown status.")
	}
}

func (handler *Handler) serveEvidence(w http.ResponseWriter, r *http.Request, caller agentIdentity) error {
	var batch protocol.Batch

	if err := decodeMessage(r, &batch); err != nil {
		return err
	}

	receipt, err := handler.acceptEvidence(r.Context(), caller, batch)

	if err != nil {
		return err
	}

	httpapi.Respond(w, r, http.StatusOK, receipt)

	return nil
}

func (handler *Handler) serveBlob(w http.ResponseWriter, r *http.Request, caller agentIdentity) error {
	// The release an agent claims to run is left out, because an agent could name any release to read its files.
	const statement = `
		SELECT EXISTS (
			SELECT 1 FROM release_files f
			WHERE f.workspace_id = $1 AND f.digest = $2 AND (
				EXISTS (SELECT 1 FROM instances i
					WHERE i.agent_id = $3 AND i.desired_release_id = f.release_id AND i.removed_at IS NULL)
				OR EXISTS (SELECT 1 FROM operations o
					WHERE o.agent_id = $3 AND o.release_id = f.release_id AND o.state IN ` + openStates + `)))`

	var assigned bool

	ctx := r.Context()
	digest := r.PathValue("digest")

	if err := handler.pool.QueryRow(ctx, statement, caller.workspace, digest, caller.id).Scan(&assigned); err != nil {
		return fmt.Errorf("authorise blob: %w", err)
	}

	if !assigned {
		return fault.Missing("content")
	}

	content, err := handler.reader(ctx, handler.pool, caller.workspace, digest)

	if err != nil {
		return err
	}

	// The server's own deadline suits small responses. A writer without deadlines needs none.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(blobTimeout))

	header := w.Header()
	header.Set("Content-Type", "application/octet-stream")
	header.Set("Content-Length", strconv.Itoa(len(content)))
	header.Set("ETag", strconv.Quote(digest))

	w.WriteHeader(http.StatusOK)

	// The agent verifies the digest, so a response cut short is detected there.
	_, _ = w.Write(content)

	return nil
}
