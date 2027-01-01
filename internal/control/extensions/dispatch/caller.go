package dispatch

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/extensions"
	"github.com/vontask/runtime/internal/control/secrets"
	"github.com/vontask/runtime/internal/extension/host"
	"github.com/vontask/runtime/sdk/plugin/abi"
)

type callState struct {
	service      *Service
	act          activation
	invocationID uuid.UUID
	trigger      *access.Principal
	settings     map[string]string
	depth        int

	approvalsOnce sync.Once
	approvals     approvals
	approvalsErr  error

	secretMu sync.Mutex
	secrets  []string
}

func (state *callState) approvalsFor(ctx context.Context) (approvals, error) {
	state.approvalsOnce.Do(func() {
		state.approvals, state.approvalsErr = loadApprovals(ctx, state.service.pool, state.act)
	})

	return state.approvals, state.approvalsErr
}

func (state *callState) redact(message string) string {
	state.secretMu.Lock()
	values := append([]string(nil), state.secrets...)
	state.secretMu.Unlock()

	if len(values) == 0 {
		return message
	}

	sort.Slice(values, func(left, right int) bool { return len(values[left]) > len(values[right]) })

	for _, value := range values {
		if value != "" {
			message = strings.ReplaceAll(message, value, "[redacted]")
		}
	}

	return message
}

func (state *callState) rememberSecret(value string) {
	if value == "" {
		return
	}

	state.secretMu.Lock()
	state.secrets = append(state.secrets, value)
	state.secretMu.Unlock()
}

func (state *callState) WriteLog(ctx context.Context, entry host.LogEntry) error {
	message := state.redact(entry.Message)

	return state.service.writeLog(ctx, state.act, state.invocationID, entry.Level, message)
}

func coded(code, message string) error {
	return &host.CodedError{Code: code, Message: message}
}

func (state *callState) SecretsGet(ctx context.Context, name string) (string, bool, error) {
	if len(name) == 0 || len(name) > 128 {
		return "", false, coded(abi.CodeInvalidRequest, "secret name is not valid")
	}

	if definition, found := state.act.Manifest.Settings[name]; !found || !definition.Secret {
		return "", false, nil
	}

	if state.service.options.Vault == nil {
		return "", false, coded(abi.CodeUnavailable, "secret storage is unavailable")
	}

	const query = `
		SELECT version, ciphertext, nonce, wrapped_key, key_nonce, coalesce(key_id, '')
		FROM extension_activation_settings
		WHERE workspace_id = $1 AND activation_id = $2 AND key = $3 AND secret AND ciphertext IS NOT NULL`

	var (
		version int
		sealed  secrets.Envelope
	)

	err := state.service.pool.QueryRow(ctx, query, state.act.Workspace, state.act.ID, name).Scan(
		&version, &sealed.Ciphertext, &sealed.Nonce, &sealed.Wrapped, &sealed.Binding, &sealed.KeyID,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}

	if err != nil {
		return "", false, fmt.Errorf("read activation secret: %w", err)
	}

	value, err := state.service.options.Vault.Unseal(
		ctx, extensions.ActivationSettings, state.act.Workspace, state.act.ID, version, sealed,
	)
	if err != nil {
		return "", false, fmt.Errorf("unseal activation secret: %w", err)
	}

	state.rememberSecret(value)

	return value, true, nil
}

func (state *callState) StorageGet(ctx context.Context, key string) ([]byte, bool, error) {
	return state.storageGet(ctx, key)
}

func (state *callState) StoragePut(ctx context.Context, key string, value []byte) error {
	return state.storagePut(ctx, key, value, host.StorageCondition{})
}

func (state *callState) StoragePutConditional(
	ctx context.Context,
	key string,
	value []byte,
	condition host.StorageCondition,
) error {
	return state.storagePut(ctx, key, value, condition)
}

func (state *callState) StorageDelete(ctx context.Context, key string) error {
	return state.storageDelete(ctx, key)
}

func (state *callState) StorageList(ctx context.Context, prefix string, limit int) ([]string, error) {
	keys, _, err := state.storageListPage(ctx, prefix, "", limit)

	return keys, err
}

func (state *callState) StorageListPage(
	ctx context.Context,
	prefix string,
	after string,
	limit int,
) ([]string, string, error) {
	return state.storageListPage(ctx, prefix, after, limit)
}

func (state *callState) APIRequest(ctx context.Context, request host.APIRequest) (host.HTTPResponse, error) {
	return state.service.apiRequest(ctx, state, request)
}

func (state *callState) HTTPFetch(ctx context.Context, request host.FetchRequest) (host.HTTPResponse, error) {
	return state.service.httpFetch(ctx, state, request)
}
