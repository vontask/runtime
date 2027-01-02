package dispatch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/explorer"
	"github.com/vontask/runtime/internal/extension/host"
	"github.com/vontask/runtime/sdk/plugin/abi"
)

type requestBody struct {
	OperationID string          `json:"operationId"`
	Parameters  json.RawMessage `json:"parameters"`
	Body        json.RawMessage `json:"body"`
	Method      string          `json:"method"`
	Params      json.RawMessage `json:"params"`
}

type requestReply struct {
	Result any `json:"result"`
}

func decodeAny(raw []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()

	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}

	return value, nil
}

// CreateExtensionActivationRequest calls a plugin backend or dispatches a public API operation.
func (service *Service) CreateExtensionActivationRequest(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID uuid.UUID,
	activationID uuid.UUID,
) {
	ctx := r.Context()

	enabled, err := service.effectiveEnabled(ctx, service.pool)
	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if !enabled {
		httpapi.Fail(w, r, fault.New(http.StatusServiceUnavailable, "extension_disabled", "Plugins and themes are disabled."))

		return
	}

	act, err := loadActivation(ctx, service.pool, workspaceID, activationID)
	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if err := service.visibleScope(ctx, act); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if apiDepth(ctx) >= 1 {
		httpapi.Fail(w, r, fault.New(
			http.StatusForbidden, "not_callable", "A plugin cannot make another plugin request through the API.",
		))

		return
	}

	act, err = service.ensureRunnable(ctx, service.pool, act)
	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var body requestBody
	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	hasOperation := body.OperationID != ""
	hasBackend := body.Method != ""

	if hasOperation == hasBackend {
		httpapi.Fail(w, r, fault.Invalid("Name either operationId or method, and not both."))

		return
	}

	caller := access.Current(ctx)

	if hasOperation {
		service.dispatchOperation(w, r, act, caller, body)

		return
	}

	service.callBackend(w, r, act, caller, body)
}

func (service *Service) visibleScope(ctx context.Context, act activation) error {
	if err := access.Enter(ctx, service.pool, act.Workspace); err != nil {
		return err
	}

	query := `
		SELECT EXISTS (
			SELECT 1 FROM scopes s
			WHERE s.workspace_id = $1 AND s.id = $2 AND ` + access.ScopedNameable(ctx, "s", 3) + `)`

	var visible bool
	err := service.pool.QueryRow(ctx, query, act.Workspace, act.Scope, access.Subject(ctx)).Scan(&visible)
	if err != nil {
		return err
	}

	if !visible {
		return fault.Missing("activation")
	}

	return nil
}

func (service *Service) dispatchOperation(
	w http.ResponseWriter,
	r *http.Request,
	act activation,
	caller access.Principal,
	body requestBody,
) {
	ctx := r.Context()
	handler := service.apiHandler()
	if handler == nil {
		httpapi.Fail(w, r, fault.Unavailable("api_unavailable", "The API is unavailable.", nil))

		return
	}

	catalogue, err := explorer.Load()
	if err != nil {
		httpapi.Fail(w, r, fault.Unavailable("api_unavailable", "The API contract is unavailable.", err))

		return
	}

	operation, err := catalogue.Find(body.OperationID)
	if err != nil {
		var refusal *explorer.Fault
		if errors.As(err, &refusal) {
			httpapi.Fail(w, r, fault.Invalid(refusal.Message))

			return
		}

		httpapi.Fail(w, r, err)

		return
	}

	if operation.Name == "createExtensionActivationRequest" {
		httpapi.Fail(w, r, fault.New(http.StatusForbidden, "not_callable", "The request endpoint cannot call itself."))

		return
	}

	if operation.Obstacle() != "" {
		httpapi.Fail(w, r, fault.New(
			http.StatusForbidden, "not_callable", "This API operation is not callable here. "+operation.Obstacle(),
		))

		return
	}

	parameters := map[string]any{}
	if len(body.Parameters) > 0 && string(body.Parameters) != "null" {
		decoded, err := decodeAny(body.Parameters)
		if err != nil {
			httpapi.Fail(w, r, fault.Invalid("The parameters must be an object."))

			return
		}

		object, ok := decoded.(map[string]any)
		if !ok {
			httpapi.Fail(w, r, fault.Invalid("The parameters must be an object."))

			return
		}

		parameters = object
	}

	key := r.Header.Get("Idempotency-Key")
	if key != "" && operation.HasParameter("Idempotency-Key") {
		parameters["Idempotency-Key"] = key
	}

	var argumentBody any
	if len(body.Body) > 0 {
		decoded, err := decodeAny(body.Body)
		if err != nil {
			httpapi.Fail(w, r, fault.Invalid("The body is not valid JSON."))

			return
		}

		argumentBody = decoded
	}

	prepared, err := operation.Prepare(ctx, "http://runtime.internal/api/v1/", explorer.Arguments{
		Parameters: parameters, Body: argumentBody,
	})
	if err != nil {
		var refusal *explorer.Fault
		if errors.As(err, &refusal) {
			code := http.StatusBadRequest
			if refusal.Code == "not_callable" {
				code = http.StatusForbidden
			}

			httpapi.Fail(w, r, fault.New(code, refusal.Code, refusal.Message))

			return
		}

		httpapi.Fail(w, r, fault.Invalid("The request could not be prepared."))

		return
	}

	plugin := access.NewPluginPrincipal(act.ID, act.PackageID, act.Version, act.Workspace, caller)
	pluginCtx := access.Attach(WithAPIDepth(ctx, 1), plugin)
	prepared = prepared.WithContext(pluginCtx)
	prepared.RequestURI = ""

	rec := newRecorder(maxResponseBytes)
	handler.ServeHTTP(rec, prepared)

	if rec.overflow {
		httpapi.Fail(w, r, fault.New(
			http.StatusBadGateway, "extension_limit", "The dispatched response exceeds the response limit.",
		))

		return
	}

	if rec.status >= 400 {
		for name, values := range rec.header {
			for _, value := range values {
				w.Header().Add(name, value)
			}
		}

		w.WriteHeader(rec.status)
		_, _ = w.Write(rec.body.Bytes())

		return
	}

	var result any
	if rec.body.Len() > 0 {
		decoded, err := decodeAny(rec.body.Bytes())
		if err == nil {
			result = decoded
		} else {
			result = rec.body.String()
		}
	}

	httpapi.Respond(w, r, http.StatusOK, requestReply{Result: result})
}

func (service *Service) callBackend(
	w http.ResponseWriter,
	r *http.Request,
	act activation,
	caller access.Principal,
	body requestBody,
) {
	transport, err := backendRequest(body.Method, body.Params)
	if err != nil {
		httpapi.Fail(w, r, fault.Invalid(err.Error()))

		return
	}

	result, invokeErr := service.InvokeHTTP(r.Context(), act, caller, transport)
	outcome := "succeeded"
	code := ""

	if invokeErr != nil {
		outcome = "failed"
		code = failureCode(invokeErr)
	}

	if auditErr := service.auditBackend(r.Context(), act, caller, body.Method, outcome, code); auditErr != nil {
		httpapi.Fail(w, r, auditErr)

		return
	}

	if invokeErr != nil {
		httpapi.Fail(w, r, mapInvokeError(act, invokeErr))

		return
	}

	var decoded any
	if len(result) > 0 {
		value, err := decodeAny(result)
		if err == nil {
			decoded = value
		} else {
			decoded = string(result)
		}
	}

	httpapi.Respond(w, r, http.StatusOK, requestReply{Result: decoded})
}

func (service *Service) auditBackend(
	ctx context.Context,
	act activation,
	caller access.Principal,
	method string,
	outcome string,
	code string,
) error {
	plugin := access.NewPluginPrincipal(act.ID, act.PackageID, act.Version, act.Workspace, caller)
	pluginCtx := access.Attach(ctx, plugin)

	details := map[string]any{"method": truncateUTF8(method, 200), "outcome": outcome}
	if code != "" {
		details["code"] = code
	}

	record := audit.Record{
		Workspace: act.Workspace, Action: "extension.requested", Kind: "extension_activation", Resource: act.ID,
		Scope: act.Scope, Details: details,
	}

	if outcome != "succeeded" {
		record.Outcome = audit.Failed
		record.Code = code
	}

	return database.Transact(pluginCtx, service.pool, func(tx pgx.Tx) error {
		return audit.Write(pluginCtx, tx, record)
	})
}

func mapInvokeError(act activation, err error) error {
	kind := host.KindOf(err)
	var typed *host.Error

	if errors.As(err, &typed) && kind == host.KindGuest {
		details := map[string]any{}
		if typed.Code != "" {
			details["pluginCode"] = truncateUTF8(typed.Code, 120)
		}

		return fault.New(
			http.StatusBadGateway, "extension_error", "The plugin returned an error.",
		).Detailed(details)
	}

	switch kind {
	case host.KindCircuitOpen:
		return degradedError(act)
	case host.KindDeadline:
		return fault.New(http.StatusGatewayTimeout, "extension_timeout", "The plugin backend exceeded its call deadline.")
	case host.KindBusy:
		return fault.New(http.StatusTooManyRequests, "extension_busy", "The plugin backend is busy. Try again shortly.")
	case host.KindLimit, host.KindMemory:
		return fault.New(http.StatusBadGateway, "extension_limit", "The plugin backend exceeded a limit.")
	case host.KindCancelled:
		return fault.New(http.StatusServiceUnavailable, "extension_cancelled", "The plugin call was cancelled.")
	default:
		return fault.New(http.StatusBadGateway, "extension_failed", "The plugin backend failed.")
	}
}

func backendRequest(method string, rawParams json.RawMessage) (abi.HTTPRequest, error) {
	method = strings.TrimSpace(method)
	if method == "" {
		return abi.HTTPRequest{}, errors.New("method is required")
	}

	httpMethod, requestPath, query, err := parseBackendMethod(method)
	if err != nil {
		return abi.HTTPRequest{}, err
	}

	request := abi.HTTPRequest{Method: httpMethod, Path: requestPath, Query: query}
	if len(rawParams) == 0 {
		return request, nil
	}

	params, err := decodeAny(rawParams)
	if err != nil {
		return abi.HTTPRequest{}, errors.New("params is not valid JSON")
	}

	if httpMethod == http.MethodGet || httpMethod == http.MethodDelete {
		encoded, err := queryFromParams(params)
		if err != nil {
			return abi.HTTPRequest{}, err
		}

		if encoded != "" {
			if request.Query == "" {
				request.Query = encoded
			} else {
				request.Query += "&" + encoded
			}
		}

		return request, nil
	}

	request.Body = append([]byte(nil), rawParams...)

	return request, nil
}

func parseBackendMethod(method string) (string, string, string, error) {
	if space := strings.IndexByte(method, ' '); space > 0 && isHTTPMethod(strings.ToUpper(method[:space])) {
		httpMethod := strings.ToUpper(method[:space])
		rest := strings.TrimSpace(method[space+1:])
		if rest == "" {
			rest = "/"
		}

		if !strings.HasPrefix(rest, "/") {
			rest = "/" + rest
		}

		requestPath, query, _ := strings.Cut(rest, "?")

		return httpMethod, requestPath, query, nil
	}

	upper := strings.ToUpper(method)
	if isHTTPMethod(upper) {
		return upper, "/", "", nil
	}

	if strings.HasPrefix(method, "/") {
		requestPath, query, _ := strings.Cut(method, "?")

		return http.MethodGet, requestPath, query, nil
	}

	requestPath, query, _ := strings.Cut("/"+method, "?")

	return http.MethodPost, requestPath, query, nil
}

func queryFromParams(params any) (string, error) {
	switch typed := params.(type) {
	case nil:
		return "", nil
	case map[string]any:
		values := url.Values{}
		for key, value := range typed {
			appendQueryValue(values, key, value)
		}

		return values.Encode(), nil
	case string:
		return strings.TrimPrefix(typed, "?"), nil
	default:
		return "", errors.New("params for GET and DELETE must be an object or query string")
	}
}

func appendQueryValue(values url.Values, key string, value any) {
	switch typed := value.(type) {
	case nil:
		values.Add(key, "")
	case string:
		values.Add(key, typed)
	case json.Number:
		values.Add(key, typed.String())
	case bool:
		values.Add(key, strconv.FormatBool(typed))
	case []any:
		for _, item := range typed {
			appendQueryValue(values, key, item)
		}
	default:
		encoded, _ := json.Marshal(typed)
		values.Add(key, string(encoded))
	}
}

func isHTTPMethod(value string) bool {
	switch value {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead,
		http.MethodOptions:
		return true
	default:
		return false
	}
}
