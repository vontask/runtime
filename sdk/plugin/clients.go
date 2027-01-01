package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/vontask/runtime/sdk/plugin/abi"
)

func callHost[T any](ctx context.Context, host Host, method string, params any) (T, error) {
	var zero T

	if host == nil {
		return zero, &Error{Code: CodeUnavailable, Message: "plugin: no host is available outside a WASI guest; supply Options.Host for native tests"}
	}

	encoded, err := json.Marshal(params)
	if err != nil {
		return zero, fmt.Errorf("plugin: encode %s parameters: %w", method, err)
	}

	raw, err := host.Call(ctx, method, encoded)
	if err != nil {
		return zero, err
	}

	var result T
	if err := json.Unmarshal(raw, &result); err != nil {
		return zero, fmt.Errorf("plugin: decode %s result: %w", method, err)
	}

	return result, nil
}

// LogClient writes bounded log lines for the activation.
type LogClient struct {
	ctx  context.Context
	host Host
}

// Debug writes a debug line.
func (l *LogClient) Debug(message string) error {
	return l.write("debug", message)
}

// Info writes an informational line.
func (l *LogClient) Info(message string) error {
	return l.write("info", message)
}

// Warn writes a warning line.
func (l *LogClient) Warn(message string) error {
	return l.write("warn", message)
}

// Error writes an error line.
func (l *LogClient) Error(message string) error {
	return l.write("error", message)
}

func (l *LogClient) write(level, message string) error {
	_, err := callHost[struct{}](l.ctx, l.host, abi.MethodLogWrite, abi.LogParams{Level: level, Message: message})

	return err
}

// StorageClient accesses storage private to one activation.
type StorageClient struct {
	ctx  context.Context
	host Host
}

// Get reads a key. It returns found false when the key does not exist.
func (s *StorageClient) Get(key string) ([]byte, bool, error) {
	result, err := callHost[abi.StorageValue](s.ctx, s.host, abi.MethodStorageGet, abi.StorageGetParams{Key: key})
	if err != nil {
		return nil, false, err
	}

	return result.Value, result.Found, nil
}

// Put stores a value under a key.
func (s *StorageClient) Put(key string, value []byte) error {
	_, err := callHost[struct{}](s.ctx, s.host, abi.MethodStoragePut, abi.StoragePutParams{Key: key, Value: value})

	return err
}

// PutIfAbsent stores a value only when the key does not exist. It returns
// false without an error when the key already exists.
func (s *StorageClient) PutIfAbsent(key string, value []byte) (bool, error) {
	_, err := callHost[struct{}](s.ctx, s.host, abi.MethodStoragePut, abi.StoragePutParams{
		Key: key, Value: value, IfAbsent: true,
	})
	if err != nil {
		var coded *Error
		if errors.As(err, &coded) && coded.Code == abi.CodeConflict {
			return false, nil
		}

		return false, err
	}

	return true, nil
}

// CompareAndSwap stores a value only when the key currently holds expected. It
// returns false without an error when the current value differs or the key is
// absent.
func (s *StorageClient) CompareAndSwap(key string, expected, value []byte) (bool, error) {
	_, err := callHost[struct{}](s.ctx, s.host, abi.MethodStoragePut, abi.StoragePutParams{
		Key: key, Value: value, IfMatch: &expected,
	})
	if err != nil {
		var coded *Error
		if errors.As(err, &coded) && coded.Code == abi.CodeConflict {
			return false, nil
		}

		return false, err
	}

	return true, nil
}

// Delete removes a key.
func (s *StorageClient) Delete(key string) error {
	_, err := callHost[struct{}](s.ctx, s.host, abi.MethodStorageDelete, abi.StorageDeleteParams{Key: key})

	return err
}

// List returns keys with a prefix, up to the host's limit for this call.
func (s *StorageClient) List(prefix string, limit int) ([]string, error) {
	keys, _, err := s.ListPage(prefix, "", limit)

	return keys, err
}

// ListPage returns key names with a prefix after the given cursor. The next
// cursor is empty when there are no more keys.
func (s *StorageClient) ListPage(prefix, after string, limit int) ([]string, string, error) {
	result, err := callHost[abi.StorageListResult](s.ctx, s.host, abi.MethodStorageList, abi.StorageListParams{
		Prefix: prefix, After: after, Limit: limit,
	})
	if err != nil {
		return nil, "", err
	}

	return result.Keys, result.Next, nil
}

// SecretsClient reads secret settings entered for this activation.
type SecretsClient struct {
	ctx  context.Context
	host Host
}

// Get reads a named secret. It returns found false when the secret is not set.
func (s *SecretsClient) Get(name string) (string, bool, error) {
	result, err := callHost[abi.SecretValue](s.ctx, s.host, abi.MethodSecretsGet, abi.SecretGetParams{Name: name})
	if err != nil {
		var coded *Error
		if errors.As(err, &coded) && coded.Code == abi.CodeNotFound {
			return "", false, nil
		}

		return "", false, err
	}

	return result.Value, true, nil
}

// HTTPClient fetches approved outbound hosts.
type HTTPClient struct {
	ctx  context.Context
	host Host
}

// Fetch performs an outbound request through Runtime's guarded client.
func (h *HTTPClient) Fetch(request FetchRequest) (FetchResponse, error) {
	return callHost[abi.HostHTTPResponse](h.ctx, h.host, abi.MethodHTTPFetch, request)
}

// APIClient calls operations of Runtime's public API.
type APIClient struct {
	ctx  context.Context
	host Host
}

// Request performs a public API request under the plugin principal rules.
func (a *APIClient) Request(request APIRequest) (APIResponse, error) {
	return callHost[abi.HostHTTPResponse](a.ctx, a.host, abi.MethodAPIRequest, request)
}
