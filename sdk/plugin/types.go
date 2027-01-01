package plugin

import "github.com/vontask/runtime/sdk/plugin/abi"

// Type aliases expose the ABI JSON documents as the SDK's public types. Their
// JSON definitions live only in package abi.
type (
	Request       = abi.Request
	Response      = abi.Response
	Invocation    = abi.Context
	Principal     = abi.Principal
	Error         = abi.Error
	HTTPRequest   = abi.HTTPRequest
	HTTPResponse  = abi.HTTPResponse
	Event         = abi.Event
	Schedule      = abi.Schedule
	Lifecycle     = abi.Lifecycle
	APIRequest    = abi.APIRequestParams
	APIResponse   = abi.HostHTTPResponse
	FetchRequest  = abi.HTTPFetchParams
	FetchResponse = abi.HostHTTPResponse

	RequestType = abi.RequestType
)

// Request types and lifecycle events.
const (
	TypeHTTP      = abi.TypeHTTP
	TypeEvent     = abi.TypeEvent
	TypeSchedule  = abi.TypeSchedule
	TypeLifecycle = abi.TypeLifecycle

	LifecycleActivate   = abi.LifecycleActivate
	LifecycleDeactivate = abi.LifecycleDeactivate
)

// Error codes used in responses and host calls.
const (
	CodeInvalidRequest   = abi.CodeInvalidRequest
	CodeNotFound         = abi.CodeNotFound
	CodePermissionDenied = abi.CodePermissionDenied
	CodeLimitExceeded    = abi.CodeLimitExceeded
	CodeUnavailable      = abi.CodeUnavailable
	CodeInternal         = abi.CodeInternal
	CodeConflict         = abi.CodeConflict
)
