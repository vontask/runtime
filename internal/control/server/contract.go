package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/api"
	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/identity"
)

const (
	basePath = "/api/v1"

	auditExtension = "x-audit"

	// limitExtension marks an operation that costs much more than it takes to request.
	limitExtension = "x-rate-limit"

	expensiveUses = 120

	expensiveSpan = time.Minute
)

// contract authenticates each request and validates it against the OpenAPI document before a handler sees it.
type contract struct {
	document *openapi3.T

	pool *pgxpool.Pool

	identity *identity.Handler

	journal *audit.Journal
}

func newContract(
	ctx context.Context,
	pool *pgxpool.Pool,
	identity *identity.Handler,
	journal *audit.Journal,
) (*contract, error) {
	document, err := openapi3.NewLoader().LoadFromData(api.Document)

	if err != nil {
		return nil, fmt.Errorf("load OpenAPI document: %w", err)
	}

	if err := document.Validate(ctx); err != nil {
		return nil, fmt.Errorf("validate OpenAPI document: %w", err)
	}

	for path, item := range document.Paths.Map() {
		for method, operation := range item.Operations() {
			if _, named := operation.Extensions[auditExtension].(string); !named && method != http.MethodGet {
				return nil, fmt.Errorf("%s %s changes state without naming an audit action", method, path)
			}

			// The budget belongs to a principal, so a public operation needs limits of its own.
			if operation.Extensions[limitExtension] != nil && isPublic(operation) {
				return nil, fmt.Errorf("%s %s is public and cannot have the general rate limit", method, path)
			}
		}
	}

	return &contract{document: document, pool: pool, identity: identity, journal: journal}, nil
}

// wrap runs after routing, so the matched pattern names the operation.
func (contract *contract) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, pattern, _ := strings.Cut(r.Pattern, " ")
		item := contract.document.Paths.Value(strings.TrimPrefix(pattern, basePath))

		if item == nil || item.GetOperation(r.Method) == nil {
			httpapi.Fail(w, r, fmt.Errorf("no operation for pattern %q", r.Pattern))

			return
		}

		operation := item.GetOperation(r.Method)
		public := isPublic(operation)
		principal := access.Unknown

		watched, refused := access.Watch(r.Context())

		// Handlers fail through httpapi, so every refusal is recorded here and none has to remember to.
		r = r.WithContext(httpapi.Intercept(watched, func(failure *fault.Error) {
			contract.record(r, operation, attempt{principal: principal, refused: refused(), failure: failure})
		}))

		current := access.Current(r.Context())
		if current.Kind == access.KindPlugin {
			// An in-process plugin API request already carries its authenticated plugin principal. No external request
			// can supply one, because authentication never yields KindPlugin.
			principal = current
		} else if !public {
			caller, err := contract.identity.Authenticate(r)

			if caller.Kind != "" {
				principal = caller
			}

			if err != nil {
				httpapi.Fail(w, r, err)

				return
			}

			r = r.WithContext(access.Attach(r.Context(), principal))
		}

		cookie := !public && access.Current(r.Context()).Session != uuid.Nil

		if err := contract.identity.Protect(r, cookie); err != nil {
			httpapi.Fail(w, r, err)

			return
		}

		if err := contract.limit(r, operation); err != nil {
			httpapi.Fail(w, r, err)

			return
		}

		if err := contract.check(r, item, operation); err != nil {
			httpapi.Fail(w, r, err)

			return
		}

		next.ServeHTTP(w, r)
	})
}

func isPublic(operation *openapi3.Operation) bool {
	return operation.Security != nil && len(*operation.Security) == 0
}

// limit gives each caller their own budget for each expensive operation, so nobody can use up somebody else's.
func (contract *contract) limit(r *http.Request, operation *openapi3.Operation) error {
	if operation.Extensions[limitExtension] == nil {
		return nil
	}

	subject := access.Current(r.Context()).ID

	if current := access.Current(r.Context()); current.Kind == access.KindPlugin && current.Caller != nil {
		subject = current.Caller.ID
	}

	key := "operation\n" + operation.OperationID + "\n" + subject.String()

	return identity.Spend(
		r.Context(), contract.pool, identity.Budget{Key: key, Uses: expensiveUses, Span: expensiveSpan},
	)
}

func (contract *contract) check(r *http.Request, item *openapi3.PathItem, operation *openapi3.Operation) error {
	values := map[string]string{}

	for _, parameters := range []openapi3.Parameters{item.Parameters, operation.Parameters} {
		for _, parameter := range parameters {
			if parameter.Value.In == openapi3.ParameterInPath {
				values[parameter.Value.Name] = r.PathValue(parameter.Value.Name)
			}
		}
	}

	// The caller is already authenticated. The validator's own check would read the whole body into memory, however large.
	authenticated := *operation

	authenticated.Security = &openapi3.SecurityRequirements{}

	err := openapi3filter.ValidateRequest(r.Context(), &openapi3filter.RequestValidationInput{
		Request:    r,
		PathParams: values,
		Route: &routers.Route{
			Spec:      contract.document,
			PathItem:  item,
			Method:    r.Method,
			Operation: &authenticated,
		},
		Options: &openapi3filter.Options{
			ExcludeReadOnlyValidations: true,
			SkipSettingDefaults:        true,
			ExcludeRequestBody:         isBinary(operation),
		},
	})

	if err != nil {
		return explain(err)
	}

	return nil
}

// isBinary is true for an operation whose handler checks and streams the body itself. Validation would read all of it.
func isBinary(operation *openapi3.Operation) bool {
	return operation.RequestBody != nil && operation.RequestBody.Value.Content["application/octet-stream"] != nil
}

// explain names the failing field without repeating its value, which may be a password or secret.
func explain(err error) error {
	var limit *http.MaxBytesError

	if errors.As(err, &limit) {
		return fault.New(http.StatusRequestEntityTooLarge, "body_too_large", "The request body is too large.")
	}

	var request *openapi3filter.RequestError
	var schema *openapi3.SchemaError

	field := "body"

	if errors.As(err, &request) && request.Parameter != nil {
		field = request.Parameter.Name
	}

	if !errors.As(err, &schema) {
		return fault.Invalid("The request does not match the API contract.").Detailed(map[string]any{"field": field})
	}

	if pointer := schema.JSONPointer(); len(pointer) > 0 && field == "body" {
		field = strings.Join(pointer, ".")
	}

	details := map[string]any{"field": field, "rule": schema.SchemaField}

	return fault.Invalid("The value of " + field + " is not valid.").Detailed(details)
}
