package host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"

	"github.com/tetratelabs/wazero/api"

	"github.com/vontask/runtime/sdk/plugin/abi"
)

const tailLimit = 1024

type logSink struct {
	state  *invocation
	level  string
	buffer []byte
	tail   []byte
}

func newLogSink(level string) *logSink {
	return &logSink{level: level}
}

// Write accepts bytes from the guest's standard output or error. It never
// returns an error to WASI: exceeding a log limit is recorded and turns the
// invocation into a limit failure, and further output is dropped.
func (s *logSink) Write(data []byte) (int, error) {
	if s.state == nil {
		return len(data), nil
	}

	s.recordTail(data)

	if s.state.halted() {
		return len(data), nil
	}

	s.state.logBytes += len(data)
	if s.state.logBytes > s.state.limits.LogBytes {
		s.state.setLimit("log output exceeds limit of %d bytes", s.state.limits.LogBytes)

		return len(data), nil
	}

	for _, current := range data {
		if current == '\n' {
			if len(s.buffer) > 0 {
				message := string(s.buffer)
				s.buffer = s.buffer[:0]
				s.state.emitStreamLog(s.level, message)
			}

			continue
		}

		if len(s.buffer) >= s.state.limits.LineBytes {
			s.state.setLimit("log line exceeds limit of %d bytes", s.state.limits.LineBytes)

			return len(data), nil
		}

		s.buffer = append(s.buffer, current)
	}

	return len(data), nil
}

func (s *logSink) recordTail(data []byte) {
	s.tail = append(s.tail, data...)
	if len(s.tail) > tailLimit {
		s.tail = append(s.tail[:0], s.tail[len(s.tail)-tailLimit:]...)
	}
}

// Flush emits a trailing line that did not end with a newline.
func (s *logSink) Flush() {
	if s.state == nil || len(s.buffer) == 0 {
		return
	}

	message := string(s.buffer)
	s.buffer = s.buffer[:0]

	if !s.state.halted() {
		s.state.emitStreamLog(s.level, message)
	}
}

func (inv *invocation) halted() bool {
	return inv.panicErr != nil || inv.limitErr != nil
}

func (inv *invocation) emitStreamLog(level, message string) {
	if inv.halted() {
		return
	}

	defer func() {
		if recovered := recover(); recovered != nil {
			inv.setPanic(recovered)
		}
	}()

	if err := inv.caller.WriteLog(inv.ctx, LogEntry{Level: level, Message: message}); err != nil {
		inv.noteHostError(err)
	}
}

type hostFailure struct {
	Code    string
	Message string
}

func errorHostResponse(code, message string) abi.HostResponse {
	return abi.HostResponse{Error: &abi.Error{Code: code, Message: message}}
}

func (inv *invocation) hostCall(mod api.Module, pointer, length uint32) (packed uint64) {
	defer func() {
		if recovered := recover(); recovered != nil {
			inv.setPanic(recovered)
			packed = 0
		}
	}()

	if inv.panicErr != nil {
		return 0
	}

	if int64(length) > int64(inv.limits.RequestBytes) {
		inv.setLimit("host call size %d exceeds request limit of %d bytes", length, inv.limits.RequestBytes)

		return 0
	}

	memory := mod.Memory()
	if memory == nil {
		inv.setFatal(KindMalformed, "host call received a module without memory")

		return 0
	}

	data, ok := memory.Read(pointer, length)
	if !ok {
		inv.setFatal(KindMalformed, "host call range %d+%d is outside guest memory", pointer, length)

		return 0
	}

	copied := append([]byte(nil), data...)
	inv.hostCalls++

	if inv.hostCalls > inv.limits.HostCalls {
		inv.setLimit("host call limit of %d exceeded", inv.limits.HostCalls)

		return inv.writeHostResponse(mod, errorHostResponse(abi.CodeLimitExceeded, "host call limit exceeded"))
	}

	var call abi.HostCall
	if err := json.Unmarshal(copied, &call); err != nil {
		return inv.writeHostResponse(mod, errorHostResponse(abi.CodeInvalidRequest, "host call is not valid JSON"))
	}

	if call.Method == "" {
		return inv.writeHostResponse(mod, errorHostResponse(abi.CodeInvalidRequest, "host call has no method"))
	}

	result, failure := inv.dispatchHostCall(call)
	if inv.panicErr != nil {
		return 0
	}

	if failure != nil {
		return inv.writeHostResponse(mod, errorHostResponse(failure.Code, failure.Message))
	}

	return inv.writeHostResponse(mod, abi.HostResponse{Result: result})
}

func (inv *invocation) dispatchHostCall(call abi.HostCall) (json.RawMessage, *hostFailure) {
	switch call.Method {
	case abi.MethodLogWrite:
		return inv.callLogWrite(call.Params)
	case abi.MethodStorageGet:
		return inv.callStorageGet(call.Params)
	case abi.MethodStoragePut:
		return inv.callStoragePut(call.Params)
	case abi.MethodStorageDelete:
		return inv.callStorageDelete(call.Params)
	case abi.MethodStorageList:
		return inv.callStorageList(call.Params)
	case abi.MethodSecretsGet:
		return inv.callSecretsGet(call.Params)
	case abi.MethodAPIRequest:
		return inv.callAPIRequest(call.Params)
	case abi.MethodHTTPFetch:
		return inv.callHTTPFetch(call.Params)
	default:
		return nil, &hostFailure{Code: abi.CodeInvalidRequest, Message: fmt.Sprintf("unknown host method %q", call.Method)}
	}
}

func decodeParams(raw json.RawMessage, target any) *hostFailure {
	if len(raw) == 0 {
		raw = json.RawMessage("null")
	}

	if err := json.Unmarshal(raw, target); err != nil {
		return &hostFailure{Code: abi.CodeInvalidRequest, Message: "invalid host call parameters"}
	}

	return nil
}

func encodeResult(value any) (json.RawMessage, *hostFailure) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, &hostFailure{Code: abi.CodeInternal, Message: "cannot encode host call result"}
	}

	return data, nil
}

func (inv *invocation) callLogWrite(params json.RawMessage) (json.RawMessage, *hostFailure) {
	var request abi.LogParams
	if failure := decodeParams(params, &request); failure != nil {
		return nil, failure
	}

	switch request.Level {
	case "debug", "info", "warn", "error":
	default:
		return nil, &hostFailure{Code: abi.CodeInvalidRequest, Message: "log level must be debug, info, warn or error"}
	}

	if len(request.Message) > inv.limits.LineBytes {
		inv.setLimit("log line of %d bytes exceeds limit of %d bytes", len(request.Message), inv.limits.LineBytes)

		return nil, &hostFailure{Code: abi.CodeLimitExceeded, Message: "log line exceeds the line limit"}
	}

	if inv.logBytes+len(request.Message) > inv.limits.LogBytes {
		inv.setLimit("log output exceeds limit of %d bytes", inv.limits.LogBytes)

		return nil, &hostFailure{Code: abi.CodeLimitExceeded, Message: "log output exceeds the invocation limit"}
	}

	inv.logBytes += len(request.Message)

	if err := inv.caller.WriteLog(inv.ctx, LogEntry{Level: request.Level, Message: request.Message}); err != nil {
		inv.noteHostError(err)

		return nil, callerFailure(err)
	}

	return json.RawMessage("null"), nil
}

func (inv *invocation) callStorageGet(params json.RawMessage) (json.RawMessage, *hostFailure) {
	var request abi.StorageGetParams
	if failure := decodeParams(params, &request); failure != nil {
		return nil, failure
	}

	value, found, err := inv.caller.StorageGet(inv.ctx, request.Key)
	if err != nil {
		inv.noteHostError(err)

		return nil, callerFailure(err)
	}

	return encodeResult(abi.StorageValue{Value: value, Found: found})
}

func (inv *invocation) callStoragePut(params json.RawMessage) (json.RawMessage, *hostFailure) {
	var request abi.StoragePutParams
	if failure := decodeParams(params, &request); failure != nil {
		return nil, failure
	}

	conditional := request.IfAbsent || request.IfMatch != nil

	if conditional {
		storage, ok := inv.caller.(ConditionalStorage)
		if !ok {
			return nil, &hostFailure{Code: abi.CodeInvalidRequest, Message: "conditional storage writes are not supported"}
		}

		condition := StorageCondition{IfAbsent: request.IfAbsent}
		if request.IfMatch != nil {
			condition.HasMatch = true
			condition.IfMatch = *request.IfMatch
		}

		if err := storage.StoragePutConditional(inv.ctx, request.Key, request.Value, condition); err != nil {
			inv.noteHostError(err)

			return nil, callerFailure(err)
		}

		return json.RawMessage("null"), nil
	}

	if err := inv.caller.StoragePut(inv.ctx, request.Key, request.Value); err != nil {
		inv.noteHostError(err)

		return nil, callerFailure(err)
	}

	return json.RawMessage("null"), nil
}

func (inv *invocation) callStorageDelete(params json.RawMessage) (json.RawMessage, *hostFailure) {
	var request abi.StorageDeleteParams
	if failure := decodeParams(params, &request); failure != nil {
		return nil, failure
	}

	if err := inv.caller.StorageDelete(inv.ctx, request.Key); err != nil {
		inv.noteHostError(err)

		return nil, callerFailure(err)
	}

	return json.RawMessage("null"), nil
}

func (inv *invocation) callStorageList(params json.RawMessage) (json.RawMessage, *hostFailure) {
	var request abi.StorageListParams
	if failure := decodeParams(params, &request); failure != nil {
		return nil, failure
	}

	var (
		keys []string
		next string
		err  error
	)

	if pager, ok := inv.caller.(PagedStorage); ok {
		keys, next, err = pager.StorageListPage(inv.ctx, request.Prefix, request.After, request.Limit)
	} else {
		keys, err = inv.caller.StorageList(inv.ctx, request.Prefix, request.Limit)
	}

	if err != nil {
		inv.noteHostError(err)

		return nil, callerFailure(err)
	}

	if keys == nil {
		keys = []string{}
	}

	return encodeResult(abi.StorageListResult{Keys: keys, Next: next})
}

func (inv *invocation) callSecretsGet(params json.RawMessage) (json.RawMessage, *hostFailure) {
	var request abi.SecretGetParams
	if failure := decodeParams(params, &request); failure != nil {
		return nil, failure
	}

	value, found, err := inv.caller.SecretsGet(inv.ctx, request.Name)
	if err != nil {
		inv.noteHostError(err)

		return nil, callerFailure(err)
	}

	if !found {
		return nil, &hostFailure{Code: abi.CodeNotFound, Message: "secret is not set"}
	}

	return encodeResult(abi.SecretValue{Value: value})
}

func (inv *invocation) callAPIRequest(params json.RawMessage) (json.RawMessage, *hostFailure) {
	var request abi.APIRequestParams
	if failure := decodeParams(params, &request); failure != nil {
		return nil, failure
	}

	response, err := inv.caller.APIRequest(inv.ctx, APIRequest{
		Method:  request.Method,
		Path:    request.Path,
		Headers: request.Headers,
		Body:    request.Body,
	})
	if err != nil {
		inv.noteHostError(err)

		return nil, callerFailure(err)
	}

	return encodeResult(abi.HostHTTPResponse{Status: response.Status, Headers: response.Headers, Body: response.Body})
}

func (inv *invocation) callHTTPFetch(params json.RawMessage) (json.RawMessage, *hostFailure) {
	var request abi.HTTPFetchParams
	if failure := decodeParams(params, &request); failure != nil {
		return nil, failure
	}

	response, err := inv.caller.HTTPFetch(inv.ctx, FetchRequest{
		Method:  request.Method,
		URL:     request.URL,
		Headers: request.Headers,
		Body:    request.Body,
	})
	if err != nil {
		inv.noteHostError(err)

		return nil, callerFailure(err)
	}

	return encodeResult(abi.HostHTTPResponse{Status: response.Status, Headers: response.Headers, Body: response.Body})
}

func callerFailure(err error) *hostFailure {
	var coded *CodedError
	if errors.As(err, &coded) {
		code := coded.Code
		if code == "" {
			code = abi.CodeInternal
		}

		message := coded.Message
		if message == "" {
			message = "host call failed"
		}

		return &hostFailure{Code: code, Message: message}
	}

	if errors.Is(err, context.DeadlineExceeded) {
		return &hostFailure{Code: abi.CodeUnavailable, Message: "host call timed out"}
	}

	if errors.Is(err, context.Canceled) {
		return &hostFailure{Code: abi.CodeUnavailable, Message: "host call was cancelled"}
	}

	return &hostFailure{Code: abi.CodeInternal, Message: "host call failed"}
}

func (inv *invocation) noteHostError(err error) {
	var coded *CodedError
	if errors.As(err, &coded) {
		switch coded.Code {
		case "", abi.CodeInternal, abi.CodeUnavailable:
			inv.hostFailed = true
		}

		return
	}

	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return
	}

	inv.hostFailed = true
}

func (inv *invocation) writeHostResponse(mod api.Module, response abi.HostResponse) uint64 {
	if inv.panicErr != nil {
		return 0
	}

	data, err := json.Marshal(response)
	if err != nil {
		inv.setFatal(KindMalformed, "cannot encode host response: %v", err)

		return 0
	}

	if len(data) > inv.limits.ResponseBytes {
		inv.setLimit("host response of %d bytes exceeds limit of %d bytes", len(data), inv.limits.ResponseBytes)

		return 0
	}

	alloc := mod.ExportedFunction(abi.ExportAlloc)
	if alloc == nil {
		inv.setFatal(KindMalformed, "module has no %s export during host call", abi.ExportAlloc)

		return 0
	}

	results, allocErr := alloc.Call(inv.ctx, uint64(len(data)))
	if allocErr != nil {
		if inv.fatalErr == nil {
			inv.fatalErr = classifyExecution(allocErr, inv.ctx, "")
		}

		return 0
	}

	if len(results) != 1 || results[0] > math.MaxUint32 {
		inv.setFatal(KindMalformed, "vontask_alloc returned an invalid result during host call")

		return 0
	}

	pointer := uint32(results[0])
	memory := mod.Memory()
	if memory == nil || !inBounds(memory, pointer, uint32(len(data))) {
		inv.setFatal(KindMalformed, "vontask_alloc returned out-of-bounds range %d+%d during host call", pointer, len(data))

		return 0
	}

	if !memory.Write(pointer, data) {
		inv.setFatal(KindMalformed, "cannot write host response to guest memory")

		return 0
	}

	return abi.Pack(pointer, uint32(len(data)))
}
