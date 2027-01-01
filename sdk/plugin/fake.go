package plugin

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"sync"

	"github.com/vontask/runtime/sdk/plugin/abi"
)

// FakeHost is an in-memory Host for native tests of a plugin application. It
// implements activation storage, secrets, logging and configurable API and
// outbound HTTP handlers.
type FakeHost struct {
	Logs    []LogEntry
	Values  map[string][]byte
	Secrets map[string]string

	APIHandler   func(ctx context.Context, request APIRequest) (APIResponse, error)
	FetchHandler func(ctx context.Context, request FetchRequest) (FetchResponse, error)

	mu sync.Mutex
}

// NewFakeHost returns an empty FakeHost ready for use.
func NewFakeHost() *FakeHost {
	return &FakeHost{
		Values:  make(map[string][]byte),
		Secrets: make(map[string]string),
	}
}

// Call implements Host for the in-memory fake.
func (f *FakeHost) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	switch method {
	case abi.MethodLogWrite:
		return f.logWrite(params)
	case abi.MethodStorageGet:
		return f.storageGet(params)
	case abi.MethodStoragePut:
		return f.storagePut(params)
	case abi.MethodStorageDelete:
		return f.storageDelete(params)
	case abi.MethodStorageList:
		return f.storageList(params)
	case abi.MethodSecretsGet:
		return f.secretsGet(params)
	case abi.MethodAPIRequest:
		return f.apiRequest(ctx, params)
	case abi.MethodHTTPFetch:
		return f.httpFetch(ctx, params)
	default:
		return nil, &Error{Code: abi.CodeInvalidRequest, Message: "unknown host method " + method}
	}
}

func fakeResult(value any) (json.RawMessage, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}

	return encoded, nil
}

func (f *FakeHost) logWrite(params json.RawMessage) (json.RawMessage, error) {
	var request abi.LogParams
	if err := json.Unmarshal(params, &request); err != nil {
		return nil, &Error{Code: abi.CodeInvalidRequest, Message: "invalid log.write parameters"}
	}

	f.mu.Lock()
	f.Logs = append(f.Logs, LogEntry{Level: request.Level, Message: request.Message})
	f.mu.Unlock()

	return json.RawMessage("null"), nil
}

func (f *FakeHost) storageGet(params json.RawMessage) (json.RawMessage, error) {
	var request abi.StorageGetParams
	if err := json.Unmarshal(params, &request); err != nil {
		return nil, &Error{Code: abi.CodeInvalidRequest, Message: "invalid storage.get parameters"}
	}

	f.mu.Lock()
	value, found := f.Values[request.Key]
	f.mu.Unlock()

	if !found {
		return fakeResult(abi.StorageValue{Found: false})
	}

	return fakeResult(abi.StorageValue{Value: append([]byte(nil), value...), Found: true})
}

func (f *FakeHost) storagePut(params json.RawMessage) (json.RawMessage, error) {
	var request abi.StoragePutParams
	if err := json.Unmarshal(params, &request); err != nil {
		return nil, &Error{Code: abi.CodeInvalidRequest, Message: "invalid storage.put parameters"}
	}

	f.mu.Lock()
	if f.Values == nil {
		f.Values = make(map[string][]byte)
	}

	f.Values[request.Key] = append([]byte(nil), request.Value...)
	f.mu.Unlock()

	return json.RawMessage("null"), nil
}

func (f *FakeHost) storageDelete(params json.RawMessage) (json.RawMessage, error) {
	var request abi.StorageDeleteParams
	if err := json.Unmarshal(params, &request); err != nil {
		return nil, &Error{Code: abi.CodeInvalidRequest, Message: "invalid storage.delete parameters"}
	}

	f.mu.Lock()
	delete(f.Values, request.Key)
	f.mu.Unlock()

	return json.RawMessage("null"), nil
}

func (f *FakeHost) storageList(params json.RawMessage) (json.RawMessage, error) {
	var request abi.StorageListParams
	if err := json.Unmarshal(params, &request); err != nil {
		return nil, &Error{Code: abi.CodeInvalidRequest, Message: "invalid storage.list parameters"}
	}

	f.mu.Lock()
	keys := make([]string, 0, len(f.Values))
	for key := range f.Values {
		if strings.HasPrefix(key, request.Prefix) {
			keys = append(keys, key)
		}
	}
	f.mu.Unlock()

	sort.Strings(keys)
	if request.Limit > 0 && len(keys) > request.Limit {
		keys = keys[:request.Limit]
	}

	return fakeResult(abi.StorageListResult{Keys: keys})
}

func (f *FakeHost) secretsGet(params json.RawMessage) (json.RawMessage, error) {
	var request abi.SecretGetParams
	if err := json.Unmarshal(params, &request); err != nil {
		return nil, &Error{Code: abi.CodeInvalidRequest, Message: "invalid secrets.get parameters"}
	}

	f.mu.Lock()
	value, found := f.Secrets[request.Name]
	f.mu.Unlock()

	if !found {
		return nil, &Error{Code: abi.CodeNotFound, Message: "secret is not set"}
	}

	return fakeResult(abi.SecretValue{Value: value})
}

func (f *FakeHost) apiRequest(ctx context.Context, params json.RawMessage) (json.RawMessage, error) {
	var request abi.APIRequestParams
	if err := json.Unmarshal(params, &request); err != nil {
		return nil, &Error{Code: abi.CodeInvalidRequest, Message: "invalid api.request parameters"}
	}

	f.mu.Lock()
	handler := f.APIHandler
	f.mu.Unlock()
	if handler == nil {
		return nil, &Error{Code: abi.CodeUnavailable, Message: "no API handler is configured on the fake host"}
	}

	response, err := handler(ctx, request)
	if err != nil {
		return nil, err
	}

	return fakeResult(abi.HostHTTPResponse{Status: response.Status, Headers: response.Headers, Body: response.Body})
}

func (f *FakeHost) httpFetch(ctx context.Context, params json.RawMessage) (json.RawMessage, error) {
	var request abi.HTTPFetchParams
	if err := json.Unmarshal(params, &request); err != nil {
		return nil, &Error{Code: abi.CodeInvalidRequest, Message: "invalid http.fetch parameters"}
	}

	f.mu.Lock()
	handler := f.FetchHandler
	f.mu.Unlock()
	if handler == nil {
		return nil, &Error{Code: abi.CodeUnavailable, Message: "no HTTP handler is configured on the fake host"}
	}

	response, err := handler(ctx, request)
	if err != nil {
		return nil, err
	}

	return fakeResult(abi.HostHTTPResponse{Status: response.Status, Headers: response.Headers, Body: response.Body})
}
