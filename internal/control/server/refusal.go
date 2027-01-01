package server

import (
	"net"
	"net/http"
	"regexp"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/identity"
)

const unauthenticated = "unauthenticated"

var segment = regexp.MustCompile(`\{(\w+)\}`)

// attempt is a request that did not succeed.
type attempt struct {
	principal access.Principal

	refused *access.Request

	failure *fault.Error
}

// record writes a refused or failed attempt to the audit log. Ordinary reads and malformed requests are left out.
func (contract *contract) record(r *http.Request, operation *openapi3.Operation, attempt attempt) {
	action, _ := operation.Extensions[auditExtension].(string)
	failure := attempt.failure
	rejected := failure.Code == unauthenticated

	switch {
	case rejected && !presents(r):
		return
	case rejected:
		action = "credential.rejected"
	case action == "", failure.Status == http.StatusBadRequest, failure.Status == http.StatusRequestEntityTooLarge:
		return
	}

	kind, _, _ := strings.Cut(action, ".")

	record := audit.Record{
		Workspace: identify(r, "workspaceId"),
		Action:    action,
		Kind:      kind,
		Outcome:   audit.Failed,
		Code:      failure.Code,
		Resource:  failure.Subject,
		Scope:     identify(r, "scopeId"),
	}

	switch failure.Status {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusTooManyRequests:
		record.Outcome = audit.Denied
	}

	if failure.Reason != "" {
		record.Code = failure.Reason
	}

	if record.Resource == uuid.Nil {
		record.Resource = target(r)
	}

	if environment := identify(r, "environmentId"); environment != uuid.Nil {
		record.Environment = &environment
	}

	// A handler may probe a permission and carry on, so a later failure of another kind keeps the request's own scope.
	if refused := attempt.refused; refused != nil && record.Outcome == audit.Denied {
		record.Scope = refused.Scope
		record.Environment = refused.Environment
		record.Details = map[string]any{"permission": refused.Permission}
	}

	// Quota refusals carry only safe counts and the source scope, never hidden members or principals.
	if failure.Code == "quota_exceeded" && failure.Details != nil {
		record.Details = failure.Details
	}

	// A revoked token belongs to its own workspace whatever address it was tried on.
	if rejected && attempt.principal.ID != uuid.Nil {
		record.Workspace = attempt.principal.Workspace
		record.Resource = attempt.principal.ID
		record.Scope = uuid.Nil
		record.Environment = nil
	}

	if attempt.principal.Kind == access.KindUnknown || failure.Reason == identity.ReasonAddress {
		address, _, err := net.SplitHostPort(r.RemoteAddr)

		if err != nil {
			address = r.RemoteAddr
		}

		record.Source = address
	}

	contract.journal.Refuse(access.Attach(r.Context(), attempt.principal), record)
}

// presents reports whether a rejected request carried a credential worth recording. A dashboard left open polls with an
// expired cookie, so only its attempts to change something count.
func presents(r *http.Request) bool {
	if r.Header.Get("Authorization") != "" {
		return true
	}

	return r.Method != http.MethodGet && r.Header.Get("Cookie") != ""
}

// target returns the last resource the path names, leaving out the workspace and environment that qualify it.
func target(r *http.Request) uuid.UUID {
	resource := uuid.Nil

	for _, match := range segment.FindAllStringSubmatch(r.Pattern, -1) {
		name := match[1]

		if name == "workspaceId" || name == "environmentId" {
			continue
		}

		if id := identify(r, name); id != uuid.Nil {
			resource = id
		}
	}

	return resource
}

func identify(r *http.Request, name string) uuid.UUID {
	id, err := uuid.Parse(r.PathValue(name))

	if err != nil {
		return uuid.Nil
	}

	return id
}
