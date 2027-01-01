// Package abi defines the JSON messages and constants of the experimental
// v0alpha1 extension ABI. It is shared by the host runtime and the guest SDK so
// that both sides agree on one definition. The ABI is experimental and carries
// no compatibility guarantee.
package abi

import "encoding/json"

const (
	// Version is the extension API version implemented by this ABI.
	Version = "v0alpha1"

	// HostModule and HostFunction name the host import that guests call.
	HostModule   = "vontask_v0alpha1"
	HostFunction = "call"

	// ExportInitialize, ExportAlloc, ExportHandle and ExportMemory are the
	// exports that every backend module must provide.
	ExportInitialize = "_initialize"
	ExportAlloc      = "vontask_alloc"
	ExportHandle     = "vontask_handle"
	ExportMemory     = "memory"
)

// RequestType identifies the kind of invocation sent to a backend.
type RequestType string

const (
	TypeHTTP      RequestType = "http"
	TypeEvent     RequestType = "event"
	TypeSchedule  RequestType = "schedule"
	TypeLifecycle RequestType = "lifecycle"
)

// Error codes used in invocation responses and host call responses.
const (
	CodeInvalidRequest   = "invalid_request"
	CodeNotFound         = "not_found"
	CodePermissionDenied = "permission_denied"
	CodeLimitExceeded    = "limit_exceeded"
	CodeUnavailable      = "unavailable"
	CodeInternal         = "internal"
	CodeConflict         = "conflict"
)

// Host call method names.
const (
	MethodLogWrite      = "log.write"
	MethodStorageGet    = "storage.get"
	MethodStoragePut    = "storage.put"
	MethodStorageDelete = "storage.delete"
	MethodStorageList   = "storage.list"
	MethodSecretsGet    = "secrets.get"
	MethodAPIRequest    = "api.request"
	MethodHTTPFetch     = "http.fetch"
)

// Lifecycle events.
const (
	LifecycleActivate   = "activate"
	LifecycleDeactivate = "deactivate"
)

// Pack combines a guest memory pointer and length into the packed u64 form
// used by host and guest exports.
func Pack(pointer, length uint32) uint64 {
	return uint64(pointer)<<32 | uint64(length)
}

// Unpack splits a packed pointer and length into its parts.
func Unpack(packed uint64) (uint32, uint32) {
	return uint32(packed >> 32), uint32(packed)
}

// Request is the JSON document sent from the host into a backend.
type Request struct {
	Type    RequestType     `json:"type"`
	Context Context         `json:"context"`
	Payload json.RawMessage `json:"payload"`
}

// Context carries the public metadata of one invocation. It never contains a
// session, token or cookie.
type Context struct {
	PluginID      string `json:"pluginId"`
	PluginVersion string `json:"pluginVersion"`
	ActivationID  string `json:"activationId"`
	WorkspaceID   string `json:"workspaceId"`
	InvocationID  string `json:"invocationId"`

	Settings  map[string]string `json:"settings,omitempty"`
	Principal *Principal        `json:"principal,omitempty"`
}

// Principal identifies the person who triggered an invocation.
type Principal struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Response is the JSON document returned by a backend. Exactly one of Result
// or Error is present.
type Response struct {
	Result json.RawMessage `json:"result,omitempty"`
	Error  *Error          `json:"error,omitempty"`
}

// Error describes a failure returned by a backend or host call. It implements
// error so guest code can return it directly.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Error returns the message with the code when one is present.
func (e *Error) Error() string {
	if e == nil {
		return ""
	}

	if e.Code == "" {
		return e.Message
	}

	return e.Code + ": " + e.Message
}

// HTTPRequest is the payload of an http invocation.
type HTTPRequest struct {
	Method string `json:"method"`
	Path   string `json:"path"`
	Query  string `json:"query,omitempty"`

	Headers map[string][]string `json:"headers,omitempty"`
	Body    []byte              `json:"body,omitempty"`

	// Params holds path parameters captured by the SDK router. It is never
	// present on the wire.
	Params map[string]string `json:"-"`
}

// HTTPResponse is the result of a successful http invocation.
type HTTPResponse struct {
	Status  int                 `json:"status"`
	Headers map[string][]string `json:"headers,omitempty"`
	Body    []byte              `json:"body,omitempty"`
}

// Event is the payload of an event invocation.
type Event struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data,omitempty"`
}

// Schedule is the payload of a schedule invocation.
type Schedule struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Lifecycle is the payload of a lifecycle invocation.
type Lifecycle struct {
	Event string `json:"event"`
}

// HostCall is the JSON document sent from a guest to the host call export.
type HostCall struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

// HostResponse is the JSON document returned by a host call. Exactly one of
// Result or Error is present.
type HostResponse struct {
	Result json.RawMessage `json:"result,omitempty"`
	Error  *Error          `json:"error,omitempty"`
}

// LogParams are the parameters of log.write.
type LogParams struct {
	Level   string `json:"level"`
	Message string `json:"message"`
}

// StorageGetParams are the parameters of storage.get.
type StorageGetParams struct {
	Key string `json:"key"`
}

// StorageValue is the result of storage.get. Value is base64 encoded in JSON.
type StorageValue struct {
	Value []byte `json:"value,omitempty"`
	Found bool   `json:"found"`
}

// StoragePutParams are the parameters of storage.put. When IfAbsent is true
// the write succeeds only when the key is absent. When IfMatch is present the
// write succeeds only when the current value equals it. A failed condition
// returns the conflict error code.
type StoragePutParams struct {
	Key      string  `json:"key"`
	Value    []byte  `json:"value"`
	IfAbsent bool    `json:"ifAbsent,omitempty"`
	IfMatch  *[]byte `json:"ifMatch,omitempty"`
}

// StorageDeleteParams are the parameters of storage.delete.
type StorageDeleteParams struct {
	Key string `json:"key"`
}

// StorageListParams are the parameters of storage.list. Keys are ordered
// lexicographically and begin strictly after After when it is present.
type StorageListParams struct {
	Prefix string `json:"prefix,omitempty"`
	After  string `json:"after,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

// StorageListResult is the result of storage.list. Next is the cursor to pass
// as After for the following page, and is empty when no keys remain.
type StorageListResult struct {
	Keys []string `json:"keys"`
	Next string   `json:"next,omitempty"`
}

// SecretGetParams are the parameters of secrets.get.
type SecretGetParams struct {
	Name string `json:"name"`
}

// SecretValue is the result of secrets.get.
type SecretValue struct {
	Value string `json:"value"`
}

// APIRequestParams are the parameters of api.request. Path may include a query
// string.
type APIRequestParams struct {
	Method  string              `json:"method"`
	Path    string              `json:"path"`
	Headers map[string][]string `json:"headers,omitempty"`
	Body    []byte              `json:"body,omitempty"`
}

// HTTPFetchParams are the parameters of http.fetch.
type HTTPFetchParams struct {
	Method  string              `json:"method"`
	URL     string              `json:"url"`
	Headers map[string][]string `json:"headers,omitempty"`
	Body    []byte              `json:"body,omitempty"`
}

// HostHTTPResponse is the result of api.request and http.fetch.
type HostHTTPResponse struct {
	Status  int                 `json:"status"`
	Headers map[string][]string `json:"headers,omitempty"`
	Body    []byte              `json:"body,omitempty"`
}
